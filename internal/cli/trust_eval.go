package cli

import (
	"context"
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

const trustEvalUsage = "usage: dev-trust eval --cwd <project-root> --skill <skill-folder> --task <task-file> [--candidates 1-3] [--iterations 1-3] [--model <model>] [--agent claude-code|cursor|codex] [--json]"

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
}

// trustAgents runs the eval's headless agents; tests replace it.
var trustAgents trust.AgentRunner = trust.NewClaudeRunner()

type trustEvalOptions struct {
	cwd, skill, task, model, agent string
	candidates, iterations         int
	json                           bool
}

func parseTrustEvalOptions(args []string) (trustEvalOptions, bool) {
	opts := trustEvalOptions{candidates: trust.MaxEvalAgents, iterations: trust.MaxEvalIterations}
	for i := 0; i < len(args); i += 2 {
		if args[i] == "--json" && !opts.json {
			opts.json = true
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
		case "--model":
			opts.model = value
		case "--agent":
			if value != "claude-code" && value != "cursor" && value != "codex" {
				return opts, false
			}
			opts.agent = value
		case "--candidates", "--iterations":
			n, err := strconv.Atoi(value)
			limit := trust.MaxEvalIterations
			if args[i] == "--candidates" {
				limit = trust.MaxEvalAgents
			}
			if err != nil || n < 1 || n > limit {
				return opts, false
			}
			if args[i] == "--candidates" {
				opts.candidates = n
			} else {
				opts.iterations = n
			}
		default:
			return opts, false
		}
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
	command := fmt.Sprintf("dev-trust eval --cwd %s --skill %s --task %s --candidates %d --iterations %d", quote(root), quote(opts.skill), quote(opts.task), opts.candidates, opts.iterations)
	if opts.model != "" {
		command += " --model " + quote(opts.model)
	}
	command += " --agent codex"
	return command
}

func runTrustEval(args []string, stdout io.Writer) error {
	opts, ok := parseTrustEvalOptions(args[1:])
	if !ok {
		return usageError(trustEvalUsage, args)
	}
	if !opts.json {
		_, err := evalTrustSkill(opts, stdout)
		return err
	}
	report, err := evalTrustSkill(opts, io.Discard)
	result := trustEvalResult{Schema: trustEvalSchema, Outcome: errorOutcome(err), Skill: filepath.Base(filepath.Clean(opts.skill)), Status: string(report.Status),
		Iterations: report.Iterations, Candidates: opts.candidates, Revised: report.Revised, MergedInto: report.MergedInto, MergeReason: report.MergeReason, RenamedFrom: report.RenamedFrom, Detail: report.Detail}
	if err != nil {
		result.Error = err.Error()
	}
	_ = writeTrustJSON(stdout, result)
	return err
}

// evalTrustSkill runs the eval, prints its human report to stdout, and
// returns an error tagged paused or needs_decision when it did not pass.
func evalTrustSkill(opts trustEvalOptions, stdout io.Writer) (trust.EvalReport, error) {
	root, err := trustProjectRoot(opts.cwd)
	if err != nil {
		return trust.EvalReport{}, err
	}
	rerun := trustEvalRerunCommand(root, opts)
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
	skillTasks := map[string]string{}
	for _, e := range cfg.SkillEvals {
		skillTasks[path.Clean(e.Skill)] = inRoot(e.Task)
	}
	runner, err := selectTrustEvalRunner(opts.agent, os.Getenv("CURSOR_AGENT"), os.Getenv("CODEX_THREAD_ID"), trustAgents)
	if err != nil {
		return trust.EvalReport{}, err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	name := filepath.Base(inRoot(opts.skill))
	_, _ = fmt.Fprintf(stdout, "trust eval: %s with %s, up to %s\n", name, plural(opts.candidates, "candidate"), plural(opts.iterations, "iteration"))
	report, err := trust.RunEval(ctx, trust.EvalRequest{
		Root: root, Skill: inRoot(opts.skill), Task: inRoot(opts.task),
		Candidates: opts.candidates, Iterations: opts.iterations, RecordDir: filepath.Join(root, filepath.FromSlash(trust.EvalRecordsRelPath)), Model: opts.model, SkillTasks: skillTasks,
	}, runner)
	if err != nil {
		return trust.EvalReport{}, fmt.Errorf("trust eval: %w; rerun %s", err, rerun)
	}
	switch report.Status {
	case trust.EvalPassed:
		if report.MergedInto != "" {
			proven := ""
			if old, found := cfg.SkillEvalFor(report.MergedInto); found && path.Clean(old.Task) != path.Clean(filepath.ToSlash(opts.task)) {
				proven = fmt.Sprintf(" on %s and %s, the task of %s,", filepath.ToSlash(opts.task), old.Task, report.MergedInto)
			}
			_, _ = fmt.Fprintf(stdout, "trust eval: %s does the same job as %s (%s); merged into it, the merge passed in %s (%s)%s and %s was removed; review %s before you commit it\n", name, report.MergedInto, report.MergeReason, plural(report.Iterations, "iteration"), plural(opts.candidates, "candidate"), proven, opts.skill, path.Join(report.MergedInto, trust.SkillFileName))
			if report.OldTaskMissing {
				_, _ = fmt.Fprintf(stdout, "trust eval: %s has no skill_evals task in %s, so only %s proved the merge; add its task so a later merge also proves the bug it was made for\n", report.MergedInto, trust.ConfigRelPath, filepath.ToSlash(opts.task))
			}
			return report, nil
		}
		if report.RenamedFrom != "" {
			newName, _ := trust.SkillName(filepath.Join(inRoot(opts.skill), trust.SkillFileName))
			_, _ = fmt.Fprintf(stdout, "trust eval: the name %s is taken by another skill, so %s is now named %s\n", report.RenamedFrom, opts.skill, newName)
		}
		_, _ = fmt.Fprintf(stdout, "trust eval: %s passed in %s (%s)\n", name, plural(report.Iterations, "iteration"), plural(opts.candidates, "candidate"))
		if report.Revised {
			_, _ = fmt.Fprintf(stdout, "trust eval: the passing skill is a revision, written to %s; review the change before you commit it\n", filepath.Join(opts.skill, "SKILL.md"))
		}
		return report, nil
	case trust.EvalPaused:
		return report, withOutcome(trust.OutcomePaused, fmt.Errorf("trust eval: paused by the usage limit (%s); rerun %s after it resets", report.Detail, rerun))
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
