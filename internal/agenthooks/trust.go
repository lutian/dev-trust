package agenthooks

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/lutian/dev-trust/internal/filemerge"
	"github.com/lutian/dev-trust/internal/runtime"
)

// cursorTrustRule is the always-on Cursor rule that states the same delivery
// bar Claude Code follows from the trust-loop skill.
const cursorTrustRule = `# dev-trust

When a Cursor session opens in a workspace whose ` + "`.dev-trust/trust.yaml`" + ` has ` + "`enabled: true`" + `, that session develops inside dev-trust. The same bar Claude Code follows.

Before you finish a change:

1. Run ` + "`dev-trust check --cwd <project-root>`" + ` and fix every line it prints.
2. Prove the change with ` + "`dev-trust run --cwd <project-root> --feature <name>`" + `. Follow the trust-loop and trust-feedback-loop skills.
3. A playwright or android driver must leave a video and a screenshot of the real application screen. A page drawn for the test is not the flow. A text log is not evidence. Read the feature map before choosing a control. If feature_map is missing, create the map from the code first. trust check fails until it exists.
4. Run ` + "`dev-trust evidence --cwd <project-root> --feature <name> --spec <spec-file> --risk \"<summary>\"`" + ` and finish only when it writes the package.

The Cursor stop hook sends those gaps back as the next message. Do not stop while it does. Headless runs under ` + "`dev-trust agent`" + ` resume your chat with the same gaps. The shell guard denies ` + "`git push`" + `, ` + "`gh pr create`" + ` and ` + "`gh pr merge`" + ` until ` + "`dev-trust verify`" + ` passes.
`

// trustStopHookTimeout bounds one `dev-trust check` run inside the
// Stop hook, in seconds.
const trustStopHookTimeout = 180

// InstallTrustStopHook adds the synchronous Stop hook that keeps an agent in
// dev-trust's loop while `dev-trust check` fails. Claude Code and
// Codex block the stop; Cursor submits a follow-up from hooks.json. Every
// other agent is a no-op.
func InstallTrustStopHook(homeDir string, agent runtime.ID) (Result, error) {
	if agent == runtime.Cursor {
		return installCursorTrustStopHook(homeDir, agent)
	}
	var path string
	switch agent {
	case runtime.ClaudeCode:
		path = runtime.SettingsPath(agent, homeDir)
	case runtime.Codex:
		if err := runtime.ValidateCodexHome(homeDir); err != nil {
			return Result{}, err
		}
		path = filepath.Join(runtime.GlobalConfigDir(agent, homeDir), "hooks.json")
	default:
		return Result{}, nil
	}
	if path == "" {
		return Result{}, nil
	}
	var data []byte
	info, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		return Result{}, err
	}
	if err == nil {
		if !info.Mode().IsRegular() {
			return Result{}, fmt.Errorf("hook settings %q is not a regular file", path)
		}
		if data, err = os.ReadFile(path); err != nil {
			return Result{}, err
		}
	}
	root, err := decodeHookSettings(data)
	if err != nil {
		return Result{}, fmt.Errorf("parse hook settings %q: %w", path, err)
	}
	raw, exists := root["hooks"]
	hooks, ok := raw.(map[string]any)
	if exists && !ok {
		return Result{}, fmt.Errorf("hook settings %q has unsupported hooks shape: want object", path)
	}
	if hooks == nil {
		hooks = map[string]any{}
	}
	command := fmt.Sprintf("dev-trust stop-hook --agent %s", agent)
	rawStop, stopExists := hooks["Stop"]
	stop, ok := rawStop.([]any)
	if stopExists && !ok {
		return Result{}, fmt.Errorf("hook settings %q has unsupported hooks.Stop shape: want array", path)
	}
	var removed []string
	for _, event := range []string{"Stop", "SessionStart"} {
		list, ok := hooks[event].([]any)
		if !ok {
			continue
		}
		kept, gone := dropLegacyNestedHooks(list)
		if len(gone) > 0 {
			setOrDropHookList(hooks, event, kept)
			removed = append(removed, gone...)
		}
	}
	stop, _ = hooks["Stop"].([]any)
	changed := len(removed) > 0
	if !claudeHookListContains(stop, command) {
		entry := map[string]any{"hooks": []any{map[string]any{"type": "command", "command": command, "timeout": trustStopHookTimeout}}}
		if agent == runtime.ClaudeCode {
			entry["matcher"] = ""
		}
		hooks["Stop"] = append(stop, entry)
		changed = true
	}
	if agent == runtime.Codex {
		startCommand := "dev-trust session-hook --agent codex"
		rawStart, startExists := hooks["SessionStart"]
		start, ok := rawStart.([]any)
		if startExists && !ok {
			return Result{}, fmt.Errorf("hook settings %q has unsupported hooks.SessionStart shape: want array", path)
		}
		if !claudeHookListContains(start, startCommand) {
			hooks["SessionStart"] = append(start, map[string]any{"hooks": []any{map[string]any{"type": "command", "command": startCommand}}})
			changed = true
		}
	}
	if !changed {
		return Result{Files: []string{path}}, nil
	}
	out, err := encodeHookSettings(data, root, hooks)
	if err != nil {
		return Result{}, fmt.Errorf("rewrite hook settings %q: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return Result{}, err
	}
	wr, err := filemerge.WriteFileAtomic(path, out, 0o644)
	if err != nil {
		return Result{}, err
	}
	return Result{Changed: wr.Changed, Files: []string{path}, Removed: removed}, nil
}

// installCursorTrustStopHook appends one flat stop command to Cursor's
// hooks.json. loop_limit is null so Cursor does not cap a new failure; the
// command's own three-repeat cap is the bound.
func installCursorTrustStopHook(homeDir string, agent runtime.ID) (Result, error) {
	path := filepath.Join(runtime.GlobalConfigDir(agent, homeDir), "hooks.json")
	var data []byte
	info, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		return Result{}, err
	}
	if err == nil {
		if !info.Mode().IsRegular() {
			return Result{}, fmt.Errorf("hook settings %q is not a regular file", path)
		}
		if data, err = os.ReadFile(path); err != nil {
			return Result{}, err
		}
	}
	root, err := decodeHookSettings(data)
	if err != nil {
		return Result{}, fmt.Errorf("parse hook settings %q: %w", path, err)
	}
	raw, exists := root["hooks"]
	hooks, ok := raw.(map[string]any)
	if exists && !ok {
		return Result{}, fmt.Errorf("hook settings %q has unsupported hooks shape: want object", path)
	}
	if hooks == nil {
		hooks = map[string]any{}
	}
	command := fmt.Sprintf("dev-trust stop-hook --agent %s", agent)
	rawStop, stopExists := hooks["stop"]
	stop, ok := rawStop.([]any)
	if stopExists && !ok {
		return Result{}, fmt.Errorf("hook settings %q has unsupported hooks.stop shape: want array", path)
	}
	var removed []string
	for _, event := range []string{"stop", "sessionStart"} {
		list, ok := hooks[event].([]any)
		if !ok {
			continue
		}
		var kept []any
		for _, raw := range list {
			if entry, ok := raw.(map[string]any); ok && isLegacyTrustCommand(entry["command"]) {
				removed = append(removed, entry["command"].(string))
				continue
			}
			kept = append(kept, raw)
		}
		if len(kept) != len(list) {
			setOrDropHookList(hooks, event, kept)
		}
	}
	stop, _ = hooks["stop"].([]any)
	changed := len(removed) > 0
	if _, ok := root["version"]; !ok {
		root["version"] = 1
	}
	if !cursorStopListContains(stop, command) {
		stop = append(stop, map[string]any{
			"command":    command,
			"timeout":    trustStopHookTimeout,
			"loop_limit": nil,
		})
		hooks["stop"] = stop
		changed = true
	}
	sessionCommand := fmt.Sprintf("dev-trust session-hook --agent %s", agent)
	rawStart, startExists := hooks["sessionStart"]
	start, ok := rawStart.([]any)
	if startExists && !ok {
		return Result{}, fmt.Errorf("hook settings %q has unsupported hooks.sessionStart shape: want array", path)
	}
	if !cursorStopListContains(start, sessionCommand) {
		start = append(start, map[string]any{"command": sessionCommand})
		hooks["sessionStart"] = start
		changed = true
	}
	if changed {
		out, err := encodeHookSettings(data, root, hooks)
		if err != nil {
			return Result{}, fmt.Errorf("rewrite hook settings %q: %w", path, err)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return Result{}, err
		}
		wr, err := filemerge.WriteFileAtomic(path, out, 0o644)
		if err != nil {
			return Result{}, err
		}
		changed = wr.Changed
	}
	rule, err := installCursorTrustRule(homeDir, agent)
	if err != nil {
		return Result{}, err
	}
	return Result{Changed: changed || rule.Changed, Files: append([]string{path}, rule.Files...), Removed: removed}, nil
}

func installCursorTrustRule(homeDir string, agent runtime.ID) (Result, error) {
	path := filepath.Join(runtime.SystemPromptDir(agent, homeDir), "dev-trust.mdc")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return Result{}, err
	}
	wr, err := filemerge.WriteFileAtomic(path, []byte(runtime.WrapCursorRule(cursorTrustRule)), 0o644)
	if err != nil {
		return Result{}, err
	}
	return Result{Changed: wr.Changed, Files: []string{path}}, nil
}

func cursorStopListContains(stop []any, command string) bool {
	for _, raw := range stop {
		entry, ok := raw.(map[string]any)
		if ok && entry["command"] == command {
			return true
		}
	}
	return false
}

// Result reports the files an install touched, whether any changed, and the
// legacy hook commands it removed.
type Result struct {
	Changed bool
	Files   []string
	Removed []string
}

// isLegacyTrustCommand matches the hooks gentle-ai installed before
// dev-trust left it: gentle-ai no longer has a trust command, so they fail
// on every stop.
func isLegacyTrustCommand(raw any) bool {
	command, ok := raw.(string)
	return ok && strings.HasPrefix(strings.TrimSpace(command), "gentle-ai trust ")
}

// setOrDropHookList stores list under event, or removes the event when no
// hook is left, so no runtime reads a null list.
func setOrDropHookList(hooks map[string]any, event string, list []any) {
	if len(list) == 0 {
		delete(hooks, event)
		return
	}
	hooks[event] = list
}

// dropLegacyNestedHooks removes legacy commands from Claude Code and Codex
// entries, and an entry left with no hooks.
func dropLegacyNestedHooks(entries []any) ([]any, []string) {
	var kept []any
	var removed []string
	for _, raw := range entries {
		item, ok := raw.(map[string]any)
		if !ok {
			kept = append(kept, raw)
			continue
		}
		list, ok := item["hooks"].([]any)
		if !ok {
			kept = append(kept, raw)
			continue
		}
		var hooks []any
		for _, hook := range list {
			if h, ok := hook.(map[string]any); ok && isLegacyTrustCommand(h["command"]) {
				removed = append(removed, h["command"].(string))
				continue
			}
			hooks = append(hooks, hook)
		}
		if len(hooks) == len(list) {
			kept = append(kept, raw)
			continue
		}
		if len(hooks) > 0 {
			item["hooks"] = hooks
			kept = append(kept, item)
		}
	}
	return kept, removed
}

func claudeHookListContains(entries []any, command string) bool {
	for _, entry := range entries {
		item, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		hooks, ok := item["hooks"].([]any)
		if !ok {
			continue
		}
		for _, hook := range hooks {
			h, ok := hook.(map[string]any)
			if ok && h["command"] == command {
				return true
			}
		}
	}
	return false
}
