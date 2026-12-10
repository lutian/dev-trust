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

// lessonProject is evidenceProject on a feature branch, so runs from here on
// belong to the branch.
func lessonProject(t *testing.T) string {
	t.Helper()
	root := evidenceProject(t)
	gitRun(t, root, "checkout", "-q", "-b", "fix")
	writeProjectFile(t, root, "src/items.py", "def read(items, id):\n    return items[id]\n")
	commitAll(t, root, "read items")
	return root
}

func failingRun(t *testing.T, root string, environment bool) string {
	t.Helper()
	return writeRun(t, root, time.Now().Add(-time.Minute),
		trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: false, Detail: "step get item 1: status 500, want 200", Artifacts: []string{"items.log"}, Environment: environment},
		trust.DriverResult{Name: "web", Kind: trust.DriverPlaywright, Passed: true, Artifacts: []string{"web.log", "web-results/add/video.webm", "web-results/add/test-finished-1.png"}, Cases: []trust.CaseResult{{Name: "S2: adds a name at the end", Passed: true}}})
}

func fixTheBug(t *testing.T, root string) {
	t.Helper()
	writeProjectFile(t, root, "src/items.py", "def read(items, id):\n    return items.get(id)\n")
}

const lessonSkill = "---\nname: items-lessons\n---\nCheck that an item id exists before reading it.\n"

func learnTheLesson(t *testing.T, root string, withTest, withSkill bool) {
	t.Helper()
	if withTest {
		writeProjectFile(t, root, "tests/test_items.py", "def test_missing_item_returns_404():\n    assert True\n")
	}
	if withSkill {
		enableTrust(t, root, "version: 1\nenabled: true\nfeature_map: .dev-trust/feature-map.yaml\ndrivers:\n  - name: items\n    kind: http\n    flow: app/items.yaml\n  - name: web\n    kind: playwright\n    app: app\n    flow: app/e2e/add.spec.ts\nskill_evals:\n  - skill: skills/items-lessons\n    task: evals/items.md\n")
		writeProjectFile(t, root, "skills/items-lessons/SKILL.md", lessonSkill)
		writeProjectFile(t, root, "evals/items.md", "Read item 7, which does not exist.\n")
		encoded, _ := json.Marshal(trust.EvalRecord{Schema: "dev-trust.eval/v1", Skill: "items-lessons", ContentHash: trust.SkillContentHash([]byte(lessonSkill)), Status: trust.EvalPassed, Iterations: 1})
		writeProjectFile(t, root, ".dev-trust/evals/items-lessons.json", string(encoded))
	}
}

func TestTrustEvidenceRequiresALessonForABugFoundOnTheBranch(t *testing.T) {
	root := lessonProject(t)
	run := failingRun(t, root, false)
	fixTheBug(t, root)
	commitAll(t, root, "fix the item read")
	passingRun(t, root)

	out, err := runEvidence(t, root, "--risk", "Risk: none")

	if err == nil {
		t.Fatalf("evidence passed without a lesson:\n%s", out)
	}
	for _, want := range []string{
		"bug found by trust run " + baseName(run),
		"items failed: step get item 1: status 500, want 200",
		"add or change a test that reproduces it",
		"create or update a skill so it does not happen again",
		"'dev-trust eval --cwd " + root + " --skill <skill-folder> --task <task-file>'",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestTrustEvidenceNamesOnlyTheMissingPartOfALesson(t *testing.T) {
	root := lessonProject(t)
	failingRun(t, root, false)
	fixTheBug(t, root)
	learnTheLesson(t, root, true, false)
	commitAll(t, root, "fix with a regression test")
	passingRun(t, root)

	out, err := runEvidence(t, root, "--risk", "Risk: none")

	if err == nil || !strings.Contains(out, "create or update a skill") || strings.Contains(out, "add or change a test") {
		t.Fatalf("want only the skill part missing, err=%v:\n%s", err, out)
	}
}

func TestTrustEvidenceAcceptsABugWithARegressionTestAndAnEvaluatedSkill(t *testing.T) {
	root := lessonProject(t)
	failingRun(t, root, false)
	fixTheBug(t, root)
	learnTheLesson(t, root, true, true)
	commitAll(t, root, "fix, regression test and lesson")
	passingRun(t, root)

	out, err := runEvidence(t, root, "--risk", "Risk: none")

	if err != nil {
		t.Fatalf("evidence refused a learned bug: %v\n%s", err, out)
	}
	evidence := evidenceFile(t, out)
	for _, want := range []string{
		"## Bugs found and their lessons",
		"items failed: step get item 1: status 500, want 200",
		"test `tests/test_items.py`",
		"skill `skills/items-lessons/SKILL.md`",
	} {
		if !strings.Contains(evidence, want) {
			t.Fatalf("EVIDENCE.md lacks %q:\n%s", want, evidence)
		}
	}
}

func TestTrustEvidenceNeedsOnlyARerunAfterAnEnvironmentFailure(t *testing.T) {
	root := lessonProject(t)
	failingRun(t, root, true)
	passingRun(t, root)

	out, err := runEvidence(t, root, "--risk", "Risk: none")

	if err != nil {
		t.Fatalf("an environment failure demanded a lesson: %v\n%s", err, out)
	}
	if evidence := evidenceFile(t, out); !strings.Contains(evidence, "## Bugs found and their lessons\n\nNo trust run on this branch found a bug.") {
		t.Fatalf("EVIDENCE.md does not say no bug was found:\n%s", evidence)
	}
}

func TestTrustEvidenceIgnoresBugsFoundBeforeTheBranch(t *testing.T) {
	root := evidenceProject(t)
	failingRun(t, root, false)
	gitRun(t, root, "checkout", "-q", "-b", "fix")
	fixTheBug(t, root)
	commitAll(t, root, "unrelated change")
	passingRun(t, root)

	out, err := runEvidence(t, root, "--risk", "Risk: none")

	if err != nil {
		t.Fatalf("a failure from before the branch demanded a lesson: %v\n%s", err, out)
	}
}

func TestTrustDeliveryBlocksABugWithoutALesson(t *testing.T) {
	root := scopedDeliveryProject(t, "app/items.yaml")
	writeRun(t, root, time.Now().Add(-time.Minute), trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: false, Detail: "step get item 1: status 500, want 200", Artifacts: []string{"items.log"}})
	fixTheBug(t, root)
	commitAll(t, root, "fix the item read")
	writeRun(t, root, time.Now(), trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: true, Artifacts: []string{"items.log"}, Cases: []trust.CaseResult{{Name: "S1: get item 1 returns it", Passed: true}}})

	decision := stopDecision(t, root)

	if decision["decision"] != "block" || !strings.Contains(decision["reason"], "bug found by trust run") {
		t.Fatalf("decision = %v, want a block naming the bug", decision)
	}
}

func baseName(dir string) string {
	return dir[strings.LastIndex(dir, "/")+1:]
}

func TestTrustEvidenceCountsABugFoundBeforeTheFirstBranchCommit(t *testing.T) {
	root := evidenceProject(t)
	gitRun(t, root, "checkout", "-q", "-b", "fix")
	run := failingRun(t, root, false)
	report := filepath.Join(run, "report.json")
	content, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	var parsed trustRunReport
	if err := json.Unmarshal(content, &parsed); err != nil {
		t.Fatal(err)
	}
	parsed.Dirty = true // the branch's first change, not committed yet
	encoded, _ := json.Marshal(parsed)
	if err := os.WriteFile(report, encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	fixTheBug(t, root)
	commitAll(t, root, "fix the item read")
	passingRun(t, root)

	out, err := runEvidence(t, root, "--risk", "Risk: none")

	if err == nil || !strings.Contains(out, "bug found by trust run "+baseName(run)) {
		t.Fatalf("want the uncommitted-change bug to need a lesson, err=%v:\n%s", err, out)
	}
}

func moveRunsTo(t *testing.T, root, feature string) {
	t.Helper()
	state, err := trustStateDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(state, "runs", "ci"), filepath.Join(state, "runs", feature)); err != nil {
		t.Fatal(err)
	}
}

// A bug found under another feature name is not a lesson for the feature delivered.
func TestTrustEvidenceCountsABugRecordedUnderAnotherFeatureName(t *testing.T) {
	root := lessonProject(t)
	failingRun(t, root, false)
	moveRunsTo(t, root, "attempt1")
	fixTheBug(t, root)
	commitAll(t, root, "fix the item read")
	passingRun(t, root)
	out, err := runEvidence(t, root, "--risk", "Risk: none")
	if err == nil {
		t.Errorf("evidence passed with the bug under feature attempt1:\n%s", out)
	}
}

// Amending the failing commit erases the obligation.
func TestTrustEvidenceCountsABugWhoseCommitWasAmended(t *testing.T) {
	root := lessonProject(t)
	failingRun(t, root, false)
	fixTheBug(t, root)
	gitRun(t, root, "commit", "-q", "-a", "--amend", "-m", "read items")
	passingRun(t, root)
	out, err := runEvidence(t, root, "--risk", "Risk: none")
	if err == nil {
		t.Errorf("evidence passed after amending the failing commit:\n%s", out)
	}
}

// Stop hook: a bug in a feature other than the covering one is not checked.
func TestTrustDeliveryCountsABugRecordedUnderAnotherFeatureName(t *testing.T) {
	root := scopedDeliveryProject(t, "app/items.yaml")
	writeRun(t, root, time.Now().Add(-time.Minute), trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: false, Detail: "step get item 1: status 500, want 200", Artifacts: []string{"items.log"}})
	moveRunsTo(t, root, "attempt1")
	fixTheBug(t, root)
	commitAll(t, root, "fix the item read")
	writeRun(t, root, time.Now(), trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: true, Artifacts: []string{"items.log"}, Cases: []trust.CaseResult{{Name: "S1: get item 1 returns it", Passed: true}}})
	decision := stopDecision(t, root)
	if !strings.Contains(decision["reason"], "bug found by trust run") {
		t.Errorf("delivery reason does not name the bug: %v", decision)
	}
}

// bugOnAbandonedBranch fails a run on branch other, then starts branch fix
// from main: nothing in git links the new work to the failure.
func bugOnAbandonedBranch(t *testing.T) string {
	t.Helper()
	root := evidenceProject(t)
	main := gitRun(t, root, "rev-parse", "--abbrev-ref", "HEAD")
	gitRun(t, root, "checkout", "-q", "-b", "other")
	writeProjectFile(t, root, "src/items.py", "def read(items, id):\n    return items[id]\n")
	commitAll(t, root, "read items")
	failingRun(t, root, false)
	gitRun(t, root, "checkout", "-q", main)
	gitRun(t, root, "checkout", "-q", "-b", "fix")
	return root
}

func TestTrustEvidenceCountsAnUnlearnedBugOfAnAbandonedBranch(t *testing.T) {
	root := bugOnAbandonedBranch(t)
	fixTheBug(t, root)
	commitAll(t, root, "redo the work")
	passingRun(t, root)

	expectLessonNeeded(t, root, "work redone on a new branch from main")
}

func TestTrustEvidenceAcceptsTheLessonOfAnAbandonedBugOnTheNewBranch(t *testing.T) {
	root := bugOnAbandonedBranch(t)
	fixTheBug(t, root)
	learnTheLesson(t, root, true, true)
	commitAll(t, root, "redo the work with its lesson")
	passingRun(t, root)

	out, err := runEvidence(t, root, "--risk", "Risk: none")

	if err != nil {
		t.Fatalf("the lesson on the new branch was refused: %v\n%s", err, out)
	}
}

func TestTrustEvidenceIgnoresABugLearnedOnItsOwnBranch(t *testing.T) {
	root := bugOnAbandonedBranch(t)
	gitRun(t, root, "checkout", "-q", "other")
	learnTheLesson(t, root, true, true)
	commitAll(t, root, "lesson on the branch that found the bug")
	gitRun(t, root, "checkout", "-q", "fix")
	writeProjectFile(t, root, "src/other.py", "x = 1\n")
	commitAll(t, root, "unrelated work")
	passingRun(t, root)

	out, err := runEvidence(t, root, "--risk", "Risk: none")

	if err != nil {
		t.Fatalf("a bug learned on its own branch blocked another: %v\n%s", err, out)
	}
}

func bugOnBranchFix(t *testing.T) (string, string) {
	root := evidenceProject(t)
	main := strings.TrimSpace(gitRun(t, root, "rev-parse", "--abbrev-ref", "HEAD"))
	gitRun(t, root, "checkout", "-q", "-b", "fix")
	writeProjectFile(t, root, "src/items.py", "def read(items, id):\n    return items[id]\n")
	commitAll(t, root, "read items")
	failingRun(t, root, false)
	return root, main
}

func expectLessonNeeded(t *testing.T, root, what string) {
	t.Helper()
	out, err := runEvidence(t, root, "--risk", "Risk: none")
	if err == nil || !strings.Contains(out, "bug found by trust run") {
		t.Errorf("%s: want the bug to need a lesson, err=%v:\n%s", what, err, out)
	}
}

func TestTrustEvidenceCountsABugAfterASquash(t *testing.T) {
	root, main := bugOnBranchFix(t)
	fixTheBug(t, root)
	commitAll(t, root, "fix")
	gitRun(t, root, "reset", "-q", "--soft", main)
	commitAll(t, root, "squashed")
	passingRun(t, root)
	expectLessonNeeded(t, root, "reset --soft squash")
}

func TestTrustEvidenceCountsABugAfterARebase(t *testing.T) {
	root, main := bugOnBranchFix(t)
	gitRun(t, root, "checkout", "-q", main)
	writeProjectFile(t, root, "src/other.py", "x = 1\n")
	commitAll(t, root, "main moves")
	gitRun(t, root, "checkout", "-q", "fix")
	fixTheBug(t, root)
	commitAll(t, root, "fix")
	gitRun(t, root, "rebase", "-q", main)
	passingRun(t, root)
	expectLessonNeeded(t, root, "rebase onto updated main")
}

// main gained a test and an evaluated skill from someone else's work.
func TestTrustEvidenceDoesNotTakeALessonFromTheBase(t *testing.T) {
	root, main := bugOnBranchFix(t)
	gitRun(t, root, "checkout", "-q", main)
	learnTheLesson(t, root, true, true)
	commitAll(t, root, "main: other team's test and skill")
	gitRun(t, root, "checkout", "-q", "fix")
	fixTheBug(t, root)
	commitAll(t, root, "fix")
	gitRun(t, root, "rebase", "-q", main)
	passingRun(t, root)
	expectLessonNeeded(t, root, "rebase onto main that added a test and skill")
}

func TestTrustEvidenceCountsABugAfterANewBranch(t *testing.T) {
	root, _ := bugOnBranchFix(t)
	gitRun(t, root, "checkout", "-q", "-b", "fix-2")
	fixTheBug(t, root)
	commitAll(t, root, "fix")
	passingRun(t, root)
	expectLessonNeeded(t, root, "checkout -b fix-2")
}

func TestTrustEvidenceCountsABugAfterABranchRename(t *testing.T) {
	root, _ := bugOnBranchFix(t)
	gitRun(t, root, "branch", "-m", "fix-renamed")
	fixTheBug(t, root)
	commitAll(t, root, "fix")
	passingRun(t, root)
	expectLessonNeeded(t, root, "branch -m")
}

func TestTrustEvidenceCountsABugOnADetachedHead(t *testing.T) {
	root, _ := bugOnBranchFix(t)
	gitRun(t, root, "checkout", "-q", "--detach")
	fixTheBug(t, root)
	commitAll(t, root, "fix")
	passingRun(t, root)
	expectLessonNeeded(t, root, "detached HEAD")
}

func markInterrupted(t *testing.T, runDir string) {
	t.Helper()
	report := filepath.Join(runDir, "report.json")
	content, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	var parsed trustRunReport
	if err := json.Unmarshal(content, &parsed); err != nil {
		t.Fatal(err)
	}
	parsed.Interrupted = true
	encoded, _ := json.Marshal(parsed)
	if err := os.WriteFile(report, encoded, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestTrustEvidenceCountsAFailureThatFinishedBeforeAnInterrupt(t *testing.T) {
	root := lessonProject(t)
	run := writeRun(t, root, time.Now().Add(-time.Minute),
		trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: false, Detail: "step get item 1: status 500, want 200", Artifacts: []string{"items.log"}},
		trust.DriverResult{Name: "web", Kind: trust.DriverPlaywright, Passed: false, Detail: "context canceled", Interrupted: true})
	markInterrupted(t, run)
	fixTheBug(t, root)
	commitAll(t, root, "fix the item read")
	passingRun(t, root)

	expectLessonNeeded(t, root, "a failure before Ctrl-C")
}

func TestTrustEvidenceIgnoresTheDriverAnInterruptCut(t *testing.T) {
	root := lessonProject(t)
	run := writeRun(t, root, time.Now().Add(-time.Minute),
		trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: true, Artifacts: []string{"items.log"}},
		trust.DriverResult{Name: "web", Kind: trust.DriverPlaywright, Passed: false, Detail: "context canceled", Interrupted: true})
	markInterrupted(t, run)
	passingRun(t, root)

	out, err := runEvidence(t, root, "--risk", "Risk: none")

	if err != nil {
		t.Fatalf("the driver Ctrl-C cut demanded a lesson: %v\n%s", err, out)
	}
}

func TestTrustEvidenceCountsABugAfterANewBranchAndAnAmend(t *testing.T) {
	root, _ := bugOnBranchFix(t)
	gitRun(t, root, "checkout", "-q", "-b", "fix-2")
	fixTheBug(t, root)
	gitRun(t, root, "commit", "-q", "-a", "--amend", "-m", "read items")
	passingRun(t, root)
	expectLessonNeeded(t, root, "checkout -b fix-2 then amend")
}

func TestTrustRunRecordsEachFinishedDriverWhileItRuns(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\ndrivers:\n  - name: alpha\n    kind: command\n    run: [sh, -c, \"exit 1\"]\n  - name: snapshot\n    kind: command\n    run: [sh, -c, \"cp \\\"$(ls -d .git/dev-trust/runs/ci/*/ | tail -1)report.json\\\" snapshot.json\"]\n")
	writeProjectFile(t, root, ".gitignore", "snapshot.json\n")
	commitAll(t, root, "init")

	_, _ = runTrustCapture("run", "--cwd", root, "--feature", "ci")

	content, err := os.ReadFile(filepath.Join(root, "snapshot.json"))
	if err != nil {
		t.Fatalf("no report while the run was going: %v", err)
	}
	var mid trustRunReport
	if err := json.Unmarshal(content, &mid); err != nil {
		t.Fatal(err)
	}
	if mid.Passed || !mid.Interrupted || len(mid.Results) != 1 || mid.Results[0].Name != "alpha" || mid.Results[0].Passed {
		t.Fatalf("report while running = %+v, want unfinished (not passed, interrupted) with alpha's failure", mid)
	}
	final := latestRunReport(t, root, "ci")
	if final.Interrupted || len(final.Results) != 2 {
		t.Fatalf("final report = %+v, want both drivers and not interrupted", final)
	}
}

func TestTrustEvidenceIgnoresALearnedBugThatWasSquashMerged(t *testing.T) {
	root, main := bugOnBranchFix(t)
	fixTheBug(t, root)
	learnTheLesson(t, root, true, true)
	commitAll(t, root, "fix and learn")
	passingRun(t, root)
	gitRun(t, root, "checkout", "-q", main)
	gitRun(t, root, "merge", "-q", "--squash", "fix")
	commitAll(t, root, "squash fix")
	gitRun(t, root, "branch", "-q", "-D", "fix")
	gitRun(t, root, "checkout", "-q", "-b", "b3")
	writeProjectFile(t, root, "src/other.py", "x = 1\n")
	commitAll(t, root, "unrelated")
	passingRun(t, root)
	out, err := runEvidence(t, root, "--risk", "Risk: none")
	if strings.Contains(out, "bug found by trust run") {
		t.Errorf("learned, squash-merged bug blocks unrelated later branch: err=%v\n%s", err, out)
	}
}

func TestTrustEvidenceRefusesAnOldLessonWithANewCommitDate(t *testing.T) {
	root := evidenceProject(t)
	main := strings.TrimSpace(gitRun(t, root, "rev-parse", "--abbrev-ref", "HEAD"))
	gitRun(t, root, "checkout", "-q", "-b", "fix-2")
	learnTheLesson(t, root, true, true)
	t.Setenv("GIT_COMMITTER_DATE", "2020-01-01T00:00:00Z")
	t.Setenv("GIT_AUTHOR_DATE", "2020-01-01T00:00:00Z")
	commitAll(t, root, "old lesson, before the bug")
	t.Setenv("GIT_COMMITTER_DATE", "")
	t.Setenv("GIT_AUTHOR_DATE", "")
	gitRun(t, root, "checkout", "-q", "-b", "fix", main)
	writeProjectFile(t, root, "src/items.py", "def read(items, id):\n    return items[id]\n")
	commitAll(t, root, "read items")
	failingRun(t, root, false)
	gitRun(t, root, "checkout", "-q", "fix-2")
	gitRun(t, root, "commit", "-q", "--amend", "--no-edit")
	writeProjectFile(t, root, "src/items.py", "def read(items, id):\n    return items[id]\n")
	fixTheBug(t, root)
	commitAll(t, root, "read items")
	passingRun(t, root)
	expectLessonNeeded(t, root, "old lesson re-dated by amend")
}

func timedOutRun(t *testing.T, root string) string {
	t.Helper()
	return writeRun(t, root, time.Now().Add(-time.Minute),
		trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: false, Detail: "timed out after 20m0s: signal: killed", Artifacts: []string{"items.log"}, TimedOut: true},
		trust.DriverResult{Name: "web", Kind: trust.DriverPlaywright, Passed: true, Artifacts: []string{"web.log", "web-results/add/video.webm", "web-results/add/test-finished-1.png"}, Cases: []trust.CaseResult{{Name: "S2: adds a name at the end", Passed: true}}})
}

func TestTrustEvidenceNeedsOnlyARerunAfterATimeoutWithNoCodeChange(t *testing.T) {
	root := lessonProject(t)
	timedOutRun(t, root)
	writeProjectFile(t, root, "notes/host.md", "Stop idle daemons before a long run.\n")
	commitAll(t, root, "note the slow host")
	passingRun(t, root)

	out, err := runEvidence(t, root, "--risk", "Risk: none")

	if err != nil {
		t.Fatalf("a timeout the unchanged code passed on rerun demanded a lesson: %v\n%s", err, out)
	}
	if evidence := evidenceFile(t, out); !strings.Contains(evidence, "No trust run on this branch found a bug.") {
		t.Fatalf("EVIDENCE.md does not say no bug was found:\n%s", evidence)
	}
}

func TestTrustEvidenceNeedsOnlyARerunAfterATimeoutTheSameCommitPasses(t *testing.T) {
	root := lessonProject(t)
	timedOutRun(t, root)
	passingRun(t, root)

	if out, err := runEvidence(t, root, "--risk", "Risk: none"); err != nil {
		t.Fatalf("a timeout the same commit passed on rerun demanded a lesson: %v\n%s", err, out)
	}
}

func TestTrustEvidenceNeedsOnlyARerunAfterAFailureTheSameCommitPasses(t *testing.T) {
	root := lessonProject(t)
	failingRun(t, root, false)
	passingRun(t, root)

	out, err := runEvidence(t, root, "--risk", "Risk: none")

	if err != nil {
		t.Fatalf("a failure the same commit passed on rerun demanded a lesson: %v\n%s", err, out)
	}
	if evidence := evidenceFile(t, out); !strings.Contains(evidence, "No trust run on this branch found a bug.") {
		t.Fatalf("EVIDENCE.md does not say no bug was found:\n%s", evidence)
	}
}

func TestTrustEvidenceNeedsOnlyARerunAfterAFailureTheSameCommitRepeatsThenPasses(t *testing.T) {
	root := lessonProject(t)
	failingRun(t, root, false)
	writeRun(t, root, time.Now().Add(-30*time.Second),
		trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: false, Detail: "step get item 1: status 500, want 200", Artifacts: []string{"items.log"}})
	passingRun(t, root)

	if out, err := runEvidence(t, root, "--risk", "Risk: none"); err != nil {
		t.Fatalf("a failure the same commit passed on a later rerun demanded a lesson: %v\n%s", err, out)
	}
}

func TestTrustEvidenceRequiresALessonForAFailureThatPassesOnlyAfterACodeChange(t *testing.T) {
	root := lessonProject(t)
	run := failingRun(t, root, false)
	writeRun(t, root, time.Now().Add(-30*time.Second),
		trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: false, Detail: "step get item 1: status 500, want 200", Artifacts: []string{"items.log"}})
	fixTheBug(t, root)
	commitAll(t, root, "fix the item read")
	passingRun(t, root)

	out, err := runEvidence(t, root, "--risk", "Risk: none")

	if err == nil {
		t.Fatalf("a failure fixed in code passed without a lesson:\n%s", out)
	}
	if want := "bug found by trust run " + baseName(run); !strings.Contains(out, want) {
		t.Fatalf("output lacks %q:\n%s", want, out)
	}
}

func TestTrustEvidenceRequiresALessonForATimeoutFixedInCode(t *testing.T) {
	root := lessonProject(t)
	run := timedOutRun(t, root)
	fixTheBug(t, root)
	commitAll(t, root, "fix the slow item read")
	passingRun(t, root)

	out, err := runEvidence(t, root, "--risk", "Risk: none")

	if err == nil {
		t.Fatalf("a timeout fixed in code passed without a lesson:\n%s", out)
	}
	if want := "bug found by trust run " + baseName(run); !strings.Contains(out, want) {
		t.Fatalf("output lacks %q:\n%s", want, out)
	}
}

func TestTrustEvidenceReadsATimeoutFromAReportWrittenBeforeTimedOut(t *testing.T) {
	root := lessonProject(t)
	writeRun(t, root, time.Now().Add(-time.Minute),
		trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: false, Detail: "timed out after 20m0s: signal: killed", Artifacts: []string{"items.log"}})
	writeProjectFile(t, root, "notes/host.md", "Stop idle daemons before a long run.\n")
	commitAll(t, root, "note the slow host")
	passingRun(t, root)

	if out, err := runEvidence(t, root, "--risk", "Risk: none"); err != nil {
		t.Fatalf("an old-format timeout the unchanged code passed on rerun demanded a lesson: %v\n%s", err, out)
	}
}
