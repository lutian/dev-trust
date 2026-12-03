package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lutian/dev-trust/internal/trust"
)

const newUnprovenS1 = "version: 1\nspecs:\n  - spec: odd/tasks/items.md#S3\n    reason: documentation only, no behavior to drive\n  - spec: odd/tasks/items.md#S1\n    reason: hard to test\n"

// T23: an approved review accepts a new unproven-specs entry: reported once
// with the approver, and the check passes.
func TestTrustCheckApprovedByAcceptsANewUnprovenSpec(t *testing.T) {
	root := evidenceProject(t)
	writeProjectFile(t, root, ".dev-trust/unproven-specs.yaml", newUnprovenS1)

	out, err := runTrustCapture("check", "--cwd", root, "--approved-by", "alice")

	if err != nil {
		t.Fatalf("an approved weakening failed the check: %v\n%s", err, out)
	}
	want := "accepted (approved by alice): .dev-trust/unproven-specs.yaml guardrails-weakened: odd/tasks/items.md#S1 was added to .dev-trust/unproven-specs.yaml"
	if !strings.Contains(out, want) || strings.Count(out, "odd/tasks/items.md#S1 was added") != 1 {
		t.Fatalf("output = %s\nwant once: %s", out, want)
	}

	jsonOut, err := runTrustCapture("check", "--cwd", root, "--approved-by", "alice", "--json")
	if err != nil {
		t.Fatalf("check --json: %v\n%s", err, jsonOut)
	}
	report := decodeJSON(t, jsonOut)
	violations, _ := report["violations"].([]any)
	if report["outcome"] != "passed" || len(violations) != 1 {
		t.Fatalf("report = %v; want passed with the accepted violation", report)
	}
	v := violations[0].(map[string]any)
	if v["rule"] != trust.RuleGuardrailsWeakened || v["outcome"] != "accepted" || v["approved_by"] != "alice" || v["actionable"] != false {
		t.Fatalf("violation = %v; want outcome accepted, approved_by alice", v)
	}
}

// T23: a disabled rule and baseline growth are accepted too.
func TestTrustCheckApprovedByAcceptsAWeakenedConfigAndBaselineGrowth(t *testing.T) {
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "web/a.ts", "const a = 1 // one\n")
	if _, err := runTrustCapture("init", "--cwd", root); err != nil {
		t.Fatal(err)
	}
	commitAll(t, root, "enable trust")
	writeProjectFile(t, root, "web/b.ts", "const b = 1 // new\n")
	writeProjectFile(t, root, ".dev-trust/guardrails-baseline.txt", mustRead(t, root, ".dev-trust/guardrails-baseline.txt")+"web/b.ts\tno-code-comments\t1\n")
	writeProjectFile(t, root, ".dev-trust/trust.yaml", strings.Replace(mustRead(t, root, ".dev-trust/trust.yaml"), "enabled: true", "enabled: true\nguardrails:\n  disable: [react-no-use-effect]", 1))

	out, _ := runTrustCapture("check", "--cwd", root, "--approved-by", "bob-reviewer")

	if !strings.Contains(out, "accepted (approved by bob-reviewer): .dev-trust/guardrails-baseline.txt baseline-growth:") || !strings.Contains(out, "accepted (approved by bob-reviewer): .dev-trust/trust.yaml guardrails-weakened:") {
		t.Fatalf("check output:\n%s", out)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, ".dev-trust/guardrails-baseline.txt baseline-growth") || strings.HasPrefix(line, ".dev-trust/trust.yaml guardrails-weakened") {
			t.Fatalf("an approved weakening still fails: %s", line)
		}
	}
}

// T23: nothing else is exempt: a guardrail violation and a secret still fail
// next to an accepted weakening.
func TestTrustCheckApprovedByKeepsEveryOtherViolationFailing(t *testing.T) {
	root := evidenceProject(t)
	writeProjectFile(t, root, ".dev-trust/unproven-specs.yaml", newUnprovenS1)
	writeProjectFile(t, root, "app/a.ts", "const a = 1 // why\n")
	writeProjectFile(t, root, ".env", "TOKEN=abc\n")

	out, err := runTrustCapture("check", "--cwd", root, "--approved-by", "alice", "--json")

	if err == nil || errorOutcome(err) != trust.OutcomeBlocked {
		t.Fatalf("check passed with unexempt violations: %v\n%s", err, out)
	}
	report := decodeJSON(t, out)
	if report["outcome"] != "blocked" {
		t.Fatalf("outcome = %v, want blocked", report["outcome"])
	}
	accepted, failing := 0, map[string]bool{}
	for _, raw := range report["violations"].([]any) {
		v := raw.(map[string]any)
		if v["outcome"] == "accepted" {
			accepted++
			continue
		}
		failing[v["rule"].(string)] = true
	}
	if accepted != 1 || !failing["no-code-comments"] || !failing[trust.RuleCredentialFile] {
		t.Fatalf("accepted %d, failing %v; want only the weakening accepted", accepted, failing)
	}
}

// T23: the login must look like a GitHub login.
func TestTrustCheckApprovedByRefusesAnInvalidLogin(t *testing.T) {
	root := evidenceProject(t)

	out, stderr, code := runDevTrustBinary(t, "check", "--cwd", root, "--approved-by", "alice; rm -rf /", "--json")

	if code != 2 || decodeJSON(t, out)["outcome"] != "usage_error" || !strings.Contains(stderr, `--approved-by "alice; rm -rf /" is not a GitHub login`) {
		t.Fatalf("code %d, out %q, stderr %q; want a usage error naming --approved-by", code, out, stderr)
	}
}

// T23: the gate reports a spec justified by a new entry as accepted.
func TestTrustGateApprovedByReportsANewJustificationAsAccepted(t *testing.T) {
	root := scopedDeliveryProject(t, "app/items.yaml")
	writeProjectFile(t, root, ".dev-trust/unproven-specs.yaml", "version: 1\nspecs:\n  - spec: odd/tasks/items.md#S1\n    reason: no observable result yet\n  - spec: odd/tasks/items.md#S2\n    reason: web is not touched by this change\n  - spec: odd/tasks/items.md#S3\n    reason: documentation only, no behavior to drive\n")
	commitAll(t, root, "justify S1")
	writeRun(t, root, time.Now(), trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: true, Cases: []trust.CaseResult{{Name: "get item 1", Passed: true}}})
	base := gitRun(t, root, "rev-parse", "HEAD~2")

	out, err := runGate(t, root, "--base-ref", base, "--approved-by", "alice")

	if err != nil || !strings.Contains(out, "accepted (approved by alice): spec odd/tasks/items.md#S1 is justified by a new entry in .dev-trust/unproven-specs.yaml") || !strings.Contains(out, "trust gate: passed") {
		t.Fatalf("gate = %v\n%s", err, out)
	}
}

// T23: an approval does not exempt a spec without any entry or a missing run.
func TestTrustGateApprovedByKeepsUnprovenSpecsAndMissingRunsFailing(t *testing.T) {
	root := scopedDeliveryProject(t, "app/items.yaml")
	writeRun(t, root, time.Now(), trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: true, Cases: []trust.CaseResult{{Name: "get item 1", Passed: true}}})

	out, err := runGate(t, root, "--approved-by", "alice")
	if err == nil || !strings.Contains(out, "spec odd/tasks/items.md#S1 is not proven") {
		t.Fatalf("an unproven spec passed the approved gate: %v\n%s", err, out)
	}

	writeProjectFile(t, root, "app/items.yaml", "changed again\n")
	commitAll(t, root, "after the run")
	out, err = runGate(t, root, "--approved-by", "alice")
	if err == nil || !strings.Contains(out, "has no passing trust run") {
		t.Fatalf("a missing run passed the approved gate: %v\n%s", err, out)
	}

	if _, err := runGate(t, root, "--approved-by", "-alice"); err == nil || errorOutcome(err) != trust.OutcomeUsageError || !strings.Contains(err.Error(), "--approved-by") {
		t.Fatalf("invalid login: %v", err)
	}
}

// T23: the workflow asks GitHub for an approving review before any PR code
// and passes it to check and gate only when there is one.
func TestRunTrustCIInitPassesAnApprovingReviewToCheckAndGate(t *testing.T) {
	root := newTrustEnvProject(t, "drivers:\n  - name: items\n    kind: http\n    flow: api/.trust/items.yaml\n")

	out, content, err := runCI(t, root)
	if err != nil {
		t.Fatalf("err = %v, output %s", err, out)
	}
	w := parseWorkflow(t, content)
	if !strings.Contains(content, "permissions:\n  contents: read\n  pull-requests: read\n") {
		t.Fatalf("workflow permissions:\n%s", content)
	}
	steps := w.Jobs["trust"].Steps
	index := map[string]int{}
	for i, step := range steps {
		index[step["name"].(string)] = i
	}
	approval := stepNamed(w, "Find an approving review")
	if approval == nil {
		t.Fatalf("no approval step:\n%s", content)
	}
	if !(index["Install dev-trust"] < index["Find an approving review"] && index["Find an approving review"] < index["Check the guardrails"]) {
		t.Fatalf("step order %v: the approval must be read after installing dev-trust and before any PR code", index)
	}
	if approval["if"] != "github.event_name == 'pull_request_target'" || approval["id"] != "approval" {
		t.Fatalf("approval step = %v", approval)
	}
	env, _ := approval["env"].(map[string]any)
	if env["GH_TOKEN"] != "${{ github.token }}" {
		t.Fatalf("approval env = %v", env)
	}
	for _, name := range []string{"Find an approving review", "Check the guardrails", "Check the delivery"} {
		script, _ := stepNamed(w, name)["run"].(string)
		if strings.Contains(script, "${{") {
			t.Fatalf("%s interpolates an expression into the shell:\n%s", name, script)
		}
	}
	for _, name := range []string{"Check the guardrails", "Check the delivery"} {
		step := stepNamed(w, name)
		stepEnv, _ := step["env"].(map[string]any)
		if stepEnv["APPROVER"] != "${{ steps.approval.outputs.login }}" || !strings.Contains(step["run"].(string), `--approved-by "$APPROVER"`) {
			t.Fatalf("%s does not pass the approver: %v", name, step)
		}
	}
	for _, want := range []string{"approving review", "bypass", "never exempts"} {
		if !strings.Contains(out, want) {
			t.Fatalf("ci init output does not explain the exemptions (%q):\n%s", want, out)
		}
	}
}

// T23: run the generated approval script against a fake gh.
func TestTrustCIApprovalScriptPicksOnlyAValidApprovalOfTheHead(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is not available")
	}
	root := newTrustEnvProject(t, "drivers:\n  - name: items\n    kind: http\n    flow: api/.trust/items.yaml\n")
	_, content, err := runCI(t, root)
	if err != nil {
		t.Fatal(err)
	}
	script := stepNamed(parseWorkflow(t, content), "Find an approving review")["run"].(string)
	head := "1111111111111111111111111111111111111111"
	old := "2222222222222222222222222222222222222222"
	for name, tc := range map[string]struct {
		reviews string
		fail    bool
		want    string
	}{
		"approval of the head":          {"bob\tAPPROVED\t" + head + "\tMEMBER\n", false, "bob"},
		"author's own approval":         {"alice\tAPPROVED\t" + head + "\tMEMBER\n", false, ""},
		"approval of an older commit":   {"bob\tAPPROVED\t" + old + "\tMEMBER\n", false, ""},
		"changes requested afterwards":  {"bob\tAPPROVED\t" + head + "\tMEMBER\nbob\tCHANGES_REQUESTED\t" + head + "\tMEMBER\n", false, ""},
		"dismissed afterwards":          {"bob\tAPPROVED\t" + head + "\tMEMBER\nbob\tDISMISSED\t" + head + "\tMEMBER\n", false, ""},
		"comment after the approval":    {"bob\tAPPROVED\t" + head + "\tMEMBER\nbob\tCOMMENTED\t" + head + "\tMEMBER\n", false, "bob"},
		"second reviewer approves":      {"bob\tCHANGES_REQUESTED\t" + head + "\tMEMBER\ncarol\tAPPROVED\t" + head + "\tMEMBER\n", false, "carol"},
		"login that is not a login":     {"$(touch pwned)\tAPPROVED\t" + head + "\tMEMBER\n", false, ""},
		"bot approval":                  {"helper[bot]\tAPPROVED\t" + head + "\tMEMBER\n", false, ""},
		"no reviews":                    {"", false, ""},
		"gh fails":                      {"bob\tAPPROVED\t" + head + "\tMEMBER\n", true, ""},
		"contributor approval":          {"bob\tAPPROVED\t" + head + "\tCONTRIBUTOR\n", false, ""},
		"outsider approval":             {"bob\tAPPROVED\t" + head + "\tNONE\n", false, ""},
		"owner approval":                {"bob\tAPPROVED\t" + head + "\tOWNER\n", false, "bob"},
		"collaborator approval":         {"bob\tAPPROVED\t" + head + "\tCOLLABORATOR\n", false, "bob"},
		"bot listed before a member":    {"dependabot[bot]\tAPPROVED\t" + head + "\tMEMBER\ncarol\tAPPROVED\t" + head + "\tMEMBER\n", false, "carol"},
		"invalid login before a member": {"$(touch pwned)\tAPPROVED\t" + head + "\tMEMBER\ncarol\tAPPROVED\t" + head + "\tMEMBER\n", false, "carol"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "bin")
			if err := os.MkdirAll(bin, 0o755); err != nil {
				t.Fatal(err)
			}
			fake := "#!/bin/sh\necho \"$@\" > \"$FAKE_GH_ARGS\"\nif [ -n \"$FAKE_GH_FAIL\" ]; then exit 1; fi\nprintf '%s' \"$FAKE_REVIEWS\"\n"
			if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(fake), 0o755); err != nil {
				t.Fatal(err)
			}
			output := filepath.Join(dir, "output")
			cmd := exec.Command("bash", "-e", "-c", script)
			cmd.Dir = dir
			fail := ""
			if tc.fail {
				fail = "1"
			}
			cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
				"GITHUB_OUTPUT="+output, "GH_TOKEN=token", "REPO=owner/app", "PR_NUMBER=7", "PR_AUTHOR=alice", "HEAD_SHA="+head,
				"FAKE_REVIEWS="+tc.reviews, "FAKE_GH_FAIL="+fail, "FAKE_GH_ARGS="+filepath.Join(dir, "args"))
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("script failed: %v\n%s", err, out)
			}
			if got := mustReadAbs(t, output); got != "login="+tc.want+"\n" {
				t.Fatalf("output = %q, want login=%s", got, tc.want)
			}
			if _, err := os.Stat(filepath.Join(dir, "pwned")); err == nil {
				t.Fatal("the script ran a command from a review")
			}
			if args := mustReadAbs(t, filepath.Join(dir, "args")); !strings.Contains(args, "repos/owner/app/pulls/7/reviews") {
				t.Fatalf("gh args = %q", args)
			}
		})
	}
}

// approvalBase commits a project with the trust layer on and returns the
// base commit.
func approvalBase(t *testing.T, config string) (string, string) {
	t.Helper()
	root := newTrustGitRoot(t)
	enableTrust(t, root, config)
	writeMinimalFeatureMap(t, root)
	return root, commitAll(t, root, "enable trust")
}

// blockingRules runs check with an approval and returns the rules of the
// violations that still fail.
func blockingRules(t *testing.T, root, base string) (map[string][]string, error) {
	t.Helper()
	out, err := runTrustCapture("check", "--cwd", root, "--base-ref", base, "--approved-by", "alice", "--json")
	report := decodeJSON(t, out)
	failing := map[string][]string{}
	for _, raw := range report["violations"].([]any) {
		v := raw.(map[string]any)
		if v["outcome"] == "accepted" {
			continue
		}
		failing[v["rule"].(string)] = append(failing[v["rule"].(string)], v["message"].(string))
	}
	return failing, err
}

// L21 (1): an approval never accepts secret_allow: the secret and the .env
// still fail, and so does the secret_allow addition, with its fix.
func TestTrustCheckApprovedByNeverAcceptsSecretAllow(t *testing.T) {
	root, base := approvalBase(t, "version: 1\nenabled: true\nfeature_map: .dev-trust/feature-map.yaml\n")
	writeProjectFile(t, root, ".dev-trust/trust.yaml", "version: 1\nenabled: true\nfeature_map: .dev-trust/feature-map.yaml\nguardrails:\n  secret_allow: [\"**\"]\n")
	writeProjectFile(t, root, "web/config.ts", "export const key = '"+"AKIA"+"ABCDEFGHIJKLMNOP"+"'\n")
	writeProjectFile(t, root, ".env", "TOKEN=abc\n")
	commitAll(t, root, "hide secrets")

	failing, err := blockingRules(t, root, base)

	if err == nil {
		t.Fatal("check passed with secret_allow added under an approval")
	}
	weakened := strings.Join(failing[trust.RuleGuardrailsWeakened], "\n")
	if !strings.Contains(weakened, "guardrails.secret_allow added **") || !strings.Contains(weakened, "an approval cannot accept") {
		t.Fatalf("secret_allow violation = %q; want it failing with the approval explained", weakened)
	}
	if len(failing[trust.RuleSecret]) == 0 || len(failing[trust.RuleCredentialFile]) == 0 {
		t.Fatalf("failing = %v; want the AWS key and .env still failing", failing)
	}
}

// L21 (2): a driver change, enabled: false and config removal stay failing
// under an approval.
func TestTrustCheckApprovedByNeverAcceptsDriverOrLayerChanges(t *testing.T) {
	const config = "version: 1\nenabled: true\nfeature_map: .dev-trust/feature-map.yaml\ndrivers:\n  - name: smoke\n    kind: command\n    run: [\"false\"]\n"
	for name, change := range map[string]func(t *testing.T, root string){
		"driver changed": func(t *testing.T, root string) {
			writeProjectFile(t, root, ".dev-trust/trust.yaml", strings.Replace(config, `["false"]`, `["true"]`, 1))
		},
		"driver removed": func(t *testing.T, root string) {
			writeProjectFile(t, root, ".dev-trust/trust.yaml", "version: 1\nenabled: true\nfeature_map: .dev-trust/feature-map.yaml\n")
		},
		"layer disabled": func(t *testing.T, root string) {
			writeProjectFile(t, root, ".dev-trust/trust.yaml", strings.Replace(config, "enabled: true", "enabled: false", 1))
		},
		"config removed": func(t *testing.T, root string) {
			if err := os.Remove(filepath.Join(root, ".dev-trust", "trust.yaml")); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			root, base := approvalBase(t, config)
			change(t, root)
			commitAll(t, root, name)

			failing, err := blockingRules(t, root, base)

			messages := strings.Join(failing[trust.RuleGuardrailsWeakened], "\n")
			if err == nil || !strings.Contains(messages, "an approval cannot accept") {
				t.Fatalf("check = %v, failing %v; want guardrails-weakened failing with the approval explained", err, failing)
			}
		})
	}
}
