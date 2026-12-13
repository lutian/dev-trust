package council_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/lutian/dev-trust/internal/council"
	"github.com/lutian/dev-trust/internal/trust"
)

func fixtureArgs() []string {
	for i, a := range os.Args {
		if a == "--" {
			return os.Args[i+1:]
		}
	}
	return nil
}

func fixtureRunners(t *testing.T, provider trust.EvalProvider, test string, extra ...string) council.Runners {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	name := map[trust.EvalProvider]string{trust.ProviderClaudeCode: "claude", trust.ProviderCodex: "codex", trust.ProviderCursor: "cursor-agent"}[provider]
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	script := "#!/bin/sh\nexec " + quote(exe) + " -test.run=" + quote("^"+test+"$") + " --"
	for _, s := range extra {
		script += " " + quote(s)
	}
	script += " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	// Fixtures must never copy the developer's actual login credentials.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	r, err := council.NewRunners(provider)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func fixtureOutput(s string) {
	data, _ := json.Marshal(map[string]any{"type": "result", "is_error": false, "result": s})
	fmt.Print(string(data))
}

// TestProviderProcess is a deterministic stand-in, never an authenticated CLI.
func TestProviderProcess(t *testing.T) {
	args := fixtureArgs()
	if len(args) < 3 {
		return
	}
	provider, scenario, log := args[0], args[1], args[2]
	args = args[3:]
	fail := func() { os.Exit(23) }
	value := func(flag string) string {
		for i, a := range args {
			if a == flag && i+1 < len(args) {
				return args[i+1]
			}
		}
		return "MISSING"
	}
	has := func(flag string) bool {
		for _, a := range args {
			if a == flag {
				return true
			}
		}
		return false
	}
	cwd, err := os.Getwd()
	if err != nil || cwd == "" || os.Getenv("HOME") == "" || cwd == os.Getenv("HOME") {
		fail()
	}
	entries, err := os.ReadDir(cwd)
	if err != nil || len(entries) != 0 {
		fail()
	}
	for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN", "SSH_AUTH_SOCK", "GIT_CONFIG_COUNT", "NODE_OPTIONS", "CURSOR_API_ENDPOINT", "ANTHROPIC_BASE_URL", "CODEX_THREAD_ID"} {
		if os.Getenv(key) != "" {
			fail()
		}
	}
	if scenario == "auth" {
		home := os.Getenv("HOME")
		auth := map[string]string{
			string(trust.ProviderClaudeCode): filepath.Join(home, ".claude", ".credentials.json"),
			string(trust.ProviderCodex):      filepath.Join(home, ".codex", "auth.json"),
			string(trust.ProviderCursor):     filepath.Join(home, ".config", "cursor", "auth.json"),
		}[provider]
		if provider == string(trust.ProviderCursor) {
			if runtime.GOOS == "darwin" {
				auth = filepath.Join(home, ".cursor", "auth.json")
			}
			if runtime.GOOS == "windows" {
				auth = filepath.Join(home, "AppData", "Roaming", "Cursor", "auth.json")
			}
		}
		data, err := os.ReadFile(auth)
		if err != nil || string(data) != `{"synthetic":"login"}` {
			fail()
		}
		for _, path := range []string{"AGENTS.md", ".claude/settings.json", ".codex/config.toml", ".config/cursor/cli-config.json"} {
			if _, err := os.Stat(filepath.Join(home, path)); !os.IsNotExist(err) {
				fail()
			}
		}
	}
	var raw []byte
	if provider == string(trust.ProviderCursor) {
		if value("--mode") != "ask" || value("--sandbox") != "enabled" || !has("--trust") || has("--force") || args[len(args)-2] != "--" {
			fail()
		}
		raw = []byte(args[len(args)-1])
	} else {
		raw, err = io.ReadAll(os.Stdin)
		if err != nil {
			fail()
		}
		for _, arg := range args {
			if strings.Contains(arg, "untrusted patch") {
				fail()
			}
		}
		if provider == string(trust.ProviderClaudeCode) {
			if value("--tools") != "" || value("--setting-sources") != "" || !has("--strict-mcp-config") || !has("--safe-mode") || !has("--no-session-persistence") {
				fail()
			}
		} else if value("--sandbox") != "read-only" || !has("--ephemeral") || !has("--ignore-user-config") || !has("--ignore-rules") || !has("--skip-git-repo-check") || !has("shell_tool") || !has("unified_exec") || !has("apps") || !has(`web_search="disabled"`) {
			fail()
		}
	}
	var req struct {
		Schema, Role string
		Candidate    council.Candidate
		Reviews      []council.Review
	}
	if json.Unmarshal(raw, &req) != nil || req.Schema != "dev-trust.council/v1" || req.Candidate.Diff != "untrusted patch ; $(never execute)" {
		fail()
	}
	settings, _ := (trust.EvalSettings{}).ForProvider(trust.EvalProvider(provider))
	index := map[string]int{"security": 0, "performance": 1, "architecture": 2, "business": 0, "judge": 2}[req.Role]
	if value("--model") != settings.Models[index] {
		fail()
	}
	f, err := os.OpenFile(log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		fail()
	}
	fmt.Fprintln(f, req.Role+" "+value("--model")+" "+cwd)
	f.Close()
	inner := `{"score":7,"status":"complete","findings":[]}`
	if req.Role == "judge" {
		if len(req.Reviews) != 4 {
			fail()
		}
		inner = `{"score":8,"verdict":"approved","summary":"Defensive review complete","blockers":[],"recommendations":[],"suggested_changes":[]}`
	}
	switch scenario {
	case "stderr":
		fmt.Fprint(os.Stderr, "PRIVATE_DIAGNOSTIC GH_TOKEN=secret")
		os.Exit(7)
	case "large":
		fmt.Print(strings.Repeat("x", (64<<10)+1))
		os.Exit(0)
	case "large-stderr":
		fmt.Fprint(os.Stderr, strings.Repeat("x", (64<<10)+1))
		os.Exit(0)
	case "duplicate-envelope":
		fmt.Print(`{"type":"result","is_error":true,"IS_ERROR":false,"result":"PRIVATE_DIAGNOSTIC"}`)
		os.Exit(0)
	case "invalid":
		fmt.Print("not JSON")
		os.Exit(0)
	case "error":
		data, _ := json.Marshal(map[string]any{"type": "result", "is_error": true, "result": "PRIVATE_DIAGNOSTIC"})
		fmt.Print(string(data))
		os.Exit(0)
	case "limited":
		fmt.Fprint(os.Stderr, "usage limit reached PRIVATE_DIAGNOSTIC")
		os.Exit(1)
	}
	if provider == string(trust.ProviderCodex) {
		event := map[string]any{"type": "item.completed", "item": map[string]string{"type": "agent_message", "text": inner}}
		if scenario == "tool" {
			event = map[string]any{"type": "item.completed", "item": map[string]string{"type": "command_execution", "text": "not executed"}}
		}
		data, _ := json.Marshal(event)
		fmt.Println(string(data))
		if scenario != "unfinished" {
			fmt.Println(`{"type":"turn.completed"}`)
		}
	} else {
		fixtureOutput(inner)
	}
	os.Exit(0)
}

func TestBuiltInProviders(t *testing.T) {
	for _, p := range []trust.EvalProvider{trust.ProviderClaudeCode, trust.ProviderCodex, trust.ProviderCursor} {
		t.Run(string(p), func(t *testing.T) {
			log := filepath.Join(t.TempDir(), "calls")
			r := fixtureRunners(t, p, "TestProviderProcess", string(p), "ok", log)
			for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN", "SSH_AUTH_SOCK", "GIT_CONFIG_COUNT", "NODE_OPTIONS", "CURSOR_API_ENDPOINT", "ANTHROPIC_BASE_URL", "CODEX_THREAD_ID"} {
				t.Setenv(key, "must-not-reach-child")
			}
			got, err := council.Run(context.Background(), council.Candidate{Diff: "untrusted patch ; $(never execute)", Spec: "criteria"}, r)
			if err != nil || got.Verdict != "approved" || len(got.Reviews) != 4 {
				t.Fatalf("%+v, %v", got, err)
			}
			data, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(lines) != 5 {
				t.Fatalf("calls: %s", data)
			}
			dirs := map[string]bool{}
			for i, line := range lines {
				fields := strings.Fields(line)
				if len(fields) != 3 || fields[0] != []string{"security", "performance", "architecture", "business", "judge"}[i] || dirs[fields[2]] {
					t.Fatalf("calls: %s", data)
				}
				dirs[fields[2]] = true
				if _, err := os.Stat(fields[2]); !os.IsNotExist(err) {
					t.Fatalf("scratch not cleaned: %s", fields[2])
				}
			}
		})
	}
}

func TestProviderFailures(t *testing.T) {
	for _, p := range []trust.EvalProvider{trust.ProviderClaudeCode, trust.ProviderCodex, trust.ProviderCursor} {
		for _, scenario := range []string{"stderr", "large", "large-stderr", "invalid", "limited", "error", "duplicate-envelope", "tool", "unfinished"} {
			if p != trust.ProviderCodex && (scenario == "tool" || scenario == "unfinished") {
				continue
			}
			t.Run(string(p)+"/"+scenario, func(t *testing.T) {
				log := filepath.Join(t.TempDir(), "calls")
				r := fixtureRunners(t, p, "TestProviderProcess", string(p), scenario, log)
				got, err := council.Run(context.Background(), council.Candidate{Diff: "untrusted patch ; $(never execute)", Spec: "criteria"}, r)
				want := "security runner: provider returned no completed review"
				switch scenario {
				case "stderr":
					want = "security runner: exit status 7"
				case "limited":
					want = "security runner: exit status 1"
				case "large", "large-stderr":
					want = "security runner: output exceeds 64 KiB"
				}
				if err == nil || err.Error() != want || !reflect.DeepEqual(got, council.Report{}) {
					t.Fatalf("%+v %v; want %q", got, err, want)
				}
				data, readErr := os.ReadFile(log)
				if readErr != nil || strings.TrimSpace(string(data)) == "" || len(strings.Split(strings.TrimSpace(string(data)), "\n")) != 1 {
					t.Fatalf("continued after failure: %s", data)
				}
			})
		}
	}
}

func TestProviderSelectionFailsClosed(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, p := range []trust.EvalProvider{"", "unsupported", trust.ProviderClaudeCode, trust.ProviderCodex, trust.ProviderCursor} {
		if _, err := council.NewRunners(p); err == nil {
			t.Fatalf("accepted unavailable provider %q", p)
		}
	}
}

func TestProviderAuthenticationIsolation(t *testing.T) {
	for _, p := range []trust.EvalProvider{trust.ProviderClaudeCode, trust.ProviderCodex, trust.ProviderCursor} {
		t.Run(string(p), func(t *testing.T) {
			log := filepath.Join(t.TempDir(), "calls")
			r := fixtureRunners(t, p, "TestProviderProcess", string(p), "auth", log)
			source := map[trust.EvalProvider]string{
				trust.ProviderClaudeCode: filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), ".credentials.json"),
				trust.ProviderCodex:      filepath.Join(os.Getenv("CODEX_HOME"), "auth.json"),
				trust.ProviderCursor:     filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "cursor", "auth.json"),
			}[p]
			if p == trust.ProviderCursor {
				if runtime.GOOS == "darwin" {
					source = filepath.Join(os.Getenv("HOME"), ".cursor", "auth.json")
				}
				if runtime.GOOS == "windows" {
					source = filepath.Join(os.Getenv("APPDATA"), "Cursor", "auth.json")
				}
			}
			if err := os.MkdirAll(filepath.Dir(source), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(source, []byte(`{"synthetic":"login"}`), 0600); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{"AGENTS.md", ".claude/settings.json", ".codex/config.toml", ".config/cursor/cli-config.json"} {
				target := filepath.Join(os.Getenv("HOME"), path)
				if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(target, []byte("untrusted user configuration"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := council.Run(context.Background(), council.Candidate{Diff: "untrusted patch ; $(never execute)", Spec: "criteria"}, r)
			if err != nil || got.Verdict != "approved" {
				t.Fatalf("%+v %v", got, err)
			}
		})
	}
}

func TestProviderInputLimitsAndCancellation(t *testing.T) {
	for _, p := range []trust.EvalProvider{trust.ProviderClaudeCode, trust.ProviderCodex, trust.ProviderCursor} {
		t.Run(string(p), func(t *testing.T) {
			log := filepath.Join(t.TempDir(), "calls")
			r := fixtureRunners(t, p, "TestProviderProcess", string(p), "ok", log)
			c := council.Candidate{Diff: strings.Repeat("x", council.MaxInput+1), Spec: "criteria"}
			got, err := council.Run(context.Background(), c, r)
			if err == nil || err.Error() != "candidate exceeds 512 KiB; narrow the review scope" || !reflect.DeepEqual(got, council.Report{}) {
				t.Fatalf("%+v %v", got, err)
			}
			if p == trust.ProviderCursor {
				c.Diff = strings.Repeat("x", 96<<10)
				got, err = council.Run(context.Background(), c, r)
				if err == nil || err.Error() != "security runner: cursor review request exceeds 96 KiB; narrow the review scope" || !reflect.DeepEqual(got, council.Report{}) {
					t.Fatalf("%+v %v", got, err)
				}
			}
			c.Diff = "untrusted patch ; $(never execute)"
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			got, err = council.Run(ctx, c, r)
			if err == nil || err.Error() != "security runner: context canceled" || !reflect.DeepEqual(got, council.Report{}) {
				t.Fatalf("%+v %v", got, err)
			}
			if _, err := os.Stat(log); !os.IsNotExist(err) {
				t.Fatalf("rejected request launched provider: %v", err)
			}
		})
	}
}
