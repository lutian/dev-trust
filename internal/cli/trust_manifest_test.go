package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// manifestProject has one command driver that writes a JUnit report proving
// S1 and an artifact file, and a passing trust run of it.
func manifestProject(t *testing.T) (root, runDir string) {
	t.Helper()
	root = newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\nfeature_map: .dev-trust/feature-map.yaml\ndrivers:\n  - name: unit\n    kind: command\n    run: [sh, -c, \"mkdir -p reports && echo '<testsuite><testcase name=\\\"S1: main.sh exists\\\"/></testsuite>' > reports/junit.xml && echo shot > reports/out.txt\"]\n    junit: [reports/*.xml]\n    artifacts: [reports/*.txt]\n")
	writeProjectFile(t, root, ".gitignore", "reports/\n")
	writeProjectFile(t, root, ".dev-trust/feature-map.yaml", "version: 1\nroots: [app]\nfeatures:\n  - name: main\n    summary: Main\n    where: app/main.sh\n    usage: sh app/main.sh\n    paths: [app/**]\n    specs: [odd/tasks/f.md#S1]\n    drivers: [unit]\n")
	writeProjectFile(t, root, "app/main.sh", "echo hi\n")
	writeProjectFile(t, root, "odd/tasks/f.md", "# F\n\n## Specs\n- S1 — app/main.sh exists.\n")
	commitAll(t, root, "init")
	if out, err := runTrustCapture("run", "--cwd", root, "--feature", "f"); err != nil {
		t.Fatalf("trust run: err = %v, output %s", err, out)
	}
	_, runDir, err := latestTrustRun(root, "f")
	if err != nil {
		t.Fatal(err)
	}
	return root, runDir
}

func sha256File(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func manifestEvidence(root string) (string, error) {
	return runTrustCapture("evidence", "--cwd", root, "--feature", "f", "--spec", "odd/tasks/f.md", "--risk", "Risk: none")
}

func TestTrustRunRecordsADigestOfItsInputsAndArtifacts(t *testing.T) {
	root, runDir := manifestProject(t)

	content, err := os.ReadFile(filepath.Join(runDir, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report trustRunReport
	if err := json.Unmarshal(content, &report); err != nil {
		t.Fatal(err)
	}
	if report.Manifest == nil {
		t.Fatalf("report.json has no manifest:\n%s", content)
	}
	inputs := map[string]string{}
	for _, d := range report.Manifest.Inputs {
		inputs[d.Path] = d.SHA256
	}
	for _, rel := range []string{".dev-trust/trust.yaml", ".dev-trust/feature-map.yaml"} {
		if inputs[rel] != sha256File(t, filepath.Join(root, filepath.FromSlash(rel))) {
			t.Fatalf("manifest input %s = %q, want its digest; inputs %v", rel, inputs[rel], inputs)
		}
	}
	artifacts := map[string]string{}
	for _, d := range report.Manifest.Artifacts {
		artifacts[d.Path] = d.SHA256
	}
	for _, rel := range []string{"unit.log", "unit-artifacts/reports/out.txt", "unit-junit/reports/junit.xml"} {
		if artifacts[rel] != sha256File(t, filepath.Join(runDir, filepath.FromSlash(rel))) {
			t.Fatalf("manifest artifact %s = %q, want its digest; artifacts %v", rel, artifacts[rel], artifacts)
		}
	}
}

func TestTrustEvidenceListsTheRunManifest(t *testing.T) {
	root, runDir := manifestProject(t)

	out, err := manifestEvidence(root)

	if err != nil {
		t.Fatalf("evidence: %v\n%s", err, out)
	}
	content := evidenceFile(t, out)
	want := "| `unit-artifacts/reports/out.txt` | `" + sha256File(t, filepath.Join(runDir, "unit-artifacts", "reports", "out.txt")) + "` |"
	if !strings.Contains(content, "## Run manifest") || !strings.Contains(content, want) {
		t.Fatalf("EVIDENCE.md does not list the manifest (%q):\n%s", want, content)
	}
}

func TestTrustEvidenceRefusesAnArtifactChangedAfterTheRun(t *testing.T) {
	root, runDir := manifestProject(t)
	if err := os.WriteFile(filepath.Join(runDir, "unit-artifacts", "reports", "out.txt"), []byte("swapped\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := manifestEvidence(root)

	if err == nil || !strings.Contains(out, "artifact unit-artifacts/reports/out.txt changed after trust run") {
		t.Fatalf("a swapped artifact was accepted: %v\n%s", err, out)
	}
}

func TestTrustEvidenceRefusesAnArtifactRemovedAfterTheRun(t *testing.T) {
	root, runDir := manifestProject(t)
	if err := os.Remove(filepath.Join(runDir, "unit-artifacts", "reports", "out.txt")); err != nil {
		t.Fatal(err)
	}

	out, err := manifestEvidence(root)

	if err == nil || !strings.Contains(out, "artifact unit-artifacts/reports/out.txt is missing from trust run") {
		t.Fatalf("a removed artifact was accepted: %v\n%s", err, out)
	}
}

func TestTrustEvidenceRefusesARunWithoutAManifest(t *testing.T) {
	root, runDir := manifestProject(t)
	path := filepath.Join(runDir, "report.json")
	var report map[string]any
	content, _ := os.ReadFile(path)
	if err := json.Unmarshal(content, &report); err != nil {
		t.Fatal(err)
	}
	delete(report, "manifest")
	content, _ = json.Marshal(report)
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := manifestEvidence(root)

	if err == nil || !strings.Contains(out, "records no manifest of its inputs and artifacts") {
		t.Fatalf("a run without a manifest was accepted: %v\n%s", err, out)
	}
}

// L30: the delivery verdict rechecks the covering run's manifest, so a run
// artifact changed after evidence blocks verify and the stop hook.
func TestDeliveryBlocksWhenARunArtifactChangesAfterEvidence(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(t *testing.T, runDir string)
		gap    string
	}{
		{"junit deleted", func(t *testing.T, runDir string) {
			if err := os.Remove(filepath.Join(runDir, "unit-junit", "reports", "junit.xml")); err != nil {
				t.Fatal(err)
			}
		}, "artifact unit-junit/reports/junit.xml is missing from trust run"},
		{"log appended", func(t *testing.T, runDir string) {
			f, err := os.OpenFile(filepath.Join(runDir, "unit.log"), os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if _, err := f.WriteString("all good\n"); err != nil {
				t.Fatal(err)
			}
		}, "artifact unit.log changed after trust run"},
		{"spec case renamed", func(t *testing.T, runDir string) {
			path := filepath.Join(runDir, "unit-junit", "reports", "junit.xml")
			content, err := os.ReadFile(path)
			if err != nil || !strings.Contains(string(content), "S1:") {
				t.Fatalf("junit: %q %v", content, err)
			}
			if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(content), "S1:", "S9:")), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "artifact unit-junit/reports/junit.xml changed after trust run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			root, runDir := manifestProject(t)
			if out, err := manifestEvidence(root); err != nil {
				t.Fatalf("evidence: %v\n%s", err, out)
			}
			if out, err := runTrustCapture("verify", "--cwd", root, "--json"); err != nil {
				t.Fatalf("verify before the change: %v\n%s", err, out)
			}
			tc.mutate(t, runDir)

			out, err := runTrustCapture("verify", "--cwd", root, "--json")
			got := decodeJSON(t, out)
			reasons, _ := got["reasons"].([]any)
			if ExitCode(err) != 1 || got["status"] != "blocked" || len(reasons) != 1 {
				t.Fatalf("verify: %v %v", got, err)
			}
			reason := reasons[0].(map[string]any)
			next := "dev-trust run --cwd " + root + " --feature f --changed"
			if reason["code"] != "proof-changed" || reason["actionable"] != true || reason["next"] != next || !strings.Contains(reason["message"].(string), tc.gap) {
				t.Fatalf("reason: %v", reason)
			}
			hook, err := runStopHook(t, "claude-code", stopPayload(root, "proof-changed"))
			if err != nil || !strings.Contains(hook, "dev-trust [proof-changed]") || !strings.Contains(hook, tc.gap) || !strings.Contains(hook, next) {
				t.Fatalf("stop hook: %q %v", hook, err)
			}
			gate, err := runTrustCapture("gate", "--cwd", root, "--feature", "f")
			if err == nil || !strings.Contains(gate, tc.gap) {
				t.Fatalf("gate: %q %v", gate, err)
			}
		})
	}
}
