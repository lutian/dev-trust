package council

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/lutian/dev-trust/internal/trust"
)

// Runners selects only built-in, same-provider models and invocation policies.
// Its zero value cannot execute a review. No external runner configuration loads.
type Runners struct {
	provider   trust.EvalProvider
	executable string
	models     []string
}

// NewRunners resolves the selected provider's CLI and the shared eval default
// trio. Security, performance and architecture use distinct models; business
// deliberately reuses the first model, and the judge uses the last (coordinator).
// Unavailable providers fail closed, never falling back to another provider.
func NewRunners(provider trust.EvalProvider) (Runners, error) {
	name := map[trust.EvalProvider]string{trust.ProviderClaudeCode: "claude", trust.ProviderCodex: "codex", trust.ProviderCursor: "cursor-agent"}[provider]
	if name == "" {
		return Runners{}, fmt.Errorf("council: unsupported provider %q", provider)
	}
	executable, err := exec.LookPath(name)
	if err != nil {
		return Runners{}, fmt.Errorf("council: %s is not installed or not on PATH", name)
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		return Runners{}, err
	}
	settings, err := (trust.EvalSettings{}).ForProvider(provider)
	if err != nil {
		return Runners{}, err
	}
	return Runners{provider, executable, settings.Models}, nil
}

func (r Runners) model(role string) string {
	index := map[string]int{"security": 0, "performance": 1, "architecture": 2, "business": 0, "judge": 2}[role]
	return r.models[index]
}

func (r Runners) argv(input request, dir string, data []byte) ([]string, error) {
	model := r.model(input.Role)
	switch r.provider {
	case trust.ProviderClaudeCode:
		return []string{"--print", "--output-format", "json", "--model", model, "--tools", "", "--permission-mode", "dontAsk", "--setting-sources", "", "--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`, "--safe-mode", "--disable-slash-commands", "--no-session-persistence"}, nil
	case trust.ProviderCodex:
		return []string{"exec", "--json", "--model", model, "--sandbox", "read-only",
			"--disable", "shell_tool", "--disable", "unified_exec", "--disable", "apps", "--config", `web_search="disabled"`,
			"--config", `approval_policy="never"`, "--config", "project_doc_max_bytes=0", "--ignore-user-config", "--ignore-rules", "--ephemeral", "--skip-git-repo-check", "-"}, nil
	case trust.ProviderCursor:
		// Cursor documents only positional prompts. Bound the individual argument
		// below Linux's per-argument limit rather than truncating review material.
		if len(data) > 96<<10 {
			return nil, errors.New("cursor review request exceeds 96 KiB; narrow the review scope")
		}
		return []string{"--print", "--output-format", "json", "--model", model, "--mode", "ask", "--sandbox", "enabled", "--trust", "--workspace", dir, "--", string(data)}, nil
	}
	return nil, errors.New("unsupported council provider")
}

// providerEnv deliberately allowlists runtime essentials and only the selected
// provider's authentication variables. Publishing credentials, endpoint overrides,
// nested-session state, shell/runtime injection and project configuration do not
// cross this boundary. Login files are copied separately, never settings/hooks.
func providerEnv(provider trust.EvalProvider, home string) []string {
	keys := []string{"PATH", "LANG", "LC_ALL", "SYSTEMROOT", "WINDIR"}
	switch provider {
	case trust.ProviderClaudeCode:
		keys = append(keys, "ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN")
	case trust.ProviderCodex:
		keys = append(keys, "OPENAI_API_KEY")
	case trust.ProviderCursor:
		keys = append(keys, "CURSOR_API_KEY", "GROK_BUILD_API_KEY")
	}
	env := []string{"HOME=" + home, "USERPROFILE=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, ".config"), "XDG_CACHE_HOME=" + filepath.Join(home, ".cache"), "XDG_DATA_HOME=" + filepath.Join(home, ".local", "share"), "XDG_STATE_HOME=" + filepath.Join(home, ".local", "state"), "CLAUDE_CONFIG_DIR=" + filepath.Join(home, ".claude"), "CODEX_HOME=" + filepath.Join(home, ".codex"), "TMPDIR=" + filepath.Dir(home), "APPDATA=" + filepath.Join(home, "AppData", "Roaming")}
	for _, key := range keys {
		if v, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+v)
		}
	}
	return env
}

// copyProviderAuth stages only the provider's login data in a private ephemeral
// home. The provider still authenticates itself; no settings, instructions, MCP
// servers or hooks from the user's real home accompany the credentials.
func copyProviderAuth(provider trust.EvalProvider, home string) error {
	original, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	override := func(key, otherwise string) string {
		if v := os.Getenv(key); v != "" {
			return v
		}
		return otherwise
	}
	var source, target string
	switch provider {
	case trust.ProviderClaudeCode:
		source = filepath.Join(override("CLAUDE_CONFIG_DIR", filepath.Join(original, ".claude")), ".credentials.json")
		target = filepath.Join(home, ".claude", ".credentials.json")
	case trust.ProviderCodex:
		source = filepath.Join(override("CODEX_HOME", filepath.Join(original, ".codex")), "auth.json")
		target = filepath.Join(home, ".codex", "auth.json")
	case trust.ProviderCursor:
		source = filepath.Join(override("XDG_CONFIG_HOME", filepath.Join(original, ".config")), "cursor", "auth.json")
		target = filepath.Join(home, ".config", "cursor", "auth.json")
		switch runtime.GOOS {
		case "darwin":
			source = filepath.Join(original, ".cursor", "auth.json")
			target = filepath.Join(home, ".cursor", "auth.json")
		case "windows":
			source = filepath.Join(override("APPDATA", filepath.Join(original, "AppData", "Roaming")), "Cursor", "auth.json")
			target = filepath.Join(home, "AppData", "Roaming", "Cursor", "auth.json")
		}
	}
	info, err := os.Lstat(source)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return errors.New("provider login file must be a small regular file")
	}
	f, err := os.Open(source)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil {
		return err
	}
	if len(data) > 1<<20 {
		return errors.New("provider login file exceeds limit")
	}
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return err
	}
	return os.WriteFile(target, data, 0600)
}

func (r Runners) invoke(ctx context.Context, input request, output any) error {
	data, err := json.Marshal(input)
	if err != nil {
		return err
	}
	root, err := os.MkdirTemp("", "dev-trust-council-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	home, dir := filepath.Join(root, "home"), filepath.Join(root, "work")
	for _, p := range []string{home, dir} {
		if err := os.Mkdir(p, 0700); err != nil {
			return err
		}
	}
	if err := copyProviderAuth(r.provider, home); err != nil {
		return fmt.Errorf("%s runner: unable to isolate provider authentication", input.Role)
	}
	args, err := r.argv(input, dir, data)
	if err != nil {
		return fmt.Errorf("%s runner: %w", input.Role, err)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var stdout, stderr cappedOutput
	cmd := exec.CommandContext(ctx, r.executable, args...)
	cmd.Dir, cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr = dir, providerEnv(r.provider, home), bytes.NewReader(data), &stdout, &stderr
	cmd.WaitDelay = time.Second
	err = cmd.Run()
	switch {
	case ctx.Err() != nil:
		return fmt.Errorf("%s runner: %w", input.Role, ctx.Err())
	case stdout.exceeded || stderr.exceeded:
		return fmt.Errorf("%s runner: output exceeds 64 KiB", input.Role)
	case err != nil:
		return fmt.Errorf("%s runner: %w", input.Role, err)
	}
	raw, err := providerResponse(r.provider, stdout.data.Bytes())
	if err != nil {
		return fmt.Errorf("%s runner: provider returned no completed review", input.Role)
	}
	if err := decodeResponse(raw, output); err != nil {
		return fmt.Errorf("%s runner: expected valid response JSON", input.Role)
	}
	return nil
}

func providerResponse(provider trust.EvalProvider, raw []byte) ([]byte, error) {
	invalid := errors.New("invalid provider response")
	if provider != trust.ProviderCodex {
		var reply struct {
			Type    string `json:"type"`
			IsError bool   `json:"is_error"`
			Result  string `json:"result"`
		}
		// Provider metadata evolves independently from the strict inner Council JSON.
		// Reject duplicate keys, but permit ordinary provider usage/timing metadata.
		if scanResponseValue(json.NewDecoder(bytes.NewReader(raw)), 0) != nil {
			return nil, invalid
		}
		if json.Unmarshal(raw, &reply) != nil || reply.Type != "result" || reply.IsError || strings.TrimSpace(reply.Result) == "" {
			return nil, invalid
		}
		return []byte(reply.Result), nil
	}
	complete := false
	var final string
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte{'\n'}) {
		var event struct {
			Type string                      `json:"type"`
			Item struct{ Type, Text string } `json:"item"`
		}
		if scanResponseValue(json.NewDecoder(bytes.NewReader(line)), 0) != nil || json.Unmarshal(line, &event) != nil || complete {
			return nil, invalid
		}
		switch event.Type {
		case "turn.failed", "error":
			return nil, invalid
		case "item.started", "item.updated", "item.completed":
			switch event.Item.Type {
			case "agent_message":
				if event.Type == "item.completed" {
					final = event.Item.Text
				}
			case "reasoning":
			default:
				return nil, invalid
			}
		case "turn.completed":
			complete = true
		case "thread.started", "turn.started":
		default:
			return nil, invalid
		}
	}
	if !complete || strings.TrimSpace(final) == "" {
		return nil, invalid
	}
	return []byte(final), nil
}
