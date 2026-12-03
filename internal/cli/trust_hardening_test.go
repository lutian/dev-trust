package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A project that is off is quiet even when its committed config was on: off
// is the user's decision, and CI still reports the weakening against the base.
func TestTrustStopHookIsSilentAfterOffOfACommittedConfig(t *testing.T) {
	onOffHome(t)
	root := newTrustGitRoot(t)
	if out, err := runTrustCapture("on", "--cwd", root); err != nil {
		t.Fatalf("on: %v\n%s", err, out)
	}
	gitRun(t, root, "add", "-A")
	gitRun(t, root, "-c", "core.hooksPath=/dev/null", "commit", "-qm", "trust on")
	if out, err := runTrustCapture("off", "--cwd", root); err != nil {
		t.Fatalf("off: %v\n%s", err, out)
	}

	out, err := runStopHook(t, "claude-code", stopPayload(root, "off"))

	if err != nil || out != "" {
		t.Fatalf("stop hook acted in a project that is off: %v %q", err, out)
	}
	check, err := runTrustCapture("check", "--cwd", root, "--base-ref", "HEAD")
	if err == nil || !strings.Contains(check, "guardrails-weakened") {
		t.Fatalf("trust check no longer reports turning trust off against the base: %v\n%s", err, check)
	}
}

func TestTrustOnKeepsAUserEditedSkillAsABackup(t *testing.T) {
	home := onOffHome(t)
	path := filepath.Join(home, ".claude", "skills", "trust-loop", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("my edits\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	root := newTrustGitRoot(t)

	out, err := runTrustCapture("on", "--cwd", root)

	if err != nil {
		t.Fatalf("on: %v\n%s", err, out)
	}
	if got := readOnOffFile(t, path+".before-dev-trust"); got != "my edits\n" {
		t.Fatalf("backup = %q, want the user's edits", got)
	}
	if !strings.Contains(out, "kept your edited "+path+" as "+path+".before-dev-trust") {
		t.Fatalf("on did not say it replaced the edited skill:\n%s", out)
	}
	if readOnOffFile(t, path) == "my edits\n" {
		t.Fatal("on did not install the shipped skill")
	}
}

func TestTrustOnChangesNothingWithoutAHomeDirectory(t *testing.T) {
	root := newTrustGitRoot(t)
	t.Setenv("HOME", "")

	out, err := runTrustCapture("on", "--cwd", root)

	if err == nil {
		t.Fatalf("on without HOME succeeded:\n%s", out)
	}
	if _, statErr := os.Stat(filepath.Join(root, ".dev-trust")); !os.IsNotExist(statErr) {
		t.Fatalf("on without HOME created the config before failing (stat err %v)", statErr)
	}
}

func TestRunTrustCIInitFailsForkPullRequestsInsteadOfSkippingThem(t *testing.T) {
	root := newTrustEnvProject(t, "drivers:\n  - name: items\n    kind: http\n    flow: api/.trust/items.yaml\n")

	_, content, err := runCI(t, root)
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(content, "\n    if: ") {
		t.Fatalf("the trust job is skipped for forks, and a skipped required check counts as passing:\n%s", content)
	}
	refuse := strings.Index(content, "name: Refuse pull requests from forks")
	checkout := strings.Index(content, "name: Check out")
	if refuse < 0 || refuse > checkout || !strings.Contains(content, "if: github.event_name == 'pull_request_target' && github.event.pull_request.head.repo.full_name != github.repository") || !strings.Contains(content[refuse:checkout], "exit 1") {
		t.Fatalf("workflow does not fail fork pull requests before checking them out:\n%s", content)
	}
}

func TestRunTrustCIInitChecksTheGuardrailsBeforeAnyPullRequestCodeRuns(t *testing.T) {
	root := newTrustEnvProject(t, "drivers:\n  - name: web\n    kind: playwright\n    app: web\n    flow: web/e2e/add.spec.ts\n")

	_, content, err := runCI(t, root)
	if err != nil {
		t.Fatal(err)
	}

	check := strings.Index(content, "name: Check the guardrails")
	for _, later := range []string{"name: Install Playwright", "name: Start the environment", "name: Run the drivers"} {
		if i := strings.Index(content, later); i >= 0 && i < check {
			t.Fatalf("%q runs pull request code before the guardrail check:\n%s", later, content)
		}
	}
	if strings.Contains(content, "cannot edit the gate that judges it") {
		t.Fatalf("workflow overstates what pull_request_target protects:\n%s", content)
	}
}
