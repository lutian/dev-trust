package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lutian/dev-trust/internal/trust"
)

// scopedRunProject has two command drivers, each mapped to its own feature,
// on a feature branch created from the default branch.
func scopedRunProject(t *testing.T) string {
	t.Helper()
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\nfeature_map: .dev-trust/feature-map.yaml\ndrivers:\n  - name: alpha\n    kind: command\n    run: [sh, -c, \"exit 0\"]\n  - name: beta\n    kind: command\n    run: [sh, -c, \"exit 0\"]\n")
	writeProjectFile(t, root, ".dev-trust/feature-map.yaml", `version: 1
roots: [src]
features:
  - name: alpha
    summary: Alpha
    where: src/alpha
    usage: alpha
    paths: [src/alpha/**]
    drivers: [alpha]
  - name: beta
    summary: Beta
    where: src/beta
    usage: beta
    paths: [src/beta/**]
    drivers: [beta]
`)
	writeProjectFile(t, root, "src/alpha/a.txt", "a\n")
	writeProjectFile(t, root, "src/beta/b.txt", "b\n")
	commitAll(t, root, "init")
	gitRun(t, root, "checkout", "-q", "-b", "feat")
	return root
}

func latestRunReport(t *testing.T, root, feature string) trustRunReport {
	t.Helper()
	report, dir, err := latestTrustRun(root, feature)
	if err != nil || dir == "" {
		t.Fatalf("latest run: %v %q", err, dir)
	}
	return report
}

func TestTrustRunChangedRunsOnlyTheAffectedDrivers(t *testing.T) {
	root := scopedRunProject(t)
	writeProjectFile(t, root, "src/alpha/a.txt", "changed\n")
	commitAll(t, root, "change alpha")
	out, err := runTrustCapture("run", "--cwd", root, "--feature", "ci", "--changed")
	if err != nil {
		t.Fatalf("run --changed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "PASS alpha") || strings.Contains(out, "beta") {
		t.Fatalf("run --changed output:\n%s", out)
	}
	report := latestRunReport(t, root, "ci")
	if len(report.Results) != 1 || report.Results[0].Name != "alpha" {
		t.Fatalf("results: %+v", report.Results)
	}
}

func TestTrustRunChangedWithNoAffectedDriverRunsNothing(t *testing.T) {
	root := scopedRunProject(t)
	writeProjectFile(t, root, "README.md", "docs\n")
	commitAll(t, root, "docs")
	out, err := runTrustCapture("run", "--cwd", root, "--feature", "ci", "--changed")
	if err != nil {
		t.Fatalf("run --changed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "no driver is affected") || strings.Contains(out, "PASS") {
		t.Fatalf("output:\n%s", out)
	}
}

func TestTrustRunWithoutChangedStillRunsEveryDriver(t *testing.T) {
	root := scopedRunProject(t)
	writeProjectFile(t, root, "src/alpha/a.txt", "changed\n")
	commitAll(t, root, "change alpha")
	out, err := runTrustCapture("run", "--cwd", root, "--feature", "ci")
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "PASS alpha") || !strings.Contains(out, "PASS beta") {
		t.Fatalf("run output:\n%s", out)
	}
}

func TestTrustRunChangedOnTheDefaultBranchWithoutRemoteRunsEveryDriver(t *testing.T) {
	root := scopedRunProject(t)
	gitRun(t, root, "checkout", "-q", "-")
	writeProjectFile(t, root, "src/alpha/a.txt", "changed\n")
	commitAll(t, root, "change alpha")
	out, err := runTrustCapture("run", "--cwd", root, "--feature", "ci", "--changed")
	if err != nil {
		t.Fatalf("run --changed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "PASS alpha") || !strings.Contains(out, "PASS beta") {
		t.Fatalf("an unknown base must fall back to every driver:\n%s", out)
	}
}

// scopedDeliveryProject is the evidence project on a feature branch whose
// commit changes only the items flow, with the web spec justified.
func scopedDeliveryProject(t *testing.T, changed string) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	root := evidenceProject(t)
	writeProjectFile(t, root, ".dev-trust/unproven-specs.yaml", "version: 1\nspecs:\n  - spec: odd/tasks/items.md#S2\n    reason: web is not touched by this change\n  - spec: odd/tasks/items.md#S3\n    reason: documentation only, no behavior to drive\n")
	commitAll(t, root, "justify the untouched spec")
	gitRun(t, root, "checkout", "-q", "-b", "feat")
	writeProjectFile(t, root, changed, "changed\n")
	if spec, ok := map[string]string{"app/items.yaml": "S1", "app/e2e/add.spec.ts": "S2"}[changed]; ok {
		writeProjectFile(t, root, ".dev-trust/test-changes.yaml", "version: 1\nchanges:\n  - path: "+changed+"\n    spec: odd/tasks/items.md#"+spec+"\n    reason: the flow follows the spec\n")
	}
	commitAll(t, root, "change")
	return root
}

func TestTrustDeliveryRequiresOnlyTheAffectedDrivers(t *testing.T) {
	root := scopedDeliveryProject(t, "app/items.yaml")
	writeRun(t, root, time.Now(), trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: true, Artifacts: []string{"items.log"}, Cases: []trust.CaseResult{{Name: "S1: get item 1", Passed: true}}})
	if out, err := runEvidence(t, root, "--risk", "Risk: none"); err != nil {
		t.Fatalf("evidence: %v\n%s", err, out)
	}
	out, err := runStopHook(t, "claude-code", stopPayload(root, "scoped"))
	if err != nil || out != "" {
		t.Fatalf("stop hook blocked a proven change: %v %q", err, out)
	}
	if got := deliveryState(t, root)["status"]; got != "passed" {
		t.Fatalf("status = %v, want passed", got)
	}
}

func TestTrustDeliveryBlocksWhenAnAffectedDriverIsMissing(t *testing.T) {
	root := scopedDeliveryProject(t, "app/e2e/add.spec.ts")
	writeRun(t, root, time.Now(), trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: true, Artifacts: []string{"items.log"}})
	out, err := runStopHook(t, "claude-code", stopPayload(root, "scoped"))
	if err != nil {
		t.Fatal(err)
	}
	var decision map[string]string
	if json.Unmarshal([]byte(out), &decision) != nil || decision["decision"] != "block" {
		t.Fatalf("stop hook: %q", out)
	}
	if !strings.Contains(decision["reason"], "driver web (playwright)") || strings.Contains(decision["reason"], "driver items") || !strings.Contains(decision["reason"], "--changed") {
		t.Fatalf("reason must name only the affected driver and the scoped run:\n%s", decision["reason"])
	}
}

func TestTrustDeliveryPassesAChangeThatTouchesNoDriver(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := evidenceProject(t)
	gitRun(t, root, "checkout", "-q", "-b", "feat")
	writeProjectFile(t, root, "README.md", "docs\n")
	commitAll(t, root, "docs")
	out, err := runStopHook(t, "claude-code", stopPayload(root, "docs"))
	if err != nil || out != "" {
		t.Fatalf("stop hook: %v %q", err, out)
	}
	state, err := trustStateDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(state, "delivery.json")); err != nil {
		t.Fatal(err)
	}
	if got := deliveryState(t, root)["status"]; got != "passed" {
		t.Fatalf("status = %v, want passed", got)
	}
}

func TestTrustRunChangedSeesFileNamesGitQuotes(t *testing.T) {
	root := scopedRunProject(t)
	writeProjectFile(t, root, "src/beta/we\"ird.txt", "x\n")
	commitAll(t, root, "quoted name")
	out, err := runTrustCapture("run", "--cwd", root, "--feature", "ci", "--changed")
	if err != nil || !strings.Contains(out, "PASS beta") || strings.Contains(out, "alpha") {
		t.Fatalf("run --changed: %v\n%s", err, out)
	}
}

func TestTrustRunChangedOnAPushedBranchWithAnUnknownDefaultRunsEveryDriver(t *testing.T) {
	root := scopedRunProject(t)
	remote := t.TempDir()
	gitRun(t, remote, "init", "-q", "--bare")
	gitRun(t, root, "checkout", "-q", "-")
	gitRun(t, root, "branch", "-m", "develop")
	gitRun(t, root, "remote", "add", "origin", remote)
	gitRun(t, root, "push", "-q", "origin", "develop")
	gitRun(t, root, "checkout", "-q", "feat")
	gitRun(t, root, "rebase", "-q", "develop")
	writeProjectFile(t, root, "src/alpha/a.txt", "changed\n")
	commitAll(t, root, "change alpha")
	gitRun(t, root, "push", "-q", "-u", "origin", "feat")
	out, err := runTrustCapture("run", "--cwd", root, "--feature", "ci", "--changed")
	if err != nil || !strings.Contains(out, "PASS alpha") || !strings.Contains(out, "PASS beta") {
		t.Fatalf("an unknown default branch must fall back to every driver: %v\n%s", err, out)
	}
}

// A spec whose proving driver the change does not affect stays proven by
// that driver's newest reusable passing result, so a scoped run need not
// rerun an unaffected driver for the evidence.
func TestTrustEvidenceProvesASpecByAReusableResultOfAnUnaffectedDriver(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := evidenceProject(t)
	writeRun(t, root, time.Now().Add(-time.Hour),
		trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: true, Artifacts: []string{"items.log"}, Cases: []trust.CaseResult{{Name: "S1: get item 1", Passed: true}}},
		trust.DriverResult{Name: "web", Kind: trust.DriverPlaywright, Passed: true, Artifacts: []string{"web.mp4", "web.png"}, Cases: []trust.CaseResult{{Name: "S2: add a name", Passed: true}}})
	gitRun(t, root, "checkout", "-q", "-b", "feat")
	writeProjectFile(t, root, "app/items.yaml", "base_url: http://y\nsteps: []\n")
	writeProjectFile(t, root, ".dev-trust/test-changes.yaml", "version: 1\nchanges:\n  - path: app/items.yaml\n    spec: odd/tasks/items.md#S1\n    reason: the flow follows the spec\n")
	commitAll(t, root, "change items")
	writeRun(t, root, time.Now(), trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: true, Artifacts: []string{"items.log"}, Cases: []trust.CaseResult{{Name: "S1: get item 1", Passed: true}}})

	out, err := runEvidence(t, root, "--risk", "Risk: none")
	if err != nil {
		t.Fatalf("evidence: %v\n%s", err, out)
	}
}

// The reusable proof follows the reuse rule: a driver the change affects
// must pass again in the run itself.
func TestTrustEvidenceDoesNotProveASpecByAnOldResultOfAnAffectedDriver(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := evidenceProject(t)
	writeRun(t, root, time.Now().Add(-time.Hour),
		trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: true, Artifacts: []string{"items.log"}, Cases: []trust.CaseResult{{Name: "S1: get item 1", Passed: true}}},
		trust.DriverResult{Name: "web", Kind: trust.DriverPlaywright, Passed: true, Artifacts: []string{"web.mp4", "web.png"}, Cases: []trust.CaseResult{{Name: "S2: add a name", Passed: true}}})
	gitRun(t, root, "checkout", "-q", "-b", "feat")
	writeProjectFile(t, root, "app/e2e/add.spec.ts", "changed\n")
	writeProjectFile(t, root, ".dev-trust/test-changes.yaml", "version: 1\nchanges:\n  - path: app/e2e/add.spec.ts\n    spec: odd/tasks/items.md#S2\n    reason: the flow follows the spec\n")
	commitAll(t, root, "change web")
	writeRun(t, root, time.Now(), trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: true, Artifacts: []string{"items.log"}, Cases: []trust.CaseResult{{Name: "S1: get item 1", Passed: true}}})

	out, err := runEvidence(t, root, "--risk", "Risk: none")
	if err == nil || !strings.Contains(out, "S2 is not proven") {
		t.Fatalf("evidence accepted an old proof of an affected driver: %v\n%s", err, out)
	}
}
