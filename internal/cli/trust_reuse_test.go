package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lutian/dev-trust/internal/trust"
)

// reuseProject is scopedRunProject whose beta driver fails while the file
// at the returned path exists, so a test can make it fail without editing
// the committed configuration.
func reuseProject(t *testing.T) (string, string) {
	t.Helper()
	root := scopedRunProject(t)
	failFlag := filepath.Join(t.TempDir(), "fail")
	enableTrust(t, root, "version: 1\nenabled: true\nfeature_map: .dev-trust/feature-map.yaml\ndrivers:\n  - name: alpha\n    kind: command\n    run: [sh, -c, \"exit 0\"]\n  - name: beta\n    kind: command\n    run: [sh, -c, \"test ! -f "+failFlag+"\"]\n")
	commitAll(t, root, "beta can fail")
	return root, failFlag
}

func trustRunOK(t *testing.T, args ...string) string {
	t.Helper()
	out, err := runTrustCapture(append([]string{"run"}, args...)...)
	if err != nil {
		t.Fatalf("run %v: %v\n%s", args, err, out)
	}
	return out
}

func resultNamed(t *testing.T, report trustRunReport, name string) trust.DriverResult {
	t.Helper()
	for _, r := range report.Results {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("no result for %s in %+v", name, report.Results)
	return trust.DriverResult{}
}

// S1, S4: a commit that touches no driver's paths (a skill or a doc) reuses
// the earlier passing results instead of rerunning them, and the new run is
// one complete run of HEAD whose manifest matches its own artifacts.
func TestTrustRunReusesPassingDriversTheChangeDoesNotAffect(t *testing.T) {
	root, _ := reuseProject(t)
	writeProjectFile(t, root, "src/alpha/a.txt", "changed\n")
	first := commitAll(t, root, "change alpha")
	out := trustRunOK(t, "--cwd", root, "--feature", "ci")
	if !strings.Contains(out, "PASS alpha") || !strings.Contains(out, "PASS beta") {
		t.Fatalf("first run output:\n%s", out)
	}
	firstRun, firstDir, _ := latestTrustRun(root, "ci")

	writeProjectFile(t, root, ".claude/skills/flows/SKILL.md", "lesson\n")
	head := commitAll(t, root, "docs(skill): lesson")
	out = trustRunOK(t, "--cwd", root, "--feature", "ci", "--changed")
	want := "REUSED alpha (command) from " + shortCommit(first)
	if !strings.Contains(out, want) || strings.Contains(out, "PASS alpha") {
		t.Fatalf("second run output, want %q:\n%s", want, out)
	}
	report, dir, err := latestTrustRun(root, "ci")
	if err != nil || dir == firstDir {
		t.Fatalf("second run report: %v %q", err, dir)
	}
	if report.Commit != head || !report.Passed || report.Dirty {
		t.Fatalf("report commit %s passed %v dirty %v, want %s", report.Commit, report.Passed, report.Dirty, head)
	}
	alpha := resultNamed(t, report, "alpha")
	if !alpha.Passed || alpha.ReusedCommit != first || alpha.ReusedFrom != filepath.Base(firstDir) {
		t.Fatalf("reused result: %+v", alpha)
	}
	if len(alpha.Artifacts) == 0 {
		t.Fatalf("reused result has no artifacts: %+v", alpha)
	}
	for _, a := range alpha.Artifacts {
		if !strings.HasPrefix(a, dir+string(filepath.Separator)) {
			t.Fatalf("artifact %s is outside the new run %s", a, dir)
		}
		if _, err := os.Stat(a); err != nil {
			t.Fatalf("artifact %s: %v", a, err)
		}
	}
	if gaps := trustManifestGaps(report, dir, "rerun"); len(gaps) > 0 {
		t.Fatalf("manifest gaps: %v", gaps)
	}
	if len(report.Manifest.Artifacts) == 0 {
		t.Fatalf("manifest records no artifacts")
	}
	if firstRun.Commit != first {
		t.Fatalf("first run commit %s", firstRun.Commit)
	}
}

// S1: a driver the change affects since the earlier run runs again, while
// the unaffected one is reused.
func TestTrustRunRerunsOnlyTheDriversTheChangeAffects(t *testing.T) {
	root, _ := reuseProject(t)
	first := gitRun(t, root, "rev-parse", "HEAD")
	trustRunOK(t, "--cwd", root, "--feature", "ci")
	writeProjectFile(t, root, "src/alpha/a.txt", "changed\n")
	commitAll(t, root, "change alpha")
	out := trustRunOK(t, "--cwd", root, "--feature", "ci")
	if !strings.Contains(out, "PASS alpha") || !strings.Contains(out, "REUSED beta (command) from "+shortCommit(first)) {
		t.Fatalf("output:\n%s", out)
	}
}

// S2, S5: --fresh runs every driver; a newer failure is never hidden by an
// older pass, so the failed driver runs again even though nothing changed.
func TestTrustRunNeverReusesPastANewerFailure(t *testing.T) {
	root, failFlag := reuseProject(t)
	trustRunOK(t, "--cwd", root, "--feature", "ci")

	writeProjectFile(t, root, "README.md", "docs\n")
	commitAll(t, root, "docs")
	if err := os.WriteFile(failFlag, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runTrustCapture("run", "--cwd", root, "--feature", "ci", "--fresh")
	if err == nil || !strings.Contains(out, "PASS alpha") || !strings.Contains(out, "FAIL beta") || strings.Contains(out, "REUSED") {
		t.Fatalf("--fresh run: %v\n%s", err, out)
	}
	if err := os.Remove(failFlag); err != nil {
		t.Fatal(err)
	}
	out = trustRunOK(t, "--cwd", root, "--feature", "ci")
	if !strings.Contains(out, "PASS beta") || !strings.Contains(out, "REUSED alpha") {
		t.Fatalf("run after the failure:\n%s", out)
	}
}

// S3: a run of uncommitted changes proves no commit, so nothing is reused
// from it.
func TestTrustRunDoesNotReuseFromADirtyRun(t *testing.T) {
	root, _ := reuseProject(t)
	writeProjectFile(t, root, "notes.txt", "wip\n")
	trustRunOK(t, "--cwd", root, "--feature", "ci")
	commitAll(t, root, "notes")
	out := trustRunOK(t, "--cwd", root, "--feature", "ci")
	if strings.Contains(out, "REUSED") || !strings.Contains(out, "PASS alpha") || !strings.Contains(out, "PASS beta") {
		t.Fatalf("output:\n%s", out)
	}
}

// S3: a run whose artifacts changed afterwards is not reused.
func TestTrustRunDoesNotReuseAResultWhoseArtifactsChanged(t *testing.T) {
	root, _ := reuseProject(t)
	trustRunOK(t, "--cwd", root, "--feature", "ci")
	report, _, _ := latestTrustRun(root, "ci")
	beta := resultNamed(t, report, "beta")
	if len(beta.Artifacts) == 0 {
		t.Fatalf("beta has no artifacts")
	}
	if err := os.WriteFile(beta.Artifacts[0], []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, root, "README.md", "docs\n")
	commitAll(t, root, "docs")
	out := trustRunOK(t, "--cwd", root, "--feature", "ci")
	if strings.Contains(out, "REUSED") || !strings.Contains(out, "PASS beta") {
		t.Fatalf("output:\n%s", out)
	}
}

// S3: a run of a commit that is not in HEAD's history is not reused, even
// when the tree is identical (an amend rewrote the commit).
func TestTrustRunDoesNotReuseACommitOutsideHEADsHistory(t *testing.T) {
	root, _ := reuseProject(t)
	trustRunOK(t, "--cwd", root, "--feature", "ci")
	gitRun(t, root, "commit", "-q", "--amend", "--allow-empty", "-m", "reworded")
	out := trustRunOK(t, "--cwd", root, "--feature", "ci")
	if strings.Contains(out, "REUSED") || !strings.Contains(out, "PASS alpha") {
		t.Fatalf("output:\n%s", out)
	}
}

// S3: without a feature map the change cannot be measured, so every driver
// runs again.
func TestTrustRunDoesNotReuseWithoutAFeatureMap(t *testing.T) {
	root := newTrustGitRoot(t)
	// enableTrust would add a minimal feature map, so write the config here.
	writeProjectFile(t, root, ".dev-trust/trust.yaml", "version: 1\nenabled: true\ndrivers:\n  - name: alpha\n    kind: command\n    run: [sh, -c, \"exit 0\"]\n")
	commitAll(t, root, "init")
	trustRunOK(t, "--cwd", root, "--feature", "ci")
	writeProjectFile(t, root, "README.md", "docs\n")
	commitAll(t, root, "docs")
	out := trustRunOK(t, "--cwd", root, "--feature", "ci")
	if strings.Contains(out, "REUSED") || !strings.Contains(out, "PASS alpha") {
		t.Fatalf("output:\n%s", out)
	}
}

// S4: the evidence table says which result was reused and from where.
func TestTrustEvidenceMarksAReusedResult(t *testing.T) {
	run := trustRunReport{Results: []trust.DriverResult{
		{Name: "alpha", Kind: "command", Passed: true, Seconds: 1, ReusedFrom: "20261204T000000Z", ReusedCommit: "0123456789abcdef"},
		{Name: "beta", Kind: "command", Passed: true, Seconds: 2},
	}}
	out := renderTrustEvidence("ci", "abc", "spec.md", nil, run, "", nil, nil, "Risk: none")
	if !strings.Contains(out, "| alpha | command | PASS (reused from "+shortCommit("0123456789abcdef")+") |") || !strings.Contains(out, "| beta | command | PASS |") {
		t.Fatalf("evidence:\n%s", out)
	}
}

// S5, S6: --fresh is accepted and documented in the help.
func TestTrustHelpDocumentsFresh(t *testing.T) {
	if !strings.Contains(trustUsage, "[--fresh]") || !strings.Contains(trustHelp, "--fresh") {
		t.Fatalf("usage or help does not mention --fresh")
	}
}

// S7: a file no feature path covers (shared code, go.mod, a lockfile) can
// change any driver's behavior, so it makes every driver run again.
func TestTrustRunRerunsEveryDriverWhenAnUnmappedFileChanged(t *testing.T) {
	root, _ := reuseProject(t)
	trustRunOK(t, "--cwd", root, "--feature", "ci")
	writeProjectFile(t, root, "shared/config.txt", "bad\n")
	commitAll(t, root, "shared config")
	out := trustRunOK(t, "--cwd", root, "--feature", "ci")
	if strings.Contains(out, "REUSED") || !strings.Contains(out, "PASS alpha") || !strings.Contains(out, "PASS beta") {
		t.Fatalf("plain run output:\n%s", out)
	}
}

// S7: Markdown files (docs, specs, skills) and dev-trust's own bookkeeping
// files cannot change what a driver does, so they keep the reuse.
func TestTrustRunKeepsReuseForMarkdownAndBookkeepingFiles(t *testing.T) {
	root, _ := reuseProject(t)
	first := gitRun(t, root, "rev-parse", "HEAD")
	trustRunOK(t, "--cwd", root, "--feature", "ci")
	writeProjectFile(t, root, ".claude/skills/flows/SKILL.md", "lesson\n")
	writeProjectFile(t, root, "odd/tasks/x.md", "- S1 — x\n")
	writeProjectFile(t, root, trust.UnprovenSpecsRelPath, "version: 1\nspecs: []\n")
	commitAll(t, root, "docs and bookkeeping")
	out := trustRunOK(t, "--cwd", root, "--feature", "ci")
	if !strings.Contains(out, "REUSED alpha (command) from "+shortCommit(first)) || !strings.Contains(out, "REUSED beta (command) from "+shortCommit(first)) {
		t.Fatalf("output:\n%s", out)
	}
}

// S7: trust.yaml sections that do not change how drivers run (skill_evals,
// eval, guardrails) keep the reuse; the environment section does not.
func TestTrustRunReuseFollowsWhichTrustYAMLSectionChanged(t *testing.T) {
	root, failFlag := reuseProject(t)
	trustRunOK(t, "--cwd", root, "--feature", "ci")
	base := "version: 1\nenabled: true\nfeature_map: .dev-trust/feature-map.yaml\ndrivers:\n  - name: alpha\n    kind: command\n    run: [sh, -c, \"exit 0\"]\n  - name: beta\n    kind: command\n    run: [sh, -c, \"test ! -f " + failFlag + "\"]\n"
	writeProjectFile(t, root, trust.ConfigRelPath, base+"eval:\n  mode: off\n")
	commitAll(t, root, "eval settings")
	out := trustRunOK(t, "--cwd", root, "--feature", "ci")
	if !strings.Contains(out, "REUSED alpha") || !strings.Contains(out, "REUSED beta") {
		t.Fatalf("eval-only change output:\n%s", out)
	}
	evalOnly := gitRun(t, root, "rev-parse", "HEAD")
	writeProjectFile(t, root, trust.ConfigRelPath, base+"eval:\n  mode: off\nenvironment:\n  compose: compose.yaml\n")
	cfg, _, err := trust.LoadFor(root, "rerun")
	if err != nil {
		t.Fatal(err)
	}
	if affected := trustAffectedSince(root, cfg, evalOnly); affected != nil {
		t.Fatalf("an environment change must make every driver run, got affected %v", affected)
	}
}

// A newer run that proves no commit (dirty, or killed before it recorded a
// manifest) cannot hide an older reliable pass: its passes are skipped and
// the older pass is reused when the change since then does not affect it.
func TestTrustRunReusesPastANewerUnreliablePass(t *testing.T) {
	root, _ := reuseProject(t)
	first := gitRun(t, root, "rev-parse", "HEAD")
	trustRunOK(t, "--cwd", root, "--feature", "ci")
	writeProjectFile(t, root, "README.md", "wip\n")
	trustRunOK(t, "--cwd", root, "--feature", "ci")
	commitAll(t, root, "docs")
	out := trustRunOK(t, "--cwd", root, "--feature", "ci")
	if !strings.Contains(out, "REUSED alpha (command) from "+shortCommit(first)) || !strings.Contains(out, "REUSED beta (command) from "+shortCommit(first)) {
		t.Fatalf("output:\n%s", out)
	}
}

// A failure is information even in a run that proves no commit: it still
// hides an older pass, so the failed driver runs again.
func TestTrustRunNeverReusesPastANewerUnreliableFailure(t *testing.T) {
	root, failFlag := reuseProject(t)
	first := gitRun(t, root, "rev-parse", "HEAD")
	trustRunOK(t, "--cwd", root, "--feature", "ci")
	writeProjectFile(t, root, "README.md", "wip\n")
	if err := os.WriteFile(failFlag, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := runTrustCapture("run", "--cwd", root, "--feature", "ci", "--fresh"); err == nil {
		t.Fatalf("dirty run with beta failing passed:\n%s", out)
	}
	if err := os.Remove(failFlag); err != nil {
		t.Fatal(err)
	}
	commitAll(t, root, "docs")
	out := trustRunOK(t, "--cwd", root, "--feature", "ci")
	if !strings.Contains(out, "REUSED alpha (command) from "+shortCommit(first)) || !strings.Contains(out, "PASS beta") {
		t.Fatalf("output:\n%s", out)
	}
}

// A run killed mid-way (SIGKILL, a closed session) never reaches its final
// report, so the report it leaves after each driver already records the
// manifest of the drivers that finished; their passes stay reusable.
func TestTrustRunRecordsTheManifestOfFinishedDriversWhileRunning(t *testing.T) {
	root := scopedRunProject(t)
	state, err := trustStateDir(root)
	if err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(t.TempDir(), "report.json")
	enableTrust(t, root, "version: 1\nenabled: true\nfeature_map: .dev-trust/feature-map.yaml\ndrivers:\n  - name: alpha\n    kind: command\n    run: [sh, -c, \"exit 0\"]\n  - name: beta\n    kind: command\n    run: [sh, -c, \"cat "+filepath.Join(state, "runs", "ci")+"/*/report.json > "+snap+"\"]\n")
	commitAll(t, root, "beta snapshots the running report")
	trustRunOK(t, "--cwd", root, "--feature", "ci")
	_, dir, err := latestTrustRun(root, "ci")
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(snap)
	if err != nil {
		t.Fatal(err)
	}
	var running trustRunReport
	if err := json.Unmarshal(content, &running); err != nil {
		t.Fatalf("running report: %v\n%s", err, content)
	}
	if !running.Interrupted || len(running.Results) != 1 || running.Results[0].Name != "alpha" {
		t.Fatalf("running report: interrupted %v results %+v", running.Interrupted, running.Results)
	}
	if running.Manifest == nil || len(running.Manifest.Artifacts) == 0 {
		t.Fatalf("running report records no manifest of alpha's artifacts: %+v", running.Manifest)
	}
	if gaps := trustManifestGaps(running, dir, "rerun"); len(gaps) > 0 {
		t.Fatalf("manifest gaps: %v", gaps)
	}
}

// A driver's own flow file outside every feature path affects only that
// driver, as --changed already says; any other unmapped file (a subflow
// several flows include) still makes every driver run again.
func TestTrustRunReuseTreatsADriversFlowFileAsAffectingOnlyThatDriver(t *testing.T) {
	root := scopedRunProject(t)
	enableTrust(t, root, "version: 1\nenabled: true\nfeature_map: .dev-trust/feature-map.yaml\ndrivers:\n  - name: alpha\n    kind: command\n    run: [sh, -c, \"exit 0\"]\n  - name: items\n    kind: http\n    flow: e2e/items.yaml\n")
	writeProjectFile(t, root, "e2e/items.yaml", "steps: []\n")
	writeProjectFile(t, root, "e2e/shared.yaml", "steps: []\n")
	first := commitAll(t, root, "flows")
	cfg, _, err := trust.LoadFor(root, "rerun")
	if err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, root, "e2e/items.yaml", "steps: [x]\n")
	commitAll(t, root, "items flow")
	affected := trustAffectedSince(root, cfg, first)
	if affected == nil || !affected["items"] || affected["alpha"] {
		t.Fatalf("affected after the items flow changed: %v", affected)
	}
	writeProjectFile(t, root, "e2e/shared.yaml", "steps: [x]\n")
	commitAll(t, root, "shared subflow")
	if affected := trustAffectedSince(root, cfg, first); affected != nil {
		t.Fatalf("affected after a shared subflow changed: %v, want every driver", affected)
	}
}
