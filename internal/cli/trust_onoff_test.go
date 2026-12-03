package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lutian/dev-trust/internal/trust"
)

// onOffHome is a HOME where only Claude Code is installed.
func onOffHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	return home
}

func readOnOffFile(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func TestTrustOnEnablesAProjectAndInstallsItsHooksAndSkills(t *testing.T) {
	home := onOffHome(t)
	root := newTrustGitRoot(t)

	out, err := runTrustCapture("on", "--cwd", root)

	if err != nil {
		t.Fatalf("on: %v\n%s", err, out)
	}
	cfg, found, err := trust.Load(root)
	if err != nil || !found || !cfg.Enabled {
		t.Fatalf("config after on: found=%v enabled=%v err=%v", found, cfg.Enabled, err)
	}
	dir, err := gitHooksDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, hook := range []string{"pre-commit", "pre-push"} {
		if !strings.Contains(readOnOffFile(t, filepath.Join(dir, hook)), "dev-trust") {
			t.Fatalf("git hook %s does not run dev-trust", hook)
		}
	}
	if !strings.Contains(readOnOffFile(t, filepath.Join(home, ".claude", "settings.json")), "dev-trust stop-hook") {
		t.Fatal("Claude Code has no dev-trust stop hook")
	}
	for _, skill := range []string{"trust-loop", "trust-feedback-loop", "trust-feature-map", "trust-architecture"} {
		if _, err := os.Stat(filepath.Join(home, ".claude", "skills", skill, "SKILL.md")); err != nil {
			t.Fatalf("skill %s not installed for Claude Code: %v", skill, err)
		}
	}
	if !strings.Contains(out, "dev-trust: on in "+root) {
		t.Fatalf("output = %s", out)
	}
}

func TestTrustOnSkipsRuntimesThatAreNotInstalled(t *testing.T) {
	home := onOffHome(t)
	root := newTrustGitRoot(t)
	pathWithGit(t, true)

	if out, err := runTrustCapture("on", "--cwd", root); err != nil {
		t.Fatalf("on: %v\n%s", err, out)
	}

	for _, dir := range []string{".cursor", ".codex"} {
		if _, err := os.Stat(filepath.Join(home, dir)); !os.IsNotExist(err) {
			t.Fatalf("on created %s for a runtime that is not installed (err=%v)", dir, err)
		}
	}
}

func TestTrustOnTwiceInstallsTheStopHookOnce(t *testing.T) {
	home := onOffHome(t)
	root := newTrustGitRoot(t)

	for i := 0; i < 2; i++ {
		if out, err := runTrustCapture("on", "--cwd", root); err != nil {
			t.Fatalf("on #%d: %v\n%s", i+1, err, out)
		}
	}

	if n := strings.Count(readOnOffFile(t, filepath.Join(home, ".claude", "settings.json")), "dev-trust stop-hook"); n != 1 {
		t.Fatalf("stop hook installed %d times, want 1", n)
	}
}

func TestTrustOffDisablesTheProjectAndRemovesItsGitHooks(t *testing.T) {
	onOffHome(t)
	root := newTrustGitRoot(t)
	if out, err := runTrustCapture("on", "--cwd", root); err != nil {
		t.Fatalf("on: %v\n%s", err, out)
	}
	writeProjectFile(t, root, ".dev-trust/feature-map.yaml", "kept\n")

	out, err := runTrustCapture("off", "--cwd", root)

	if err != nil {
		t.Fatalf("off: %v\n%s", err, out)
	}
	cfg, found, err := trust.Load(root)
	if err != nil || !found || cfg.Enabled {
		t.Fatalf("config after off: found=%v enabled=%v err=%v", found, cfg.Enabled, err)
	}
	if readOnOffFile(t, filepath.Join(root, ".dev-trust", "feature-map.yaml")) != "kept\n" {
		t.Fatal("off changed the project's other dev-trust files")
	}
	dir, _ := gitHooksDir(root)
	for _, hook := range []string{"pre-commit", "pre-push"} {
		if content, err := os.ReadFile(filepath.Join(dir, hook)); err == nil && strings.Contains(string(content), "dev-trust") {
			t.Fatalf("git hook %s still runs dev-trust after off", hook)
		}
	}
	status, _ := runTrustCapture("status", "--cwd", root)
	if !strings.Contains(status, "trust: disabled") {
		t.Fatalf("status after off = %s", status)
	}
}

func TestTrustOnReenablesAProjectAndKeepsItsConfig(t *testing.T) {
	onOffHome(t)
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, ".dev-trust/trust.yaml", "version: 1\nenabled: false\nmode: legacy\ndrivers:\n  - name: unit\n    kind: command\n    run: [sh, -c, \"exit 0\"]\n")

	if out, err := runTrustCapture("on", "--cwd", root); err != nil {
		t.Fatalf("on: %v\n%s", err, out)
	}

	cfg, _, err := trust.Load(root)
	if err != nil || !cfg.Enabled || cfg.Mode != "legacy" || len(cfg.Drivers) != 1 {
		t.Fatalf("config after on = %+v, err=%v; want it enabled and otherwise unchanged", cfg, err)
	}
}

func TestTrustOffOfAProjectThatWasNeverOnSaysSo(t *testing.T) {
	onOffHome(t)
	root := newTrustGitRoot(t)

	out, err := runTrustCapture("off", "--cwd", root)

	if err != nil || !strings.Contains(out, "dev-trust: already off in "+root) {
		t.Fatalf("off of a project without dev-trust: %v\n%s", err, out)
	}
}

func TestTrustStopHookDoesNothingInAProjectThatIsOff(t *testing.T) {
	onOffHome(t)
	root := newTrustGitRoot(t)
	if out, err := runTrustCapture("on", "--cwd", root); err != nil {
		t.Fatalf("on: %v\n%s", err, out)
	}
	if out, err := runTrustCapture("off", "--cwd", root); err != nil {
		t.Fatalf("off: %v\n%s", err, out)
	}

	out, err := runStopHook(t, "claude-code", stopPayload(root, "off"))

	if err != nil || out != "" {
		t.Fatalf("stop hook acted in a project that is off: %v %q", err, out)
	}
}

// pathWithGit sets PATH to a folder that holds git and, when withDevTrust,
// an executable dev-trust.
func pathWithGit(t *testing.T, withDevTrust bool) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not on PATH")
	}
	bin := t.TempDir()
	if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	if withDevTrust {
		if err := os.WriteFile(filepath.Join(bin, "dev-trust"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
}

// L23: on keeps working without dev-trust on PATH, and warns that the agent
// hooks fail until it is installed.
func TestTrustOnWarnsWhenDevTrustIsNotOnPath(t *testing.T) {
	onOffHome(t)
	root := newTrustGitRoot(t)
	pathWithGit(t, false)

	out, err := runTrustCapture("on", "--cwd", root)

	if err != nil {
		t.Fatalf("on: %v\n%s", err, out)
	}
	for _, part := range []string{"dev-trust: on in " + root, "warning: dev-trust is not on PATH", "the agent hooks run 'dev-trust ...' and will fail until it is installed", "go install github.com/lutian/dev-trust/cmd/dev-trust@latest"} {
		if !strings.Contains(out, part) {
			t.Fatalf("output = %s\nwant it to contain %q", out, part)
		}
	}

	pathWithGit(t, true)
	out, err = runTrustCapture("on", "--cwd", root)
	if err != nil || strings.Contains(out, "not on PATH") {
		t.Fatalf("with dev-trust on PATH: %v\n%s", err, out)
	}
}

// L30: a runtime whose command is on PATH counts as installed even before it
// created its config folder; on creates the folder and installs into it.
func TestTrustOnInstallsForARuntimeOnPathWithoutItsConfigFolder(t *testing.T) {
	for _, tc := range []struct {
		binary string
		id     string
		dir    string
	}{
		{"claude", "claude-code", ".claude"},
		{"codex", "codex", ".codex"},
		{"cursor-agent", "cursor", ".cursor"},
	} {
		t.Run(tc.binary, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("CODEX_HOME", "")
			root := newTrustGitRoot(t)
			pathWithGit(t, true)
			bin := os.Getenv("PATH")
			if err := os.WriteFile(filepath.Join(bin, tc.binary), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
				t.Fatal(err)
			}

			out, err := runTrustCapture("on", "--cwd", root)

			if err != nil || strings.Contains(out, "no agent runtime found") || !strings.Contains(out, "stop hook and skills installed for "+tc.id) {
				t.Fatalf("on: %v\n%s", err, out)
			}
			if _, err := os.Stat(filepath.Join(home, tc.dir, "skills", "trust-loop", "SKILL.md")); err != nil {
				t.Fatalf("skills not installed in %s: %v", tc.dir, err)
			}
			for _, other := range []string{".claude", ".codex", ".cursor"} {
				if _, err := os.Stat(filepath.Join(home, other)); other != tc.dir && !os.IsNotExist(err) {
					t.Fatalf("on created %s for a runtime that is not installed (err=%v)", other, err)
				}
			}
		})
	}
}

// onWithFakeRuntime runs on with only the given runtime command on PATH, in a
// fresh HOME, and returns the output, the HOME and the project root.
func onWithFakeRuntime(t *testing.T, binary string) (string, string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	root := newTrustGitRoot(t)
	pathWithGit(t, true)
	if err := os.WriteFile(filepath.Join(os.Getenv("PATH"), binary), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := runTrustCapture("on", "--cwd", root)
	if err != nil {
		t.Fatalf("on: %v\n%s", err, out)
	}
	return out, home, root
}

// L33: Codex runs only hooks the user trusts and documents no command or
// config entry to trust them, so on tells the user to approve them in codex,
// and never writes trust itself.
func TestTrustOnTellsHowToTrustTheCodexHooks(t *testing.T) {
	out, home, _ := onWithFakeRuntime(t, "codex")

	want := "dev-trust: Codex runs only hooks you approve, and skips the dev-trust hooks until you do. Once per machine: open `codex`, type `/hooks`, and trust the `dev-trust session-hook` and `dev-trust stop-hook` entries; Codex asks again only when a hook changes. Headless runs can use `dev-trust agent -- codex exec \"<task>\"`, which checks delivery after the agent stops."
	if !strings.Contains(out, want) {
		t.Fatalf("on output lacks the Codex hook trust step:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(home, ".codex", "config.toml")); !os.IsNotExist(err) {
		t.Fatalf("on wrote Codex config.toml (trust entries must never be written automatically): err=%v", err)
	}
}

// L33: Codex's workspace-write sandbox keeps .git read-only; on prints the
// config line that makes the repository's .git a writable root.
func TestTrustOnTellsHowToMakeGitWritableInTheCodexSandbox(t *testing.T) {
	out, home, root := onWithFakeRuntime(t, "codex")

	line := `sandbox_workspace_write.writable_roots = ["` + filepath.Join(root, ".git") + `"]`
	for _, part := range []string{
		"dev-trust: Codex's workspace-write sandbox keeps .git read-only, so the agent cannot commit or record runs",
		filepath.Join(home, ".codex", "config.toml"),
		line,
	} {
		if !strings.Contains(out, part) {
			t.Fatalf("on output lacks %q:\n%s", part, out)
		}
	}
}

// L33, S33: cursor-agent -p never runs the stop hook; on recommends the
// dev-trust agent wrapper for headless Cursor.
func TestTrustOnTellsThatHeadlessCursorSkipsTheStopHook(t *testing.T) {
	out, _, _ := onWithFakeRuntime(t, "cursor-agent")

	want := "dev-trust: cursor-agent -p does not run the stop hook; for headless runs use `dev-trust agent -- cursor-agent -p \"<task>\"`"
	if !strings.Contains(out, want) {
		t.Fatalf("on output lacks the headless Cursor note:\n%s", out)
	}
	if strings.Contains(out, "Codex") {
		t.Fatalf("on printed Codex steps without Codex installed:\n%s", out)
	}
}

// Previous behavior: with only Claude Code, on prints no Codex or Cursor notes.
func TestTrustOnPrintsNoRuntimeNotesForClaudeCodeOnly(t *testing.T) {
	out, _, _ := onWithFakeRuntime(t, "claude")

	if strings.Contains(out, "Codex") || strings.Contains(out, "cursor-agent") {
		t.Fatalf("on printed notes for runtimes that are not installed:\n%s", out)
	}
}

func TestTrustOnReportsTheLegacyHooksItRemoved(t *testing.T) {
	home := onOffHome(t)
	root := newTrustGitRoot(t)
	settings := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := `{"hooks":{"Stop":[{"matcher":"","hooks":[{"type":"command","command":"gentle-ai trust stop-hook --agent claude-code"}]}]}}`
	if err := os.WriteFile(settings, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := runTrustCapture("on", "--cwd", root)

	if err != nil {
		t.Fatalf("on: %v\n%s", err, out)
	}
	want := "dev-trust: removed the legacy claude-code hooks from " + settings + " (gentle-ai has no trust command anymore): gentle-ai trust stop-hook --agent claude-code"
	if !strings.Contains(out, want) {
		t.Fatalf("on output = %q, want %q", out, want)
	}
	if text := readOnOffFile(t, settings); strings.Contains(text, "gentle-ai trust") || !strings.Contains(text, "dev-trust stop-hook --agent claude-code") {
		t.Fatalf("settings = %s", text)
	}
}
