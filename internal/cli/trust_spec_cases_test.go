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

func stopDecision(t *testing.T, root string) map[string]string {
	t.Helper()
	out, err := runStopHook(t, "claude-code", stopPayload(root, "specs"))
	if err != nil {
		t.Fatal(err)
	}
	if out == "" {
		return nil
	}
	var decision map[string]string
	if err := json.Unmarshal([]byte(out), &decision); err != nil {
		t.Fatalf("stop hook output %q: %v", out, err)
	}
	return decision
}

func TestTrustDeliveryBlocksASpecOfAnAffectedFeatureWithoutANamedCase(t *testing.T) {
	root := scopedDeliveryProject(t, "app/items.yaml")
	writeRun(t, root, time.Now(), trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: true, Artifacts: []string{"items.log"}, Cases: []trust.CaseResult{{Name: "get item 1", Passed: true}}})

	decision := stopDecision(t, root)

	if decision["decision"] != "block" {
		t.Fatalf("decision = %v, want block", decision)
	}
	want := "spec odd/tasks/items.md#S1 is not proven: no passing test case named S1 ran in the covering trust run. Add or name a test case 'S1: ...' in a driver the feature map links to it (items), assert exactly what the spec states, and rerun 'dev-trust run --cwd " + root + " --feature ci --changed', or justify the spec in .dev-trust/unproven-specs.yaml."
	if !strings.Contains(decision["reason"], want) {
		t.Fatalf("reason = %s\nwant it to contain %s", decision["reason"], want)
	}
	if strings.Contains(decision["reason"], "#S2") || strings.Contains(decision["reason"], "#S3") {
		t.Fatalf("reason names a justified spec or one of an unaffected feature:\n%s", decision["reason"])
	}
	if got := deliveryState(t, root)["status"]; got == "passed" {
		t.Fatalf("status = %v, want not passed", got)
	}
}

func TestTrustDeliveryPassesWhenEveryAffectedSpecHasANamedCase(t *testing.T) {
	root := scopedDeliveryProject(t, "app/items.yaml")
	writeRun(t, root, time.Now(), trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: true, Artifacts: []string{"items.log"}, Cases: []trust.CaseResult{{Name: "S1: get item 1", Passed: true}}})
	if out, err := runEvidence(t, root, "--risk", "Risk: none"); err != nil {
		t.Fatalf("evidence: %v\n%s", err, out)
	}

	if decision := stopDecision(t, root); decision != nil {
		t.Fatalf("stop hook blocked a proven change: %v", decision)
	}
	if got := deliveryState(t, root)["status"]; got != "passed" {
		t.Fatalf("status = %v, want passed", got)
	}
}

func TestTrustDeliveryAcceptsAnAffectedSpecJustifiedBeforeTheBranch(t *testing.T) {
	root := evidenceProject(t)
	writeProjectFile(t, root, ".dev-trust/unproven-specs.yaml", "version: 1\nspecs:\n  - spec: odd/tasks/items.md#S1\n    reason: the API has no observable result yet\n  - spec: odd/tasks/items.md#S2\n    reason: web is not touched\n  - spec: odd/tasks/items.md#S3\n    reason: documentation only\n")
	commitAll(t, root, "justify S1 on the default branch")
	t.Setenv("HOME", t.TempDir())
	gitRun(t, root, "checkout", "-q", "-b", "feat")
	writeProjectFile(t, root, "app/items.yaml", "changed\n")
	writeProjectFile(t, root, ".dev-trust/test-changes.yaml", "version: 1\nchanges:\n  - path: app/items.yaml\n    spec: odd/tasks/items.md#S1\n    reason: the flow follows S1\n")
	commitAll(t, root, "change")
	writeRun(t, root, time.Now(), trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: true, Artifacts: []string{"items.log"}, Cases: []trust.CaseResult{{Name: "get item 1", Passed: true}}})
	if out, err := runEvidence(t, root, "--risk", "Risk: none"); err != nil {
		t.Fatalf("evidence: %v\n%s", err, out)
	}
	if decision := stopDecision(t, root); decision != nil {
		t.Fatalf("stop hook blocked a spec justified on the default branch: %v", decision)
	}
}

const branchJustifiesS1 = "version: 1\nspecs:\n  - spec: odd/tasks/items.md#S1\n    reason: the API has no observable result yet\n  - spec: odd/tasks/items.md#S2\n    reason: web is not touched\n  - spec: odd/tasks/items.md#S3\n    reason: documentation only\n"

const awaitingReviewer = "; it is committed on this branch, so a reviewer decides it: the pull request check accepts it with --approved-by"

// A weakening committed on the branch waits for the reviewer: the local check
// reports it as a notice, while the pull request check (--base-ref) and CI
// still block it until --approved-by accepts it.
func TestTrustCheckDefersAWeakeningCommittedOnTheBranch(t *testing.T) {
	t.Setenv("CI", "")
	root := scopedDeliveryProject(t, "app/items.yaml")
	writeProjectFile(t, root, ".dev-trust/unproven-specs.yaml", branchJustifiesS1)
	commitAll(t, root, "justify S1")

	out, err := runTrustCapture("check", "--cwd", root)

	want := "notice: .dev-trust/unproven-specs.yaml guardrails-weakened: odd/tasks/items.md#S1 was added to .dev-trust/unproven-specs.yaml; prove the spec with a driver test case named 'S1: ...' that asserts what it states instead, remove the entry, and rerun 'dev-trust check --cwd " + root + "'" + awaitingReviewer
	if err != nil || !strings.Contains(out, want) {
		t.Fatalf("check = %v\n%s\nwant %s", err, out, want)
	}
	jsonOut, err := runTrustCapture("check", "--cwd", root, "--json")
	if err != nil {
		t.Fatalf("check --json: %v\n%s", err, jsonOut)
	}
	report := decodeJSON(t, jsonOut)
	notices, _ := report["notices"].([]any)
	if report["outcome"] != trust.OutcomePassed || len(notices) != 1 || notices[0].(map[string]any)["outcome"] != trust.OutcomeAwaitingApproval {
		t.Fatalf("report = %v; want passed with one awaiting_approval notice", report)
	}

	if out, err := runTrustCapture("check", "--cwd", root, "--base-ref", "HEAD~2"); err == nil || !strings.Contains(out, "guardrails-weakened: odd/tasks/items.md#S1 was added") {
		t.Fatalf("check --base-ref accepted a weakening no reviewer approved: %v\n%s", err, out)
	}
	t.Setenv("CI", "true")
	if out, err := runTrustCapture("check", "--cwd", root); err == nil || !strings.Contains(out, "guardrails-weakened: odd/tasks/items.md#S1 was added") {
		t.Fatalf("check in CI accepted a weakening no reviewer approved: %v\n%s", err, out)
	}
}

// The same weakening still blocks while it is not committed: the reviewer
// sees only what the branch commits.
func TestTrustCheckBlocksAnUncommittedWeakeningOnTheBranch(t *testing.T) {
	t.Setenv("CI", "")
	root := scopedDeliveryProject(t, "app/items.yaml")
	writeProjectFile(t, root, ".dev-trust/unproven-specs.yaml", branchJustifiesS1)

	out, err := runTrustCapture("check", "--cwd", root)

	if err == nil || !strings.Contains(out, "guardrails-weakened: odd/tasks/items.md#S1 was added") || strings.Contains(out, awaitingReviewer) {
		t.Fatalf("an uncommitted weakening passed: %v\n%s", err, out)
	}
}

// The stop hook and the evidence follow the local check: a committed
// justification waits for the reviewer instead of stalling the agent.
func TestTrustDeliveryAcceptsASpecJustifiedOnTheBranchUntilReview(t *testing.T) {
	t.Setenv("CI", "")
	root := scopedDeliveryProject(t, "app/items.yaml")
	writeProjectFile(t, root, ".dev-trust/unproven-specs.yaml", branchJustifiesS1)
	commitAll(t, root, "justify S1")
	writeRun(t, root, time.Now(), trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: true, Artifacts: []string{"items.log"}, Cases: []trust.CaseResult{{Name: "get item 1", Passed: true}}})

	out, err := runEvidence(t, root, "--risk", "Risk: none")

	if err != nil || !strings.Contains(out, "awaiting reviewer approval: .dev-trust/unproven-specs.yaml guardrails-weakened") {
		t.Fatalf("evidence = %v\n%s", err, out)
	}
	if markdown := evidenceFile(t, out); !strings.Contains(markdown, "## Awaiting reviewer approval\n\n- .dev-trust/unproven-specs.yaml guardrails-weakened: odd/tasks/items.md#S1 was added") {
		t.Fatalf("EVIDENCE.md does not show the weakening awaiting the reviewer:\n%s", markdown)
	}
	if decision := stopDecision(t, root); decision != nil {
		t.Fatalf("stop hook blocked a justification waiting for the reviewer: %v", decision)
	}
}

func TestTrustDeliveryIgnoresTheSpecsOfAChangeThatAffectsNoDriver(t *testing.T) {
	root := scopedDeliveryProject(t, "README.md")

	if decision := stopDecision(t, root); decision != nil {
		t.Fatalf("stop hook blocked a change that affects no driver: %v", decision)
	}
}

func TestTrustCheckReportsANewUnprovenSpecAsWeakening(t *testing.T) {
	root := evidenceProject(t)
	writeProjectFile(t, root, ".dev-trust/unproven-specs.yaml", "version: 1\nspecs:\n  - spec: odd/tasks/items.md#S3\n    reason: documentation only, no behavior to drive\n  - spec: odd/tasks/items.md#S1\n    reason: hard to test\n")

	out, err := trustCheck(t, root)

	if err == nil {
		t.Fatalf("a new unproven spec passed trust check:\n%s", out)
	}
	want := ".dev-trust/unproven-specs.yaml guardrails-weakened: odd/tasks/items.md#S1 was added to .dev-trust/unproven-specs.yaml; prove the spec with a driver test case named 'S1: ...' that asserts what it states instead, remove the entry, and rerun 'dev-trust check --cwd " + root + "'"
	if !strings.Contains(out, want) {
		t.Fatalf("output = %s\nwant %s", out, want)
	}
}

// A base without the unproven specs file justifies nothing, so every entry
// the change adds is a weakening.
func TestTrustCheckReportsAnUnprovenSpecWhenTheBaseHasNoFile(t *testing.T) {
	root := evidenceProject(t)
	if err := os.Remove(filepath.Join(root, ".dev-trust", "unproven-specs.yaml")); err != nil {
		t.Fatal(err)
	}
	commitAll(t, root, "drop the unproven specs file")
	writeProjectFile(t, root, ".dev-trust/unproven-specs.yaml", "version: 1\nspecs:\n  - spec: odd/tasks/items.md#S1\n    reason: hard to test\n")

	out, err := trustCheck(t, root)

	want := ".dev-trust/unproven-specs.yaml guardrails-weakened: odd/tasks/items.md#S1 was added to .dev-trust/unproven-specs.yaml"
	if err == nil || !strings.Contains(out, want) {
		t.Fatalf("an entry added over a base without the file passed: %v\n%s", err, out)
	}
}

func TestTrustCheckKeepsAnUnprovenSpecTheBaseAlreadyHad(t *testing.T) {
	root := evidenceProject(t)
	writeProjectFile(t, root, ".dev-trust/unproven-specs.yaml", "version: 1\nspecs:\n  - spec: odd/tasks/items.md#S3\n    reason: still documentation only\n")

	out, err := trustCheck(t, root)

	if err != nil || strings.Contains(out, "unproven-specs") {
		t.Fatalf("an existing entry was reported: %v\n%s", err, out)
	}
}

// A command driver without junit keeps the output and report it had before
// test cases existed: exit-code verdict, no cases field.
func TestTrustRunOfACommandDriverWithoutJUnitIsUnchanged(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\ndrivers:\n  - name: unit\n    kind: command\n    run: [sh, -c, \"echo ok\"]\n  - name: broken\n    kind: command\n    run: [sh, -c, \"exit 3\"]\n")
	commitAll(t, root, "init")

	out, err := runTrustCapture("run", "--cwd", root, "--feature", "f")

	if err == nil {
		t.Fatalf("a failing command passed:\n%s", out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var verdicts []string
	for _, line := range lines {
		if strings.HasPrefix(line, "PASS ") || strings.HasPrefix(line, "FAIL ") {
			verdicts = append(verdicts, line)
		}
	}
	if len(verdicts) != 2 || !strings.HasPrefix(verdicts[0], "PASS unit (command) ") || verdicts[1] != "FAIL broken (command): exit status 3" {
		t.Fatalf("verdicts = %q, output:\n%s", verdicts, out)
	}
	_, dir, err := latestTrustRun(root, "f")
	if err != nil {
		t.Fatal(err)
	}
	report, err := os.ReadFile(filepath.Join(dir, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(report), `"cases"`) {
		t.Fatalf("report.json gained a cases field:\n%s", report)
	}
}
