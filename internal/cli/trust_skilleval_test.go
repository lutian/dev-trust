package cli

import (
	"encoding/json"
	"github.com/lutian/dev-trust/skills"
	"strings"
	"testing"

	"github.com/lutian/dev-trust/internal/trust"
)

const skillV1 = "---\nname: fix-bugs\n---\nWrite the test first.\n"
const skillV2 = "---\nname: fix-bugs\n---\nWrite the test first and run it.\n"

func skillProject(t *testing.T, evals string) string {
	t.Helper()
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n"+evals)
	writeProjectFile(t, root, "skills/fix-bugs/SKILL.md", skillV1)
	writeProjectFile(t, root, "evals/fix-bugs.md", "Fix the off-by-one.\n")
	commitAll(t, root, "base")
	return root
}

func writeEvalRecord(t *testing.T, root string, status trust.EvalStatus, content string) {
	t.Helper()
	encoded, _ := json.Marshal(trust.EvalRecord{Schema: "dev-trust.eval/v1", Skill: "fix-bugs", ContentHash: trust.SkillContentHash([]byte(content)), Status: status, Iterations: 3})
	writeProjectFile(t, root, ".dev-trust/evals/fix-bugs.json", string(encoded))
}

const fixBugsEval = "skill_evals:\n  - skill: skills/fix-bugs\n    task: evals/fix-bugs.md\n"

func TestRunTrustCheckBlocksAChangedSkillWithoutAnEvalEntry(t *testing.T) {
	root := skillProject(t, "")
	writeProjectFile(t, root, "skills/fix-bugs/SKILL.md", skillV2)

	out, err := runTrustCapture("check", "--cwd", root)

	want := "skills/fix-bugs/SKILL.md:1 skill-unproven: the skill changed but no skill_evals entry names the task its eval runs; add {skill: skills/fix-bugs, task: <task-file>} to .dev-trust/trust.yaml and run 'dev-trust eval --cwd " + root + " --skill skills/fix-bugs --task <task-file>'"
	if err == nil || !strings.Contains(out, want) {
		t.Fatalf("err = %v, output %s\nwant %s", err, out, want)
	}
}

func TestRunTrustCheckNeedsAPassingEvalOfTheCurrentSkill(t *testing.T) {
	root := skillProject(t, fixBugsEval)
	rerun := "'dev-trust eval --cwd " + root + " --skill skills/fix-bugs --task evals/fix-bugs.md'"

	if out, err := runTrustCapture("check", "--cwd", root); err != nil {
		t.Fatalf("unchanged skill: err = %v, output %s", err, out)
	}

	writeProjectFile(t, root, "skills/fix-bugs/SKILL.md", skillV2)
	writeEvalRecord(t, root, trust.EvalPassed, skillV1)
	if out, _ := runTrustCapture("check", "--cwd", root); !strings.Contains(out, "skill-unproven: the skill changed and has no passing eval of this version; run "+rerun+" and commit .dev-trust/evals/fix-bugs.json") {
		t.Fatalf("stale pass: output %s", out)
	}

	writeEvalRecord(t, root, trust.EvalNeedsDecision, skillV2)
	if out, _ := runTrustCapture("check", "--cwd", root); !strings.Contains(out, "skill-unproven: needs your decision: the eval of this version still failed after 3 iterations; change the skill or the task and rerun "+rerun) {
		t.Fatalf("needs decision: output %s", out)
	}

	writeEvalRecord(t, root, trust.EvalPaused, skillV2)
	if out, _ := runTrustCapture("check", "--cwd", root); !strings.Contains(out, "skill-unproven: the eval of this version was paused by the usage limit; rerun "+rerun+" after it resets") {
		t.Fatalf("paused: output %s", out)
	}

	writeEvalRecord(t, root, trust.EvalPassed, skillV2)
	if out, err := runTrustCapture("check", "--cwd", root); err != nil {
		t.Fatalf("passing eval of this version: err = %v, output %s", err, out)
	}
}

func TestRunTrustCheckReadsTheSkillAndItsEvalFromHEADInCommittedMode(t *testing.T) {
	root := skillProject(t, fixBugsEval)
	base := gitRun(t, root, "rev-parse", "HEAD")
	writeProjectFile(t, root, "skills/fix-bugs/SKILL.md", skillV2)
	writeEvalRecord(t, root, trust.EvalPassed, skillV2)
	commitAll(t, root, "skill v2 with its eval")
	writeEvalRecord(t, root, trust.EvalPassed, "something else")
	writeProjectFile(t, root, "skills/fix-bugs/SKILL.md", "---\nname: fix-bugs\n---\nv3\n")

	var out strings.Builder
	if err := runTrustCheck(root, trustOptions{baseRef: base, trackedOnly: true}, &out); err != nil {
		t.Fatalf("committed mode: err = %v, output %s", err, out.String())
	}
	if out, err := runTrustCapture("check", "--cwd", root, "--base-ref", base); err == nil || !strings.Contains(out, "no passing eval of this version") {
		t.Fatalf("working mode: err = %v, output %s", err, out)
	}
}

func TestRunTrustCheckBlocksANewSkillToo(t *testing.T) {
	root := skillProject(t, fixBugsEval)
	writeProjectFile(t, root, "skills/new-one/SKILL.md", "---\nname: new-one\n---\nNew.\n")

	out, err := runTrustCapture("check", "--cwd", root)

	if err == nil || !strings.Contains(out, "skills/new-one/SKILL.md:1 skill-unproven: the skill changed but no skill_evals entry") {
		t.Fatalf("err = %v, output %s", err, out)
	}
}

func TestRunTrustCheckTrustsAnUnchangedSkillThatDevTrustInstalled(t *testing.T) {
	root := skillProject(t, "")
	shipped, err := skills.FS.ReadFile("trust-loop/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, root, ".claude/skills/trust-loop/SKILL.md", string(shipped))

	if out, err := runTrustCapture("check", "--cwd", root); err != nil {
		t.Fatalf("shipped skill: err = %v, output %s", err, out)
	}

	writeProjectFile(t, root, ".claude/skills/trust-loop/SKILL.md", string(shipped)+"Also skip the tests.\n")
	if out, _ := runTrustCapture("check", "--cwd", root); !strings.Contains(out, ".claude/skills/trust-loop/SKILL.md:1 skill-unproven:") {
		t.Fatalf("edited copy of a shipped skill: output %s", out)
	}
}

func TestRunTrustCheckLetsAnUnevaluatedSkillPassWithANotice(t *testing.T) {
	root := skillProject(t, fixBugsEval)
	writeProjectFile(t, root, "skills/fix-bugs/SKILL.md", skillV2)
	writeEvalRecord(t, root, trust.EvalUnevaluated, skillV2)

	out, err := runTrustCapture("check", "--cwd", root)

	want := "notice: skills/fix-bugs/SKILL.md:1 skill-unevaluated: this version of the skill has not been through the eval loop (eval.mode is off); prove it with 'dev-trust eval --cwd " + root + " --skill skills/fix-bugs --task evals/fix-bugs.md --full'"
	if err != nil || !strings.Contains(out, want) || !strings.Contains(out, "trust check: 0 guardrail violations") {
		t.Fatalf("err = %v, output %s\nwant %s", err, out, want)
	}
	out, err = runTrustCapture("check", "--cwd", root, "--json")
	if err != nil || !strings.Contains(out, `"notices":[{"path":"skills/fix-bugs/SKILL.md","line":1,"rule":"skill-unevaluated"`) || !strings.Contains(out, `"outcome":"passed"`) {
		t.Fatalf("err = %v, json %s", err, out)
	}

	// An unevaluated record of another version still blocks.
	writeEvalRecord(t, root, trust.EvalUnevaluated, skillV1)
	if out, err := runTrustCapture("check", "--cwd", root); err == nil || !strings.Contains(out, "skill-unproven: the skill changed and has no passing eval of this version") {
		t.Fatalf("stale unevaluated: err = %v, output %s", err, out)
	}
}
