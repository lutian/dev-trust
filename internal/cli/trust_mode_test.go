package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunTrustInitDetectsTheProjectMode(t *testing.T) {
	for _, tc := range []struct {
		name string
		code bool
		want string
	}{
		{"existing code is legacy", true, "mode: legacy"},
		{"no code yet is new", false, "mode: new"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := newTrustGitRoot(t)
			writeProjectFile(t, root, "README.md", "readme\n")
			if tc.code {
				writeProjectFile(t, root, "src/app.ts", "export const a = 1\n")
			}
			commitAll(t, root, "start")
			out, err := runTrustCapture("init", "--cwd", root)
			if err != nil {
				t.Fatalf("init: %v\n%s", err, out)
			}
			content, err := os.ReadFile(filepath.Join(root, ".dev-trust", "trust.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(content), tc.want+"\n") || !strings.Contains(out, tc.want) {
				t.Fatalf("config %q, output %q, want %s", content, out, tc.want)
			}
		})
	}
}

// legacyProject has code committed before trust was adopted.
func legacyProject(t *testing.T, trustBody string) string {
	t.Helper()
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "src/old.ts", "export const a = 1\n")
	commitAll(t, root, "existing code")
	enableTrust(t, root, trustBody)
	ensureArchitecture(t, root)
	commitAll(t, root, "adopt trust")
	return root
}

func TestRunTrustCheckLegacyKeepsTheOpinionatedRulesOff(t *testing.T) {
	root := legacyProject(t, "version: 1\nenabled: true\nmode: legacy\n")
	writeProjectFile(t, root, "src/new.tsx", "import { useEffect } from 'react'\nexport function A() { useEffect(() => {}, []); return null }\n")
	out, err := runTrustCapture("check", "--cwd", root)
	if err != nil || strings.Contains(out, "react-no-use-effect") {
		t.Fatalf("legacy check: %v\n%s", err, out)
	}
}

func TestRunTrustCheckLegacyEnforcesEnabledRules(t *testing.T) {
	root := legacyProject(t, "version: 1\nenabled: true\nmode: legacy\nguardrails:\n  enable: [react-no-use-effect]\n")
	writeProjectFile(t, root, "src/new.tsx", "import { useEffect } from 'react'\nexport function A() { useEffect(() => {}, []); return null }\n")
	out, err := runTrustCapture("check", "--cwd", root)
	if err == nil || !strings.Contains(out, "react-no-use-effect") {
		t.Fatalf("enabled rule not enforced: %v\n%s", err, out)
	}
}

func TestRunTrustCheckRefusesLegacyForAProjectThatStartedWithTrust(t *testing.T) {
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "README.md", "readme\n")
	commitAll(t, root, "empty start")
	enableTrust(t, root, "version: 1\nenabled: true\nmode: new\n")
	commitAll(t, root, "adopt trust")
	writeProjectFile(t, root, "src/app.ts", "export const a = 1\n")
	commitAll(t, root, "first code")
	enableTrust(t, root, "version: 1\nenabled: true\nmode: legacy\n")
	out, err := runTrustCapture("check", "--cwd", root)
	if err == nil || !strings.Contains(out, "project-mode") || !strings.Contains(out, "mode: new") {
		t.Fatalf("legacy accepted for a new project: %v\n%s", err, out)
	}
}

func TestRunTrustCheckUnsetModeKeepsEveryRule(t *testing.T) {
	root := legacyProject(t, "version: 1\nenabled: true\n")
	writeProjectFile(t, root, "src/new.tsx", "import { useEffect } from 'react'\nexport function A() { useEffect(() => {}, []); return null }\n")
	out, err := runTrustCapture("check", "--cwd", root)
	if err == nil || !strings.Contains(out, "react-no-use-effect") {
		t.Fatalf("unset mode must keep the current rules: %v\n%s", err, out)
	}
}

func TestRunTrustStatusPrintsTheMode(t *testing.T) {
	root := legacyProject(t, "version: 1\nenabled: true\nmode: legacy\n")
	out, err := runTrustCapture("status", "--cwd", root)
	if err != nil || !strings.Contains(out, "mode legacy") {
		t.Fatalf("status: %v\n%s", err, out)
	}
}

func TestRunTrustCheckReportsTheNewProjectProfile(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\nmode: new\n")
	writeProjectFile(t, root, "src/utils/format.ts", "export const f = 1\n")
	out, err := runTrustCapture("check", "--cwd", root)
	if err == nil || !strings.Contains(out, "generic-folder") || !strings.Contains(out, "feature-roots-required") {
		t.Fatalf("new profile not enforced: %v\n%s", err, out)
	}
}

func TestRunTrustCheckReportsLegacyArchitecture(t *testing.T) {
	root := legacyProject(t, "version: 1\nenabled: true\nmode: legacy\n")
	writeProjectFile(t, root, "scripts/new.ts", "export const a = 1\n")
	out, err := runTrustCapture("check", "--cwd", root)
	if err == nil || !strings.Contains(out, "architecture-violation") {
		t.Fatalf("architecture not enforced: %v\n%s", err, out)
	}
}

func TestRunTrustCheckRequiresTheLegacyArchitectureMap(t *testing.T) {
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "src/old.ts", "export const a = 1\n")
	commitAll(t, root, "existing code")
	enableTrust(t, root, "version: 1\nenabled: true\nmode: legacy\n")
	commitAll(t, root, "adopt trust")
	out, err := runTrustCapture("check", "--cwd", root)
	if err == nil || !strings.Contains(out, "architecture-missing") {
		t.Fatalf("missing map accepted: %v\n%s", err, out)
	}
}

func TestRunTrustCheckBlocksAWidenedArchitecture(t *testing.T) {
	root := legacyProject(t, "version: 1\nenabled: true\nmode: legacy\n")
	writeProjectFile(t, root, ".dev-trust/architecture.yaml", "version: 1\ntop_level: [web, src, app, scripts]\nlayers:\n  - name: app\n    paths: [web, src, app]\n")
	out, err := runTrustCapture("check", "--cwd", root)
	if err == nil || !strings.Contains(out, "guardrails-weakened") || !strings.Contains(out, "scripts") {
		t.Fatalf("widened map accepted: %v\n%s", err, out)
	}
}

func TestRunTrustCheckLegacyFailsClosedOnShallowHistory(t *testing.T) {
	origin := legacyProject(t, "version: 1\nenabled: true\nmode: legacy\n")
	writeProjectFile(t, origin, "src/more.ts", "export const b = 1\n")
	commitAll(t, origin, "more")
	clone := filepath.Join(t.TempDir(), "shallow")
	if out, err := exec.Command("git", "clone", "-q", "--depth", "1", "file://"+origin, clone).CombinedOutput(); err != nil {
		t.Fatalf("clone: %v\n%s", err, out)
	}
	out, err := runTrustCapture("check", "--cwd", clone)
	if err == nil || !strings.Contains(out, "project-mode") || !strings.Contains(out, "git fetch --unshallow") {
		t.Fatalf("shallow legacy accepted: %v\n%s", err, out)
	}
}

func TestRunTrustCheckComparesWithTheBranchPointByDefault(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	writeProjectFile(t, root, "web/app.ts", "export const a = 1\n")
	commitAll(t, root, "adopt trust")
	gitRun(t, root, "branch", "-M", "main")
	gitRun(t, root, "checkout", "-q", "-b", "feat")
	enableTrust(t, root, "version: 1\nenabled: true\nguardrails:\n  secret_allow: [\"**\"]\n")
	commitAll(t, root, "allow every secret")
	out, err := runTrustCapture("check", "--cwd", root)
	if err == nil || !strings.Contains(out, "guardrails-weakened") || !strings.Contains(out, "secret_allow") {
		t.Fatalf("committed weakening passed against HEAD: %v\n%s", err, out)
	}
}
