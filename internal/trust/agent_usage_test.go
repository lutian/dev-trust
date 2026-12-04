package trust

import (
	"context"
	"testing"
)

func TestClaudeRunnerReportsTheTokensAndCostOfARun(t *testing.T) {
	runner, _ := fakeClaude(t, `{"type":"result","is_error":false,"result":"ok","total_cost_usd":0.0102,"usage":{"input_tokens":2,"cache_creation_input_tokens":50615,"cache_read_input_tokens":9453,"output_tokens":6}}`, 0)

	result := runner.Run(context.Background(), AgentRun{Dir: t.TempDir(), Prompt: "ROLE: judge"})

	want := TokenUsage{Input: 2, Output: 6, CacheRead: 9453, CacheWrite: 50615}
	if result.Usage == nil || *result.Usage != want || result.Usage.Total() != 60076 || result.Cost != 0.0102 {
		t.Fatalf("usage = %+v, cost = %v; want %+v", result.Usage, result.Cost, want)
	}
}

func TestCursorRunnerReportsTheTokensOfARun(t *testing.T) {
	runner, _ := fakeAgent(t, `{"type":"result","is_error":false,"result":"ok","usage":{"inputTokens":12416,"outputTokens":47,"cacheReadTokens":4352,"cacheWriteTokens":3,"reasoningTokens":43}}`, 0)

	result := runner.Run(context.Background(), AgentRun{Dir: t.TempDir(), Prompt: "ROLE: judge"})

	want := TokenUsage{Input: 12416, Output: 47, CacheRead: 4352, CacheWrite: 3}
	if result.Usage == nil || *result.Usage != want {
		t.Fatalf("usage = %+v; want %+v", result.Usage, want)
	}
}

func TestCodexRunnerReportsTheTokensOfEveryTurn(t *testing.T) {
	stream := `{"type":"item.completed","item":{"type":"agent_message","text":"ok"}}
{"type":"turn.completed","usage":{"input_tokens":38133,"cached_input_tokens":7040,"cache_write_input_tokens":0,"output_tokens":5,"reasoning_output_tokens":0}}`
	runner, _ := fakeCodex(t, stream, 0)

	result := runner.Run(context.Background(), AgentRun{Dir: t.TempDir(), Prompt: "ROLE: judge"})

	// Codex counts cached tokens inside input_tokens.
	want := TokenUsage{Input: 31093, Output: 5, CacheRead: 7040}
	if result.Status != AgentDone || result.Usage == nil || *result.Usage != want || result.Usage.Total() != 38138 {
		t.Fatalf("result = %+v, usage = %+v; want %+v", result, result.Usage, want)
	}
}

func TestARunWithoutUsageReportsNone(t *testing.T) {
	runner, _ := fakeAgent(t, `{"type":"result","is_error":false,"result":"ok"}`, 0)

	if result := runner.Run(context.Background(), AgentRun{Dir: t.TempDir(), Prompt: "ROLE: judge"}); result.Usage != nil {
		t.Fatalf("usage = %+v, want none", result.Usage)
	}
}
