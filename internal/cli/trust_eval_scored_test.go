package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/lutian/dev-trust/internal/trust"
)

// fakeAgentScript plays every eval role from the prompt's first line. Files
// in the control folder steer it: reuse-exam makes the coordinator repeat
// its exam, never-revise keeps the skill unchanged, judge-score sets the
// judge's score, and limit-<role> makes the next call of that role hit the
// usage limit once. Every call is logged as "role model dir home".
const fakeAgentScript = `#!/bin/sh
model=$2
ctl=$4
prompt=$(cat)
role=$(printf '%s\n' "$prompt" | head -n 1 | sed 's/^ROLE: //')
printf '%s %s %s %s\n' "$role" "$model" "$(pwd)" "$HOME" >> "$ctl/calls.log"
if [ -f "$ctl/limit-$role" ]; then
  rm -f "$ctl/limit-$role"
  echo "You've hit your 5-hour limit · resets 1:50am" >&2
  exit 1
fi
case "$role" in
  exam)
    n=$(cat "$ctl/exams" 2>/dev/null || echo 0)
    n=$((n + 1))
    echo "$n" > "$ctl/exams"
    if [ -f "$ctl/reuse-exam" ]; then n=1; fi
    printf '{"task": "Write done.txt with the skill text (exam %s)", "criteria": [{"id": "C1", "text": "done.txt exists", "check": "test -f done.txt"}, {"id": "C2", "text": "done.txt follows the revised skill", "check": "grep -q Revised done.txt"}]}\n' "$n"
    ;;
  candidate)
    cat .claude/skills/fix-bugs/SKILL.md > done.txt
    echo "wrote done.txt"
    ;;
  judge)
    score=$(cat "$ctl/judge-score" 2>/dev/null || echo 10)
    printf '{"candidates": [{"candidate": 1, "score": %s, "reasoning": "looks right"}, {"candidate": 2, "score": %s, "reasoning": "looks right"}, {"candidate": 3, "score": %s, "reasoning": "looks right"}]}\n' "$score" "$score" "$score"
    ;;
  revise)
    if [ -f "$ctl/never-revise" ]; then
      printf -- '---\nname: fix-bugs\n---\nWrite the test first.\n'
    else
      printf -- '---\nname: fix-bugs\n---\nRevised: write the test first.\n'
    fi
    ;;
  dedupe)
    echo '{"duplicate_of": "", "why": "distinct"}'
    ;;
  *)
    echo "unknown role $role" >&2
    exit 9
    ;;
esac
`

type fakeAgent struct {
	root, ctl string
}

func scoredEvalProject(t *testing.T, models string) fakeAgent {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake agent is a shell script")
	}
	bin := t.TempDir()
	script := filepath.Join(bin, "fake-agent")
	if err := os.WriteFile(script, []byte(fakeAgentScript), 0o755); err != nil {
		t.Fatal(err)
	}
	ctl := t.TempDir()
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\nskill_evals:\n  - skill: skills/fix-bugs\n    task: evals/fix-bugs.md\neval:\n  mode: on\n  agent: ["+strconv.Quote(script)+", \"--model\", \"{model}\", \"--ctl\", "+strconv.Quote(ctl)+"]\n  models: "+models+"\n")
	writeProjectFile(t, root, "skills/fix-bugs/SKILL.md", "---\nname: fix-bugs\n---\nWrite the test first.\n")
	writeProjectFile(t, root, "evals/fix-bugs.md", "Write done.txt with the skill text.\n")
	commitAll(t, root, "skill")
	return fakeAgent{root: root, ctl: ctl}
}

func (f fakeAgent) touch(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.ctl, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f fakeAgent) calls(t *testing.T) [][]string {
	t.Helper()
	content, _ := os.ReadFile(filepath.Join(f.ctl, "calls.log"))
	var calls [][]string
	for _, line := range strings.Split(strings.TrimSpace(string(content)), "\n") {
		if line != "" {
			calls = append(calls, strings.Fields(line))
		}
	}
	return calls
}

func (f fakeAgent) eval(args ...string) (string, error) {
	return runTrustCapture(append([]string{"eval", "--cwd", f.root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md"}, args...)...)
}

func readEvalReport(t *testing.T, root string) trust.EvalReportFile {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(trust.EvalReportRelPath("fix-bugs"))))
	if err != nil {
		t.Fatal(err)
	}
	var report trust.EvalReportFile
	if err := json.Unmarshal(content, &report); err != nil {
		t.Fatal(err)
	}
	return report
}

const threeModels = "[m-small, m-medium, m-large]"

func TestRunTrustEvalRefusesFewerThanThreeDistinctModels(t *testing.T) {
	for _, models := range []string{"[m-small, m-small, m-large]", "[m-small, m-large]"} {
		f := scoredEvalProject(t, models)
		_, err := f.eval()
		want := "list 3 distinct models in eval.models of .dev-trust/trust.yaml, for example 'models: [haiku, sonnet, opus]'"
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("models %s: err = %v\nwant %s", models, err, want)
		}
		if len(f.calls(t)) != 0 {
			t.Fatalf("models %s: the agent ran %v", models, f.calls(t))
		}
	}
	root := evalProject(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	useAgents(t, &cliAgents{judgePass: true})
	if _, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md", "--full"); err == nil || !strings.Contains(err.Error(), "eval.models") {
		t.Fatalf("no eval section: err = %v", err)
	}
}

func TestRunTrustEvalRunsThreeModelsInIsolatedCopiesAndJudgesByChecks(t *testing.T) {
	f := scoredEvalProject(t, threeModels)

	out, err := f.eval()

	if err != nil || !strings.Contains(out, "trust eval: fix-bugs passed in 2 iterations (3 candidates)") {
		t.Fatalf("err = %v, output %s", err, out)
	}
	models := map[string]bool{}
	exams := 0
	for _, call := range f.calls(t) {
		if call[2] == f.root || strings.HasPrefix(call[2], f.root+string(filepath.Separator)) {
			t.Fatalf("%s ran in the project: %v", call[0], call)
		}
		if call[3] == os.Getenv("HOME") {
			t.Fatalf("%s ran with the caller's HOME: %v", call[0], call)
		}
		switch call[0] {
		case "candidate":
			models[call[1]] = true
		case "exam":
			exams++
		}
	}
	if len(models) != 3 || !models["m-small"] || !models["m-medium"] || !models["m-large"] {
		t.Fatalf("candidate models = %v", models)
	}
	if exams != 2 {
		t.Fatalf("exams = %d, want a fresh exam in each of the 2 iterations", exams)
	}
	report := readEvalReport(t, f.root)
	if report.Status != string(trust.EvalPassed) || len(report.Evidence) != 6 {
		t.Fatalf("report = %#v", report)
	}
	first := report.Evidence[0]
	// The judge gave 10, but the C2 check failed in iteration 1.
	if first.Iteration != 1 || first.JudgeScore != 10 || first.Score == 10 || first.Model != "m-small" || first.Reasoning != "looks right" || len(first.Checks) != 2 || !first.Checks[0].Passed || first.Checks[1].Passed || first.Checks[1].ExitCode == 0 {
		t.Fatalf("iteration 1 evidence = %#v", first)
	}
	last := report.Evidence[5]
	if last.Iteration != 2 || last.Score != 10 || last.Model != "m-large" {
		t.Fatalf("iteration 2 evidence = %#v", last)
	}
	transcript, err := os.ReadFile(filepath.Join(f.root, filepath.FromSlash(last.Transcript)))
	if err != nil || trust.SkillContentHash(transcript) != "sha256:"+last.SHA256 || !strings.Contains(string(transcript), "wrote done.txt") {
		t.Fatalf("transcript %s: %v, sha %s", last.Transcript, err, last.SHA256)
	}
	evidence, err := os.ReadFile(filepath.Join(f.root, filepath.FromSlash(trust.EvalEvidenceRelPath("fix-bugs"))))
	if err != nil || !strings.Contains(string(evidence), "| 1 | 1 | m-small | 5/10 (judge 10) | C1 pass, C2 fail (exit 1) |") || !strings.Contains(string(evidence), last.SHA256) {
		t.Fatalf("EVIDENCE: %v\n%s", err, evidence)
	}
	skill, _ := os.ReadFile(filepath.Join(f.root, "skills", "fix-bugs", "SKILL.md"))
	if !strings.Contains(string(skill), "Revised") {
		t.Fatalf("the passing revision was not written: %s", skill)
	}
}

func TestRunTrustEvalFailsAReusedExam(t *testing.T) {
	f := scoredEvalProject(t, threeModels)
	f.touch(t, "reuse-exam", "")

	_, err := f.eval()

	if err == nil || !strings.Contains(err.Error(), "the coordinator reused the exam of an earlier iteration in iteration 2") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunTrustEvalNeedsADecisionAfterThreeIterationsBelowTen(t *testing.T) {
	f := scoredEvalProject(t, threeModels)
	f.touch(t, "never-revise", "")

	out, err := f.eval("--json")

	if ExitCode(err) != ExitNeedsDecision {
		t.Fatalf("exit = %d, err = %v", ExitCode(err), err)
	}
	var result trustEvalResult
	if jerr := json.Unmarshal([]byte(out), &result); jerr != nil || result.Outcome != trust.OutcomeNeedsDecision || result.Iterations != 3 || len(result.Evidence) != 9 || result.Report != trust.EvalReportRelPath("fix-bugs") {
		t.Fatalf("result = %#v, %v\n%s", result, jerr, out)
	}
	if !strings.Contains(result.Detail, "Candidate 1 (m-small), C2: done.txt follows the revised skill — check exited 1") {
		t.Fatalf("detail = %s", result.Detail)
	}
}

func TestRunTrustEvalNeedsTheJudgesTenToo(t *testing.T) {
	f := scoredEvalProject(t, threeModels)
	f.touch(t, "judge-score", "8")

	_, err := f.eval("--iterations", "2")

	if ExitCode(err) != ExitNeedsDecision || !strings.Contains(err.Error(), "still failed after 2 iterations") {
		t.Fatalf("exit = %d, err = %v", ExitCode(err), err)
	}
	report := readEvalReport(t, f.root)
	last := report.Evidence[len(report.Evidence)-1]
	if last.Score != 8 || last.JudgeScore != 8 || !last.Checks[1].Passed {
		t.Fatalf("last evidence = %#v", last)
	}
}

func TestRunTrustEvalPausesOnTheUsageLimitAndResumes(t *testing.T) {
	f := scoredEvalProject(t, threeModels)
	f.touch(t, "limit-judge", "")
	writeProjectFile(t, f.root, "skills/fix-bugs/SKILL.md", "---\nname: fix-bugs\n---\nRevised: write the test first.\n")

	_, err := f.eval()

	if ExitCode(err) != ExitPaused || !strings.Contains(err.Error(), "trust eval: paused by the usage limit (You've hit your 5-hour limit · resets 1:50am); nothing is approved while it is paused; rerun 'dev-trust eval --cwd "+f.root+" --resume' after it resets") {
		t.Fatalf("exit = %d, err = %v", ExitCode(err), err)
	}
	if _, serr := os.Stat(filepath.Join(f.root, filepath.FromSlash(trust.EvalResumeRelPath))); serr != nil {
		t.Fatalf("resume state: %v", serr)
	}
	if out, cerr := runTrustCapture("check", "--cwd", f.root); ExitCode(cerr) != ExitPaused || !strings.Contains(out, "skill-unproven: the eval of this version was paused by the usage limit") {
		t.Fatalf("check while paused: exit %d, output %s", ExitCode(cerr), out)
	}

	out, err := runTrustCapture("eval", "--cwd", f.root, "--resume")

	if err != nil || !strings.Contains(out, "trust eval: fix-bugs passed in 1 iteration (3 candidates)") {
		t.Fatalf("resume: err = %v, output %s", err, out)
	}
	exams := 0
	for _, call := range f.calls(t) {
		if call[0] == "exam" {
			exams++
		}
	}
	if exams != 1 {
		t.Fatalf("exams = %d, want the paused iteration's exam kept", exams)
	}
	if _, serr := os.Stat(filepath.Join(f.root, filepath.FromSlash(trust.EvalResumeRelPath))); !os.IsNotExist(serr) {
		t.Fatalf("resume state left after the pass: %v", serr)
	}
	if out, cerr := runTrustCapture("check", "--cwd", f.root); cerr != nil {
		t.Fatalf("check after the pass: %v, output %s", cerr, out)
	}
}

func TestRunTrustEvalResumeWithoutAPausedEval(t *testing.T) {
	f := scoredEvalProject(t, threeModels)

	_, err := runTrustCapture("eval", "--cwd", f.root, "--resume")

	if err == nil || !strings.Contains(err.Error(), "trust eval: no paused eval to resume in "+trust.EvalResumeRelPath+"; run 'dev-trust eval --cwd "+f.root+" --skill <skill-folder> --task <task-file>'") {
		t.Fatalf("err = %v", err)
	}
}
