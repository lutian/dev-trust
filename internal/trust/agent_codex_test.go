package trust

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func fakeCodex(t *testing.T, output string, code int) (*CodexRunner, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake codex is a shell script")
	}
	dir := t.TempDir()
	record := filepath.Join(dir, "record")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + record + ".args\ncat > " + record + ".stdin\npwd > " + record + ".pwd\ncat <<'JSON'\n" + output + "\nJSON\nexit " + string(rune('0'+code)) + "\n"
	bin := filepath.Join(dir, "codex")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	runner := NewCodexRunner()
	runner.LookPath = func(string) (string, error) { return bin, nil }
	return runner, record
}

func TestCodexRunnerRunsCandidateInWritableWorktree(t *testing.T) {
	stream := "{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"implemented\"}}\n{\"type\":\"turn.completed\"}"
	runner, record := fakeCodex(t, stream, 0)
	work := t.TempDir()
	result := runner.Run(context.Background(), AgentRun{Dir: work, Prompt: "do task", Tools: EvalCandidateTools, Model: "test-model", Timeout: time.Minute})
	if result.Status != AgentDone || result.Output != "implemented" {
		t.Fatalf("result = %#v", result)
	}
	if recorded(t, record, "stdin") != "do task" || recorded(t, record, "pwd") != work {
		t.Fatalf("prompt or cwd was not passed to Codex")
	}
	args := recorded(t, record, "args")
	for _, want := range []string{"exec", "--json", "--sandbox\nworkspace-write", "approval_policy=never", "--model\ntest-model"} {
		if !strings.Contains(args, want) {
			t.Fatalf("args = %q, missing %q", args, want)
		}
	}
}

func TestCodexRunnerExplicitlyInvokesCandidateSkill(t *testing.T) {
	runner, record := fakeCodex(t, "{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"done\"}}\n{\"type\":\"turn.completed\"}", 0)
	result := runner.Run(context.Background(), AgentRun{Dir: t.TempDir(), Prompt: "do task", Skill: "fix-bugs", Tools: EvalCandidateTools})
	if result.Status != AgentDone || !strings.Contains(recorded(t, record, "stdin"), "$fix-bugs") {
		t.Fatalf("result = %#v, prompt = %q", result, recorded(t, record, "stdin"))
	}
}

func TestCodexRunnerKeepsJudgeReadOnly(t *testing.T) {
	runner, record := fakeCodex(t, "{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"pass\"}}\n{\"type\":\"turn.completed\"}", 0)
	result := runner.Run(context.Background(), AgentRun{Dir: t.TempDir(), Prompt: "judge"})
	if result.Status != AgentDone || !strings.Contains(recorded(t, record, "args"), "--sandbox\nread-only") {
		t.Fatalf("result = %#v, args = %q", result, recorded(t, record, "args"))
	}
}

func TestCodexRunnerRejectsToolUseByJudge(t *testing.T) {
	stream := "{\"type\":\"item.completed\",\"item\":{\"type\":\"command_execution\"}}\n{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"pass\"}}\n{\"type\":\"turn.completed\"}"
	runner, _ := fakeCodex(t, stream, 0)
	result := runner.Run(context.Background(), AgentRun{Dir: t.TempDir(), Prompt: "judge"})
	if result.Status != AgentFailed || !strings.Contains(result.Reason, "used a tool") {
		t.Fatalf("tool-using judge = %#v", result)
	}
}

func TestCodexRunnerRejectsIncompleteOrLimitedRuns(t *testing.T) {
	runner, _ := fakeCodex(t, "{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"not final\"}}", 0)
	if result := runner.Run(context.Background(), AgentRun{Dir: t.TempDir(), Prompt: "x"}); result.Status != AgentFailed {
		t.Fatalf("incomplete result = %#v", result)
	}
	limited, _ := fakeCodex(t, "{\"type\":\"turn.failed\",\"error\":{\"message\":\"usage limit reached\"}}", 1)
	if result := limited.Run(context.Background(), AgentRun{Dir: t.TempDir(), Prompt: "x"}); result.Status != AgentLimited {
		t.Fatalf("limited result = %#v", result)
	}
	missing := NewCodexRunner()
	missing.LookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	if result := missing.Run(context.Background(), AgentRun{Dir: t.TempDir(), Prompt: "x"}); result.Status != AgentFailed {
		t.Fatalf("missing binary = %#v", result)
	}
}

func TestCodexRunnerTreatsAWarningItemAsNoToolUse(t *testing.T) {
	// Codex reports non-fatal warnings, such as instructions above
	// project_doc_max_bytes, as an item of type "error" and goes on.
	stream := `{"type":"item.completed","item":{"id":"item_0","type":"error","message":"Combined user instructions use 104240 bytes, above the 32768-byte ` + "`project_doc_max_bytes`" + ` setting."}}
{"type":"item.completed","item":{"type":"agent_message","text":"{\"candidates\": []}"}}
{"type":"turn.completed","usage":{"input_tokens":10,"output_tokens":2}}`
	runner, _ := fakeCodex(t, stream, 0)

	result := runner.Run(context.Background(), AgentRun{Dir: t.TempDir(), Prompt: "ROLE: judge"})

	if result.Status != AgentDone || result.Output != `{"candidates": []}` {
		t.Fatalf("result = %+v; a warning item is not tool use", result)
	}
}
