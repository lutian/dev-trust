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

// writeFeatureRun stores a run of feature as trust run does, tested at commit.
func writeFeatureRun(t *testing.T, root, feature, commit string, at time.Time, results ...trust.DriverResult) string {
	t.Helper()
	state, err := trustStateDir(root)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(state, "runs", feature, at.UTC().Format(trustRunTimeLayout))
	passed := true
	for i, r := range results {
		passed = passed && r.Passed
		artifacts := make([]string, len(r.Artifacts))
		for j, a := range r.Artifacts {
			full := filepath.Join(dir, a)
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, trustMediaFixture(t, full), 0o644); err != nil {
				t.Fatal(err)
			}
			artifacts[j] = full
		}
		results[i].Artifacts = artifacts
	}
	encoded, _ := json.Marshal(trustRunReport{Manifest: &trustRunManifest{Inputs: []trustFileDigest{}, Artifacts: trustArtifactDigests(dir, results)}, Schema: "dev-trust.run/v1", Feature: feature, Commit: commit, Passed: passed, Artifacts: dir, Results: results})
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "report.json"), encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func itemsResult(passed bool) trust.DriverResult {
	return trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: passed, Artifacts: []string{"items.log"}, Cases: []trust.CaseResult{{Name: "S1: get item 1 returns it", Passed: passed}}}
}

func webResult() trust.DriverResult {
	return trust.DriverResult{Name: "web", Kind: trust.DriverPlaywright, Passed: true, Artifacts: []string{"web.log", "web-results/add/video.webm", "web-results/add/test-finished-1.png"}, Cases: []trust.CaseResult{{Name: "S2: adds a name at the end", Passed: true}}}
}

// filesIn lists the files under dir, relative to it.
func filesIn(t *testing.T, dir string) []string {
	t.Helper()
	var files []string
	_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			rel, _ := filepath.Rel(dir, path)
			files = append(files, rel)
		}
		return nil
	})
	return files
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// S1: superseded runs keep only their reports; the newest run and the run a driver is still reused from stay whole.
func TestPruneKeepsTheNewestRunAndEveryRunADriverIsStillReusedFrom(t *testing.T) {
	root := prProject(t)
	head := gitRun(t, root, "rev-parse", "HEAD")
	now := time.Now()
	failed := writeFeatureRun(t, root, "ci", head, now.Add(-3*time.Hour), itemsResult(false))
	superseded := writeFeatureRun(t, root, "ci", head, now.Add(-2*time.Hour), itemsResult(true))
	webOnly := writeFeatureRun(t, root, "ci", head, now.Add(-time.Hour), webResult())
	newest := writeFeatureRun(t, root, "ci", head, now, itemsResult(true))

	out, err := runTrustCapture("prune", "--cwd", root, "--feature", "ci")
	if err != nil {
		t.Fatalf("err = %v, output %s", err, out)
	}

	for _, dir := range []string{failed, superseded} {
		if got := filesIn(t, dir); len(got) != 1 || got[0] != "report.json" {
			t.Fatalf("%s holds %q, want only report.json", filepath.Base(dir), got)
		}
	}
	if got := filesIn(t, webOnly); len(got) != 4 {
		t.Fatalf("the run web is reused from holds %q, want its report and 3 artifacts", got)
	}
	if got := filesIn(t, newest); len(got) != 2 {
		t.Fatalf("the newest run holds %q, want its report and artifact", got)
	}
	if !strings.Contains(out, "2 runs of ci") {
		t.Fatalf("output = %s, want the 2 pruned runs counted", out)
	}
}

// S1: after pr, the older runs keep only their reports and the evidence still builds from what is left.
func TestRunTrustPRPrunesTheFeaturesOlderRunsAndTheEvidenceStillBuilds(t *testing.T) {
	root := prProject(t)
	head := gitRun(t, root, "rev-parse", "HEAD")
	old := writeFeatureRun(t, root, "ci", head, time.Now().Add(-time.Hour), itemsResult(true), webResult())
	passingRun(t, root)
	useFakeGH(t)

	out, err := runPR(t, root)
	if err != nil {
		t.Fatalf("err = %v, output %s", err, out)
	}

	if got := filesIn(t, old); len(got) != 1 {
		t.Fatalf("the older run holds %q, want only its report", got)
	}
	if !strings.Contains(out, "trust prune: freed") {
		t.Fatalf("output = %s, want the freed space", out)
	}
	if out, err := runTrustCapture("evidence", "--cwd", root, "--feature", "ci", "--spec", "odd/tasks/items.md", "--risk", "Risk: none"); err != nil {
		t.Fatalf("evidence after pruning: %v, output %s", err, out)
	}
}

// S1: only the newest evidence folder of the feature stays.
func TestRunTrustPRKeepsOnlyTheNewestEvidenceFolder(t *testing.T) {
	root := prProject(t)
	passingRun(t, root)
	useFakeGH(t)
	if out, err := runTrustCapture("evidence", "--cwd", root, "--feature", "ci", "--spec", "odd/tasks/items.md", "--risk", "Risk: none"); err != nil {
		t.Fatalf("evidence: %v, output %s", err, out)
	}
	time.Sleep(10 * time.Millisecond)

	if out, err := runPR(t, root); err != nil {
		t.Fatalf("err = %v, output %s", err, out)
	}

	state, _ := trustStateDir(root)
	entries, err := os.ReadDir(filepath.Join(state, "evidence", "ci"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("evidence folders = %v (%v), want only the one pr published", entries, err)
	}
}

// S2: features the base branch already contains lose their runs and evidence; a feature not merged keeps them.
func TestRunTrustPRRemovesTheRunsOfFeaturesTheBaseBranchAlreadyContains(t *testing.T) {
	root := prProject(t)
	passingRun(t, root)
	mainCommit := gitRun(t, root, "rev-parse", "origin/main")
	head := gitRun(t, root, "rev-parse", "HEAD")
	delivered := writeFeatureRun(t, root, "delivered", mainCommit, time.Now().Add(-time.Hour), itemsResult(true))
	state, _ := trustStateDir(root)
	deliveredEvidence := filepath.Join(state, "evidence", "delivered", "20261201T000000.000000000Z")
	if err := os.MkdirAll(deliveredEvidence, 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, root, "checkout", "-q", "-b", "other", "main")
	writeProjectFile(t, root, "app/other.txt", "other\n")
	commitAll(t, root, "feat: other")
	open := writeFeatureRun(t, root, "open", gitRun(t, root, "rev-parse", "HEAD"), time.Now().Add(-time.Hour), itemsResult(true))
	gitRun(t, root, "checkout", "-q", "feat")
	if gitRun(t, root, "rev-parse", "HEAD") != head {
		t.Fatal("back on feat")
	}
	useFakeGH(t)

	out, err := runPR(t, root)
	if err != nil {
		t.Fatalf("err = %v, output %s", err, out)
	}

	if exists(filepath.Dir(delivered)) || exists(filepath.Dir(deliveredEvidence)) {
		t.Fatalf("the delivered feature's runs or evidence are still there")
	}
	if got := filesIn(t, open); len(got) != 2 {
		t.Fatalf("the open feature's run holds %q, want it untouched", got)
	}
	if !strings.Contains(out, "1 delivered feature") {
		t.Fatalf("output = %s, want the delivered feature counted", out)
	}
}

// S3: prune runs on demand with the same rules and reports what it freed.
func TestRunTrustPruneDoesTheSameOnDemand(t *testing.T) {
	root := prProject(t)
	head := gitRun(t, root, "rev-parse", "HEAD")
	old := writeFeatureRun(t, root, "ci", head, time.Now().Add(-time.Hour), itemsResult(true))
	newest := writeFeatureRun(t, root, "ci", head, time.Now(), itemsResult(true))

	out, err := runTrustCapture("prune", "--cwd", root, "--feature", "ci")
	if err != nil {
		t.Fatalf("err = %v, output %s", err, out)
	}

	if got := filesIn(t, old); len(got) != 1 {
		t.Fatalf("old run holds %q, want only its report", got)
	}
	if got := filesIn(t, newest); len(got) != 2 {
		t.Fatalf("newest run holds %q", got)
	}
	if !strings.Contains(out, "trust prune: freed") || !strings.Contains(out, "1 run of ci") {
		t.Fatalf("output = %s", out)
	}
	if _, err := runTrustCapture("prune", "--cwd", root); err == nil {
		t.Fatal("prune without --feature must fail with the usage")
	}
}

// S3: a pruning error never fails pr.
func TestRunTrustPRStillSucceedsWhenPruningFails(t *testing.T) {
	root := prProject(t)
	passingRun(t, root)
	useFakeGH(t)
	previous := trustPruneRuns
	trustPruneRuns = func(string, string, string) (trustPruned, error) { return trustPruned{}, os.ErrPermission }
	t.Cleanup(func() { trustPruneRuns = previous })

	out, err := runPR(t, root)
	if err != nil {
		t.Fatalf("err = %v, output %s", err, out)
	}
	if !strings.Contains(out, "trust prune: could not prune") || !strings.Contains(out, "dev-trust prune --cwd") {
		t.Fatalf("output = %s, want the error and the command to rerun", out)
	}
}
