package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func shellHookPayload(root, command string) string {
	encoded, _ := json.Marshal(map[string]any{
		"conversation_id": "c1",
		"hook_event_name": "beforeShellExecution",
		"command":         command,
		"cwd":             root,
		"workspace_roots": []string{root},
	})
	return string(encoded)
}

func runShellHook(t *testing.T, payload string) map[string]any {
	t.Helper()
	var out bytes.Buffer
	if err := runTrustShellHook([]string{"shell-hook", "--agent", "cursor"}, strings.NewReader(payload), &out); err != nil {
		t.Fatalf("shell-hook: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("shell-hook stdout %q: %v", out.String(), err)
	}
	return got
}

// S33: inside Cursor, pushing and opening or merging a pull request is denied
// while delivery is blocked; the reason names the reasons and next commands.
func TestTrustShellHookDeniesDeliveryCommandsWhileBlocked(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, _, _ := blockedUntilEvidence(t)
	for _, command := range []string{
		"git push",
		"git push origin HEAD",
		"npm test && git push -u origin feat",
		"echo ok; gh pr create --fill",
		"GIT_TRACE=1 git -c core.x=y push",
		"gh pr merge 12 --squash",
		"bash -c 'git push'",
	} {
		got := runShellHook(t, shellHookPayload(root, command))
		if got["permission"] != "deny" {
			t.Fatalf("%q: %v, want deny", command, got)
		}
		for _, field := range []string{"user_message", "agent_message"} {
			message, _ := got[field].(string)
			if !strings.Contains(message, "has no trust evidence") || !strings.Contains(message, "dev-trust verify --cwd "+root) {
				t.Fatalf("%q %s = %q", command, field, message)
			}
		}
	}
}

func TestTrustShellHookAllowsOtherCommands(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, _, _ := blockedUntilEvidence(t)
	for _, command := range []string{"ls", "git status", "git log --oneline | head", "echo 'git push'", "gh pr view 3"} {
		if got := runShellHook(t, shellHookPayload(root, command)); got["permission"] != "allow" {
			t.Fatalf("%q: %v, want allow", command, got)
		}
	}
}

func TestTrustShellHookAllowsAPushOnceDeliveryPasses(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, fix, body := blockedUntilEvidence(t)
	if err := os.WriteFile(fix, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := runShellHook(t, shellHookPayload(root, "git push origin HEAD")); got["permission"] != "allow" {
		t.Fatalf("push after passing: %v", got)
	}
}

// S33: on installs the guard in the project's Cursor hooks (ignored by git),
// and off and hooks uninstall remove it.
func TestTrustOnInstallsTheCursorShellGuardAndOffRemovesIt(t *testing.T) {
	_, _, root := onWithFakeRuntime(t, "cursor-agent")
	path := filepath.Join(root, ".cursor", "hooks.json")
	if !strings.Contains(readOnOffFile(t, path), "dev-trust shell-hook --agent cursor") {
		t.Fatal("on did not install the Cursor shell guard")
	}
	if status := gitRun(t, root, "status", "--porcelain", "--", ".cursor"); status != "" {
		t.Fatalf("the guard dirties the tree: %q", status)
	}

	if out, err := runTrustCapture("off", "--cwd", root); err != nil {
		t.Fatalf("off: %v\n%s", err, out)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("off kept %s (err=%v)", path, err)
	}
	exclude := filepath.Join(root, ".git", "info", "exclude")
	if content, _ := os.ReadFile(exclude); strings.Contains(string(content), ".cursor/hooks.json") {
		t.Fatalf("off kept the exclude line: %s", content)
	}

	if out, err := runTrustCapture("on", "--cwd", root); err != nil {
		t.Fatalf("on again: %v\n%s", err, out)
	}
	if out, err := runTrustCapture("hooks", "uninstall", "--cwd", root); err != nil {
		t.Fatalf("hooks uninstall: %v\n%s", err, out)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("hooks uninstall kept %s (err=%v)", path, err)
	}
}

// S33: on recommends the wrapper for headless Cursor.
func TestTrustOnRecommendsTheAgentWrapperForCursor(t *testing.T) {
	out, _, _ := onWithFakeRuntime(t, "cursor-agent")
	for _, want := range []string{"dev-trust agent -- cursor-agent -p \"<task>\"", "does not run the stop hook", "shell guard"} {
		if !strings.Contains(out, want) {
			t.Fatalf("on output %q, want %q", out, want)
		}
	}
}

func TestTrustOnWithoutCursorInstallsNoShellGuard(t *testing.T) {
	onOffHome(t)
	root := newTrustGitRoot(t)
	pathWithGit(t, true)
	if out, err := runTrustCapture("on", "--cwd", root); err != nil {
		t.Fatalf("on: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(root, ".cursor")); !os.IsNotExist(err) {
		t.Fatalf("on created .cursor without Cursor (err=%v)", err)
	}
}
