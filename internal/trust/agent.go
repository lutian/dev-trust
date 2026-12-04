package trust

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// AgentStatus says how a headless agent run ended.
type AgentStatus string

const (
	// AgentDone means the agent finished and Output holds its final answer.
	AgentDone AgentStatus = "done"
	// AgentFailed means the run could not start or ended in an error.
	AgentFailed AgentStatus = "failed"
	// AgentLimited means the account hit a usage limit; the work should
	// pause until it resets, never be skipped.
	AgentLimited AgentStatus = "limited"
)

// AgentRun is one headless agent invocation.
type AgentRun struct {
	// Dir is the working directory, such as a candidate's worktree.
	Dir    string
	Prompt string
	// Skill names the candidate skill when the runtime supports explicit invocation.
	Skill string
	// Tools are the built-in tools the agent may use; none leaves it
	// tool-free, as a judge that only reads the prompt.
	Tools   []string
	Model   string
	Timeout time.Duration
	// Candidate is the eval candidate's number, 0 for other roles.
	Candidate int
}

// AgentResult is the outcome of an AgentRun.
type AgentResult struct {
	Status AgentStatus
	Output string
	Reason string
	Cost   float64
	// Usage is what the run spent, nil when the agent did not report it.
	Usage *TokenUsage
}

// AgentRunner runs headless agents; tests replace it.
type AgentRunner interface {
	Run(ctx context.Context, run AgentRun) AgentResult
}

// ClaudeRunner runs Claude Code headless. Only project settings load, so
// the user's own hooks and instructions do not bias an eval, while skills
// installed in the worktree's .claude/skills do.
type ClaudeRunner struct {
	LookPath func(string) (string, error)
	Command  func(ctx context.Context, name string, args ...string) *exec.Cmd
}

// NewClaudeRunner returns a runner that finds claude on PATH.
func NewClaudeRunner() *ClaudeRunner {
	return &ClaudeRunner{LookPath: exec.LookPath, Command: exec.CommandContext}
}

// usageLimitPattern matches Claude Code's own account-limit messages ("You've
// hit your 5-hour limit", "5-hour limit reached ∙ resets 5am", "Opus weekly
// limit reached", "Claude AI usage limit reached"), so the eval pauses on
// them while a run that fails on some service's rate limit stays a failure.
var usageLimitPattern = regexp.MustCompile(`(?i)\byou['’]?ve hit your [^.\n]*limit|\b(5-hour|weekly|daily|opus|sonnet|session)\b[^.\n]{0,20}\blimit reached|claude (ai )?usage limit reached`)

// Run runs the prompt and classifies the outcome.
func (r *ClaudeRunner) Run(ctx context.Context, run AgentRun) AgentResult {
	bin, err := r.LookPath("claude")
	if err != nil {
		return AgentResult{Status: AgentFailed, Reason: "claude is not installed or not on PATH: " + err.Error()}
	}
	args := []string{"--print", "--output-format", "json", "--no-session-persistence", "--setting-sources", "project", "--permission-mode", "dontAsk"}
	tools := strings.Join(run.Tools, ",")
	args = append(args, "--tools", tools)
	if tools != "" {
		args = append(args, "--allowedTools", tools)
	}
	if run.Model != "" {
		args = append(args, "--model", run.Model)
	}
	parent := ctx
	if run.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, run.Timeout)
		defer cancel()
	}
	cmd := r.Command(ctx, bin, args...)
	cmd.Dir = run.Dir
	cmd.Stdin = strings.NewReader(run.Prompt)
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	if ctx.Err() != nil {
		if run.Timeout > 0 && errors.Is(ctx.Err(), context.DeadlineExceeded) && parent.Err() == nil {
			return AgentResult{Status: AgentFailed, Reason: fmt.Sprintf("claude did not finish within %s", run.Timeout)}
		}
		return AgentResult{Status: AgentFailed, Reason: "claude stopped: " + ctx.Err().Error()}
	}
	var reply struct {
		IsError        bool                   `json:"is_error"`
		Result         string                 `json:"result"`
		APIErrorStatus int                    `json:"api_error_status"`
		Cost           float64                `json:"total_cost_usd"`
		Usage          *claudeUsage           `json:"usage"`
		ModelUsage     map[string]claudeUsage `json:"modelUsage"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &reply); err != nil {
		reason := firstLine(stderr.String())
		if reason == "" {
			reason = firstLine(stdout.String())
		}
		if runErr != nil {
			reason = strings.TrimSpace(reason + " (" + runErr.Error() + ")")
		}
		if usageLimitPattern.MatchString(reason) {
			return AgentResult{Status: AgentLimited, Reason: reason}
		}
		return AgentResult{Status: AgentFailed, Reason: "claude printed no result: " + reason}
	}
	if reply.IsError || runErr != nil {
		reason := strings.TrimSpace(reply.Result)
		if reason == "" && runErr != nil {
			reason = runErr.Error()
		}
		status := AgentFailed
		if reply.APIErrorStatus == 429 || usageLimitPattern.MatchString(reason) {
			status = AgentLimited
		}
		return AgentResult{Status: status, Reason: reason, Cost: reply.Cost, Usage: claudeTokens(reply.Usage, reply.ModelUsage)}
	}
	return AgentResult{Status: AgentDone, Output: reply.Result, Cost: reply.Cost, Usage: claudeTokens(reply.Usage, reply.ModelUsage)}
}

// claudeUsage reads both of Claude Code's spellings: usage (snake_case,
// the main model) and modelUsage (camelCase, every model the run used).
type claudeUsage struct {
	Input       int64 `json:"input_tokens"`
	Output      int64 `json:"output_tokens"`
	CacheRead   int64 `json:"cache_read_input_tokens"`
	CacheWrite  int64 `json:"cache_creation_input_tokens"`
	InputC      int64 `json:"inputTokens"`
	OutputC     int64 `json:"outputTokens"`
	CacheReadC  int64 `json:"cacheReadInputTokens"`
	CacheWriteC int64 `json:"cacheCreationInputTokens"`
}

// claudeTokens prefers modelUsage, which also counts the helper models a
// run used, and falls back to usage.
func claudeTokens(usage *claudeUsage, byModel map[string]claudeUsage) *TokenUsage {
	if len(byModel) > 0 {
		var total TokenUsage
		for _, u := range byModel {
			total.add(TokenUsage{Input: u.InputC, Output: u.OutputC, CacheRead: u.CacheReadC, CacheWrite: u.CacheWriteC})
		}
		return &total
	}
	if usage == nil {
		return nil
	}
	return &TokenUsage{Input: usage.Input, Output: usage.Output, CacheRead: usage.CacheRead, CacheWrite: usage.CacheWrite}
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	if len(line) > 512 {
		line = line[:512]
	}
	return line
}

// AddWorktree checks out ref, detached, in a new worktree at dir.
func AddWorktree(ctx context.Context, repo, dir, ref string) error {
	if strings.HasPrefix(ref, "-") {
		return fmt.Errorf("git worktree add: ref %s must not start with -", ref)
	}
	if strings.HasPrefix(dir, "-") {
		return fmt.Errorf("git worktree add: folder %s must not start with -", dir)
	}
	if out, err := exec.CommandContext(ctx, "git", "-C", repo, "worktree", "add", "--detach", "--quiet", dir, ref).CombinedOutput(); err != nil {
		return fmt.Errorf("git worktree add %s: %v: %s", dir, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// RemoveWorktree deletes the worktree at dir with whatever the agent left.
func RemoveWorktree(ctx context.Context, repo, dir string) error {
	if out, err := exec.CommandContext(ctx, "git", "-C", repo, "worktree", "remove", "--force", dir).CombinedOutput(); err != nil {
		return fmt.Errorf("git worktree remove %s: %v: %s", dir, err, strings.TrimSpace(string(out)))
	}
	return nil
}
