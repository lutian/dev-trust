package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func checkJSONViolations(t *testing.T, root string) []map[string]any {
	t.Helper()
	out, _ := runTrustCapture("check", "--cwd", root, "--json")
	var report struct {
		Violations []map[string]any `json:"violations"`
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("check --json = %q: %v", out, err)
	}
	return report.Violations
}

func violationOf(t *testing.T, violations []map[string]any, rule string) map[string]any {
	t.Helper()
	for _, v := range violations {
		if v["rule"] == rule {
			return v
		}
	}
	t.Fatalf("no %s violation in %v", rule, violations)
	return nil
}

// T28: every violation names the command that fixes or rechecks it and
// whether an agent can act on it.
func TestTrustCheckJSONGivesEachViolationItsNextCommand(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	writeProjectFile(t, root, "web/a.ts", "const a = 1 // why\n")

	v := violationOf(t, checkJSONViolations(t, root), "no-code-comments")
	if v["next"] != "dev-trust check --cwd "+root || v["actionable"] != true {
		t.Fatalf("violation = %v; want next 'dev-trust check --cwd %s' and actionable true", v, root)
	}
}

// T28: baseline growth and a weakened configuration name the exact restore
// command and the recheck.
func TestTrustCheckNamesTheRestoreCommandForGrowthAndWeakening(t *testing.T) {
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "web/a.ts", "const a = 1 // one\n")
	if _, err := runTrustCapture("init", "--cwd", root); err != nil {
		t.Fatal(err)
	}
	commitAll(t, root, "enable trust")
	writeProjectFile(t, root, "web/b.ts", "const b = 1 // new\n")
	writeProjectFile(t, root, ".dev-trust/guardrails-baseline.txt", mustRead(t, root, ".dev-trust/guardrails-baseline.txt")+"web/b.ts\tno-code-comments\t1\n")

	out, err := runTrustCapture("check", "--cwd", root)
	restore := "git -C " + root + " checkout HEAD -- .dev-trust/guardrails-baseline.txt"
	if err == nil || !strings.Contains(out, "web/b.ts no-code-comments added with 1; ") || !strings.Contains(out, "'"+restore+"'") || !strings.Contains(out, "rerun 'dev-trust check --cwd "+root+"'") {
		t.Fatalf("growth = %q, %v; want the restore command %q and the recheck", out, err, restore)
	}
	if v := violationOf(t, checkJSONViolations(t, root), "baseline-growth"); v["next"] != restore+" && dev-trust check --cwd "+root {
		t.Fatalf("growth next = %v", v["next"])
	}

	writeProjectFile(t, root, ".dev-trust/guardrails-baseline.txt", strings.TrimSuffix(mustRead(t, root, ".dev-trust/guardrails-baseline.txt"), "web/b.ts\tno-code-comments\t1\n"))
	writeProjectFile(t, root, "web/b.ts", "export const b = 1\n")
	writeProjectFile(t, root, ".dev-trust/trust.yaml", strings.Replace(mustRead(t, root, ".dev-trust/trust.yaml"), "enabled: true", "enabled: true\nguardrails:\n  disable: [react-no-use-effect]", 1))
	out, err = runTrustCapture("check", "--cwd", root)
	restore = "git -C " + root + " checkout HEAD -- .dev-trust/trust.yaml"
	if err == nil || !strings.Contains(out, "rule react-no-use-effect disabled; ") || !strings.Contains(out, "'"+restore+"'") {
		t.Fatalf("weakened = %q, %v; want the restore command %q", out, err, restore)
	}
}

// T28: a stale feature map names the recheck command.
func TestTrustCheckFeatureMapStaleNamesTheRecheck(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	writeProjectFile(t, root, ".dev-trust/map-root/new.txt", "x\n")
	writeProjectFile(t, root, ".dev-trust/feature-map.yaml", "version: 1\nroots: [.dev-trust/map-root]\nfeatures:\n  - name: mapped\n    summary: s\n    where: w\n    usage: u\n    paths: [.dev-trust/map-root/keep.txt]\n")

	out, _ := runTrustCapture("check", "--cwd", root)
	if !strings.Contains(out, ".dev-trust/map-root/new.txt feature-map-stale: no feature in .dev-trust/feature-map.yaml covers this file; add it to a feature's paths or to ignore and rerun 'dev-trust check --cwd "+root+"'") {
		t.Fatalf("stale map = %q", out)
	}
}

// T28: a configuration error names the file and the recheck command.
func TestTrustConfigErrorNamesTheRecheck(t *testing.T) {
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, ".dev-trust/trust.yaml", "version: 9\nenabled: true\n")
	for _, args := range [][]string{{"check", "--cwd", root}, {"status", "--cwd", root}} {
		_, err := runTrustCapture(args...)
		if err == nil || !strings.Contains(err.Error(), "unsupported version 9") || !strings.Contains(err.Error(), "fix .dev-trust/trust.yaml and rerun 'dev-trust check --cwd "+root+"'") {
			t.Fatalf("%v: err = %v", args, err)
		}
	}
}

// T28: a folder outside git names the command that fixes it.
func TestTrustProjectRootErrorNamesTheFix(t *testing.T) {
	dir := t.TempDir()
	_, err := runTrustCapture("status", "--cwd", dir)
	if err == nil || !strings.Contains(err.Error(), "not inside a git work tree") || !strings.Contains(err.Error(), "'git -C "+dir+" init'") {
		t.Fatalf("err = %v", err)
	}
}

// T28: a usage error names the wrong flag or argument and prints only the
// usage of that subcommand.
func TestTrustUsageErrorNamesTheWrongArgument(t *testing.T) {
	root := newTrustGitRoot(t)
	for name, tc := range map[string]struct {
		args []string
		want []string
	}{
		"unknown flag":    {[]string{"check", "--cwd", root, "--jsn"}, []string{"dev-trust check: unknown flag --jsn", "usage: dev-trust check --cwd <project-root> [--base-ref <ref>] [--approved-by <login>] [--json]"}},
		"missing flag":    {[]string{"run", "--cwd", root}, []string{"dev-trust run: missing --feature <name>", "usage: dev-trust run --cwd <project-root> --feature <name>"}},
		"bad feature":     {[]string{"run", "--cwd", root, "--feature", "Bad!"}, []string{`--feature "Bad!" is not a valid name`}},
		"missing value":   {[]string{"eval", "--cwd"}, []string{"dev-trust eval: --cwd needs a value", "usage: dev-trust eval --cwd <project-root>"}},
		"repeated flag":   {[]string{"verify", "--cwd", root, "--json", "--json"}, []string{"dev-trust verify: --json given twice", "usage: dev-trust verify --cwd <project-root> [--json]"}},
		"unknown command": {[]string{"merge", "--cwd", root}, []string{`unknown command "merge"`, "dev-trust help"}},
		"bad subcommand":  {[]string{"hooks", "status", "--cwd", root}, []string{`dev-trust hooks: unknown subcommand "status" (want install or uninstall)`, "usage: dev-trust hooks <install|uninstall> --cwd <project-root>"}},
		"missing sub":     {[]string{"env", "--cwd", root}, []string{"dev-trust env: missing subcommand (up or down)", "usage: dev-trust env up"}},
		"extra argument":  {[]string{"status", "--cwd", root, "--force"}, []string{"dev-trust status: unknown flag --force", "usage: dev-trust <init|status> --cwd <project-root>"}},
		"kit positional":  {[]string{"kit", "show"}, []string{"dev-trust kit show: missing <stack>", "usage: dev-trust kit show <stack>"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := runTrustCapture(tc.args...)
			if ExitCode(err) != ExitUsage {
				t.Fatalf("exit = %d, err %v; want %d", ExitCode(err), err, ExitUsage)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("err = %q, want %q", err, want)
				}
			}
			if strings.Contains(err.Error(), "dev-trust kit <list") || len(err.Error()) > 400 {
				t.Fatalf("err = %q (%d chars); want only the subcommand's usage", err, len(err.Error()))
			}
		})
	}
}

// T28: the session context gives each command with --cwd and the root.
func TestTrustSessionHookContextGivesCommandsWithCwd(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	var out bytes.Buffer
	if err := runTrustSessionHook([]string{"session-hook", "--agent", "cursor"}, strings.NewReader(cursorStopPayload(root, "conv-cwd", "completed", "sessionStart")), &out); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Context string `json:"additional_context"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"dev-trust check --cwd " + root, "dev-trust run --cwd " + root + " --feature <name> --changed", "dev-trust evidence --cwd " + root, "dev-trust eval --cwd " + root} {
		if !strings.Contains(got.Context, want) {
			t.Fatalf("context %q, want %q", got.Context, want)
		}
	}
}

// T28: a delivery reason carries the command that fixes it.
func TestTrustVerifyReasonsCarryTheirNextCommand(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	writeProjectFile(t, root, "web/a.ts", "const a = 1 // why\n")
	out, _ := runTrustCapture("verify", "--cwd", root, "--json")
	var verdict struct {
		Reasons []map[string]any `json:"reasons"`
	}
	if err := json.Unmarshal([]byte(out), &verdict); err != nil || len(verdict.Reasons) == 0 {
		t.Fatalf("verify --json = %q: %v", out, err)
	}
	if verdict.Reasons[0]["next"] != "dev-trust check --cwd "+root {
		t.Fatalf("reason = %v", verdict.Reasons[0])
	}
}

// T30: the stop reason says each rule once, lists root-relative locations
// under it, and caps a long per-file list.
func TestTrustStopHookReasonGroupsAndCapsBlocks(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	writeProjectFile(t, root, "web/a.ts", "const a = 1 // why\n")
	writeProjectFile(t, root, "web/b.ts", "const b = 1 // why\n")
	writeProjectFile(t, root, ".dev-trust/feature-map.yaml", "version: 1\nroots: [.dev-trust/map-root]\nfeatures:\n  - name: mapped\n    summary: s\n    where: w\n    usage: u\n    paths: [.dev-trust/map-root/keep.txt]\n")
	for i := 0; i < 13; i++ {
		writeProjectFile(t, root, fmt.Sprintf(".dev-trust/map-root/f%02d.txt", i), "x\n")
	}

	out, err := runStopHook(t, "claude-code", stopPayload(root, "s-group"))
	if err != nil {
		t.Fatal(err)
	}
	var decision struct{ Reason string }
	if err := json.Unmarshal([]byte(out), &decision); err != nil {
		t.Fatalf("stdout %q: %v", out, err)
	}
	reason := decision.Reason
	for _, want := range []string{
		"dev-trust: 'dev-trust check --cwd " + root + "' still fails (15 blocks)",
		"[no-code-comments] ",
		"web/a.ts:1, web/b.ts:1",
		"[feature-map-stale] no feature in .dev-trust/feature-map.yaml covers this file",
		".dev-trust/map-root/f09.txt and 3 more",
	} {
		if !strings.Contains(reason, want) {
			t.Fatalf("reason %q, want %q", reason, want)
		}
	}
	if n := strings.Count(reason, "covers this file"); n != 1 {
		t.Fatalf("reason repeats the feature-map rule %d times: %q", n, reason)
	}
	if n := strings.Count(reason, "[no-code-comments]"); n != 1 {
		t.Fatalf("reason repeats the comment rule %d times: %q", n, reason)
	}
	if strings.Contains(reason, "f10.txt") || strings.Count(reason, root) > 2 {
		t.Fatalf("reason not capped or repeats the root: %q", reason)
	}
}

func mustRead(t *testing.T, root, rel string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// T30: a missing-proof reason carries its code and states the recording
// rules only when a driver must record the screen.
func TestTrustStopHookProofReasonIsCompact(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\ndrivers:\n  - name: smoke\n    kind: command\n    run: [sh, -c, 'true']\n")
	writeProjectFile(t, root, "web/a.ts", "export const a = 1\n")

	out, err := runStopHook(t, "claude-code", stopPayload(root, "s-proof"))
	if err != nil {
		t.Fatal(err)
	}
	var decision struct{ Reason string }
	if err := json.Unmarshal([]byte(out), &decision); err != nil {
		t.Fatalf("stdout %q: %v", out, err)
	}
	for _, want := range []string{"dev-trust [proof-missing]: ", "'dev-trust run --cwd " + root + " --feature <name> --changed'", "'dev-trust evidence --cwd " + root, "driver smoke (command) has no passing trust run for this tree"} {
		if !strings.Contains(decision.Reason, want) {
			t.Fatalf("reason %q, want %q", decision.Reason, want)
		}
	}
	if strings.Contains(decision.Reason, "video") || strings.Contains(decision.Reason, "\n\n") {
		t.Fatalf("reason %q repeats the screen rules or blank lines", decision.Reason)
	}
}
