package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/lutian/dev-trust/internal/trust"
)

type cliAgents struct {
	mu        sync.Mutex
	judgePass bool
	limitAt   string
	dedupe    string
	merge     string
	exams     int
	runs      []trust.AgentRun
	// usage makes every call report 116 tokens and $0.01.
	usage bool
}

func (a *cliAgents) Run(ctx context.Context, run trust.AgentRun) trust.AgentResult {
	result := a.play(ctx, run)
	if a.usage {
		result.Usage, result.Cost = &trust.TokenUsage{Input: 100, Output: 10, CacheRead: 5, CacheWrite: 1}, 0.01
	}
	return result
}

func (a *cliAgents) play(_ context.Context, run trust.AgentRun) trust.AgentResult {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.runs = append(a.runs, run)
	role, _, _ := strings.Cut(run.Prompt, "\n")
	role = strings.TrimPrefix(role, "ROLE: ")
	if role == a.limitAt {
		return trust.AgentResult{Status: trust.AgentLimited, Reason: "You've hit your 5-hour limit · resets 1:50am"}
	}
	switch role {
	case "exam":
		a.exams++
		return trust.AgentResult{Status: trust.AgentDone, Output: fmt.Sprintf(`{"task": "Fix the off-by-one (exam %d)", "criteria": [{"id": "C1", "text": "adds a test", "check": "test -f fix_test.go"}]}`, a.exams)}
	case "candidate":
		if a.judgePass {
			_ = os.WriteFile(filepath.Join(run.Dir, "fix_test.go"), []byte("package x\n"), 0o644)
		}
		return trust.AgentResult{Status: trust.AgentDone, Output: "done"}
	case "judge":
		score := map[bool]int{true: 10, false: 4}[a.judgePass]
		return trust.AgentResult{Status: trust.AgentDone, Output: fmt.Sprintf(`{"candidates": [{"candidate": 1, "score": %d, "reasoning": "no test"}, {"candidate": 2, "score": %d, "reasoning": "no test"}, {"candidate": 3, "score": %d, "reasoning": "no test"}]}`, score, score, score)}
	case "dedupe":
		return trust.AgentResult{Status: trust.AgentDone, Output: a.dedupe}
	case "merge":
		return trust.AgentResult{Status: trust.AgentDone, Output: a.merge}
	case "revise":
		return trust.AgentResult{Status: trust.AgentDone, Output: "---\nname: fix-bugs\n---\nRevised.\n"}
	}
	return trust.AgentResult{Status: trust.AgentDone, Output: "done"}
}

func useAgents(t *testing.T, a *cliAgents) {
	t.Helper()
	previous := trustAgents
	trustAgents = a
	t.Cleanup(func() { trustAgents = previous })
}

const cliEvalModels = "eval:\n  mode: on\n  models: [m-one, m-two, m-three]\n"

func evalProject(t *testing.T) string {
	t.Helper()
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n"+cliEvalModels)
	writeProjectFile(t, root, "skills/fix-bugs/SKILL.md", "---\nname: fix-bugs\n---\nWrite the test first.\n")
	writeProjectFile(t, root, "evals/fix-bugs.md", "Fix the off-by-one.\n")
	commitAll(t, root, "skill")
	return root
}

func TestSelectTrustEvalRunnerKeepsClaudeUnlessCursorIsAsked(t *testing.T) {
	fallback := trust.NewClaudeRunner()
	got, err := selectTrustEvalRunner("", "", "", fallback)
	if err != nil || got != fallback {
		t.Fatalf("default = %T, %v; want the Claude runner already in use", got, err)
	}
	fake := &cliAgents{}
	got, err = selectTrustEvalRunner("", "1", "", fake)
	if err != nil || got != fake {
		t.Fatalf("replaced runner = %T, %v; want it kept", got, err)
	}
	got, err = selectTrustEvalRunner("", "1", "", fallback)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.(*trust.CursorRunner); !ok {
		t.Fatalf("inside Cursor = %T, want *CursorRunner", got)
	}
	got, err = selectTrustEvalRunner("claude-code", "1", "", fallback)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.(*trust.ClaudeRunner); !ok {
		t.Fatalf("--agent claude-code = %T, want *ClaudeRunner", got)
	}
	got, err = selectTrustEvalRunner("cursor", "", "", fake)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.(*trust.CursorRunner); !ok {
		t.Fatalf("--agent cursor = %T, want *CursorRunner", got)
	}
	got, err = selectTrustEvalRunner("codex", "", "", fallback)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.(*trust.CodexRunner); !ok {
		t.Fatalf("--agent codex = %T, want *CodexRunner", got)
	}
	got, err = selectTrustEvalRunner("", "", "codex-thread", fallback)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.(*trust.CodexRunner); !ok {
		t.Fatalf("inside Codex = %T, want *CodexRunner", got)
	}
}

func TestParseTrustEvalAcceptsCodexWithoutChangingLimits(t *testing.T) {
	opts, ok := parseTrustEvalOptions([]string{"--cwd", "/tmp/project", "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md", "--agent", "codex"})
	if !ok || opts.agent != "codex" || opts.iterations != 3 {
		t.Fatalf("options = %#v, valid = %v", opts, ok)
	}
}

func TestTrustEvalRerunPreservesCodexAndLimits(t *testing.T) {
	cmd := trustEvalRerunCommand("/tmp/project", trustEvalOptions{skill: "skills/fix-bugs", task: "evals/fix-bugs.md", agent: "codex", iterations: 2})
	for _, want := range []string{"--agent codex", "--iterations 2"} {
		if !strings.Contains(cmd, want) {
			t.Fatalf("rerun command = %q, missing %q", cmd, want)
		}
	}
}

func TestRunTrustEvalWithCodexRunnerWritesPassingRecord(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake codex uses a shell script")
	}
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\neval:\n  mode: on\n")
	writeProjectFile(t, root, "skills/fix-bugs/SKILL.md", "---\nname: fix-bugs\n---\nWrite the test first.\n")
	writeProjectFile(t, root, "evals/fix-bugs.md", "Fix the off-by-one.\n")
	commitAll(t, root, "skill")
	binDir := t.TempDir()
	script := `#!/bin/sh
prompt=$(cat)
case "$prompt" in
  'ROLE: exam'*)
    printf '%s\n' '{"type":"item.completed","item":{"type":"agent_message","text":"{\"task\":\"Fix it\",\"criteria\":[{\"id\":\"C1\",\"text\":\"adds a test\",\"check\":\"test -f fix_test.go\"}]}"}}'
    ;;
  'ROLE: candidate'*)
    test -f .codex/skills/fix-bugs/SKILL.md || exit 2
    printf 'package example\n' > fix_test.go
    printf '%s\n' '{"type":"item.completed","item":{"type":"agent_message","text":"added a test"}}'
    ;;
  'ROLE: judge'*)
    printf '%s\n' '{"type":"item.completed","item":{"type":"agent_message","text":"{\"candidates\":[{\"candidate\":1,\"score\":10,\"reasoning\":\"test added\"},{\"candidate\":2,\"score\":10,\"reasoning\":\"test added\"},{\"candidate\":3,\"score\":10,\"reasoning\":\"test added\"}]}"}}'
    ;;
  *) exit 3 ;;
esac
printf '%s\n' '{"type":"turn.completed"}'
`
	if err := os.WriteFile(filepath.Join(binDir, "codex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md", "--agent", "codex")
	if err != nil || !strings.Contains(out, "passed in 1 iteration") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	record, found, err := trust.ReadEvalRecord(filepath.Join(root, trust.EvalRecordsRelPath), "fix-bugs")
	if err != nil || !found || record.Status != trust.EvalPassed || strings.Join(record.Models, ",") != "gpt-6-luna,gpt-6.1-terra,gpt-6.2-sol" {
		t.Fatalf("record = %#v, found = %v, err = %v; want the codex default trio", record, found, err)
	}
}

func TestRunTrustEvalRefusesAModelOfAnotherProvider(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\neval:\n  mode: on\n  models: [haiku, sonnet, gpt-6.2-sol]\n")
	writeProjectFile(t, root, "skills/fix-bugs/SKILL.md", "---\nname: fix-bugs\n---\nWrite the test first.\n")
	writeProjectFile(t, root, "evals/fix-bugs.md", "Fix the off-by-one.\n")
	commitAll(t, root, "skill")

	_, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md", "--agent", "claude-code")

	if err == nil || !strings.Contains(err.Error(), `eval.models: "gpt-6.2-sol" is not a claude-code model; claude-code evals run haiku, sonnet or opus`) {
		t.Fatalf("err = %v", err)
	}
	if _, found, _ := trust.ReadEvalRecord(filepath.Join(root, trust.EvalRecordsRelPath), "fix-bugs"); found {
		t.Fatal("a refused eval wrote a record")
	}
}

func TestRunTrustEvalReportsAPassingSkill(t *testing.T) {
	root := evalProject(t)
	agents := &cliAgents{judgePass: true}
	useAgents(t, agents)

	out, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md")

	if err != nil || !strings.Contains(out, "trust eval: fix-bugs passed in 1 iteration (3 candidates)") || !strings.Contains(out, "trust eval: fix-bugs with 3 candidates (m-one, m-two, m-three), up to 3 iterations") {
		t.Fatalf("err = %v, output %s", err, out)
	}
	candidates := map[string]bool{}
	for _, run := range agents.runs {
		if strings.HasPrefix(run.Prompt, "ROLE: candidate") {
			candidates[run.Model] = true
		} else if run.Model != "m-three" {
			t.Fatalf("run %q used model %q, want the coordinator m-three", run.Prompt[:12], run.Model)
		}
	}
	if len(candidates) != 3 {
		t.Fatalf("candidate models = %v", candidates)
	}
}

func TestRunTrustEvalAsksForADecisionAfterTheLastIteration(t *testing.T) {
	root := evalProject(t)
	useAgents(t, &cliAgents{judgePass: false})

	out, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md", "--iterations", "2")

	if err == nil || !strings.Contains(err.Error(), "trust eval: fix-bugs needs your decision: it still failed after 2 iterations") || !strings.Contains(out, "Candidate 1 (m-one), C1: adds a test — check exited 1") || !strings.Contains(out, "Candidate 3 (m-three) scored 4/10 by the judge: no test") {
		t.Fatalf("err = %v, output %s", err, out)
	}
	if !strings.Contains(err.Error(), "dev-trust eval --cwd") {
		t.Fatalf("err = %v, want the rerun command", err)
	}
}

func TestRunTrustEvalPausesOnTheUsageLimit(t *testing.T) {
	t.Setenv("CODEX_THREAD_ID", "")
	root := evalProject(t)
	useAgents(t, &cliAgents{limitAt: "exam"})

	_, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md")

	if err == nil || !strings.Contains(err.Error(), "trust eval: paused by the usage limit (You've hit your 5-hour limit · resets 1:50am); nothing is approved while it is paused; rerun 'dev-trust eval --cwd "+root+" --resume'") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunTrustEvalRejectsBadOptions(t *testing.T) {
	root := evalProject(t)
	useAgents(t, &cliAgents{})
	for _, args := range [][]string{
		{"eval", "--cwd", root, "--task", "evals/fix-bugs.md"},
		{"eval", "--cwd", root, "--skill", "skills/fix-bugs"},
		{"eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md", "--candidates", "4"},
		{"eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md", "--iterations", "x"},
	} {
		if _, err := runTrustCapture(args...); err == nil || !strings.Contains(err.Error(), "usage: dev-trust eval --cwd <project-root> --skill <skill-folder> --task <task-file>") {
			t.Fatalf("args %q: err = %v", args, err)
		}
	}
	if _, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/none", "--task", "evals/fix-bugs.md"); err == nil || !strings.Contains(err.Error(), "trust eval: skills/none has no SKILL.md") {
		t.Fatalf("missing skill: err = %v", err)
	}
}

func TestRunTrustEvalMergesADuplicateSkillIntoTheExistingOne(t *testing.T) {
	root := evalProject(t)
	enableTrust(t, root, "version: 1\nenabled: true\nskill_evals:\n  - skill: skills/fix-bugs\n    task: evals/fix-bugs.md\n"+cliEvalModels)
	commitAll(t, root, "trust")
	writeProjectFile(t, root, "skills/test-first/SKILL.md", "---\nname: test-first\n---\nTest first.\n")
	useAgents(t, &cliAgents{judgePass: true, merge: "---\nname: fix-bugs\n---\nMerged.\n", dedupe: `{"duplicate_of": "skills/fix-bugs", "why": "both write the test first"}`})

	writeProjectFile(t, root, "evals/test-first.md", "Fix the empty-list crash.\n")
	out, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/test-first", "--task", "evals/test-first.md")

	want := "trust eval: test-first does the same job as skills/fix-bugs (both write the test first); merged into it, the merge passed in 1 iteration (3 candidates) on evals/test-first.md and evals/fix-bugs.md, the task of skills/fix-bugs, and skills/test-first was removed; review skills/fix-bugs/SKILL.md before you commit it"
	if err != nil || !strings.Contains(out, want) {
		t.Fatalf("err = %v, output %s\nwant %s", err, out, want)
	}
	if out, err := runTrustCapture("check", "--cwd", root); err != nil {
		t.Fatalf("check after the merge: err = %v, output %s", err, out)
	}
}

func TestRunTrustEvalRenamesASkillThatReusesAName(t *testing.T) {
	root := evalProject(t)
	writeProjectFile(t, root, "skills/fix-bugs-v2/SKILL.md", "---\nname: fix-bugs\n---\nDeploy.\n")
	useAgents(t, &cliAgents{judgePass: true, dedupe: `{"duplicate_of": "", "why": "deploys"}`})

	out, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/fix-bugs-v2", "--task", "evals/fix-bugs.md")

	want := "trust eval: the name fix-bugs is taken by another skill, so skills/fix-bugs-v2 is now named fix-bugs-v2"
	if err != nil || !strings.Contains(out, want) || !strings.Contains(out, "trust eval: fix-bugs-v2 passed in 1 iteration") {
		t.Fatalf("err = %v, output %s\nwant %s", err, out, want)
	}
}

func TestRunTrustEvalSaysWhenTheMergedIntoSkillHasNoTask(t *testing.T) {
	root := evalProject(t)
	writeProjectFile(t, root, "skills/test-first/SKILL.md", "---\nname: test-first\n---\nTest first.\n")
	useAgents(t, &cliAgents{judgePass: true, merge: "---\nname: fix-bugs\n---\nMerged.\n", dedupe: `{"duplicate_of": "skills/fix-bugs", "why": "same"}`})

	out, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/test-first", "--task", "evals/fix-bugs.md")

	want := "trust eval: skills/fix-bugs has no skill_evals task in .dev-trust/trust.yaml, so only evals/fix-bugs.md proved the merge; add its task so a later merge also proves the bug it was made for"
	if err != nil || !strings.Contains(out, want) {
		t.Fatalf("err = %v, output %s\nwant %s", err, out, want)
	}
}

// L29: the live run scored a candidate 9/10 for how it worked, though its
// script met every criterion. The judge scores the delivered work only.
func TestRunTrustEvalJudgeScoresTheDeliveredWorkOnly(t *testing.T) {
	root := evalProject(t)
	agents := &cliAgents{judgePass: true}
	useAgents(t, agents)

	if out, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md"); err != nil {
		t.Fatalf("eval: %v\n%s", err, out)
	}

	for _, run := range agents.runs {
		if strings.HasPrefix(run.Prompt, "ROLE: judge") {
			if !strings.Contains(run.Prompt, "Score the delivered work, not how the candidate worked") || !strings.Contains(run.Prompt, "every point you take away names a defect in the delivered work") {
				t.Fatalf("judge prompt does not limit the score to the delivered work:\n%s", run.Prompt)
			}
			return
		}
	}
	t.Fatal("no judge run")
}

func TestRunTrustEvalReportsTheTokensOfEveryIterationAndModel(t *testing.T) {
	root := evalProject(t)
	useAgents(t, &cliAgents{judgePass: false, usage: true})

	out, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md", "--iterations", "2")

	if ExitCode(err) != ExitNeedsDecision {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{
		"trust eval: usage iteration 1: 696 tokens in 6 calls (m-three, m-one, m-two)",
		"trust eval: usage iteration 2: 580 tokens in 5 calls (m-three, m-one, m-two)",
		"trust eval: usage total: 1276 tokens (input 1100, output 110, cache read 55, cache write 11) in 11 calls, $0.11 reported",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
	var report struct {
		Calls []trust.EvalCall `json:"calls"`
		Usage trust.EvalUsage  `json:"usage"`
	}
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(trust.EvalReportRelPath("fix-bugs"))))
	if err != nil || json.Unmarshal(content, &report) != nil {
		t.Fatalf("report: %v", err)
	}
	if len(report.Calls) != 11 || report.Usage.TotalTokens != 1276 || len(report.Usage.Iterations) != 2 || report.Usage.Iterations[1].TotalTokens != 580 {
		t.Fatalf("report usage = %+v, %d calls", report.Usage, len(report.Calls))
	}
	roles := map[string]int{}
	for _, c := range report.Calls {
		roles[c.Role]++
		if c.Role == "candidate" && (c.Candidate < 1 || c.Model != []string{"m-one", "m-two", "m-three"}[c.Candidate-1]) {
			t.Fatalf("candidate call = %+v", c)
		}
		if c.Role != "candidate" && c.Model != "m-three" || c.TotalTokens != 116 || c.Task != "evals/fix-bugs.md" && c.Role != "revise" {
			t.Fatalf("call = %+v", c)
		}
	}
	if roles["exam"] != 2 || roles["candidate"] != 6 || roles["judge"] != 2 || roles["revise"] != 1 {
		t.Fatalf("roles = %v", roles)
	}
	evidence, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(trust.EvalEvidenceRelPath("fix-bugs"))))
	if !strings.Contains(string(evidence), "## Token usage") || !strings.Contains(string(evidence), "| 2 | 5 | m-three, m-one, m-two | 580 |") {
		t.Fatalf("EVIDENCE.md:\n%s", evidence)
	}
}

func TestRunTrustEvalJSONCarriesTheUsage(t *testing.T) {
	root := evalProject(t)
	useAgents(t, &cliAgents{judgePass: true, usage: true})

	out, _ := runTrustCapture("eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md", "--json")

	var result struct {
		Usage trust.EvalUsage `json:"usage"`
	}
	if err := json.Unmarshal([]byte(out), &result); err != nil || result.Usage.TotalTokens != 580 || result.Usage.Calls != 5 {
		t.Fatalf("usage = %+v, err = %v, out %s", result.Usage, err, out)
	}
}

func budgetEvalProject(t *testing.T, budget int) string {
	t.Helper()
	root := newTrustGitRoot(t)
	enableTrust(t, root, fmt.Sprintf("version: 1\nenabled: true\n%s  budget_tokens: %d\n", cliEvalModels, budget))
	writeProjectFile(t, root, "skills/fix-bugs/SKILL.md", "---\nname: fix-bugs\n---\nWrite the test first.\n")
	writeProjectFile(t, root, "evals/fix-bugs.md", "Fix the off-by-one.\n")
	commitAll(t, root, "skill")
	return root
}

func TestRunTrustEvalPausesWhenTheTokenBudgetIsSpent(t *testing.T) {
	root := budgetEvalProject(t, 600)
	agents := &cliAgents{judgePass: false, usage: true}
	useAgents(t, agents)

	out, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md")

	// 116 tokens a call: exam, 3 candidates and the judge spend 580, the
	// revision starts under 600 and ends at 696, so iteration 2 never starts.
	if ExitCode(err) != ExitPaused || !strings.Contains(err.Error(), "trust eval: paused: the token budget is spent (696 of 600 tokens); nothing is approved while it is paused; raise eval.budget_tokens in .dev-trust/trust.yaml and rerun 'dev-trust eval --cwd "+root+" --resume'") {
		t.Fatalf("err = %v", err)
	}
	if len(agents.runs) != 6 || !strings.Contains(out, "trust eval: usage total: 696 tokens") {
		t.Fatalf("%d runs, output %s", len(agents.runs), out)
	}
	record, _, _ := trust.ReadEvalRecord(filepath.Join(root, trust.EvalRecordsRelPath), "fix-bugs")
	if record.Status != trust.EvalPaused || !record.BudgetSpent || len(record.Calls) != 6 {
		t.Fatalf("record = %+v", record)
	}
}

func TestRunTrustEvalResumeKeepsCountingTheSpentBudget(t *testing.T) {
	root := budgetEvalProject(t, 600)
	agents := &cliAgents{judgePass: false, usage: true}
	useAgents(t, agents)
	_, _ = runTrustCapture("eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md")

	_, err := runTrustCapture("eval", "--cwd", root, "--resume")

	if ExitCode(err) != ExitPaused || !strings.Contains(err.Error(), "the token budget is spent (696 of 600 tokens)") || len(agents.runs) != 6 {
		t.Fatalf("a resume on a spent budget ran %d agents, err = %v", len(agents.runs), err)
	}

	writeProjectFile(t, root, trust.ConfigRelPath, "version: 1\nenabled: true\n"+cliEvalModels+"  budget_tokens: 100000\n")
	out, err := runTrustCapture("eval", "--cwd", root, "--resume")

	if ExitCode(err) != ExitNeedsDecision || !strings.Contains(out, "trust eval: usage total: 1972 tokens") || !strings.Contains(out, "in 17 calls") {
		t.Fatalf("err = %v, output %s", err, out)
	}
}

// loopOffProject has skill_evals and models but no eval.mode: the loop is off.
func loopOffProject(t *testing.T) string {
	t.Helper()
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\nskill_evals:\n  - skill: skills/fix-bugs\n    task: evals/fix-bugs.md\neval:\n  models: [m-one, m-two, m-three]\n")
	writeProjectFile(t, root, "skills/fix-bugs/SKILL.md", "---\nname: fix-bugs\n---\nWrite the test first.\n")
	writeProjectFile(t, root, "evals/fix-bugs.md", "Fix the off-by-one.\n")
	commitAll(t, root, "skill")
	return root
}

func TestRunTrustEvalWithTheLoopOffRecordsTheSkillUnevaluated(t *testing.T) {
	root := loopOffProject(t)
	agents := &cliAgents{judgePass: true}
	useAgents(t, agents)

	out, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md")

	want := "trust eval: fix-bugs recorded as unevaluated: the eval loop is off (eval.mode in .dev-trust/trust.yaml), so no agent ran; prove it later with 'dev-trust eval --cwd " + root + " --skill skills/fix-bugs --task evals/fix-bugs.md --full'"
	if err != nil || !strings.Contains(out, want) {
		t.Fatalf("err = %v, output %s\nwant %s", err, out, want)
	}
	if len(agents.runs) != 0 {
		t.Fatalf("the loop is off but %d agents ran", len(agents.runs))
	}
	record, found, _ := trust.ReadEvalRecord(filepath.Join(root, trust.EvalRecordsRelPath), "fix-bugs")
	if !found || record.Status != trust.EvalUnevaluated || record.ContentHash != trust.SkillContentHash([]byte("---\nname: fix-bugs\n---\nWrite the test first.\n")) {
		t.Fatalf("record = %+v", record)
	}

	out, err = runTrustCapture("eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md", "--json")
	var result trustEvalResult
	if jsonErr := json.Unmarshal([]byte(out), &result); err != nil || jsonErr != nil || result.Status != "unevaluated" || result.Outcome != "passed" {
		t.Fatalf("err = %v, json = %s", err, out)
	}
}

func TestRunTrustEvalFullRunsTheLoopWhileItIsOff(t *testing.T) {
	root := loopOffProject(t)
	agents := &cliAgents{judgePass: true}
	useAgents(t, agents)

	out, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md", "--full")

	if err != nil || !strings.Contains(out, "trust eval: fix-bugs passed in 1 iteration (3 candidates)") || len(agents.runs) == 0 {
		t.Fatalf("err = %v, %d runs, output %s", err, len(agents.runs), out)
	}
	record, _, _ := trust.ReadEvalRecord(filepath.Join(root, trust.EvalRecordsRelPath), "fix-bugs")
	if record.Status != trust.EvalPassed {
		t.Fatalf("record = %+v", record)
	}

	// The loop off never downgrades the pass of the same version.
	out, err = runTrustCapture("eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md")
	record, _, _ = trust.ReadEvalRecord(filepath.Join(root, trust.EvalRecordsRelPath), "fix-bugs")
	if err != nil || record.Status != trust.EvalPassed || !strings.Contains(out, "trust eval: fix-bugs already passed the eval loop in this version; nothing to record") {
		t.Fatalf("err = %v, record = %+v, output %s", err, record, out)
	}
}

func TestRunTrustEvalListShowsTheEvalStatusOfEverySkill(t *testing.T) {
	root := loopOffProject(t)
	useAgents(t, &cliAgents{})
	writeProjectFile(t, root, trust.ConfigRelPath, "version: 1\nenabled: true\nskill_evals:\n  - skill: skills/fix-bugs\n    task: evals/fix-bugs.md\n  - skill: skills/trim\n    task: evals/trim.md\n")
	writeProjectFile(t, root, "skills/trim/SKILL.md", "---\nname: trim\n---\nTrim.\n")
	if _, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md"); err != nil {
		t.Fatal(err)
	}

	out, err := runTrustCapture("eval", "--cwd", root, "--list")

	if err != nil || !strings.Contains(out, "trust eval: skills/fix-bugs unevaluated (task evals/fix-bugs.md)") || !strings.Contains(out, "trust eval: skills/trim none (task evals/trim.md)") {
		t.Fatalf("err = %v, output %s", err, out)
	}
	writeProjectFile(t, root, "skills/fix-bugs/SKILL.md", "---\nname: fix-bugs\n---\nChanged.\n")
	out, _ = runTrustCapture("eval", "--cwd", root, "--list", "--json")
	var list struct {
		Schema string `json:"schema"`
		Skills []struct {
			Skill, Task, Status string
		} `json:"skills"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil || list.Schema != "dev-trust.eval-list/v1" || len(list.Skills) != 2 || list.Skills[0].Status != "stale" || list.Skills[1].Status != "none" {
		t.Fatalf("list = %+v, err = %v, out %s", list, err, out)
	}
}
