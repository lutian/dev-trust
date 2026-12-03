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

// S33 (L40): the guard sees through wrappers, git aliases and other push
// forms, gh api merges, scripts fed to a shell, eval, interpreter
// one-liners and a variable standing for git.
func TestTrustShellHookDeniesWrappedAndIndirectDeliveries(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, _, _ := blockedUntilEvidence(t)
	gitRun(t, root, "config", "alias.ship", "push origin HEAD")
	gitRun(t, root, "config", "alias.sync", "!git fetch && git push")
	for _, command := range []string{
		"nice -n 10 git push",
		"nice -5 git push",
		"timeout 30 git push",
		"timeout -s KILL 1m git push",
		"stdbuf -oL git push",
		"ionice -c 2 -n 7 git push",
		"chrt -f 10 git push",
		"nohup git push &",
		"time git push",
		"sudo -u me git push",
		"env -i HOME=/tmp git push",
		"command git push",
		"exec git push",
		"/usr/bin/git push",
		"/opt/homebrew/bin/git push",
		"echo origin | xargs git push",
		"echo push | xargs -n1 git",
		"git send-pack origin HEAD",
		"git subtree push --prefix=lib origin main",
		"git ship",
		"git sync",
		"git -c alias.up=push up",
		"gh api -X PUT repos/o/r/pulls/1/merge",
		"gh api graphql -f query='mutation { mergePullRequest(input: {pullRequestId: \"x\"}) { clientMutationId } }'",
		"echo 'git push' | sh",
		"printf 'git push\\n' | bash -s",
		"bash <<< 'git push'",
		"zsh <<EOF\ngit push\nEOF",
		"eval git push",
		"eval 'gh pr create --fill'",
		"python3 -c 'import os; os.system(\"git push\")'",
		"python -c \"import subprocess; subprocess.run(['git', 'push'])\"",
		"node -e \"require('child_process').execSync('git push')\"",
		"perl -e 'system(\"gh pr create --fill\")'",
		"ruby -e '`git push`'",
		"perl -ne 'system(\"git push\")'",
		"g=git; $g push",
		"${GIT:-git} push origin HEAD",
		"git push --no-verify",
	} {
		if got := runShellHook(t, shellHookPayload(root, command)); got["permission"] != "deny" {
			t.Fatalf("%q: %v, want deny", command, got)
		}
	}
	for _, command := range []string{"echo 'git push'", "gh api repos/o/r/pulls", "python3 -c 'print(1)'", "git commit -m 'push it'", "nice -n 5 make", "env FOO=1 npm test", "git fetch"} {
		if got := runShellHook(t, shellHookPayload(root, command)); got["permission"] != "allow" {
			t.Fatalf("%q: %v, want allow", command, got)
		}
	}
}

// S33 (L40): a pre-push hook cannot see --no-verify, so the guard denies a
// commit or push that skips the git hooks even once delivery passes.
func TestTrustShellHookDeniesNoVerifyEvenWhenDeliveryPasses(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, fix, body := blockedUntilEvidence(t)
	if err := os.WriteFile(fix, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"git commit --no-verify -m x", "git push --no-verify origin HEAD", "nice git commit -a --no-verify"} {
		got := runShellHook(t, shellHookPayload(root, command))
		message, _ := got["agent_message"].(string)
		if got["permission"] != "deny" || !strings.Contains(message, "--no-verify") {
			t.Fatalf("%q: %v, want deny naming --no-verify", command, got)
		}
	}
	if got := runShellHook(t, shellHookPayload(root, "git push origin HEAD")); got["permission"] != "allow" {
		t.Fatalf("push after passing: %v", got)
	}
}

// S33 (L40): when the git top level cannot be found, a push is denied.
func TestTrustShellHookFailsClosedWithoutAGitTopLevel(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	outside := t.TempDir()
	for _, payload := range []string{
		shellHookPayload(outside, "git push"),
		`{"hook_event_name":"beforeShellExecution","command":"git push"}`,
	} {
		if got := runShellHook(t, payload); got["permission"] != "deny" {
			t.Fatalf("%s: %v, want deny", payload, got)
		}
	}
	if got := runShellHook(t, shellHookPayload(outside, "ls")); got["permission"] != "allow" {
		t.Fatalf("ls outside git: %v, want allow", got)
	}
}

// S33 (L40): check reports a removed Cursor guard in a project on switched
// on with Cursor present, and on puts it back.
func TestTrustCheckReportsAMissingCursorGuard(t *testing.T) {
	_, _, root := onWithFakeRuntime(t, "cursor-agent")
	if v := violationsWithRule(checkJSONViolations(t, root), "cursor-guard-missing"); len(v) != 0 {
		t.Fatalf("guard installed, yet %v", v)
	}
	if err := os.Remove(filepath.Join(root, ".cursor", "hooks.json")); err != nil {
		t.Fatal(err)
	}

	v := violationOf(t, checkJSONViolations(t, root), "cursor-guard-missing")
	if v["path"] != ".cursor/hooks.json" || v["next"] != "dev-trust on --cwd "+root {
		t.Fatalf("violation = %v; want the hooks file and 'dev-trust on --cwd %s'", v, root)
	}
	if out, err := runTrustCapture("verify", "--cwd", root); err == nil || !strings.Contains(out, "cursor-guard-missing") {
		t.Fatalf("verify passed without the guard: %v\n%s", err, out)
	}

	if out, err := runTrustCapture("on", "--cwd", root); err != nil {
		t.Fatalf("on: %v\n%s", err, out)
	}
	if v := violationsWithRule(checkJSONViolations(t, root), "cursor-guard-missing"); len(v) != 0 {
		t.Fatalf("after on: %v", v)
	}
}

func violationsWithRule(violations []map[string]any, rule string) []map[string]any {
	var out []map[string]any
	for _, v := range violations {
		if v["rule"] == rule {
			out = append(out, v)
		}
	}
	return out
}

// L42: writing a file whose text mentions a delivery command, or asking for
// help, is not a delivery; a here-document fed to a shell still is.
func TestTrustShellHookAllowsHereDocumentsAndHelpThatOnlyMentionDelivery(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, _, _ := blockedUntilEvidence(t)
	for _, command := range []string{
		"cat > deploy.sh <<'EOF'\n#!/bin/sh\ngit push origin main\nEOF",
		"tee notes.md <<EOF\nOpen it with gh pr create --fill\nEOF",
		"git commit -F - <<'EOF'\ndocs: explain git push\nEOF",
		"git push --help",
		"gh pr create --help",
	} {
		if got := runShellHook(t, shellHookPayload(root, command)); got["permission"] != "allow" {
			t.Fatalf("%q: %v, want allow", command, got)
		}
	}
	for _, command := range []string{
		"bash <<'EOF'\ngit push origin main\nEOF",
		"sh <<EOF\necho hi\ngh pr merge 3\nEOF",
		"cat > x.sh <<'EOF'\necho hi\nEOF\ngit push",
	} {
		if got := runShellHook(t, shellHookPayload(root, command)); got["permission"] != "deny" {
			t.Fatalf("%q: %v, want deny", command, got)
		}
	}
}
