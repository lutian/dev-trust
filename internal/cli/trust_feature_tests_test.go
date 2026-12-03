package cli

import (
	"sort"
	"testing"
)

func featureWithoutTestPaths(violations []map[string]any) []string {
	var paths []string
	for _, v := range violations {
		if v["rule"] == "feature-without-test" {
			paths = append(paths, v["path"].(string))
		}
	}
	sort.Strings(paths)
	return paths
}

// S22 (L39c): feature-without-test counts shell tests, and any file the
// config or the drivers name as a test (a driver's run script, a junit glob,
// an e2e_tests glob), not only files with it(/test( cases.
func TestTrustCheckCountsShellAndConfiguredTestsForFeatures(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\nmode: new\n"+
		"e2e_tests: [\"src/features/web/checks/*.ts\"]\n"+
		"guardrails:\n  disable: [no-code-comments]\n  feature_roots: [src/features]\n"+
		"drivers:\n"+
		"  - name: billing\n    kind: command\n    run: [sh, ./src/features/billing/flow-check.sh]\n"+
		"  - name: report\n    kind: command\n    run: [\"true\"]\n    junit: [\"src/features/report/reports/*.xml\"]\n")
	writeProjectFile(t, root, "src/features/cli/run.sh", "echo run\n")
	writeProjectFile(t, root, "src/features/cli/tests/run_test.sh", "out=$(sh src/features/cli/run.sh)\n[ \"$out\" = run ] || exit 1\n")
	writeProjectFile(t, root, "src/features/tool/tool.sh", "echo tool\n")
	writeProjectFile(t, root, "src/features/tool/test_tool.sh", "[ \"$(sh tool.sh)\" = tool ]\n")
	writeProjectFile(t, root, "src/features/billing/billing.ts", "export const total = 1\n")
	writeProjectFile(t, root, "src/features/billing/flow-check.sh", "curl -fsS localhost/total\n")
	writeProjectFile(t, root, "src/features/web/page.ts", "export const page = 1\n")
	writeProjectFile(t, root, "src/features/web/checks/smoke.ts", "await page.goto('/')\n")
	writeProjectFile(t, root, "src/features/report/report.ts", "export const report = 1\n")
	writeProjectFile(t, root, "src/features/report/reports/cases.xml", "<testsuite/>\n")
	writeProjectFile(t, root, "src/features/untested/a.ts", "export const a = 1\n")
	writeProjectFile(t, root, "src/features/untested/a.sh", "echo a\n")

	got := featureWithoutTestPaths(checkJSONViolations(t, root))

	if len(got) != 1 || got[0] != "src/features/untested" {
		t.Fatalf("feature-without-test = %v; want only src/features/untested", got)
	}
}
