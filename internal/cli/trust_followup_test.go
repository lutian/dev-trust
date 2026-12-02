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

// M1: check, run, verify and kit list with --json print one JSON object
// when they fail before their report, and keep their exit codes.
func TestTrustJSONCommandsPrintTheirFailureWhenTheyStopEarly(t *testing.T) {
	notGit := t.TempDir()
	noDrivers := newTrustGitRoot(t)
	enableTrust(t, noDrivers, "version: 1\nenabled: true\n")
	malformed := newTrustGitRoot(t)
	writeProjectFile(t, malformed, ".dev-trust/trust.yaml", "version: 1\nenabled: [\n")
	for name, tc := range map[string]struct {
		args   []string
		schema string
	}{
		"check outside git":    {[]string{"check", "--cwd", notGit, "--json"}, "dev-trust.check/v1"},
		"check bad config":     {[]string{"check", "--cwd", malformed, "--json"}, "dev-trust.check/v1"},
		"run without drivers":  {[]string{"run", "--cwd", noDrivers, "--feature", "ci", "--json"}, "dev-trust.run/v1"},
		"run --changed":        {[]string{"run", "--cwd", noDrivers, "--feature", "ci", "--changed", "--json"}, "dev-trust.run/v1"},
		"verify outside git":   {[]string{"verify", "--cwd", notGit, "--json"}, "dev-trust.delivery/v1"},
		"kit list outside git": {[]string{"kit", "list", "--cwd", notGit, "--json"}, "dev-trust.kits/v1"},
	} {
		t.Run(name, func(t *testing.T) {
			out, stderr, code := runDevTrustBinary(t, tc.args...)
			if code != 1 {
				t.Fatalf("exit code %d, want 1; stderr %q", code, stderr)
			}
			got := decodeJSON(t, out)
			if got["schema"] != tc.schema || got["outcome"] != "failed" || got["error"] == "" || got["error"] == nil {
				t.Fatalf("stdout = %v; want schema %s, outcome failed and the error", got, tc.schema)
			}
		})
	}
}

// M1: a check that reaches its report keeps printing only that report.
func TestTrustCheckJSONReportIsUnchangedWhenItBlocks(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	writeProjectFile(t, root, "web/a.ts", "const a = 1 // why\n")

	out, _, code := runDevTrustBinary(t, "check", "--cwd", root, "--json")

	got := decodeJSON(t, out)
	if code != 1 || got["outcome"] != "blocked" || got["error"] != nil {
		t.Fatalf("code %d, report %v; want the blocked report without an error field", code, got)
	}
}

// L1: the stop hook names the feature it already knows.
func TestTrustStopHookNamesTheKnownFeature(t *testing.T) {
	root := scopedDeliveryProject(t, "app/items.yaml")
	writeRun(t, root, time.Now(), trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: true, Artifacts: []string{"items.log"}, Cases: []trust.CaseResult{{Name: "S1: get item 1", Passed: true}}})

	decision := stopDecision(t, root)
	want := "'dev-trust evidence --cwd " + root + " --feature ci --spec <spec-file>"
	if !strings.Contains(decision["reason"], want) || strings.Contains(decision["reason"], "--feature <name>") {
		t.Fatalf("evidence reason = %q; want %q", decision["reason"], want)
	}
	verdict := decodeJSON(t, mustVerifyJSON(t, root))
	reasons, _ := verdict["reasons"].([]any)
	if len(reasons) == 0 || !strings.HasPrefix(reasons[0].(map[string]any)["next"].(string), "dev-trust evidence --cwd "+root+" --feature ci ") {
		t.Fatalf("verify reasons = %v; want next with --feature ci", reasons)
	}
}

func TestTrustStopHookNamesTheKnownFeatureForUncommittedChanges(t *testing.T) {
	root := scopedDeliveryProject(t, "app/items.yaml")
	dir := writeRun(t, root, time.Now(), trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: true, Artifacts: []string{"items.log"}, Cases: []trust.CaseResult{{Name: "S1: get item 1", Passed: true}}})
	markRunDirty(t, dir)
	writeProjectFile(t, root, "notes.txt", "draft\n")

	decision := stopDecision(t, root)

	want := "rerun 'dev-trust run --cwd " + root + " --feature ci --changed'"
	if !strings.Contains(decision["reason"], want) || strings.Contains(decision["reason"], "--feature <name>") {
		t.Fatalf("dirty reason = %q; want %q", decision["reason"], want)
	}
}

func markRunDirty(t *testing.T, dir string) {
	t.Helper()
	path := filepath.Join(dir, "report.json")
	var report map[string]any
	if err := json.Unmarshal([]byte(mustReadAbs(t, path)), &report); err != nil {
		t.Fatal(err)
	}
	report["dirty"] = true
	encoded, _ := json.Marshal(report)
	if err := os.WriteFile(path, encoded, 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustReadAbs(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func mustVerifyJSON(t *testing.T, root string) string {
	t.Helper()
	out, _ := runTrustCapture("verify", "--cwd", root, "--json")
	return out
}

// L1: pr on the base branch prints the full command to rerun.
func TestTrustPROnTheBaseBranchPrintsTheFullCommand(t *testing.T) {
	root := prProject(t)
	passingRun(t, root)
	useFakeGH(t)

	_, err := runPR(t, root, "--base", "feat")

	want := "'dev-trust pr --cwd " + root + " --feature ci --spec odd/tasks/items.md --risk \"Risk: none\" --base <branch>'"
	if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "...") {
		t.Fatalf("err = %v; want %s", err, want)
	}
}

// L2: init on an existing configuration names the commands to use instead.
func TestTrustInitOnAnExistingConfigNamesTheCommand(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: false\n")

	_, err := runTrustCapture("init", "--cwd", root)

	if err == nil || !strings.Contains(err.Error(), "already exists") || !strings.Contains(err.Error(), "'dev-trust on --cwd "+root+"'") {
		t.Fatalf("err = %v; want the on command", err)
	}
}

// L2: init on a project without configuration is unchanged.
func TestTrustInitWithoutConfigStillInitializes(t *testing.T) {
	root := newTrustGitRoot(t)

	out, err := runTrustCapture("init", "--cwd", root)

	if err != nil || !strings.Contains(out, "trust: initialized ") {
		t.Fatalf("init = %q, %v", out, err)
	}
}

// L2: evidence with a missing spec file names the rerun.
func TestTrustEvidenceWithAMissingSpecNamesTheRerun(t *testing.T) {
	root := evidenceProject(t)

	_, err := runTrustCapture("evidence", "--cwd", root, "--feature", "ci", "--spec", "odd/tasks/missing.md")

	want := "'dev-trust evidence --cwd " + root + " --feature ci --spec <spec-file>'"
	if err == nil || !strings.Contains(err.Error(), "read the spec file") || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v; want %s", err, want)
	}
}

// L2: a malformed guardrails baseline names the restore and the recheck.
func TestTrustCheckWithAMalformedBaselineNamesTheFix(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	writeProjectFile(t, root, ".dev-trust/guardrails-baseline.txt", "not a baseline line\n")

	_, err := runTrustCapture("check", "--cwd", root)

	if err == nil || !strings.Contains(err.Error(), "'git -C "+root+" checkout HEAD -- .dev-trust/guardrails-baseline.txt'") || !strings.Contains(err.Error(), "'dev-trust check --cwd "+root+"'") {
		t.Fatalf("err = %v; want the restore and recheck commands", err)
	}
}

// L2: kit save with an invalid stack name names the rerun.
func TestTrustKitSaveWithAnInvalidStackNamesTheRerun(t *testing.T) {
	useKitStore(t)
	root := angularProject(t)

	_, err := runKit(t, "save", "Angular!", "--cwd", root, "--driver", "add-name", "--detect", "angular.json", "--file", "e2e/**/*.ts")

	want := "'dev-trust kit save <stack> --cwd " + root + " --driver add-name --detect angular.json --file \"e2e/**/*.ts\"'"
	if err == nil || !strings.Contains(err.Error(), "lowercase letters") || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v; want %s", err, want)
	}
}

// L3: run --changed failures keep --changed (and --base-ref) in the rerun.
func TestTrustRunChangedFailuresKeepTheScopeInTheRerun(t *testing.T) {
	root := scopedRunProject(t)
	writeProjectFile(t, root, ".dev-trust/trust.yaml", strings.Replace(mustRead(t, root, ".dev-trust/trust.yaml"), "exit 0", "exit 1", 1))
	writeProjectFile(t, root, "src/alpha/a.txt", "changed\n")
	commitAll(t, root, "break alpha")
	base := gitRun(t, root, "rev-parse", "HEAD~1")

	_, err := runTrustCapture("run", "--cwd", root, "--feature", "ci", "--changed", "--base-ref", base)

	if err == nil || !strings.Contains(err.Error(), "--feature ci --changed --base-ref "+base+"'") {
		t.Fatalf("err = %v; want the rerun with --changed --base-ref", err)
	}
}

func TestTrustRunChangedWithoutTheEnvironmentKeepsTheScopeInTheRerun(t *testing.T) {
	root := newTrustEnvProject(t, "drivers:\n  - name: smoke\n    kind: command\n    run: [sh, -c, \"exit 0\"]\n")

	_, err := runTrustCapture("run", "--cwd", root, "--feature", "ci", "--changed")

	if err == nil || !strings.Contains(err.Error(), "'dev-trust run --cwd "+root+" --feature ci --changed'") {
		t.Fatalf("err = %v; want the rerun with --changed", err)
	}
}

// L3: env up config errors point to env up, not to check.
func TestTrustEnvUpConfigErrorNamesEnvUp(t *testing.T) {
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, ".dev-trust/trust.yaml", "version: 1\nenabled: [\n")

	_, err := runTrustCapture("env", "up", "--cwd", root, "--feature", "ci")

	if err == nil || !strings.Contains(err.Error(), "'dev-trust env up --cwd "+root+" --feature ci'") || strings.Contains(err.Error(), "dev-trust check") {
		t.Fatalf("err = %v; want the env up rerun", err)
	}
}

// L4: env up takes --json anywhere and names an unknown flag.
func TestTrustEnvUpAcceptsJSONAnywhereAndNamesAnUnknownFlag(t *testing.T) {
	calls := fakeCompose(t, "")
	root := newTrustEnvProject(t, "")

	out, err := runTrustCapture("env", "up", "--json", "--cwd", root, "--feature", "ci")
	if err != nil {
		t.Fatalf("env up --json first: %v\n%s", err, out)
	}
	if got := decodeJSON(t, out); got["outcome"] != "passed" || len(*calls) == 0 {
		t.Fatalf("env up --json = %v", got)
	}
	if _, err := runTrustCapture("env", "down", "--cwd", root, "--feature", "ci"); err != nil {
		t.Fatal(err)
	}

	_, err = runTrustCapture("env", "up", "--cwd", root, "--bogus", "--feature", "ci", "--json")
	if err == nil || !strings.Contains(err.Error(), "unknown flag --bogus") || trustOutcomeOf(err) != trust.OutcomeUsageError {
		t.Fatalf("err = %v; want the unknown flag named", err)
	}
}

// L4: env up --json as the last argument keeps working.
func TestTrustEnvUpJSONLastStillWorks(t *testing.T) {
	fakeCompose(t, "")
	root := newTrustEnvProject(t, "")

	out, err := runTrustCapture("env", "up", "--cwd", root, "--feature", "ci", "--json")

	if err != nil || decodeJSON(t, out)["outcome"] != "passed" {
		t.Fatalf("env up --json last = %q, %v", out, err)
	}
}

func trustOutcomeOf(err error) string { return errorOutcome(err) }
