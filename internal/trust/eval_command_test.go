package trust

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func commandAgent(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake agent is a shell script")
	}
	script := filepath.Join(t.TempDir(), "agent")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

func TestCommandRunnerRunsTheTemplateWithTheModelInAnIsolatedHome(t *testing.T) {
	script := commandAgent(t, `prompt=$(cat); printf '%s|%s|%s|%s' "$1" "$HOME" "$(pwd)" "$prompt"`)
	runner, err := NewCommandRunner(EvalSettings{Agent: []string{script, "{model}"}})
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()

	result := runner.Run(context.Background(), AgentRun{Dir: work, Model: "m-small", Prompt: "ROLE: candidate\nhi", Tools: EvalCandidateTools})

	parts := strings.SplitN(result.Output, "|", 4)
	if result.Status != AgentDone || len(parts) != 4 || parts[0] != "m-small" || parts[2] != work || parts[3] != "ROLE: candidate\nhi" {
		t.Fatalf("result = %#v", result)
	}
	if parts[1] == os.Getenv("HOME") || parts[1] == "" {
		t.Fatalf("HOME = %q, want an isolated one", parts[1])
	}
	if _, err := os.Stat(parts[1]); !os.IsNotExist(err) {
		t.Fatalf("the isolated HOME %s was left behind: %v", parts[1], err)
	}

	tooling := runner.Run(context.Background(), AgentRun{Dir: work, Model: "m-large", Prompt: "ROLE: judge"})
	if dir := strings.SplitN(tooling.Output, "|", 4)[2]; dir == work {
		t.Fatalf("a tool-free run used the project folder %s", dir)
	}
}

func TestCommandRunnerPausesOnlyOnAUsageLimitThatFailedTheRun(t *testing.T) {
	limited := commandAgent(t, `cat >/dev/null; echo "Claude AI usage limit reached|1767000000" >&2; exit 1`)
	runner, _ := NewCommandRunner(EvalSettings{Agent: []string{limited, "{model}"}})
	if r := runner.Run(context.Background(), AgentRun{Dir: t.TempDir(), Model: "m"}); r.Status != AgentLimited || !strings.Contains(r.Reason, "usage limit reached") {
		t.Fatalf("limited = %#v", r)
	}

	broken := commandAgent(t, `cat >/dev/null; echo "connection refused" >&2; exit 1`)
	runner, _ = NewCommandRunner(EvalSettings{Agent: []string{broken, "{model}"}})
	if r := runner.Run(context.Background(), AgentRun{Dir: t.TempDir(), Model: "m"}); r.Status != AgentFailed || !strings.Contains(r.Reason, "connection refused") {
		t.Fatalf("failed = %#v", r)
	}

	quiet := commandAgent(t, `cat >/dev/null; echo "the API rate limit for this service was hit"`)
	runner, _ = NewCommandRunner(EvalSettings{Agent: []string{quiet, "{model}"}})
	if r := runner.Run(context.Background(), AgentRun{Dir: t.TempDir(), Model: "m"}); r.Status != AgentDone {
		t.Fatalf("a zero exit must not pause: %#v", r)
	}

	custom := commandAgent(t, `cat >/dev/null; echo "quota exhausted for team" >&2; exit 2`)
	runner, _ = NewCommandRunner(EvalSettings{Agent: []string{custom, "{model}"}, LimitPatterns: []string{`quota exhausted`}})
	if r := runner.Run(context.Background(), AgentRun{Dir: t.TempDir(), Model: "m"}); r.Status != AgentLimited {
		t.Fatalf("configured pattern = %#v", r)
	}
}

func TestParseConfigValidatesTheEvalSection(t *testing.T) {
	cfg, err := ParseConfig([]byte("version: 1\nenabled: true\neval:\n  agent: [claude, -p, --model, \"{model}\"]\n  models: [haiku, sonnet, opus]\n  limit_patterns: ['usage limit']\n"))
	if err != nil || len(cfg.Eval.Agent) != 4 || len(cfg.Eval.Models) != 3 || cfg.Eval.CoordinatorModel() != "opus" {
		t.Fatalf("cfg = %#v, err = %v", cfg.Eval, err)
	}
	for body, want := range map[string]string{
		"eval:\n  agent: [claude, -p]\n  models: [a, b, c]\n":                          "eval.agent must contain {model}",
		"eval:\n  agent: [x, \"{model}\"]\n  limit_patterns: ['(']\n":                  "eval.limit_patterns",
		"eval:\n  agent: [x, \"{model}\"]\n  models: [a, b, c]\n  coordinator: \"\"\n": "",
	} {
		_, err := ParseConfig([]byte("version: 1\nenabled: true\n" + body))
		if want == "" {
			if err != nil {
				t.Fatalf("%q: err = %v", body, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%q: err = %v, want %q", body, err, want)
		}
	}
}

func TestEvalSettingsNeedThreeDistinctModels(t *testing.T) {
	if err := (EvalSettings{Models: []string{"a", "b", "c"}}).RequireModels(); err != nil {
		t.Fatal(err)
	}
	for _, models := range [][]string{nil, {"a", "b"}, {"a", "a", "b"}, {"a", "b", "c", "d"}} {
		if err := (EvalSettings{Models: models}).RequireModels(); err == nil || !strings.Contains(err.Error(), "list 3 distinct models in eval.models of .dev-trust/trust.yaml") {
			t.Fatalf("%v: err = %v", models, err)
		}
	}
}
