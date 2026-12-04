package trust

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// EvalResumeRelPath is where 'dev-trust eval' keeps what a paused eval
// needs to resume with 'dev-trust eval --resume'.
const EvalResumeRelPath = ".dev-trust/eval-resume.json"

// EvalReportRelPath is the project-relative scored report of a skill's eval.
func EvalReportRelPath(skill string) string {
	return EvalRecordsRelPath + "/" + skill + "/report.json"
}

// EvalEvidenceRelPath is the project-relative EVIDENCE markdown of a skill's
// eval.
func EvalEvidenceRelPath(skill string) string {
	return EvalRecordsRelPath + "/" + skill + "/EVIDENCE.md"
}

// EvalExam is what the coordinator writes for one task of one iteration:
// the task the candidates do and the criteria with their checks.
type EvalExam struct {
	// Task is the project-relative task file the exam is written from.
	Task     string          `json:"task"`
	Prompt   string          `json:"prompt"`
	Criteria []EvalCriterion `json:"criteria"`
}

func (e EvalExam) hash() string {
	encoded, _ := json.Marshal(struct {
		Prompt   string          `json:"prompt"`
		Criteria []EvalCriterion `json:"criteria"`
	}{strings.TrimSpace(e.Prompt), e.Criteria})
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// EvalCheckResult is how one criterion's check ended in a candidate's
// workspace.
type EvalCheckResult struct {
	ID       string `json:"id"`
	Check    string `json:"check"`
	ExitCode int    `json:"exit_code"`
	Passed   bool   `json:"passed"`
	Output   string `json:"output,omitempty"`
}

// EvalEvidence is the scored evidence of one candidate in one iteration.
type EvalEvidence struct {
	Iteration int         `json:"iteration"`
	Task      string      `json:"task"`
	Candidate int         `json:"candidate"`
	Model     string      `json:"model"`
	Status    AgentStatus `json:"status"`
	// Score is 0-10: the judge's score, capped by the share of checks that
	// passed, so 10 needs the judge's 10 and every check passing.
	Score      int               `json:"score"`
	JudgeScore int               `json:"judge_score"`
	Reasoning  string            `json:"reasoning"`
	Checks     []EvalCheckResult `json:"checks"`
	// Transcript is the project-relative transcript of the candidate and
	// SHA256 the hex SHA-256 of its bytes.
	Transcript string `json:"transcript"`
	SHA256     string `json:"sha256"`
}

// EvalReportFile is the stored scored report of a skill's eval.
type EvalReportFile struct {
	Schema      string         `json:"schema"`
	Skill       string         `json:"skill"`
	Status      string         `json:"status"`
	Iterations  int            `json:"iterations"`
	Models      []string       `json:"models"`
	Coordinator string         `json:"coordinator"`
	At          string         `json:"at"`
	Evidence    []EvalEvidence `json:"evidence"`
	// Calls are every agent run of the eval so far and Usage their totals.
	Calls []EvalCall `json:"calls"`
	Usage EvalUsage  `json:"usage"`
}

type scoredState struct {
	// exams are the current iteration's exams, one per task.
	exams    []EvalExam
	hashes   []string
	evidence []EvalEvidence
}

// scoredLoop runs the iterations of a scored eval; RunEval owns the setup
// (resume, dedupe, merge) and the outcomes.
type scoredLoop struct {
	meter            *evalMeter
	req, target      EvalRequest
	name, targetName string
	tasks            []evalTask
	start            int
	agents           AgentRunner
	state            *scoredState
	current          func() []byte
	revise           func([]byte)
	pause            func(reason string, iteration int) (EvalReport, error)
	passed           func(iteration int) (EvalReport, error)
	needsDecision    func(detail string) (EvalReport, error)
}

const evalCheckTimeout = 5 * time.Minute

func (l *scoredLoop) run(ctx context.Context) (EvalReport, error) {
	st := l.state
	if len(st.evidence) == 0 {
		if err := os.RemoveAll(filepath.Join(l.req.RecordDir, l.name)); err != nil {
			return EvalReport{}, fmt.Errorf("clear the old evidence of %s: %w", l.name, err)
		}
	}
	runDir, err := os.MkdirTemp("", "dev-trust-eval-"+l.name+"-")
	if err != nil {
		return EvalReport{}, fmt.Errorf("create the candidates' folder: %w", err)
	}
	defer os.RemoveAll(runDir)
	var failures []string
	for iteration := l.start; iteration <= l.req.Iterations; iteration++ {
		st.evidence = slices.DeleteFunc(st.evidence, func(e EvalEvidence) bool { return e.Iteration >= iteration })
		// A paused iteration keeps its exams; every other iteration gets
		// fresh ones, and an exam used before fails the eval.
		if iteration != l.start || len(st.exams) != len(l.tasks) {
			earlier := st.exams
			var exams []EvalExam
			for _, t := range l.tasks {
				l.meter.at(iteration, t.rel)
				exam, limited, err := l.writeExam(ctx, t, iteration, earlier)
				if err != nil {
					return EvalReport{}, err
				}
				if limited != "" {
					// The resume writes this iteration's exams afresh, never
					// reusing the last iteration's.
					st.exams = nil
					return l.pause(limited, iteration)
				}
				if slices.Contains(st.hashes, exam.hash()) {
					return EvalReport{}, fmt.Errorf("the coordinator reused the exam of an earlier iteration in iteration %d; every iteration needs a fresh exam", iteration)
				}
				exams = append(exams, exam)
			}
			st.exams = exams
			for _, exam := range exams {
				st.hashes = append(st.hashes, exam.hash())
			}
		}
		runs := make([][]evalCandidate, len(l.tasks))
		for k := range l.tasks {
			l.meter.at(iteration, l.tasks[k].rel)
			candidates, err := runEvalCandidates(ctx, l.target, l.targetName, l.current(), st.exams[k].Prompt, filepath.Join(runDir, fmt.Sprintf("iteration-%d", iteration), fmt.Sprintf("task-%d", k+1)), l.agents, &scoredCandidates{models: l.req.Models, checks: st.exams[k].Criteria})
			if err != nil {
				return EvalReport{}, err
			}
			runs[k] = candidates
		}
		if err := ctx.Err(); err != nil {
			return EvalReport{}, stoppedEval(err)
		}
		for _, candidates := range runs {
			for _, c := range candidates {
				if c.result.Status == AgentLimited {
					return l.pause(c.result.Reason, iteration)
				}
			}
		}
		failures = nil
		var evidence []EvalEvidence
		for k := range l.tasks {
			label := ""
			if len(l.tasks) > 1 {
				label = "Task " + l.tasks[k].rel + ", "
			}
			l.meter.at(iteration, l.tasks[k].rel)
			judged, limited, err := l.judge(ctx, st.exams[k], runs[k])
			if err != nil {
				return EvalReport{}, err
			}
			if limited != "" {
				return l.pause(limited, iteration)
			}
			for i, c := range runs[k] {
				verdict, found := judged[i+1]
				e, err := l.score(iteration, k, i, c, verdict, found)
				if err != nil {
					return EvalReport{}, err
				}
				evidence = append(evidence, e)
				failures = append(failures, scoredFailures(label, e, c, st.exams[k].Criteria)...)
			}
		}
		st.evidence = append(st.evidence, evidence...)
		if len(failures) == 0 {
			return l.passed(iteration)
		}
		if iteration == l.req.Iterations {
			break
		}
		var criteria strings.Builder
		for _, exam := range st.exams {
			for _, c := range exam.Criteria {
				fmt.Fprintf(&criteria, "- %s: %s (check: %s)\n", c.ID, c.Text, c.Check)
			}
		}
		l.meter.at(iteration, "")
		revision := l.agents.Run(ctx, AgentRun{Dir: l.req.Root, Model: l.req.Model, Timeout: 10 * time.Minute, Prompt: "ROLE: revise\n" +
			"You maintain the skill below. Candidates that used it on three different models did not all score 10/10: a criterion passes only when its executable check exits 0 in the candidate's workspace, and the judge scored each candidate from 0 to 10. Rewrite the skill so every candidate meets every criterion; keep what already works. The next iteration gets a fresh exam, so fix the cause, not this exam.\n" +
			"Reply with only the full new SKILL.md, frontmatter included.\n\n## Criteria\n\n" + criteria.String() + "\n## Failures\n\n" + strings.Join(failures, "\n") + "\n\n## Skill " + l.targetName + "\n\n" + string(l.current())})
		switch revision.Status {
		case AgentLimited:
			return l.pause(revision.Reason, iteration)
		case AgentFailed:
			return EvalReport{}, fmt.Errorf("the skill could not be revised: %s", revision.Reason)
		}
		if err := ctx.Err(); err != nil {
			return EvalReport{}, stoppedEval(err)
		}
		next := stripFence(revision.Output)
		if strings.TrimSpace(next) == "" {
			return EvalReport{}, errors.New("the revision of the skill is empty")
		}
		l.revise([]byte(next))
	}
	return l.needsDecision(strings.Join(failures, "\n"))
}

func (l *scoredLoop) writeExam(ctx context.Context, t evalTask, iteration int, earlier []EvalExam) (EvalExam, string, error) {
	var previous strings.Builder
	for _, e := range earlier {
		fmt.Fprintf(&previous, "Task: %s\n", e.Prompt)
		for _, c := range e.Criteria {
			fmt.Fprintf(&previous, "- %s: %s (check: %s)\n", c.ID, c.Text, c.Check)
		}
	}
	prompt := "ROLE: exam\n" +
		fmt.Sprintf("You coordinate a skill eval, iteration %d. Write a fresh exam from the base task below: a concrete task for the candidates (a variant of the base task that is different from every earlier exam), its acceptance criteria, and for each criterion one shell command that proves it when run from the root of the candidate's copy of the project (exit 0 means met). Only these checks decide whether a criterion is met.\n", iteration) +
		"Reply with only JSON: {\"task\": \"...\", \"criteria\": [{\"id\": \"C1\", \"text\": \"...\", \"check\": \"...\"}]}\n\n## Base task\n\n" + string(t.body) + "\n## Skill " + l.targetName + "\n\n" + string(l.current())
	if previous.Len() > 0 {
		prompt += "\n## Earlier exam (write a different one)\n\n" + previous.String()
	}
	result := l.agents.Run(ctx, AgentRun{Dir: l.req.Root, Model: l.req.Model, Timeout: 10 * time.Minute, Prompt: prompt})
	switch result.Status {
	case AgentLimited:
		return EvalExam{}, result.Reason, nil
	case AgentFailed:
		return EvalExam{}, "", fmt.Errorf("the exam could not be written: %s", result.Reason)
	}
	var written struct {
		Task     string          `json:"task"`
		Criteria []EvalCriterion `json:"criteria"`
	}
	if err := json.Unmarshal([]byte(extractJSON(result.Output)), &written); err != nil || strings.TrimSpace(written.Task) == "" || len(written.Criteria) == 0 {
		return EvalExam{}, "", fmt.Errorf("the exam has no task or no criteria: %s", firstLine(result.Output))
	}
	for i := range written.Criteria {
		c := &written.Criteria[i]
		if strings.TrimSpace(c.Check) == "" {
			return EvalExam{}, "", fmt.Errorf("criterion %s of the exam has no executable check; a criterion passes only by its check", c.ID)
		}
		c.Task = t.rel
	}
	return EvalExam{Task: t.rel, Prompt: written.Task, Criteria: written.Criteria}, "", nil
}

type judgedCandidate struct {
	score     int
	reasoning string
}

func (l *scoredLoop) judge(ctx context.Context, exam EvalExam, runs []evalCandidate) (map[int]judgedCandidate, string, error) {
	var prompt strings.Builder
	prompt.WriteString("ROLE: judge\nYou judge a skill eval. Score each candidate from 0 to 10 for how well its work does the task, and give your reasoning. The executable checks already ran in each candidate's workspace; a criterion is met only when its check exited 0. Score the delivered work, not how the candidate worked: what it tested, reported or explained about its process takes no points away. 10 means the work does the task and follows the skill; every point you take away names a defect in the delivered work.\n" +
		"Reply with only JSON: {\"candidates\": [{\"candidate\": 1, \"score\": 10, \"reasoning\": \"...\"}]}\n\n## Task\n\n" + exam.Prompt + "\n\n## Criteria\n\n")
	for _, c := range exam.Criteria {
		fmt.Fprintf(&prompt, "- %s: %s (check: %s)\n", c.ID, c.Text, c.Check)
	}
	ran := 0
	for i, c := range runs {
		if c.result.Status != AgentDone {
			continue
		}
		ran++
		fmt.Fprintf(&prompt, "\n## Candidate %d\n\nFinal message:\n%s\n\nDiff:\n```diff\n%s\n```\n\nChecks:\n", i+1, c.result.Output, c.diff)
		for _, r := range c.checks {
			fmt.Fprintf(&prompt, "- %s exited %d\n", r.ID, r.ExitCode)
		}
	}
	scores := map[int]judgedCandidate{}
	if ran == 0 {
		return scores, "", nil
	}
	result := l.agents.Run(ctx, AgentRun{Dir: l.req.Root, Model: l.req.Model, Timeout: 10 * time.Minute, Prompt: prompt.String()})
	switch result.Status {
	case AgentLimited:
		return nil, result.Reason, nil
	case AgentFailed:
		return nil, "", fmt.Errorf("the judge could not run: %s", result.Reason)
	}
	if err := ctx.Err(); err != nil {
		return nil, "", stoppedEval(err)
	}
	var verdict struct {
		Candidates []struct {
			Candidate int    `json:"candidate"`
			Score     *int   `json:"score"`
			Reasoning string `json:"reasoning"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal([]byte(extractJSON(result.Output)), &verdict); err != nil || len(verdict.Candidates) == 0 {
		return nil, "", fmt.Errorf("the judge did not return scores: %s", firstLine(result.Output))
	}
	for _, c := range verdict.Candidates {
		if c.Score == nil {
			continue
		}
		scores[c.Candidate] = judgedCandidate{score: min(max(*c.Score, 0), 10), reasoning: c.Reasoning}
	}
	return scores, "", nil
}

// score records a candidate's evidence and writes its transcript.
func (l *scoredLoop) score(iteration, task, index int, c evalCandidate, judged judgedCandidate, found bool) (EvalEvidence, error) {
	e := EvalEvidence{Iteration: iteration, Task: l.tasks[task].rel, Candidate: index + 1, Model: c.model, Status: c.result.Status, Checks: c.checks}
	switch {
	case c.result.Status != AgentDone:
		e.Reasoning = "the candidate could not run: " + c.result.Reason
	case !found:
		e.Reasoning = "the judge did not score it"
	default:
		e.JudgeScore, e.Reasoning = judged.score, judged.reasoning
		passed := 0
		for _, r := range c.checks {
			if r.Passed {
				passed++
			}
		}
		e.Score = e.JudgeScore
		if len(c.checks) > 0 {
			e.Score = min(e.JudgeScore, 10*passed/len(c.checks))
		}
	}
	var t strings.Builder
	fmt.Fprintf(&t, "# Eval transcript: %s, iteration %d, task %s, candidate %d\n\nModel: %s\nStatus: %s\nScore: %d/10 (judge %d): %s\n\n## Prompt\n\n%s\n\n## Final message\n\n%s\n\n## Diff\n\n```diff\n%s\n```\n\n## Checks\n\n", l.name, iteration, e.Task, e.Candidate, e.Model, e.Status, e.Score, e.JudgeScore, e.Reasoning, c.prompt, c.result.Output+c.result.Reason, c.diff)
	for _, r := range c.checks {
		fmt.Fprintf(&t, "- %s `%s`: exit %d\n", r.ID, r.Check, r.ExitCode)
		if r.Output != "" {
			fmt.Fprintf(&t, "\n```\n%s\n```\n\n", r.Output)
		}
	}
	rel := fmt.Sprintf("%s/%s/iteration-%d/task-%d-candidate-%d.md", EvalRecordsRelPath, l.name, iteration, task+1, index+1)
	target := filepath.Join(l.req.RecordDir, l.name, fmt.Sprintf("iteration-%d", iteration), fmt.Sprintf("task-%d-candidate-%d.md", task+1, index+1))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return EvalEvidence{}, err
	}
	content := []byte(t.String())
	if err := os.WriteFile(target, content, 0o644); err != nil {
		return EvalEvidence{}, fmt.Errorf("write the transcript of candidate %d: %w", index+1, err)
	}
	sum := sha256.Sum256(content)
	e.Transcript, e.SHA256 = rel, hex.EncodeToString(sum[:])
	return e, nil
}

func scoredFailures(label string, e EvalEvidence, c evalCandidate, criteria []EvalCriterion) []string {
	who := fmt.Sprintf("%sCandidate %d (%s)", label, e.Candidate, e.Model)
	if e.Status != AgentDone {
		return []string{fmt.Sprintf("%s could not run: %s", who, c.result.Reason)}
	}
	text := map[string]string{}
	for _, crit := range criteria {
		text[crit.ID] = crit.Text
	}
	var failures []string
	for _, r := range e.Checks {
		if !r.Passed {
			failures = append(failures, fmt.Sprintf("%s, %s: %s — check exited %d", who, r.ID, text[r.ID], r.ExitCode))
		}
	}
	if e.JudgeScore < 10 {
		failures = append(failures, fmt.Sprintf("%s scored %d/10 by the judge: %s", who, e.JudgeScore, e.Reasoning))
	}
	return failures
}

// runEvalChecks runs every criterion's check in the candidate's workspace,
// with an isolated HOME.
func runEvalChecks(ctx context.Context, dir string, criteria []EvalCriterion) []EvalCheckResult {
	results := make([]EvalCheckResult, 0, len(criteria))
	for _, c := range criteria {
		results = append(results, runEvalCheck(ctx, dir, c))
	}
	return results
}

func runEvalCheck(ctx context.Context, dir string, c EvalCriterion) EvalCheckResult {
	result := EvalCheckResult{ID: c.ID, Check: c.Check, ExitCode: -1}
	home, err := os.MkdirTemp("", "dev-trust-check-home-")
	if err != nil {
		result.Output = err.Error()
		return result
	}
	defer os.RemoveAll(home)
	ctx, cancel := context.WithTimeout(ctx, evalCheckTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", c.Check)
	cmd.Dir = dir
	cmd.Env = isolatedEnv(home)
	cmd.WaitDelay = 2 * time.Second
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err = cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		result.ExitCode, result.Passed = 0, true
	case errors.As(err, &exit) && ctx.Err() == nil:
		result.ExitCode = exit.ExitCode()
	default:
		fmt.Fprintf(&out, "\n%v", err)
	}
	result.Output = strings.TrimSpace(out.String())
	if len(result.Output) > 2000 {
		result.Output = result.Output[:2000] + "\n... (output cut at 2000 bytes)"
	}
	return result
}

// cloneProject copies the project's committed state into dir, a repository
// of its own.
func cloneProject(ctx context.Context, root, dir string) error {
	if strings.HasPrefix(dir, "-") {
		return fmt.Errorf("git clone: folder %s must not start with -", dir)
	}
	if out, err := exec.CommandContext(ctx, "git", "clone", "--quiet", "--no-hardlinks", "--", root, dir).CombinedOutput(); err != nil {
		return fmt.Errorf("copy the project into %s: %v: %s", dir, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func sameModels(a, b []string) bool {
	return len(a) > 0 && slices.Equal(a, b)
}

// writeEvalEvidence writes the scored report and its EVIDENCE markdown.
func writeEvalEvidence(req EvalRequest, name string, status EvalStatus, iterations int, evidence []EvalEvidence, calls []EvalCall) error {
	dir := filepath.Join(req.RecordDir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	report := EvalReportFile{Schema: "dev-trust.eval-report/v1", Skill: name, Status: string(status), Iterations: iterations, Models: req.Models, Coordinator: req.Model, At: time.Now().UTC().Format(time.RFC3339), Evidence: evidence, Calls: calls, Usage: SummarizeEvalCalls(calls)}
	if report.Evidence == nil {
		report.Evidence = []EvalEvidence{}
	}
	if report.Calls == nil {
		report.Calls = []EvalCall{}
	}
	encoded, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "report.json"), append(encoded, '\n'), 0o644); err != nil {
		return fmt.Errorf("write the eval report of %s: %w", name, err)
	}
	var md strings.Builder
	fmt.Fprintf(&md, "# Eval evidence: %s\n\nStatus: %s after %d of up to %d iterations. Candidates: %s; coordinator and judge: %s.\n\n", name, status, iterations, req.Iterations, strings.Join(req.Models, ", "), req.Model)
	md.WriteString("A criterion passes only when its executable check exits 0 in the candidate's workspace. A candidate scores 10/10 only when the judge gives 10 and every check passes; the eval passes when all three do.\n\n")
	md.WriteString("| Iteration | Candidate | Model | Score | Checks | Transcript | SHA-256 | Task |\n|---|---|---|---|---|---|---|---|\n")
	for _, e := range evidence {
		var checks []string
		for _, r := range e.Checks {
			if r.Passed {
				checks = append(checks, r.ID+" pass")
			} else {
				checks = append(checks, fmt.Sprintf("%s fail (exit %d)", r.ID, r.ExitCode))
			}
		}
		if len(checks) == 0 {
			checks = []string{"not run"}
		}
		fmt.Fprintf(&md, "| %d | %d | %s | %d/10 (judge %d) | %s | %s | %s | %s |\n", e.Iteration, e.Candidate, e.Model, e.Score, e.JudgeScore, strings.Join(checks, ", "), e.Transcript, e.SHA256, e.Task)
	}
	writeUsageMarkdown(&md, report.Usage, report.Calls)
	if err := os.WriteFile(filepath.Join(dir, "EVIDENCE.md"), []byte(md.String()), 0o644); err != nil {
		return fmt.Errorf("write the eval evidence of %s: %w", name, err)
	}
	return nil
}
