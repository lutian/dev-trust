package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/lutian/dev-trust/internal/trust"
)

const trustEvalUsage = "usage: dev-trust eval --cwd <project-root> --skill <skill-folder> --task <task-file> [--iterations 1-3] [--agent claude-code|cursor|codex] [--full] [--json] | dev-trust eval --cwd <project-root> <--resume|--list> [--json]; the loop runs with eval.mode: on or --full"

const trustEvalSchema = "dev-trust.eval-result/v1"

// trustEvalResult is what eval --json prints.
type trustEvalResult struct {
	Schema      string `json:"schema"`
	Outcome     string `json:"outcome"`
	Skill       string `json:"skill"`
	Status      string `json:"status"`
	Iterations  int    `json:"iterations"`
	Candidates  int    `json:"candidates"`
	Revised     bool   `json:"revised,omitempty"`
	MergedInto  string `json:"merged_into,omitempty"`
	MergeReason string `json:"merge_reason,omitempty"`
	RenamedFrom string `json:"renamed_from,omitempty"`
	Detail      string `json:"detail,omitempty"`
	Error       string `json:"error,omitempty"`
	// Models are the candidates' models, Report the scored eval report and
	// Evidence its score, checks and transcript per iteration and candidate.
	Models   []string             `json:"models,omitempty"`
	Report   string               `json:"report,omitempty"`
	Evidence []trust.EvalEvidence `json:"evidence,omitempty"`
	// Usage is what the eval's agent runs spent, per iteration and overall.
	Usage *trust.EvalUsage `json:"usage,omitempty"`
}

// trustAgents runs the eval's headless agents; tests replace it.
var trustAgents trust.AgentRunner = trust.NewClaudeRunner()

type trustEvalOptions struct {
	cwd, skill, task, agent string
	iterations              int
	json, resume            bool
	// full runs the eval loop whatever eval.mode says; list prints the
	// eval status of every skill_evals entry.
	full, list bool
	// models are the candidates' models, read from the configuration.
	models []string
}

// trustEvalResume is what a paused eval leaves for 'dev-trust eval --resume'.
type trustEvalResume struct {
	Schema     string `json:"schema"`
	Skill      string `json:"skill"`
	Task       string `json:"task"`
	Iterations int    `json:"iterations"`
	Agent      string `json:"agent,omitempty"`
}

const trustEvalResumeSchema = "dev-trust.eval-resume/v1"

func readTrustEvalResume(root string) (trustEvalResume, error) {
	var state trustEvalResume
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(trust.EvalResumeRelPath)))
	if err == nil {
		err = json.Unmarshal(content, &state)
	}
	if err != nil || state.Skill == "" || state.Task == "" {
		return state, fmt.Errorf("trust eval: no paused eval to resume in %s; run 'dev-trust eval --cwd %s --skill <skill-folder> --task <task-file>'", trust.EvalResumeRelPath, root)
	}
	if state.Iterations < 1 || state.Iterations > trust.MaxEvalIterations {
		state.Iterations = trust.MaxEvalIterations
	}
	return state, nil
}

// keepTrustEvalResume writes the resume state of a paused eval, and removes
// the state of this skill once its eval ends another way.
func keepTrustEvalResume(root string, opts trustEvalOptions, paused bool) error {
	target := filepath.Join(root, filepath.FromSlash(trust.EvalResumeRelPath))
	if !paused {
		if current, err := readTrustEvalResume(root); err == nil && path.Clean(current.Skill) == path.Clean(filepath.ToSlash(opts.skill)) {
			if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("trust eval: remove %s: %w", trust.EvalResumeRelPath, err)
			}
		}
		return nil
	}
	encoded, _ := json.MarshalIndent(trustEvalResume{Schema: trustEvalResumeSchema, Skill: filepath.ToSlash(opts.skill), Task: filepath.ToSlash(opts.task), Iterations: opts.iterations, Agent: opts.agent}, "", "  ")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return fmt.Errorf("trust eval: write %s: %w", trust.EvalResumeRelPath, err)
	}
	if err := os.WriteFile(target, append(encoded, '\n'), 0o644); err != nil {
		return fmt.Errorf("trust eval: write %s: %w", trust.EvalResumeRelPath, err)
	}
	return nil
}

func parseTrustEvalOptions(args []string) (trustEvalOptions, bool) {
	opts := trustEvalOptions{iterations: trust.MaxEvalIterations}
	for i := 0; i < len(args); i += 2 {
		if args[i] == "--json" && !opts.json {
			opts.json = true
			i--
			continue
		}
		if args[i] == "--resume" && !opts.resume {
			opts.resume = true
			i--
			continue
		}
		if args[i] == "--full" && !opts.full {
			opts.full = true
			i--
			continue
		}
		if args[i] == "--list" && !opts.list {
			opts.list = true
			i--
			continue
		}
		if i+1 >= len(args) {
			return opts, false
		}
		value := args[i+1]
		switch args[i] {
		case "--cwd":
			opts.cwd = value
		case "--skill":
			opts.skill = value
		case "--task":
			opts.task = value
		case "--agent":
			if value != "claude-code" && value != "cursor" && value != "codex" {
				return opts, false
			}
			opts.agent = value
		case "--iterations":
			n, err := strconv.Atoi(value)
			if err != nil || n < 1 || n > trust.MaxEvalIterations {
				return opts, false
			}
			opts.iterations = n
		default:
			return opts, false
		}
	}
	if opts.list {
		return opts, strings.TrimSpace(opts.cwd) != "" && opts.skill == "" && opts.task == "" && !opts.resume && !opts.full && opts.agent == ""
	}
	if opts.resume {
		return opts, strings.TrimSpace(opts.cwd) != "" && opts.skill == "" && opts.task == "" && !opts.full
	}
	return opts, strings.TrimSpace(opts.cwd) != "" && strings.TrimSpace(opts.skill) != "" && strings.TrimSpace(opts.task) != ""
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func trustEvalRerunCommand(root string, opts trustEvalOptions) string {
	if opts.agent != "codex" && (opts.agent != "" || os.Getenv("CODEX_THREAD_ID") == "" || os.Getenv("CURSOR_AGENT") == "1") {
		return fmt.Sprintf("'dev-trust eval --cwd %s --skill %s --task %s'", root, opts.skill, opts.task)
	}
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'" }
	command := fmt.Sprintf("dev-trust eval --cwd %s --skill %s --task %s --iterations %d --agent codex", quote(root), quote(opts.skill), quote(opts.task), opts.iterations)
	return command
}

func runTrustEval(args []string, stdout io.Writer) error {
	opts, ok := parseTrustEvalOptions(args[1:])
	if !ok {
		return usageError(trustEvalUsage, args)
	}
	if opts.list {
		return listTrustEvals(opts, stdout)
	}
	if !opts.json {
		_, err := evalTrustSkill(&opts, stdout)
		return err
	}
	report, err := evalTrustSkill(&opts, io.Discard)
	result := trustEvalResult{Schema: trustEvalSchema, Outcome: errorOutcome(err), Skill: filepath.Base(filepath.Clean(opts.skill)), Status: string(report.Status),
		Iterations: report.Iterations, Candidates: len(opts.models), Revised: report.Revised, MergedInto: report.MergedInto, MergeReason: report.MergeReason, RenamedFrom: report.RenamedFrom, Detail: report.Detail,
		Models: opts.models, Report: report.Report, Evidence: report.Evidence}
	if report.Usage.Calls > 0 {
		result.Usage = &report.Usage
	}
	if err != nil {
		result.Error = err.Error()
	}
	_ = writeTrustJSON(stdout, result)
	return err
}

// evalTrustSkill runs the eval, prints its human report to stdout, and
// returns an error tagged paused or needs_decision when it did not pass.
func evalTrustSkill(opts *trustEvalOptions, stdout io.Writer) (trust.EvalReport, error) {
	root, err := trustProjectRoot(opts.cwd)
	if err != nil {
		return trust.EvalReport{}, err
	}
	if opts.resume {
		state, err := readTrustEvalResume(root)
		if err != nil {
			return trust.EvalReport{}, err
		}
		opts.skill, opts.task, opts.iterations = state.Skill, state.Task, state.Iterations
		if opts.agent == "" {
			opts.agent = state.Agent
		}
	}
	rerun := trustEvalRerunCommand(root, *opts)
	inRoot := func(p string) string {
		if filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(root, filepath.FromSlash(p))
	}
	if _, err := os.Stat(filepath.Join(inRoot(opts.skill), "SKILL.md")); err != nil {
		return trust.EvalReport{}, fmt.Errorf("trust eval: %s has no SKILL.md; pass the skill's folder and rerun %s", opts.skill, rerun)
	}
	if _, err := os.Stat(inRoot(opts.task)); err != nil {
		return trust.EvalReport{}, fmt.Errorf("trust eval: task %s cannot be read: %v; write the task the candidates do and rerun %s", opts.task, err, rerun)
	}
	cfg, _, err := trust.Load(root)
	if err != nil {
		return trust.EvalReport{}, err
	}
	if !cfg.Eval.LoopOn() && !opts.full && !opts.resume {
		name := filepath.Base(inRoot(opts.skill))
		wrote, err := trust.RecordUnevaluated(filepath.Join(root, filepath.FromSlash(trust.EvalRecordsRelPath)), inRoot(opts.skill))
		if err != nil {
			return trust.EvalReport{}, fmt.Errorf("trust eval: %w; rerun %s", err, rerun)
		}
		if err := keepTrustEvalResume(root, *opts, false); err != nil {
			return trust.EvalReport{}, err
		}
		if !wrote {
			_, _ = fmt.Fprintf(stdout, "trust eval: %s already passed the eval loop in this version; nothing to record\n", name)
			return trust.EvalReport{Status: trust.EvalPassed}, nil
		}
		_, _ = fmt.Fprintf(stdout, "trust eval: %s recorded as unevaluated: the eval loop is off (eval.mode in %s), so no agent ran; prove it later with %s\n", name, trust.ConfigRelPath, trustEvalFullCommand(rerun))
		return trust.EvalReport{Status: trust.EvalUnevaluated}, nil
	}
	skillTasks := map[string]string{}
	for _, e := range cfg.SkillEvals {
		skillTasks[path.Clean(e.Skill)] = inRoot(e.Task)
	}
	var runner trust.AgentRunner
	if len(cfg.Eval.Agent) > 0 {
		if opts.agent != "" {
			return trust.EvalReport{}, usageProblem(trustEvalUsage, []string{"eval"}, fmt.Sprintf("--agent %s and eval.agent in %s both choose the agent; drop one", opts.agent, trust.ConfigRelPath))
		}
		if runner, err = trust.NewCommandRunner(cfg.Eval); err != nil {
			return trust.EvalReport{}, fmt.Errorf("trust eval: %w; fix %s and rerun %s", err, trust.ConfigRelPath, rerun)
		}
	} else if runner, err = selectTrustEvalRunner(opts.agent, os.Getenv("CURSOR_AGENT"), os.Getenv("CODEX_THREAD_ID"), trustAgents); err != nil {
		return trust.EvalReport{}, err
	}
	settings, err := cfg.Eval.ForProvider(trustEvalProvider(runner))
	if err != nil {
		return trust.EvalReport{}, fmt.Errorf("trust eval: %w; then rerun %s", err, rerun)
	}
	if err := settings.RequireModels(); err != nil {
		return trust.EvalReport{}, fmt.Errorf("trust eval: %w; then rerun %s", err, rerun)
	}
	opts.models = settings.Models
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	name := filepath.Base(inRoot(opts.skill))
	candidates := len(opts.models)
	_, _ = fmt.Fprintf(stdout, "trust eval: %s with %s (%s), up to %s\n", name, plural(candidates, "candidate"), strings.Join(opts.models, ", "), plural(opts.iterations, "iteration"))
	report, err := trust.RunEval(ctx, trust.EvalRequest{
		Root: root, Skill: inRoot(opts.skill), Task: inRoot(opts.task),
		Candidates: candidates, Iterations: opts.iterations, RecordDir: filepath.Join(root, filepath.FromSlash(trust.EvalRecordsRelPath)), Model: settings.CoordinatorModel(), Models: opts.models, SkillTasks: skillTasks, BudgetTokens: settings.BudgetTokens,
	}, runner)
	printTrustEvalUsage(stdout, report.Usage)
	if err != nil {
		return report, fmt.Errorf("trust eval: %w; rerun %s", err, rerun)
	}
	if err := keepTrustEvalResume(root, *opts, report.Status == trust.EvalPaused); err != nil {
		return report, err
	}
	if report.Report != "" {
		_, _ = fmt.Fprintf(stdout, "trust eval: scored evidence in %s and %s\n", report.Report, path.Join(path.Dir(report.Report), "EVIDENCE.md"))
	}
	switch report.Status {
	case trust.EvalPassed:
		if report.MergedInto != "" {
			proven := ""
			if old, found := cfg.SkillEvalFor(report.MergedInto); found && path.Clean(old.Task) != path.Clean(filepath.ToSlash(opts.task)) {
				proven = fmt.Sprintf(" on %s and %s, the task of %s,", filepath.ToSlash(opts.task), old.Task, report.MergedInto)
			}
			_, _ = fmt.Fprintf(stdout, "trust eval: %s does the same job as %s (%s); merged into it, the merge passed in %s (%s)%s and %s was removed; review %s before you commit it\n", name, report.MergedInto, report.MergeReason, plural(report.Iterations, "iteration"), plural(candidates, "candidate"), proven, opts.skill, path.Join(report.MergedInto, trust.SkillFileName))
			if report.OldTaskMissing {
				_, _ = fmt.Fprintf(stdout, "trust eval: %s has no skill_evals task in %s, so only %s proved the merge; add its task so a later merge also proves the bug it was made for\n", report.MergedInto, trust.ConfigRelPath, filepath.ToSlash(opts.task))
			}
			return report, nil
		}
		if report.RenamedFrom != "" {
			newName, _ := trust.SkillName(filepath.Join(inRoot(opts.skill), trust.SkillFileName))
			_, _ = fmt.Fprintf(stdout, "trust eval: the name %s is taken by another skill, so %s is now named %s\n", report.RenamedFrom, opts.skill, newName)
		}
		_, _ = fmt.Fprintf(stdout, "trust eval: %s passed in %s (%s)\n", name, plural(report.Iterations, "iteration"), plural(candidates, "candidate"))
		if report.Revised {
			_, _ = fmt.Fprintf(stdout, "trust eval: the passing skill is a revision, written to %s; review the change before you commit it\n", filepath.Join(opts.skill, "SKILL.md"))
		}
		return report, nil
	case trust.EvalPaused:
		if report.BudgetSpent {
			return report, withOutcome(trust.OutcomePaused, fmt.Errorf("trust eval: paused: %s; nothing is approved while it is paused; raise eval.budget_tokens in %s and rerun 'dev-trust eval --cwd %s --resume'", report.Detail, trust.ConfigRelPath, root))
		}
		return report, withOutcome(trust.OutcomePaused, fmt.Errorf("trust eval: paused by the usage limit (%s); nothing is approved while it is paused; rerun 'dev-trust eval --cwd %s --resume' after it resets", report.Detail, root))
	case trust.EvalNeedsDecision:
		if report.MergedInto != "" {
			_, _ = fmt.Fprintf(stdout, "%s\n", report.Detail)
			return report, withOutcome(trust.OutcomeNeedsDecision, fmt.Errorf("trust eval: %s needs your decision: it does the same job as %s (%s), and their merge still failed after %s; both skills are unchanged; change them or the task and rerun %s", name, report.MergedInto, report.MergeReason, plural(report.Iterations, "iteration"), rerun))
		}
		fallthrough
	default:
		_, _ = fmt.Fprintf(stdout, "%s\n", report.Detail)
		return report, withOutcome(trust.OutcomeNeedsDecision, fmt.Errorf("trust eval: %s needs your decision: it still failed after %s; change the skill or the task and rerun %s", name, plural(report.Iterations, "iteration"), rerun))
	}
}

// trustEvalFullCommand is the rerun command with --full.
func trustEvalFullCommand(rerun string) string {
	if command, quoted := strings.CutSuffix(rerun, "'"); quoted && strings.HasPrefix(rerun, "'dev-trust") {
		return command + " --full'"
	}
	return rerun + " --full"
}

const trustEvalListSchema = "dev-trust.eval-list/v1"

// listTrustEvals prints the eval status of every skill_evals entry.
func listTrustEvals(opts trustEvalOptions, stdout io.Writer) error {
	root, err := trustProjectRoot(opts.cwd)
	if err != nil {
		return err
	}
	cfg, _, err := trust.Load(root)
	if err != nil {
		return err
	}
	list, err := trust.ListSkillEvals(root, cfg)
	if err != nil {
		return fmt.Errorf("trust eval: %w", err)
	}
	if opts.json {
		return writeTrustJSON(stdout, struct {
			Schema string                  `json:"schema"`
			Skills []trust.SkillEvalStatus `json:"skills"`
		}{trustEvalListSchema, list})
	}
	if len(list) == 0 {
		_, _ = fmt.Fprintf(stdout, "trust eval: no skill_evals in %s\n", trust.ConfigRelPath)
	}
	for _, s := range list {
		_, _ = fmt.Fprintf(stdout, "trust eval: %s %s (task %s)\n", s.Skill, s.Status, s.Task)
	}
	return nil
}

// printTrustEvalUsage prints the tokens of every iteration (0 is the
// setup) and the total.
func printTrustEvalUsage(stdout io.Writer, usage trust.EvalUsage) {
	if usage.Calls == 0 {
		return
	}
	for _, it := range usage.Iterations {
		label := fmt.Sprintf("iteration %d", it.Iteration)
		if it.Iteration == 0 {
			label = "setup"
		}
		_, _ = fmt.Fprintf(stdout, "trust eval: usage %s: %d tokens in %s (%s)\n", label, it.TotalTokens, plural(it.Calls, "call"), strings.Join(it.Models, ", "))
	}
	t := usage.Tokens
	line := fmt.Sprintf("trust eval: usage total: %d tokens (input %d, output %d, cache read %d, cache write %d) in %s", usage.TotalTokens, t.Input, t.Output, t.CacheRead, t.CacheWrite, plural(usage.Calls, "call"))
	if usage.CostUSD > 0 {
		line += fmt.Sprintf(", $%.2f reported", usage.CostUSD)
	}
	if usage.UnreportedCalls > 0 {
		line += fmt.Sprintf("; %s reported no usage", plural(usage.UnreportedCalls, "call"))
	}
	_, _ = fmt.Fprintln(stdout, line)
}

// trustEvalProvider is the provider whose models a built-in runner runs;
// any other runner (a custom eval.agent template, a test fake) has none.
func trustEvalProvider(runner trust.AgentRunner) trust.EvalProvider {
	switch runner.(type) {
	case *trust.ClaudeRunner:
		return trust.ProviderClaudeCode
	case *trust.CodexRunner:
		return trust.ProviderCodex
	case *trust.CursorRunner:
		return trust.ProviderCursor
	}
	return ""
}

// selectTrustEvalRunner uses the current agent when the caller did not select
// one. A test-supplied runner is never replaced by ambient session variables.
func selectTrustEvalRunner(explicit, cursorAgent, codexThread string, fallback trust.AgentRunner) (trust.AgentRunner, error) {
	switch explicit {
	case "":
		if cursorAgent == "1" {
			if _, ok := fallback.(*trust.ClaudeRunner); ok {
				return trust.NewCursorRunner(), nil
			}
		}
		if codexThread != "" {
			if _, ok := fallback.(*trust.ClaudeRunner); ok {
				return trust.NewCodexRunner(), nil
			}
		}
		return fallback, nil
	case "claude-code":
		return trust.NewClaudeRunner(), nil
	case "cursor":
		return trust.NewCursorRunner(), nil
	case "codex":
		return trust.NewCodexRunner(), nil
	default:
		return nil, usageProblem(trustEvalUsage, []string{"eval"}, fmt.Sprintf("--agent %q is not claude-code, cursor or codex", explicit))
	}
}
