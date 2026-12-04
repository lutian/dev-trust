package trust

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// CodexRunner runs each eval role in a fresh Codex session. Candidates may
// edit only their detached worktree; other roles run in a read-only sandbox.
type CodexRunner struct {
	LookPath func(string) (string, error)
	Command  func(ctx context.Context, name string, args ...string) *exec.Cmd
}

func NewCodexRunner() *CodexRunner {
	return &CodexRunner{LookPath: exec.LookPath, Command: exec.CommandContext}
}

func (r *CodexRunner) Run(ctx context.Context, run AgentRun) AgentResult {
	bin, err := r.LookPath("codex")
	if err != nil {
		return AgentResult{Status: AgentFailed, Reason: "codex is not installed or not on PATH: " + err.Error()}
	}
	mode := "read-only"
	workDir := run.Dir
	if len(run.Tools) != 0 {
		mode = "workspace-write"
	} else {
		workDir, err = os.MkdirTemp("", "dev-trust-codex-eval-")
		if err != nil {
			return AgentResult{Status: AgentFailed, Reason: "create isolated eval directory: " + err.Error()}
		}
		defer os.RemoveAll(workDir)
	}
	args := []string{"exec", "--json", "--sandbox", mode, "--config", "approval_policy=never"}
	if mode == "read-only" {
		args = append(args, "--skip-git-repo-check")
	}
	if run.Model != "" {
		args = append(args, "--model", run.Model)
	}
	args = append(args, "-")
	parent := ctx
	if run.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, run.Timeout)
		defer cancel()
	}
	cmd := r.Command(ctx, bin, args...)
	cmd.Dir = workDir
	prompt := run.Prompt
	if run.Skill != "" && len(run.Tools) != 0 {
		prompt += "\n\nCodex: invoke $" + run.Skill + " and read its SKILL.md before editing.\n"
	}
	cmd.Stdin = strings.NewReader(prompt)
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	if ctx.Err() != nil {
		if run.Timeout > 0 && errors.Is(ctx.Err(), context.DeadlineExceeded) && parent.Err() == nil {
			return AgentResult{Status: AgentFailed, Reason: fmt.Sprintf("codex did not finish within %s", run.Timeout)}
		}
		return AgentResult{Status: AgentFailed, Reason: "codex stopped: " + ctx.Err().Error()}
	}
	var output, failure string
	completed := false
	usedTool := false
	var usage *TokenUsage
	for _, line := range bytes.Split(stdout.Bytes(), []byte{'\n'}) {
		var event struct {
			Type string `json:"type"`
			Item struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"item"`
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
			Usage *struct {
				Input      int64 `json:"input_tokens"`
				Cached     int64 `json:"cached_input_tokens"`
				CacheWrite int64 `json:"cache_write_input_tokens"`
				Output     int64 `json:"output_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(line, &event) != nil {
			continue
		}
		switch event.Type {
		case "item.started", "item.updated":
			usedTool = usedTool || codexToolItem(event.Item.Type)
		case "item.completed":
			usedTool = usedTool || codexToolItem(event.Item.Type)
			if event.Item.Type == "agent_message" {
				output = event.Item.Text
			}
		case "turn.completed":
			completed = true
			if u := event.Usage; u != nil {
				// input_tokens includes the cached tokens.
				if usage == nil {
					usage = &TokenUsage{}
				}
				usage.add(TokenUsage{Input: max(u.Input-u.Cached-u.CacheWrite, 0), Output: u.Output, CacheRead: u.Cached, CacheWrite: u.CacheWrite})
			}
		case "turn.failed", "error":
			if event.Error.Message != "" {
				failure = event.Error.Message
			}
		}
	}
	if len(run.Tools) == 0 && usedTool {
		return AgentResult{Status: AgentFailed, Reason: "codex eval non-candidate role used a tool; it must answer from the supplied prompt only", Usage: usage}
	}
	if runErr != nil || !completed || strings.TrimSpace(output) == "" || failure != "" {
		reason := failure
		if reason == "" {
			reason = firstLine(stderr.String())
		}
		if reason == "" {
			reason = firstLine(stdout.String())
		}
		if reason == "" && runErr != nil {
			reason = runErr.Error()
		}
		status := AgentFailed
		if codexUsageLimit(reason) {
			status = AgentLimited
		}
		return AgentResult{Status: status, Reason: "codex printed no completed result: " + reason, Usage: usage}
	}
	return AgentResult{Status: AgentDone, Output: output, Usage: usage}
}

// codexToolItem reports whether a Codex item type is a tool call. Messages,
// reasoning and "error" items are not: Codex reports non-fatal warnings
// (such as instructions above project_doc_max_bytes) as error items and
// goes on; a fatal error ends the turn with turn.failed or error instead.
func codexToolItem(itemType string) bool {
	switch itemType {
	case "", "agent_message", "reasoning", "error":
		return false
	}
	return true
}

func codexUsageLimit(reason string) bool {
	lower := strings.ToLower(reason)
	return strings.Contains(lower, "usage limit") || strings.Contains(lower, "rate limit") || strings.Contains(lower, "quota exceeded") || strings.Contains(lower, "429")
}
