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
