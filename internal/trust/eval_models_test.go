package trust

import (
	"slices"
	"strings"
	"testing"
)

func TestEvalSettingsForProviderUsesTheProviderDefaultTrio(t *testing.T) {
	for provider, want := range map[EvalProvider][]string{
		ProviderClaudeCode: {"haiku", "sonnet", "opus"},
		ProviderCodex:      {"gpt-6-luna", "gpt-6.1-terra", "gpt-6.2-sol"},
		ProviderCursor:     {"composer-2.5", "cursor-grok-4.6-high", "grok-4.7-high"},
	} {
		got, err := EvalSettings{}.ForProvider(provider)
		if err != nil || !slices.Equal(got.Models, want) || got.CoordinatorModel() != want[2] {
			t.Fatalf("%s: models = %v, coordinator = %q, err = %v; want %v", provider, got.Models, got.CoordinatorModel(), err, want)
		}
	}
}

func TestEvalSettingsForProviderAcceptsTheProviderFamilies(t *testing.T) {
	for provider, models := range map[EvalProvider][]string{
		ProviderClaudeCode: {"claude-haiku-5-5", "claude-sonnet-5-5", "opus[1m]"},
		ProviderCodex:      {"gpt-6-sol", "gpt-6.1-luna-high", "gpt-6.2-terra-xhigh-fast"},
		ProviderCursor:     {"composer-2.5-fast", "cursor-grok-4.6-xhigh", "grok-4.7-medium-fast"},
	} {
		if _, err := (EvalSettings{Models: models, Coordinator: models[0]}).ForProvider(provider); err != nil {
			t.Fatalf("%s: %v", provider, err)
		}
	}
}

func TestEvalSettingsForProviderRefusesAModelOfAnotherProvider(t *testing.T) {
	cases := []struct {
		provider EvalProvider
		settings EvalSettings
		want     string
	}{
		{ProviderClaudeCode, EvalSettings{Models: []string{"haiku", "sonnet", "gpt-6-sol"}}, `eval.models: "gpt-6-sol" is not a claude-code model; claude-code evals run haiku, sonnet or opus`},
		{ProviderCodex, EvalSettings{Models: []string{"gpt-5.6-sol", "gpt-6-luna", "gpt-6.1-terra"}}, `eval.models: "gpt-5.6-sol" is not a codex model; codex evals run gpt-6, gpt-6.1 or gpt-6.2 (terra, luna or sol)`},
		{ProviderCursor, EvalSettings{Models: []string{"composer-2.5", "grok-4.7-high", "cursor-grok-4.5-high"}}, `eval.models: "cursor-grok-4.5-high" is not a cursor model; cursor evals run grok 4.6, grok 4.7 or composer 2.5`},
		{ProviderClaudeCode, EvalSettings{Coordinator: "gpt-6.2-sol"}, `eval.coordinator: "gpt-6.2-sol" is not a claude-code model`},
	}
	for _, c := range cases {
		_, err := c.settings.ForProvider(c.provider)
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "remove eval.models to use the default") {
			t.Fatalf("%s %v: err = %v, want %q", c.provider, c.settings, err, c.want)
		}
	}
}

func TestEvalSettingsForProviderKeepsACustomAgentUnchecked(t *testing.T) {
	settings := EvalSettings{Models: []string{"m-one", "m-two", "m-three"}}
	got, err := settings.ForProvider("")
	if err != nil || !slices.Equal(got.Models, settings.Models) {
		t.Fatalf("models = %v, err = %v", got.Models, err)
	}
}

func TestCheckSkillEvalNamesASpentTokenBudget(t *testing.T) {
	content := []byte("---\nname: fix-bugs\n---\nWrite the test first.\n")
	cfg := Config{SkillEvals: []SkillEval{{Skill: "skills/fix-bugs", Task: "evals/fix-bugs.md"}}}
	record := EvalRecord{Skill: "fix-bugs", ContentHash: SkillContentHash(content), Status: EvalPaused, BudgetSpent: true, Detail: "the token budget is spent (696 of 600 tokens)"}

	v, blocked := CheckSkillEval("/p", cfg, "skills/fix-bugs", content, &record)

	if !blocked || v.Outcome != OutcomePaused || !strings.Contains(v.Message, "the eval of this version is paused: the token budget is spent (696 of 600 tokens); raise eval.budget_tokens in .dev-trust/trust.yaml and rerun") {
		t.Fatalf("violation = %+v", v)
	}
}

func TestEvalSettingsRefuseANegativeBudget(t *testing.T) {
	if err := (EvalSettings{BudgetTokens: -1}).validate(); err == nil || !strings.Contains(err.Error(), "eval.budget_tokens must be 0 (no cap) or a positive number of tokens") {
		t.Fatalf("err = %v", err)
	}
}
