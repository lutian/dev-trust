package trust

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// EvalSettings configure the agents of a skill eval (the eval section of
// trust.yaml). Every eval runs MaxEvalAgents candidates on distinct models.
type EvalSettings struct {
	// Agent is the command template of every eval agent: the prompt goes
	// on stdin, the final answer comes on stdout, and {model} is replaced
	// by the model of the run, e.g. [claude, -p, --model, "{model}"].
	// Empty runs the built-in runner of the current agent.
	Agent []string `yaml:"agent,omitempty"`
	// Models are the candidates' models, one per candidate.
	Models []string `yaml:"models,omitempty"`
	// Coordinator is the model that writes the exams, judges and revises
	// the skill; empty uses the last of Models.
	Coordinator string `yaml:"coordinator,omitempty"`
	// LimitPatterns are regular expressions that, matched in the output of
	// a run that exited nonzero, mean the account's usage ran out: the eval
	// pauses instead of failing. Claude Code's own messages always match.
	LimitPatterns []string `yaml:"limit_patterns,omitempty"`
	// Mode is "on" to run the eval loop; "off" or empty (the default)
	// records a skill as unevaluated without any agent run.
	Mode string `yaml:"mode,omitempty"`
	// BudgetTokens caps the tokens one skill version may spend in an eval,
	// resumes included; 0 means no cap.
	BudgetTokens int64 `yaml:"budget_tokens,omitempty"`
}

const modelPlaceholder = "{model}"

// apiRateLimitPattern is the Anthropic API's own rate-limit error, which
// Claude Code prints when the account's rate limit stops a run.
var apiRateLimitPattern = regexp.MustCompile(`\brate_limit_error\b`)

func (s EvalSettings) validate() error {
	if len(s.Agent) > 0 {
		found := false
		for _, arg := range s.Agent {
			found = found || strings.Contains(arg, modelPlaceholder)
		}
		if !found || strings.TrimSpace(s.Agent[0]) == "" {
			return fmt.Errorf("eval.agent must contain {model} and start with the command, for example [claude, -p, --model, \"{model}\"]")
		}
	}
	if _, err := compileLimitPatterns(s.LimitPatterns); err != nil {
		return err
	}
	if s.Mode != "" && s.Mode != "on" && s.Mode != "off" {
		return fmt.Errorf("eval.mode must be on or off, got %q", s.Mode)
	}
	if s.BudgetTokens < 0 {
		return fmt.Errorf("eval.budget_tokens must be 0 (no cap) or a positive number of tokens, got %d", s.BudgetTokens)
	}
	return nil
}

// LoopOn reports whether eval.mode turns the eval loop on.
func (s EvalSettings) LoopOn() bool { return s.Mode == "on" }

// RequireModels refuses an eval that would not run MaxEvalAgents candidates
// on distinct models.
func (s EvalSettings) RequireModels() error {
	distinct := map[string]bool{}
	for _, m := range s.Models {
		if m = strings.TrimSpace(m); m != "" {
			distinct[m] = true
		}
	}
	if len(distinct) == MaxEvalAgents && len(s.Models) == MaxEvalAgents {
		return nil
	}
	return fmt.Errorf("the eval needs %d candidates on %d distinct models, and eval.models names %d distinct of %d; list 3 distinct models in eval.models of %s, for example 'models: [haiku, sonnet, opus]'", MaxEvalAgents, MaxEvalAgents, len(distinct), len(s.Models), ConfigRelPath)
}

// CoordinatorModel is the model of the exam, the judge and the revisions.
func (s EvalSettings) CoordinatorModel() string {
	if strings.TrimSpace(s.Coordinator) != "" {
		return s.Coordinator
	}
	if len(s.Models) == 0 {
		return ""
	}
	return s.Models[len(s.Models)-1]
}

func compileLimitPatterns(patterns []string) ([]*regexp.Regexp, error) {
	compiled := []*regexp.Regexp{usageLimitPattern, apiRateLimitPattern}
	for _, p := range patterns {
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, fmt.Errorf("eval.limit_patterns: %q is not a regular expression: %v", p, err)
		}
		compiled = append(compiled, re)
	}
	return compiled, nil
}

// CommandRunner runs every eval agent through the configured command
// template, each run with a fresh empty HOME so the user's own settings,
// hooks and credentials files never reach it. Runs without tools (exam,
// judge, revision) start in an empty folder, never in the project.
type CommandRunner struct {
	template []string
	limits   []*regexp.Regexp
}

// NewCommandRunner returns the runner of the eval section's agent template.
func NewCommandRunner(settings EvalSettings) (*CommandRunner, error) {
	if err := settings.validate(); err != nil {
		return nil, err
	}
	if len(settings.Agent) == 0 {
		return nil, errors.New("eval.agent is empty")
	}
	limits, _ := compileLimitPatterns(settings.LimitPatterns)
	return &CommandRunner{template: settings.Agent, limits: limits}, nil
}

// isolatedEnv is the caller's environment with HOME (and the folders agents
// derive from it) moved to home.
func isolatedEnv(home string) []string {
	drop := map[string]bool{"HOME": true, "XDG_CONFIG_HOME": true, "XDG_CACHE_HOME": true, "XDG_DATA_HOME": true, "XDG_STATE_HOME": true, "CLAUDE_CONFIG_DIR": true, "CODEX_HOME": true}
	var env []string
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if !drop[key] {
			env = append(env, kv)
		}
	}
	return append(env, "HOME="+home, "XDG_CONFIG_HOME="+home+"/.config", "XDG_CACHE_HOME="+home+"/.cache", "XDG_DATA_HOME="+home+"/.local/share", "XDG_STATE_HOME="+home+"/.local/state")
}

// Run runs the template with the run's model and classifies the outcome.
func (r *CommandRunner) Run(ctx context.Context, run AgentRun) AgentResult {
	home, err := os.MkdirTemp("", "dev-trust-eval-home-")
	if err != nil {
		return AgentResult{Status: AgentFailed, Reason: "create an isolated HOME: " + err.Error()}
	}
	defer os.RemoveAll(home)
	dir := run.Dir
	if len(run.Tools) == 0 {
		dir = home
	}
	args := make([]string, len(r.template))
	for i, arg := range r.template {
		args[i] = strings.ReplaceAll(arg, modelPlaceholder, run.Model)
	}
	parent := ctx
	if run.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, run.Timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Env = isolatedEnv(home)
	cmd.Stdin = strings.NewReader(run.Prompt)
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	if ctx.Err() != nil {
		if run.Timeout > 0 && errors.Is(ctx.Err(), context.DeadlineExceeded) && parent.Err() == nil {
			return AgentResult{Status: AgentFailed, Reason: fmt.Sprintf("%s did not finish within %s", args[0], run.Timeout)}
		}
		return AgentResult{Status: AgentFailed, Reason: args[0] + " stopped: " + ctx.Err().Error()}
	}
	if runErr != nil {
		output := stderr.String() + "\n" + stdout.String()
		for _, re := range r.limits {
			if re.MatchString(output) {
				return AgentResult{Status: AgentLimited, Reason: limitLine(output, re)}
			}
		}
		reason := firstLine(stderr.String())
		if reason == "" {
			reason = firstLine(stdout.String())
		}
		return AgentResult{Status: AgentFailed, Reason: strings.TrimSpace(fmt.Sprintf("%s %s (%v)", args[0], reason, runErr))}
	}
	return AgentResult{Status: AgentDone, Output: stdout.String()}
}

// limitLine is the output line that matched a usage-limit pattern.
func limitLine(output string, re *regexp.Regexp) string {
	for _, line := range strings.Split(output, "\n") {
		if re.MatchString(line) {
			return firstLine(line)
		}
	}
	return firstLine(output)
}
