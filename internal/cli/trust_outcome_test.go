package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/lutian/dev-trust/internal/trust"
)

var (
	devTrustBinaryOnce sync.Once
	devTrustBinaryPath string
	devTrustBinaryErr  error
)

// devTrustBinary builds cmd/dev-trust once, so exit codes are observed the
// way a hook, CI step, or agent sees them.
func devTrustBinary(t *testing.T) string {
	t.Helper()
	devTrustBinaryOnce.Do(func() {
		_, file, _, _ := runtime.Caller(0)
		module := filepath.Join(filepath.Dir(file), "..", "..")
		dir, err := os.MkdirTemp("", "dev-trust-bin-*")
		if err != nil {
			devTrustBinaryErr = err
			return
		}
		devTrustBinaryPath = filepath.Join(dir, "dev-trust")
		cmd := exec.Command("go", "build", "-o", devTrustBinaryPath, "./cmd/dev-trust")
		cmd.Dir = module
		if out, err := cmd.CombinedOutput(); err != nil {
			devTrustBinaryErr = errors.New(string(out))
		}
	})
	if devTrustBinaryErr != nil {
		t.Fatalf("build dev-trust: %v", devTrustBinaryErr)
	}
	return devTrustBinaryPath
}

func runDevTrustBinary(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(devTrustBinary(t), args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatalf("run dev-trust %q: %v", args, err)
	}
	return stdout.String(), stderr.String(), code
}

func decodeJSON(t *testing.T, out string) map[string]any {
	t.Helper()
	var got map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v\n%s", err, out)
	}
	return got
}

// T26: distinct exit codes for failed, paused, needs-decision, usage error.
func TestDevTrustExitCodesSeparateOutcomes(t *testing.T) {
	if _, stderr, code := runDevTrustBinary(t, "no-such-command"); code != 2 || !strings.Contains(stderr, "usage: dev-trust") {
		t.Fatalf("usage error: code %d, stderr %q; want 2 and the usage", code, stderr)
	}
	if _, stderr, code := runDevTrustBinary(t, "eval", "--cwd"); code != 2 || !strings.Contains(stderr, "usage: dev-trust eval") {
		t.Fatalf("eval usage error: code %d, stderr %q", code, stderr)
	}
	if out, _, code := runDevTrustBinary(t, "--help"); code != 0 || !strings.Contains(out, "dev-trust verify --cwd <project-root> [--json]") || !strings.Contains(out, "needs_decision   4") {
		t.Fatalf("help: code %d, out %q", code, out)
	}

	violating := newTrustGitRoot(t)
	enableTrust(t, violating, "version: 1\nenabled: true\n")
	writeProjectFile(t, violating, "web/a.ts", "const a = 1 // why\n")
	out, stderr, code := runDevTrustBinary(t, "check", "--cwd", violating)
	if code != 1 || !strings.Contains(out, "no-code-comments") || !strings.Contains(stderr, "1 guardrail violations") {
		t.Fatalf("failed check: code %d, out %q, stderr %q; want 1", code, out, stderr)
	}

	for _, tc := range []struct {
		status  trust.EvalStatus
		code    int
		outcome string
	}{
		{trust.EvalPaused, 3, "paused"},
		{trust.EvalNeedsDecision, 4, "needs_decision"},
	} {
		root := skillProject(t, fixBugsEval)
		writeProjectFile(t, root, "skills/fix-bugs/SKILL.md", skillV2)
		writeEvalRecord(t, root, tc.status, skillV2)
		out, _, code := runDevTrustBinary(t, "check", "--cwd", root, "--json")
		if code != tc.code {
			t.Fatalf("%s check: code %d, want %d\n%s", tc.status, code, tc.code, out)
		}
		got := decodeJSON(t, out)
		violations, _ := got["violations"].([]any)
		if got["schema"] != "dev-trust.check/v1" || got["outcome"] != tc.outcome || len(violations) != 1 {
			t.Fatalf("%s check JSON: %v", tc.status, got)
		}
		if v := violations[0].(map[string]any); v["rule"] != trust.RuleSkillUnproven || v["outcome"] != tc.outcome {
			t.Fatalf("%s violation: %v", tc.status, v)
		}
	}
}

// T26: every JSON output carries an outcome.
func TestCheckJSONCarriesTheOutcome(t *testing.T) {
	root := newTrustGitRoot(t)
	out, err := runTrustCapture("check", "--cwd", root, "--json")
	if err != nil || out != `{"schema":"dev-trust.check/v1","outcome":"skipped","violations":[]}`+"\n" {
		t.Fatalf("disabled: %q %v", out, err)
	}
	enableTrust(t, root, "version: 1\nenabled: true\n")
	out, err = runTrustCapture("check", "--cwd", root, "--json")
	if err != nil || out != `{"schema":"dev-trust.check/v1","outcome":"passed","violations":[]}`+"\n" {
		t.Fatalf("clean: %q %v", out, err)
	}
	writeProjectFile(t, root, "web/a.ts", "const a = 1 // why\n")
	out, err = runTrustCapture("check", "--cwd", root, "--json")
	if got := decodeJSON(t, out); err == nil || got["outcome"] != "blocked" || ExitCode(err) != 1 {
		t.Fatalf("violating: %v %v", got, err)
	}
}

// T26: the delivery verdict reads the eval status from the violation's field.
func TestDeliveryVerdictCarriesTheOutcomeField(t *testing.T) {
	for _, tc := range []struct {
		status  trust.EvalStatus
		verdict string
		outcome string
	}{
		{trust.EvalPaused, "paused", "paused"},
		{trust.EvalNeedsDecision, "blocked", "needs_decision"},
	} {
		t.Setenv("HOME", t.TempDir())
		root := skillProject(t, fixBugsEval)
		writeProjectFile(t, root, "skills/fix-bugs/SKILL.md", skillV2)
		writeEvalRecord(t, root, tc.status, skillV2)
		if out, err := runStopHook(t, "claude-code", stopPayload(root, "outcome")); err != nil || out != "" {
			t.Fatalf("%s: %q %v", tc.status, out, err)
		}
		got := deliveryState(t, root)
		reasons, _ := got["reasons"].([]any)
		if got["status"] != tc.verdict || got["outcome"] != tc.outcome || len(reasons) != 1 || reasons[0].(map[string]any)["actionable"] != false {
			t.Fatalf("%s verdict: %v", tc.status, got)
		}
	}
}

// T27: verify returns the delivery verdict on demand and persists it.
func TestVerifyReturnsTheDeliveryVerdict(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)

	out, err := runTrustCapture("verify", "--cwd", root, "--json")
	if got := decodeJSON(t, out); err != nil || got["schema"] != "dev-trust.delivery/v1" || got["outcome"] != "skipped" || got["status"] != "skipped" {
		t.Fatalf("disabled: %v %v", got, err)
	}
	out, err = runTrustCapture("verify", "--cwd", root)
	if err != nil || out != "trust verify: skipped (trust layer disabled)\n" {
		t.Fatalf("disabled human: %q %v", out, err)
	}

	enableTrust(t, root, "version: 1\nenabled: true\n")
	head := commitAll(t, root, "enable")
	out, err = runTrustCapture("verify", "--cwd", root, "--json")
	got := decodeJSON(t, out)
	reasons, _ := got["reasons"].([]any)
	if err == nil || ExitCode(err) != 1 || got["status"] != "blocked" || got["outcome"] != "blocked" || got["commit"] != head || len(reasons) != 1 {
		t.Fatalf("no drivers: %v %v", got, err)
	}
	if reason := reasons[0].(map[string]any); reason["code"] != "proof-missing" || !strings.Contains(reason["message"].(string), "no real-flow driver is configured") {
		t.Fatalf("reason: %v", reason)
	}
	if persisted := deliveryState(t, root); persisted["status"] != "blocked" || persisted["outcome"] != "blocked" {
		t.Fatalf("persisted: %v", persisted)
	}
	out, err = runTrustCapture("verify", "--cwd", root)
	if err == nil || !strings.HasPrefix(out, "trust verify: blocked\n") || !strings.Contains(out, "no real-flow driver is configured") || !strings.Contains(err.Error(), "dev-trust verify --cwd "+root) {
		t.Fatalf("blocked human: %q %v", out, err)
	}

	if _, err := runTrustCapture("verify"); ExitCode(err) != 2 {
		t.Fatalf("usage: %v", err)
	}
	if _, err := runTrustCapture("verify", "--cwd", root, "--bogus"); ExitCode(err) != 2 {
		t.Fatalf("usage flag: %v", err)
	}
}

func TestVerifyReportsPausedWithItsExitCode(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := skillProject(t, fixBugsEval)
	writeProjectFile(t, root, "skills/fix-bugs/SKILL.md", skillV2)
	writeEvalRecord(t, root, trust.EvalPaused, skillV2)
	out, err := runTrustCapture("verify", "--cwd", root, "--json")
	if got := decodeJSON(t, out); ExitCode(err) != 3 || got["status"] != "paused" || got["outcome"] != "paused" {
		t.Fatalf("paused: %v %v", got, err)
	}
}

// writeRecordedRun stores a passing screen run of feature checkout for HEAD.
func writeRecordedRun(t *testing.T, root, head string) {
	t.Helper()
	state, err := trustStateDir(root)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(state, "runs", "checkout", "20260101T000000.000000000Z")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	video, shot := filepath.Join(dir, "video.webm"), filepath.Join(dir, "screen.png")
	for _, file := range []string{video, shot} {
		if err := os.WriteFile(file, trustMediaFixture(t, file), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	results := []trust.DriverResult{{Name: "web", Kind: trust.DriverPlaywright, Passed: true, Artifacts: []string{video, shot}, Seconds: 1}}
	encoded, _ := json.Marshal(trustRunReport{Schema: "dev-trust.run/v1", Feature: "checkout", Commit: head, Passed: true, Artifacts: dir,
		Results: results, Manifest: &trustRunManifest{Inputs: []trustFileDigest{}, Artifacts: trustArtifactDigests(dir, results)}})
	if err := os.WriteFile(filepath.Join(dir, "report.json"), encoded, 0o644); err != nil {
		t.Fatal(err)
	}
}

// T27: the proof is the structured evidence record, not EVIDENCE.md text.
func TestDeliveryReadsTheStructuredEvidenceRecord(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	enableTrust(t, root, screenDriver)
	writeProjectFile(t, root, "web/a.ts", "export const a = 1\n")
	head := commitAll(t, root, "record the flow")
	writeRecordedRun(t, root, head)
	state, _ := trustStateDir(root)
	evidence := filepath.Join(state, "evidence", "checkout", "20260101T000000.000000000Z")
	if err := os.MkdirAll(evidence, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(evidence, "EVIDENCE.md"), []byte("Commit `"+head+"`.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runTrustCapture("verify", "--cwd", root, "--json")
	if got := decodeJSON(t, out); err == nil || got["status"] != "blocked" || !strings.Contains(out, "feature checkout has no trust evidence for "+head) {
		t.Fatalf("text-only evidence counted: %v %v", got, err)
	}
	record, _ := json.Marshal(map[string]any{"schema": "dev-trust.evidence/v1", "outcome": "passed", "feature": "checkout", "commit": head})
	if err := os.WriteFile(filepath.Join(evidence, "evidence.json"), record, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err = runTrustCapture("verify", "--cwd", root, "--json")
	if got := decodeJSON(t, out); err != nil || got["status"] != "passed" || got["outcome"] != "passed" {
		t.Fatalf("recorded evidence: %v %v", got, err)
	}
	if out, err := runTrustCapture("verify", "--cwd", root); err != nil || out != "trust verify: passed ("+shortCommit(head)+")\n" {
		t.Fatalf("passed human: %q %v", out, err)
	}
}

// T27: evidence writes the structured record next to EVIDENCE.md.
func TestEvidenceWritesTheStructuredRecord(t *testing.T) {
	root := evidenceProject(t)
	passingRun(t, root)
	out, err := runEvidence(t, root, "--risk", "Risk: none")
	if err != nil {
		t.Fatalf("err = %v, output %s", err, out)
	}
	markdown, ok := strings.CutPrefix(strings.TrimSpace(out), "evidence: complete, wrote ")
	if !ok {
		t.Fatalf("human output changed: %q", out)
	}
	content, err := os.ReadFile(filepath.Join(filepath.Dir(markdown), "evidence.json"))
	if err != nil {
		t.Fatal(err)
	}
	got := decodeJSON(t, string(content))
	specs, _ := got["specs"].([]any)
	if got["schema"] != "dev-trust.evidence/v1" || got["outcome"] != "passed" || got["feature"] != "ci" || got["commit"] != gitRun(t, root, "rev-parse", "HEAD") || got["spec"] != "odd/tasks/items.md" || got["evidence"] != markdown || len(specs) != 3 {
		t.Fatalf("record: %v", got)
	}
	if s1 := specs[0].(map[string]any); s1["id"] != "S1" || s1["proven"] != true {
		t.Fatalf("S1: %v", s1)
	}
	if s3 := specs[2].(map[string]any); s3["id"] != "S3" || s3["justified"] != "documentation only, no behavior to drive" {
		t.Fatalf("S3: %v", s3)
	}
}

// T29: evidence --json lists missing parts.
func TestEvidenceJSON(t *testing.T) {
	root := evidenceProject(t)
	passingRun(t, root)
	out, err := runEvidence(t, root, "--json")
	got := decodeJSON(t, out)
	missing, _ := got["missing"].([]any)
	if err == nil || ExitCode(err) != 1 || got["schema"] != "dev-trust.evidence/v1" || got["outcome"] != "blocked" || len(missing) != 1 || !strings.HasPrefix(missing[0].(string), "the risk summary;") {
		t.Fatalf("missing: %v %v", got, err)
	}
	if strings.Contains(out, "missing: ") {
		t.Fatalf("json mode printed human lines: %q", out)
	}
	out, err = runEvidence(t, root, "--risk", "Risk: none", "--json")
	got = decodeJSON(t, out)
	if err != nil || got["outcome"] != "passed" || len(got["missing"].([]any)) != 0 || !strings.HasSuffix(got["evidence"].(string), "EVIDENCE.md") {
		t.Fatalf("complete: %v %v", got, err)
	}
}

// T29: eval --json with distinct outcomes and exit codes.
func TestEvalJSON(t *testing.T) {
	t.Setenv("CODEX_THREAD_ID", "")
	for _, tc := range []struct {
		agents  *cliAgents
		outcome string
		code    int
	}{
		{&cliAgents{judgePass: true}, "passed", 0},
		{&cliAgents{limitAt: "exam"}, "paused", 3},
		{&cliAgents{judgePass: false}, "needs_decision", 4},
	} {
		root := evalProject(t)
		useAgents(t, tc.agents)
		out, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md", "--iterations", "1", "--json")
		got := decodeJSON(t, out)
		if ExitCode(err) != tc.code || got["schema"] != "dev-trust.eval-result/v1" || got["outcome"] != tc.outcome || got["skill"] != "fix-bugs" {
			t.Fatalf("%s: %v %v", tc.outcome, got, err)
		}
	}
	root := evalProject(t)
	useAgents(t, &cliAgents{judgePass: true})
	out, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md")
	if err != nil || !strings.Contains(out, "trust eval: fix-bugs with 3 candidates") || !strings.Contains(out, "trust eval: fix-bugs passed in 1 iteration (3 candidates)") {
		t.Fatalf("human output changed: %q %v", out, err)
	}
}

// T29: env up --json reports the ports.
func TestEnvUpJSON(t *testing.T) {
	root := newTrustEnvProject(t, "")
	calls := fakeCompose(t, "")
	out, err := runTrustCapture("env", "up", "--cwd", root, "--feature", "items", "--json")
	if err != nil || len(*calls) != 1 {
		t.Fatalf("env up: %v %v", err, *calls)
	}
	got := decodeJSON(t, out)
	ports, _ := got["ports"].(map[string]any)
	if got["schema"] != "dev-trust.env/v1" || got["outcome"] != "passed" || got["feature"] != "items" || got["project"] != (*calls)[0].args[2] || ports["TRUST_API_PORT"] != (*calls)[0].env["TRUST_API_PORT"] {
		t.Fatalf("env up JSON: %v", got)
	}
	if _, err := runTrustCapture("env", "down", "--cwd", root, "--feature", "items", "--json"); ExitCode(err) != 2 {
		t.Fatalf("env down --json: %v", err)
	}
}

// T29: pr --json reports the URL.
func TestPRJSON(t *testing.T) {
	root := prProject(t)
	passingRun(t, root)
	useFakeGH(t)
	out, err := runPR(t, root, "--json")
	got := decodeJSON(t, out)
	if err != nil || got["schema"] != "dev-trust.pr/v1" || got["outcome"] != "passed" || got["url"] != "https://github.com/o/r/pull/7" || !strings.HasSuffix(got["evidence"].(string), "EVIDENCE.md") {
		t.Fatalf("pr JSON: %v %v", got, err)
	}
}

// T29: run --changed --json with nothing to run names the base and drivers.
func TestRunChangedJSONWithNothingToRun(t *testing.T) {
	root := scopedRunProject(t)
	writeProjectFile(t, root, "README.md", "docs\n")
	commitAll(t, root, "docs")
	out, err := runTrustCapture("run", "--cwd", root, "--feature", "ci", "--changed", "--json")
	got := decodeJSON(t, out)
	drivers, isList := got["drivers"].([]any)
	if err != nil || got["schema"] != "dev-trust.run/v1" || got["outcome"] != "skipped" || got["feature"] != "ci" || got["base"] != gitRun(t, root, "rev-parse", "HEAD~1") || !isList || len(drivers) != 0 {
		t.Fatalf("nothing to run: %v %v", got, err)
	}

	writeProjectFile(t, root, "src/alpha/a.txt", "changed\n")
	commitAll(t, root, "change alpha")
	out, err = runTrustCapture("run", "--cwd", root, "--feature", "ci", "--changed", "--json")
	got = decodeJSON(t, out)
	drivers, _ = got["drivers"].([]any)
	if err != nil || got["outcome"] != "passed" || got["passed"] != true || len(drivers) != 1 || drivers[0] != "alpha" {
		t.Fatalf("scoped run: %v %v", got, err)
	}
}
