package cli

import (
	"strings"
	"testing"
)

func countComposeBuilds(calls []composeCall) int {
	n := 0
	for _, c := range calls {
		if composeHas(c.args, "up") && composeHas(c.args, "--build") {
			n++
		}
	}
	return n
}

// A run must never test images older than the code: when a compose build
// context changed since 'env up', run rebuilds the environment first, and
// it does nothing extra when only files outside every build context changed.
func TestTrustRunRebuildsTheEnvironmentWhenABuildContextChanged(t *testing.T) {
	root := newTrustEnvProject(t, "drivers:\n  - name: alpha\n    kind: command\n    run: [sh, -c, \"exit 0\"]\n")
	writeProjectFile(t, root, "api/compose.yaml", "services:\n  api:\n    build: .\n")
	writeProjectFile(t, root, "api/main.py", "v1\n")
	commitAll(t, root, "api")
	calls := fakeCompose(t, "")
	if _, err := runTrustCapture("env", "up", "--cwd", root, "--feature", "items"); err != nil {
		t.Fatal(err)
	}
	if got := countComposeBuilds(*calls); got != 1 {
		t.Fatalf("builds after env up = %d", got)
	}

	out := trustRunOK(t, "--cwd", root, "--feature", "items")
	if got := countComposeBuilds(*calls); got != 1 || strings.Contains(out, "REBUILT") {
		t.Fatalf("unchanged context: builds = %d\n%s", got, out)
	}

	writeProjectFile(t, root, "docs/notes.md", "notes\n")
	commitAll(t, root, "docs")
	out = trustRunOK(t, "--cwd", root, "--feature", "items")
	if got := countComposeBuilds(*calls); got != 1 || strings.Contains(out, "REBUILT") {
		t.Fatalf("change outside the context: builds = %d\n%s", got, out)
	}

	writeProjectFile(t, root, "api/main.py", "v2\n")
	commitAll(t, root, "api v2")
	out = trustRunOK(t, "--cwd", root, "--feature", "items")
	if got := countComposeBuilds(*calls); got != 2 || !strings.Contains(out, "REBUILT items") {
		t.Fatalf("changed context: builds = %d\n%s", got, out)
	}

	out = trustRunOK(t, "--cwd", root, "--feature", "items")
	if got := countComposeBuilds(*calls); got != 2 || strings.Contains(out, "REBUILT") {
		t.Fatalf("after the rebuild: builds = %d\n%s", got, out)
	}
}

// A run recorded before its environment was checked against the tree (an
// older dev-trust) may have tested old images, so it is never reused.
func TestTrustRunDoesNotReuseARunWhoseEnvironmentWasNotChecked(t *testing.T) {
	root := newTrustEnvProject(t, "feature_map: .dev-trust/feature-map.yaml\ndrivers:\n  - name: alpha\n    kind: command\n    run: [sh, -c, \"exit 0\"]\n")
	writeProjectFile(t, root, "api/compose.yaml", "services:\n  api:\n    build: .\n")
	writeProjectFile(t, root, ".dev-trust/feature-map.yaml", "version: 1\nroots: [src]\nfeatures:\n  - name: alpha\n    summary: Alpha\n    where: src/alpha\n    usage: alpha\n    paths: [src/alpha/**]\n    drivers: [alpha]\n")
	writeProjectFile(t, root, "src/alpha/a.txt", "a\n")
	commitAll(t, root, "api")
	fakeCompose(t, "")
	if _, err := runTrustCapture("env", "up", "--cwd", root, "--feature", "items"); err != nil {
		t.Fatal(err)
	}
	trustRunOK(t, "--cwd", root, "--feature", "items")
	report, dir, err := latestTrustRun(root, "items")
	if err != nil || report.EnvBuild == "" {
		t.Fatalf("run records no environment build: %v %+v", err, report)
	}
	report.EnvBuild = ""
	if err := writeTrustRunReport(dir, report); err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, root, "README.md", "docs\n")
	commitAll(t, root, "docs")
	out := trustRunOK(t, "--cwd", root, "--feature", "items")
	if strings.Contains(out, "REUSED") || !strings.Contains(out, "PASS alpha") {
		t.Fatalf("output:\n%s", out)
	}
	writeProjectFile(t, root, "README.md", "docs 2\n")
	commitAll(t, root, "docs 2")
	if out := trustRunOK(t, "--cwd", root, "--feature", "items"); !strings.Contains(out, "REUSED alpha") {
		t.Fatalf("a checked run is reused:\n%s", out)
	}
}
