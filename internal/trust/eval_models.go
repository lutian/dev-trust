package trust

import (
	"fmt"
	"regexp"
	"strings"
)

// EvalProvider names the agent whose built-in runner runs an eval; the
// eval's models must belong to it.
type EvalProvider string

const (
	ProviderClaudeCode EvalProvider = "claude-code"
	ProviderCodex      EvalProvider = "codex"
	ProviderCursor     EvalProvider = "cursor"
)

type providerModels struct {
	// families is how the allowed models read in a message.
	families string
	pattern  *regexp.Regexp
	// defaults are the candidates' models when eval.models is empty, the
	// last one also the coordinator.
	defaults []string
}

var evalProviderModels = map[EvalProvider]providerModels{
	ProviderClaudeCode: {
		families: "haiku, sonnet or opus",
		pattern:  regexp.MustCompile(`^(claude-)?(haiku|sonnet|opus)([-\[].*)?$`),
		defaults: []string{"haiku", "sonnet", "opus"},
	},
	ProviderCodex: {
		families: "gpt-6, gpt-6.1 or gpt-6.2 (terra, luna or sol)",
		pattern:  regexp.MustCompile(`^gpt-6(\.[12])?-(terra|luna|sol)(-.*)?$`),
		defaults: []string{"gpt-6-luna", "gpt-6.1-terra", "gpt-6.2-sol"},
	},
	ProviderCursor: {
		families: "grok 4.6, grok 4.7 or composer 2.5",
		pattern:  regexp.MustCompile(`^((cursor-)?grok-4\.[67]|composer-2\.5)(-.*)?$`),
		defaults: []string{"composer-2.5", "cursor-grok-4.6-high", "grok-4.7-high"},
	},
}

// ForProvider returns the settings an eval on provider runs: empty
// eval.models becomes the provider's default trio, and every model and the
// coordinator must belong to the provider. An empty provider (a custom
// eval.agent template) keeps the settings as they are.
func (s EvalSettings) ForProvider(provider EvalProvider) (EvalSettings, error) {
	allowed, known := evalProviderModels[provider]
	if !known {
		return s, nil
	}
	if len(s.Models) == 0 {
		s.Models = append([]string(nil), allowed.defaults...)
	}
	check := func(field, model string) error {
		if allowed.pattern.MatchString(strings.TrimSpace(model)) {
			return nil
		}
		return fmt.Errorf("eval.%s: %q is not a %s model; %s evals run %s; fix it in %s, or remove eval.models to use the default %s", field, model, provider, provider, allowed.families, ConfigRelPath, strings.Join(allowed.defaults, ", "))
	}
	for _, m := range s.Models {
		if err := check("models", m); err != nil {
			return s, err
		}
	}
	if strings.TrimSpace(s.Coordinator) != "" {
		if err := check("coordinator", s.Coordinator); err != nil {
			return s, err
		}
	}
	return s, nil
}
