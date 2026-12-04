package trust

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// EvalStatus is how a skill eval ended.
type EvalStatus string

const (
	// EvalPassed means every candidate met every criterion of the exam.
	EvalPassed EvalStatus = "passed"
	// EvalNeedsDecision means the last iteration still failed; a person
	// decides what happens to the skill.
	EvalNeedsDecision EvalStatus = "needs-decision"
	// EvalPaused means a usage limit stopped the eval; rerun it after reset.
	EvalPaused EvalStatus = "paused"
	// EvalUnevaluated means the eval loop is off: the skill was recorded
	// without any agent run, to be proven later with --full.
	EvalUnevaluated EvalStatus = "unevaluated"
)

// EvalRecordsRelPath is where eval records live, committed with the project
// so the check can run in CI as well as on the developer's machine.
const EvalRecordsRelPath = ".dev-trust/evals"

// MaxEvalAgents and MaxEvalIterations are the limits the user set for evals.
const (
	MaxEvalAgents     = 3
	MaxEvalIterations = 3
)

// EvalCandidateTools are what a candidate may use inside its worktree.
var EvalCandidateTools = []string{"Read", "Write", "Edit", "Bash", "Glob", "Grep"}

// EvalRequest describes one eval of a skill against a task.
type EvalRequest struct {
	Root string
	// Skill is the folder with SKILL.md; its base name is the skill name.
	Skill      string
	Task       string
	Candidates int
	Iterations int
	// RecordDir is where the outcome is stored, normally
	// <project>/.dev-trust/evals so it is committed with the skill.
	RecordDir        string
	Model            string
	CandidateTimeout time.Duration
	// SkillTasks maps project-relative skill folders to the task file
	// their eval runs (skill_evals), so a merge into an existing skill is
	// also proven on the task that skill was made for.
	SkillTasks map[string]string
	// mergeFrom is the new skill folder whose supporting files go with a
	// merge, so candidates get every file the merged rules point to.
	mergeFrom    string
	mergeRenames map[string]string
	// Models, when set, are the candidates' distinct models (one per
	// candidate) and switch on the scored eval: a fresh exam with
	// executable checks each iteration, a 0-10 score per candidate, and
	// evidence per iteration and candidate. Model then runs the coordinator.
	Models []string
	// BudgetTokens caps what this skill version may spend, the calls of a
	// paused run included; 0 means no cap.
	BudgetTokens int64
}

// EvalReport is what RunEval found.
type EvalReport struct {
	Status     EvalStatus
	Iterations int
	// Revised is true when the passing skill is a coordinator revision,
	// already written back to SKILL.md.
	Revised bool
	Detail  string
	// MergedInto names the existing skill a duplicate was merged into, and
	// MergeReason why the two do the same job.
	MergedInto  string
	MergeReason string
	// OldTaskMissing is true when the skill a duplicate was merged into
	// has no task in skill_evals, so only the new task proved the merge.
	OldTaskMissing bool
	// RenamedFrom is the taken name a new skill had before it got a free
	// one (already written to its SKILL.md).
	RenamedFrom string
	// Evidence is the scored evidence of every iteration and candidate, and
	// Report the project-relative eval report holding it (scored evals).
	Evidence []EvalEvidence
	Report   string
	// Calls are every agent run of the eval and Usage what they spent,
	// whatever the outcome.
	Calls []EvalCall
	Usage EvalUsage
	// BudgetSpent is true when the eval paused on its token budget.
	BudgetSpent bool
}

// EvalRecord is the stored outcome for a skill; ContentHash ties a pass to
// the exact SKILL.md it proved.
type EvalRecord struct {
	Schema      string     `json:"schema"`
	Skill       string     `json:"skill"`
	ContentHash string     `json:"content_hash"`
	Status      EvalStatus `json:"status"`
	Iterations  int        `json:"iterations"`
	Detail      string     `json:"detail,omitempty"`
	At          string     `json:"at"`
	// A paused eval keeps its exam, the revision under test and the
	// iteration to rerun, so the next run resumes instead of paying again.
	Exam            []EvalCriterion `json:"exam,omitempty"`
	Revision        string          `json:"revision,omitempty"`
	ResumeIteration int             `json:"resume_iteration,omitempty"`
	// A merge in progress keeps where it goes, why, and the hash of that
	// skill when the merge was written, so a changed target is not resumed.
	MergedInto  string `json:"merged_into,omitempty"`
	MergeReason string `json:"merge_reason,omitempty"`
	TargetHash  string `json:"target_hash,omitempty"`
	// A paused scored eval keeps its models, the exams of the iteration to
	// rerun, the hash of every exam used so far (an exam is never reused),
	// and the evidence of the iterations already done.
	Models     []string       `json:"models,omitempty"`
	Exams      []EvalExam     `json:"exams,omitempty"`
	ExamHashes []string       `json:"exam_hashes,omitempty"`
	Evidence   []EvalEvidence `json:"evidence,omitempty"`
	// A paused eval keeps the agent runs it paid for, so a resume keeps
	// counting them against the token budget; BudgetSpent says the budget,
	// not the usage limit, paused it.
	Calls       []EvalCall `json:"calls,omitempty"`
	BudgetSpent bool       `json:"budget_spent,omitempty"`
}

// SkillContentHash identifies one version of a SKILL.md.
func SkillContentHash(content []byte) string {
	sum := sha256.Sum256(content)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func evalRecordPath(recordDir, skill string) string {
	return filepath.Join(recordDir, skill+".json")
}

// ReadEvalRecord returns the stored outcome of the skill's latest eval.
// ParseEvalRecord decodes a stored eval record.
func ParseEvalRecord(content []byte) (EvalRecord, error) {
	var record EvalRecord
	if err := json.Unmarshal(content, &record); err != nil {
		return EvalRecord{}, err
	}
	return record, nil
}

func ReadEvalRecord(recordDir, skill string) (EvalRecord, bool, error) {
	content, err := os.ReadFile(evalRecordPath(recordDir, skill))
	if errors.Is(err, fs.ErrNotExist) {
		return EvalRecord{}, false, nil
	}
	if err != nil {
		return EvalRecord{}, false, err
	}
	var record EvalRecord
	if err := json.Unmarshal(content, &record); err != nil {
		return EvalRecord{}, false, fmt.Errorf("read the eval record of %s: %w", skill, err)
	}
	return record, true, nil
}

func writeEvalRecord(recordDir string, record EvalRecord) error {
	record.Schema = "dev-trust.eval/v1"
	record.At = time.Now().UTC().Format(time.RFC3339)
	encoded, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	target := evalRecordPath(recordDir, record.Skill)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, append(encoded, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}

// EvalCriterion is one acceptance criterion of an eval's exam.
type EvalCriterion struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	// Task is the project-relative task file the criterion belongs to.
	Task string `json:"task,omitempty"`
	// Check is the shell command that proves the criterion in a
	// candidate's workspace: it passes only when the command exits 0.
	Check string `json:"check,omitempty"`
}

// evalTask is one task an eval proves the skill on, with its exam.
type evalTask struct {
	rel      string
	body     []byte
	criteria []EvalCriterion
}

func projectRel(root, p string) string {
	if rel, err := filepath.Rel(root, p); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(p)
}

type evalCandidate struct {
	result AgentResult
	diff   string
	model  string
	prompt string
	checks []EvalCheckResult
}

type evalVerdict struct {
	Candidates []struct {
		Candidate int `json:"candidate"`
		Criteria  []struct {
			ID   string `json:"id"`
			Pass bool   `json:"pass"`
			Why  string `json:"why"`
		} `json:"criteria"`
	} `json:"candidates"`
}

// RunEval writes an exam for the task, has candidates do it with the skill
// in their own worktrees, has a judge score them, and revises the skill
// until it passes or the iterations run out.
func RunEval(ctx context.Context, req EvalRequest, agents AgentRunner) (EvalReport, error) {
	meter := newEvalMeter(agents, req.BudgetTokens)
	report, err := runEval(ctx, req, meter)
	report.Calls = meter.snapshot()
	report.Usage = SummarizeEvalCalls(report.Calls)
	return report, err
}

func runEval(ctx context.Context, req EvalRequest, meter *evalMeter) (EvalReport, error) {
	var agents AgentRunner = meter
	scored := len(req.Models) > 0
	if scored {
		if err := (EvalSettings{Models: req.Models}).RequireModels(); err != nil {
			return EvalReport{}, err
		}
		req.Candidates = len(req.Models)
	}
	if req.Candidates < 1 || req.Candidates > MaxEvalAgents || req.Iterations < 1 || req.Iterations > MaxEvalIterations {
		return EvalReport{}, fmt.Errorf("candidates must be between 1 and %d and iterations between 1 and %d, got %d and %d", MaxEvalAgents, MaxEvalIterations, req.Candidates, req.Iterations)
	}
	name := filepath.Base(req.Skill)
	skillFile := filepath.Join(req.Skill, SkillFileName)
	original, err := os.ReadFile(skillFile)
	if err != nil {
		return EvalReport{}, fmt.Errorf("read the skill: %w", err)
	}
	task, err := os.ReadFile(req.Task)
	if err != nil {
		return EvalReport{}, fmt.Errorf("read the task: %w", err)
	}
	if req.CandidateTimeout == 0 {
		req.CandidateTimeout = 30 * time.Minute
	}
	hash := SkillContentHash(original)
	// A paused run of this version already spent its calls: they count
	// against the budget and stay in the report.
	if previous, found, err := ReadEvalRecord(req.RecordDir, name); err == nil && found && previous.Status == EvalPaused && previous.ContentHash == hash {
		meter.seed(previous.Calls)
	}
	var examDoc struct {
		Criteria []EvalCriterion `json:"criteria"`
	}
	current, revised, start := original, false, 1
	// target is where the proven skill lands: the skill itself, or the
	// existing skill a duplicate is merged into.
	target := req
	targetName, targetFile := name, skillFile
	var merge evalMerge
	renamedFrom := ""
	useTarget := func(m evalMerge) error {
		merge = m
		target.Skill = filepath.Join(req.Root, filepath.FromSlash(m.into))
		target.mergeFrom = req.Skill
		renames, err := mergeRenames(req.Skill, target.Skill, name)
		if err != nil {
			return err
		}
		merge.renames, target.mergeRenames = renames, renames
		targetName, targetFile = filepath.Base(target.Skill), filepath.Join(target.Skill, SkillFileName)
		return nil
	}
	resumed := false
	var sc scoredState
	if previous, found, err := ReadEvalRecord(req.RecordDir, name); err == nil && found && previous.Status == EvalPaused && previous.ContentHash == hash && (len(previous.Exam) > 0 || (scored && sameModels(previous.Models, req.Models))) {
		if previous.MergedInto == "" || mergeTargetUnchanged(req.Root, previous) {
			resumed = true
			if previous.MergedInto != "" {
				if err := useTarget(evalMerge{into: previous.MergedInto, why: previous.MergeReason, targetHash: previous.TargetHash}); err != nil {
					return EvalReport{}, err
				}
			}
			examDoc.Criteria, start = previous.Exam, previous.ResumeIteration
			sc = scoredState{exams: previous.Exams, hashes: previous.ExamHashes, evidence: previous.Evidence}
			if previous.Revision != "" {
				current, revised = []byte(previous.Revision), true
			}
		}
	}
	record := func(status EvalStatus, iterations int, detail string) EvalRecord {
		return EvalRecord{Skill: name, ContentHash: hash, Status: status, Iterations: iterations, Detail: detail, MergedInto: merge.into, MergeReason: merge.why, TargetHash: merge.targetHash}
	}
	pause := func(reason string, iteration int) (EvalReport, error) {
		paused := record(EvalPaused, iteration, reason)
		paused.Exam, paused.ResumeIteration = examDoc.Criteria, max(iteration, 1)
		paused.Calls, paused.BudgetSpent = meter.snapshot(), meter.budgetHit()
		if revised {
			paused.Revision = string(current)
		}
		report := EvalReport{Status: EvalPaused, Iterations: iteration, Detail: reason, MergedInto: merge.into, MergeReason: merge.why, BudgetSpent: paused.BudgetSpent}
		// Only a pause inside the iterations resumes a scored eval; one in
		// the dedupe or the merge starts over.
		if scored && iteration >= 1 {
			paused.Models, paused.Exams, paused.ExamHashes, paused.Evidence = req.Models, sc.exams, sc.hashes, sc.evidence
			if err := writeEvalEvidence(req, name, EvalPaused, iteration, sc.evidence, meter.snapshot()); err != nil {
				return EvalReport{}, err
			}
			report.Evidence, report.Report = sc.evidence, EvalReportRelPath(name)
		}
		return report, writeEvalRecord(req.RecordDir, paused)
	}

	if !resumed {
		verdict, err := dedupeSkill(ctx, req, original, agents)
		switch {
		case err != nil:
			return EvalReport{}, err
		case verdict.limited != "":
			return pause(verdict.limited, 0)
		case verdict.duplicateOf != "":
			existing, err := os.ReadFile(filepath.Join(req.Root, filepath.FromSlash(verdict.duplicateOf), SkillFileName))
			if err != nil {
				return EvalReport{}, fmt.Errorf("read %s: %w", verdict.duplicateOf, err)
			}
			if err := useTarget(evalMerge{into: verdict.duplicateOf, why: verdict.why, targetHash: SkillContentHash(existing)}); err != nil {
				return EvalReport{}, err
			}
			merged, limited, err := mergeSkills(ctx, req, verdict, existing, original, merge.renames, agents)
			switch {
			case err != nil:
				return EvalReport{}, err
			case limited != "":
				return pause(limited, 0)
			}
			current, revised = merged, true
		case verdict.nameUsedBy != "":
			// A different job under a taken name: give it a free name, so
			// both skills can be installed, instead of asking.
			renamedFrom = verdict.name
			current, revised = setSkillName(current, freeSkillName(name, verdict.taken)), true
		}
	}
	tasks := []evalTask{{rel: projectRel(req.Root, req.Task), body: task}}
	oldTaskMissing := false
	if merge.into != "" {
		old, found := req.SkillTasks[merge.into]
		switch {
		case !found:
			oldTaskMissing = true
		case filepath.Clean(old) != filepath.Clean(req.Task):
			body, err := os.ReadFile(old)
			if err != nil {
				return EvalReport{}, fmt.Errorf("read the task of %s: %w", merge.into, err)
			}
			tasks = append(tasks, evalTask{rel: projectRel(req.Root, old), body: body})
		}
	}
	passed := func(iteration int) (EvalReport, error) {
		if revised {
			if err := os.WriteFile(targetFile, current, 0o644); err != nil {
				return EvalReport{}, fmt.Errorf("write the passing revision of the skill: %w", err)
			}
		}
		report := EvalReport{Status: EvalPassed, Iterations: iteration, Revised: revised, MergedInto: merge.into, MergeReason: merge.why, OldTaskMissing: oldTaskMissing, RenamedFrom: renamedFrom}
		if scored {
			if err := writeEvalEvidence(req, name, EvalPassed, iteration, sc.evidence, meter.snapshot()); err != nil {
				return EvalReport{}, err
			}
			report.Evidence, report.Report = sc.evidence, EvalReportRelPath(name)
		}
		if err := writeEvalRecord(req.RecordDir, EvalRecord{Skill: targetName, ContentHash: SkillContentHash(current), Status: EvalPassed, Iterations: iteration, Models: req.Models}); err != nil {
			return EvalReport{}, err
		}
		if merge.into != "" {
			// Only one skill may solve a problem: the merged-away one goes,
			// after its supporting files join the skill it was merged into.
			if err := copySupportingFiles(req.Skill, target.Skill, merge.renames); err != nil {
				return EvalReport{}, fmt.Errorf("move the files of %s into %s: %w; %s was kept", req.Skill, merge.into, err, req.Skill)
			}
			if err := os.RemoveAll(req.Skill); err != nil {
				return EvalReport{}, fmt.Errorf("remove %s after merging it into %s: %w", req.Skill, merge.into, err)
			}
			if err := os.Remove(evalRecordPath(req.RecordDir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return EvalReport{}, fmt.Errorf("remove the record of %s after merging it: %w", name, err)
			}
		}
		return report, nil
	}
	needsDecision := func(detail string) (EvalReport, error) {
		report := EvalReport{Status: EvalNeedsDecision, Iterations: req.Iterations, Detail: detail, MergedInto: merge.into, MergeReason: merge.why, OldTaskMissing: oldTaskMissing}
		if scored {
			if err := writeEvalEvidence(req, name, EvalNeedsDecision, req.Iterations, sc.evidence, meter.snapshot()); err != nil {
				return EvalReport{}, err
			}
			report.Evidence, report.Report = sc.evidence, EvalReportRelPath(name)
		}
		return report, writeEvalRecord(req.RecordDir, record(EvalNeedsDecision, req.Iterations, detail))
	}
	if scored {
		loop := scoredLoop{meter: meter, req: req, target: target, name: name, targetName: targetName, tasks: tasks, start: start, agents: agents, state: &sc,
			current: func() []byte { return current }, revise: func(next []byte) { current, revised = next, true },
			pause: pause, passed: passed, needsDecision: needsDecision}
		return loop.run(ctx)
	}
	for _, c := range examDoc.Criteria {
		for k := range tasks {
			if c.Task == tasks[k].rel || (c.Task == "" && k == 0) {
				tasks[k].criteria = append(tasks[k].criteria, c)
			}
		}
	}
	for k := range tasks {
		if len(tasks[k].criteria) > 0 {
			continue
		}
		meter.at(start, tasks[k].rel)
		exam := agents.Run(ctx, AgentRun{Dir: req.Root, Model: req.Model, Timeout: 10 * time.Minute, Prompt: "ROLE: exam\n" +
			"You write the exam for a skill eval. Read the task and the skill below and write the acceptance criteria an independent judge can check from a candidate's final message and diff alone. Each criterion is one observable outcome.\n" +
			"Reply with only JSON: {\"criteria\": [{\"id\": \"C1\", \"text\": \"...\"}]}\n\n## Task\n\n" + string(tasks[k].body) + "\n## Skill " + targetName + "\n\n" + string(current)})
		switch exam.Status {
		case AgentLimited:
			return pause(exam.Reason, 0)
		case AgentFailed:
			return EvalReport{}, fmt.Errorf("the exam could not be written: %s", exam.Reason)
		}
		var written struct {
			Criteria []EvalCriterion `json:"criteria"`
		}
		if err := json.Unmarshal([]byte(extractJSON(exam.Output)), &written); err != nil || len(written.Criteria) == 0 {
			return EvalReport{}, fmt.Errorf("the exam has no criteria: %s", firstLine(exam.Output))
		}
		for _, c := range written.Criteria {
			c.Task = tasks[k].rel
			tasks[k].criteria = append(tasks[k].criteria, c)
			examDoc.Criteria = append(examDoc.Criteria, c)
		}
	}
	var criteria strings.Builder
	for _, t := range tasks {
		if len(tasks) > 1 {
			fmt.Fprintf(&criteria, "Task %s:\n", t.rel)
		}
		for _, c := range t.criteria {
			fmt.Fprintf(&criteria, "- %s: %s\n", c.ID, c.Text)
		}
	}

	// Candidate worktrees live outside the repository: Claude Code refuses
	// writes under a .git directory, where the state folder is.
	runDir, err := os.MkdirTemp("", "dev-trust-eval-"+name+"-")
	if err != nil {
		return EvalReport{}, fmt.Errorf("create the candidates' folder: %w", err)
	}
	defer os.RemoveAll(runDir)
	var failures []string
	for iteration := start; iteration <= req.Iterations; iteration++ {
		runs := make([][]evalCandidate, len(tasks))
		for k, t := range tasks {
			meter.at(iteration, t.rel)
			candidates, err := runEvalCandidates(ctx, target, targetName, current, string(t.body), filepath.Join(runDir, fmt.Sprintf("iteration-%d", iteration), fmt.Sprintf("task-%d", k+1)), agents, nil)
			if err != nil {
				return EvalReport{}, err
			}
			runs[k] = candidates
		}
		// A stop by the caller is not an outcome: candidates it cancelled
		// must not count as failures, and the stored record stays as it was.
		if err := ctx.Err(); err != nil {
			return EvalReport{}, stoppedEval(err)
		}
		// A usage limit pauses the whole eval even when another candidate
		// failed, so no paid work is thrown away as an error.
		for _, candidates := range runs {
			for _, c := range candidates {
				if c.result.Status == AgentLimited {
					return pause(c.result.Reason, iteration)
				}
			}
		}
		failures = nil
		for k, t := range tasks {
			label := ""
			if len(tasks) > 1 {
				label = "Task " + t.rel + ", "
			}
			var taskCriteria strings.Builder
			for _, c := range t.criteria {
				fmt.Fprintf(&taskCriteria, "- %s: %s\n", c.ID, c.Text)
			}
			var ran []int
			var judgePrompt strings.Builder
			judgePrompt.WriteString("ROLE: judge\nYou judge a skill eval. For each candidate, decide for every criterion whether its final message and diff show the outcome. Judge only what is shown.\n" +
				"Reply with only JSON: {\"candidates\": [{\"candidate\": 1, \"criteria\": [{\"id\": \"C1\", \"pass\": true, \"why\": \"...\"}]}]}\n\n## Task " + t.rel + "\n\n" + string(t.body) + "\n## Criteria\n\n")
			judgePrompt.WriteString(taskCriteria.String())
			for i, c := range runs[k] {
				if c.result.Status == AgentFailed {
					failures = append(failures, fmt.Sprintf("%sCandidate %d could not run: %s", label, i+1, c.result.Reason))
					continue
				}
				ran = append(ran, i+1)
				fmt.Fprintf(&judgePrompt, "\n## Candidate %d\n\nFinal message:\n%s\n\nDiff:\n```diff\n%s\n```\n", i+1, c.result.Output, c.diff)
			}
			if len(ran) == 0 {
				continue
			}
			meter.at(iteration, t.rel)
			judged := agents.Run(ctx, AgentRun{Dir: req.Root, Model: req.Model, Timeout: 10 * time.Minute, Prompt: judgePrompt.String()})
			switch judged.Status {
			case AgentLimited:
				return pause(judged.Reason, iteration)
			case AgentFailed:
				return EvalReport{}, fmt.Errorf("the judge could not run: %s", judged.Reason)
			}
			if err := ctx.Err(); err != nil {
				return EvalReport{}, stoppedEval(err)
			}
			var v evalVerdict
			if err := json.Unmarshal([]byte(extractJSON(judged.Output)), &v); err != nil || len(v.Candidates) == 0 {
				return EvalReport{}, fmt.Errorf("the judge did not return a verdict: %s", firstLine(judged.Output))
			}
			for _, f := range evalFailures(v, t.criteria, ran) {
				failures = append(failures, label+f)
			}
		}
		if len(failures) == 0 {
			return passed(iteration)
		}
		if iteration == req.Iterations {
			break
		}
		meter.at(iteration, "")
		revision := agents.Run(ctx, AgentRun{Dir: req.Root, Model: req.Model, Timeout: 10 * time.Minute, Prompt: "ROLE: revise\n" +
			"You maintain the skill below. Candidates that used it failed these criteria of the exam. Rewrite the skill so the next candidates meet every criterion; keep what already works.\n" +
			"Reply with only the full new SKILL.md, frontmatter included.\n\n## Criteria\n\n" + criteria.String() + "\n## Failures\n\n" + strings.Join(failures, "\n") + "\n\n## Skill " + targetName + "\n\n" + string(current)})
		switch revision.Status {
		case AgentLimited:
			return pause(revision.Reason, iteration)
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
		current, revised = []byte(next), true
	}
	return needsDecision(strings.Join(failures, "\n"))
}

func stoppedEval(cause error) error {
	return fmt.Errorf("the eval was stopped (%v); the stored record is unchanged, rerun the same command to resume", cause)
}

// scoredCandidates give each candidate of a scored eval its own model and
// the exam's checks, run in its workspace once it is done.
type scoredCandidates struct {
	models []string
	checks []EvalCriterion
}

func runEvalCandidates(ctx context.Context, req EvalRequest, name string, skill []byte, task, dir string, agents AgentRunner, scored *scoredCandidates) ([]evalCandidate, error) {
	dirs := make([]string, req.Candidates)
	bases := make([]string, req.Candidates)
	defer func() {
		for _, d := range dirs {
			if d == "" {
				continue
			}
			if scored != nil {
				_ = os.RemoveAll(d)
			} else {
				_ = RemoveWorktree(context.Background(), req.Root, d)
			}
		}
	}()
	for i := range dirs {
		wt := filepath.Join(dir, fmt.Sprintf("candidate-%d", i+1))
		if err := os.MkdirAll(filepath.Dir(wt), 0o755); err != nil {
			return nil, err
		}
		// A scored candidate works in its own copy of the project, so
		// nothing it does reaches the project's repository.
		if scored != nil {
			if err := cloneProject(ctx, req.Root, wt); err != nil {
				return nil, err
			}
		} else if err := AddWorktree(ctx, req.Root, wt, "HEAD"); err != nil {
			return nil, err
		}
		dirs[i] = wt
		if err := installEvalSkill(req, name, skill, wt); err != nil {
			return nil, err
		}
		base, err := snapshotEvalHarness(ctx, wt)
		if err != nil {
			return nil, err
		}
		bases[i] = base
	}
	results := make([]evalCandidate, len(dirs))
	prompt := "ROLE: candidate\n" +
		"You are working in a git worktree of this project. Use the skill " + name + " to do the task below. When you are done, reply with a short summary of what you did.\n\n## Task\n\n" + task
	var wg sync.WaitGroup
	for i, wt := range dirs {
		results[i].model, results[i].prompt = req.Model, prompt
		if scored != nil {
			results[i].model = scored.models[i]
		}
		wg.Add(1)
		go func(i int, wt string) {
			defer wg.Done()
			results[i].result = agents.Run(ctx, AgentRun{Dir: wt, Model: results[i].model, Skill: name, Tools: EvalCandidateTools, Timeout: req.CandidateTimeout, Prompt: prompt, Candidate: i + 1})
		}(i, wt)
	}
	wg.Wait()
	for i, wt := range dirs {
		if results[i].result.Status != AgentDone {
			continue
		}
		diff, err := worktreeDiff(ctx, wt, bases[i])
		if err != nil {
			return nil, err
		}
		results[i].diff = diff
		if scored != nil {
			results[i].checks = runEvalChecks(ctx, wt, scored.checks)
		}
	}
	return results, nil
}

func snapshotEvalHarness(ctx context.Context, wt string) (string, error) {
	dir, err := os.MkdirTemp("", "dev-trust-index-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	env := append(os.Environ(), "GIT_INDEX_FILE="+filepath.Join(dir, "index"))
	var out []byte
	for _, args := range [][]string{{"read-tree", "HEAD"}, {"add", "-A"}, {"write-tree"}} {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", wt}, args...)...)
		cmd.Env = env
		out, err = cmd.CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("snapshot installed skill: %w: %s", err, out)
		}
	}
	return strings.TrimSpace(string(out)), nil
}

// installEvalSkill copies the skill folder into the worktree's project
// skills, with SKILL.md replaced by the version under test. Claude Code reads
// Each candidate receives identical skill bytes at each runtime's project
// installation locations, including .codex/skills for Codex.
func installEvalSkill(req EvalRequest, name string, skill []byte, worktree string) error {
	for _, root := range []string{".claude", ".cursor", ".codex"} {
		if err := installEvalSkillAt(req, skill, filepath.Join(worktree, root, "skills", name)); err != nil {
			return err
		}
	}
	return nil
}

func installEvalSkillAt(req EvalRequest, skill []byte, target string) error {
	source := req.Skill
	err := filepath.WalkDir(source, func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(source, p)
		if entry.IsDir() {
			return os.MkdirAll(filepath.Join(target, rel), 0o755)
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		content, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(target, rel), content, 0o644)
	})
	if err == nil && req.mergeFrom != "" {
		err = copySupportingFiles(req.mergeFrom, target, req.mergeRenames)
	}
	if err != nil {
		return fmt.Errorf("install the skill in %s: %w", target, err)
	}
	return os.WriteFile(filepath.Join(target, "SKILL.md"), skill, 0o644)
}

const maxEvalDiff = 20000

// worktreeDiff compares candidate work with the installed harness snapshot,
// including committed work and edits to skills other than the exam installation.
func worktreeDiff(ctx context.Context, wt, base string) (string, error) {
	if out, err := exec.CommandContext(ctx, "git", "-C", wt, "add", "-A").CombinedOutput(); err != nil {
		return "", fmt.Errorf("stage the work of %s: %v: %s", wt, err, strings.TrimSpace(string(out)))
	}
	out, err := exec.CommandContext(ctx, "git", "-C", wt, "diff", "--cached", base, "--", ".").Output()
	if err != nil {
		return "", fmt.Errorf("diff the work of %s: %v", wt, err)
	}
	diff := string(out)
	if len(diff) > maxEvalDiff {
		diff = diff[:maxEvalDiff] + "\n... (diff cut at 20000 bytes)"
	}
	return diff, nil
}

func evalFailures(v evalVerdict, criteria []EvalCriterion, ran []int) []string {
	text := map[string]string{}
	for _, c := range criteria {
		text[c.ID] = c.Text
	}
	judged := map[int]bool{}
	var failures []string
	for _, c := range v.Candidates {
		judged[c.Candidate] = true
		seen := map[string]bool{}
		for _, r := range c.Criteria {
			seen[r.ID] = true
			if !r.Pass {
				failures = append(failures, fmt.Sprintf("Candidate %d, %s: %s — %s", c.Candidate, r.ID, text[r.ID], r.Why))
			}
		}
		for _, crit := range criteria {
			if !seen[crit.ID] {
				failures = append(failures, fmt.Sprintf("Candidate %d, %s: %s — the judge did not score it", c.Candidate, crit.ID, crit.Text))
			}
		}
	}
	for _, i := range ran {
		if !judged[i] {
			failures = append(failures, fmt.Sprintf("Candidate %d — the judge did not score it", i))
		}
	}
	return failures
}

// extractJSON takes the outermost JSON object from an agent's answer, which
// may wrap it in prose or a code fence.
func extractJSON(s string) string {
	start, end := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if start < 0 || end < start {
		return s
	}
	return s[start : end+1]
}

func stripFence(s string) string {
	trimmed := strings.TrimSpace(s)
	if !strings.HasPrefix(trimmed, "```") {
		return s
	}
	_, body, _ := strings.Cut(trimmed, "\n")
	if i := strings.LastIndex(body, "```"); i >= 0 {
		body = body[:i]
	}
	return body
}
