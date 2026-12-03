package agenthooks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lutian/dev-trust/internal/runtime"
)

func stopHooks(t *testing.T, path string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var root struct {
		Hooks map[string][]struct {
			Hooks []map[string]any `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatal(err)
	}
	var hooks []map[string]any
	for _, entry := range root.Hooks["Stop"] {
		hooks = append(hooks, entry.Hooks...)
	}
	return hooks
}

func TestInstallTrustStopHookAddsASynchronousStopHook(t *testing.T) {
	for agent, command := range map[runtime.ID]string{
		runtime.ClaudeCode: "dev-trust stop-hook --agent claude-code",
		runtime.Codex:      "dev-trust stop-hook --agent codex",
	} {
		home := t.TempDir()
		first, err := InstallTrustStopHook(home, agent)
		if err != nil || !first.Changed || len(first.Files) != 1 {
			t.Fatalf("%s: first = %+v, %v", agent, first, err)
		}
		hooks := stopHooks(t, first.Files[0])
		if len(hooks) != 1 || hooks[0]["type"] != "command" || hooks[0]["command"] != command || hooks[0]["async"] != nil || hooks[0]["timeout"] != float64(180) {
			t.Fatalf("%s: Stop hooks = %+v", agent, hooks)
		}
		if agent == runtime.Codex {
			data, err := os.ReadFile(first.Files[0])
			if err != nil {
				t.Fatal(err)
			}
			var root struct {
				Hooks map[string][]struct {
					Hooks []map[string]any `json:"hooks"`
				} `json:"hooks"`
			}
			if err := json.Unmarshal(data, &root); err != nil {
				t.Fatal(err)
			}
			start := root.Hooks["SessionStart"]
			if len(start) != 1 || len(start[0].Hooks) != 1 || start[0].Hooks[0]["command"] != "dev-trust session-hook --agent codex" {
				t.Fatalf("Codex SessionStart hooks = %+v", start)
			}
		}
		before, _ := os.ReadFile(first.Files[0])
		second, err := InstallTrustStopHook(home, agent)
		after, _ := os.ReadFile(first.Files[0])
		if err != nil || second.Changed || string(before) != string(after) {
			t.Fatalf("%s: second = %+v, %v; want unchanged", agent, second, err)
		}
	}
}

func TestInstallTrustStopHookKeepsTheOtherStopHooks(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	// Another tool's Stop hooks, in the shape Claude Code settings hold them.
	existing := `{"hooks":{"Stop":[{"matcher":"","hooks":[{"type":"command","command":"other-tool review stop-hook --agent claude-code","timeout":60}]},{"matcher":"","hooks":[{"type":"command","command":"other-tool telemetry runtime claude --json","timeout":5,"async":true}]}]}}`
	if err := os.WriteFile(path, []byte(existing), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := InstallTrustStopHook(home, runtime.ClaudeCode)
	if err != nil {
		t.Fatal(err)
	}
	commands := map[any]bool{}
	for _, hook := range stopHooks(t, result.Files[0]) {
		commands[hook["command"]] = true
	}
	for _, want := range []string{"other-tool review stop-hook --agent claude-code", "other-tool telemetry runtime claude --json", "dev-trust stop-hook --agent claude-code"} {
		if !commands[want] {
			t.Fatalf("Stop hooks %v, want %q", commands, want)
		}
	}
}

func TestInstallTrustStopHookWritesCursorStopHook(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".cursor", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	existing := []byte("{\n  \"version\": 1,\n  \"hooks\": {\n    \"sessionStart\": [{ \"command\": \"echo keep\" }],\n    \"stop\": [{ \"command\": \"echo other\", \"timeout\": 10 }]\n  }\n}\n")
	if err := os.WriteFile(path, existing, 0o644); err != nil {
		t.Fatal(err)
	}

	first, err := InstallTrustStopHook(home, runtime.Cursor)
	rulePath := filepath.Join(home, ".cursor", "rules", "dev-trust.mdc")
	if err != nil || !first.Changed || len(first.Files) != 2 || first.Files[0] != path || first.Files[1] != rulePath {
		t.Fatalf("first = %+v, %v", first, err)
	}
	rule, err := os.ReadFile(rulePath)
	if err != nil || !strings.Contains(string(rule), "alwaysApply: true") || !strings.Contains(string(rule), "A text log is not evidence.") {
		t.Fatalf("rule %q, err %v", rule, err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "\"loop_limit\": null") {
		t.Fatalf("hooks.json = %s, want loop_limit null", body)
	}
	var root struct {
		Version float64 `json:"version"`
		Hooks   map[string][]struct {
			Command string  `json:"command"`
			Timeout float64 `json:"timeout"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(body, &root); err != nil {
		t.Fatal(err)
	}
	if root.Version != 1 || root.Hooks["sessionStart"][0].Command != "echo keep" {
		t.Fatalf("root = %+v, want version 1 and the other hook kept", root)
	}
	stop := root.Hooks["stop"]
	if len(stop) != 2 || stop[0].Command != "echo other" || stop[1].Command != "dev-trust stop-hook --agent cursor" || stop[1].Timeout != 180 {
		t.Fatalf("stop = %+v", stop)
	}
	start := root.Hooks["sessionStart"]
	if len(start) != 2 || start[0].Command != "echo keep" || start[1].Command != "dev-trust session-hook --agent cursor" {
		t.Fatalf("sessionStart = %+v", start)
	}

	before := string(body)
	second, err := InstallTrustStopHook(home, runtime.Cursor)
	after, readErr := os.ReadFile(path)
	if err != nil || readErr != nil || second.Changed || string(after) != before {
		t.Fatalf("second = %+v, %v; want unchanged", second, err)
	}
}

func TestInstallTrustStopHookSkipsAgentsWithoutStopHooks(t *testing.T) {
	result, err := InstallTrustStopHook(t.TempDir(), runtime.ID("opencode"))
	if err != nil || result.Changed || len(result.Files) != 0 {
		t.Fatalf("result = %+v, %v", result, err)
	}
}

func TestInstallTrustStopHookRemovesLegacyGentleAITrustHooks(t *testing.T) {
	legacy := map[runtime.ID]struct{ rel, content string }{
		runtime.ClaudeCode: {".claude/settings.json", `{"hooks":{"Stop":[` +
			`{"matcher":"","hooks":[{"type":"command","command":"gentle-ai review stop-hook --agent claude-code"}]},` +
			`{"matcher":"","hooks":[{"type":"command","command":"gentle-ai trust stop-hook --agent claude-code","timeout":180}]}]}}`},
		runtime.Codex: {".codex/hooks.json", `{"hooks":{` +
			`"SessionStart":[{"hooks":[{"type":"command","command":"gentle-ai trust session-hook --agent codex"}]}],` +
			`"Stop":[{"hooks":[{"type":"command","command":"gentle-ai trust stop-hook --agent codex"},{"type":"command","command":"keep-me"}]}]}}`},
		runtime.Cursor: {".cursor/hooks.json", `{"version":1,"hooks":{` +
			`"sessionStart":[{"command":"gentle-ai trust session-hook --agent cursor"}],` +
			`"stop":[{"command":"gentle-ai trust stop-hook --agent cursor"},{"command":"keep-me"}]}}`},
	}
	for agent, file := range legacy {
		home := t.TempDir()
		t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
		path := filepath.Join(home, file.rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(file.content), 0o644); err != nil {
			t.Fatal(err)
		}

		result, err := InstallTrustStopHook(home, agent)

		if err != nil || !result.Changed {
			t.Fatalf("%s: result = %+v, %v", agent, result, err)
		}
		if len(result.Removed) == 0 {
			t.Fatalf("%s: Removed = %v, want the legacy commands", agent, result.Removed)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		if strings.Contains(text, "gentle-ai trust") {
			t.Fatalf("%s: legacy hook kept:\n%s", agent, text)
		}
		for _, keep := range []string{"dev-trust stop-hook --agent " + string(agent)} {
			if !strings.Contains(text, keep) {
				t.Fatalf("%s: %q missing:\n%s", agent, keep, text)
			}
		}
		if agent == runtime.ClaudeCode && !strings.Contains(text, "gentle-ai review stop-hook") {
			t.Fatalf("%s: unrelated gentle-ai hook removed:\n%s", agent, text)
		}
		if agent != runtime.ClaudeCode && !strings.Contains(text, "keep-me") {
			t.Fatalf("%s: unrelated hook removed:\n%s", agent, text)
		}
	}
}

func TestInstallTrustStopHookDropsAnEventLeftWithOnlyLegacyHooks(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	content := `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"gentle-ai trust session-hook --agent claude-code"}]}]}}`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := InstallTrustStopHook(home, runtime.ClaudeCode); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "SessionStart") || strings.Contains(string(data), "null") {
		t.Fatalf("settings = %s, want SessionStart removed", data)
	}
}
