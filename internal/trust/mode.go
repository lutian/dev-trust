package trust

import (
	"fmt"
	"path"
	"strings"
)

// Project modes. A new project is built and checked against the
// agent-optimized profile; a legacy project keeps its own architecture, so
// the opinionated base rules apply only when guardrails.enable names them.
// An unset mode keeps every base rule.
const (
	ModeNew    = "new"
	ModeLegacy = "legacy"
)

// RuleProjectMode blocks a mode the project history does not support.
const RuleProjectMode = "project-mode"

func validateMode(mode string) error {
	switch mode {
	case "", ModeNew, ModeLegacy:
		return nil
	}
	return fmt.Errorf("mode: unknown mode %q (want %s or %s)", mode, ModeNew, ModeLegacy)
}

// EffectiveGuardrails returns the guardrails the check enforces: in legacy
// mode every base rule not listed in guardrails.enable is off.
func (c Config) EffectiveGuardrails() Guardrails {
	g := c.Guardrails
	if c.Mode != ModeLegacy {
		return g
	}
	disable := append([]string{}, g.Disable...)
	for _, rule := range BuiltinRules {
		if !contains(g.Enable, rule) && !contains(disable, rule) {
			disable = append(disable, rule)
		}
	}
	g.Disable = disable
	return g
}

// ModeDisabledRules lists the base rules legacy mode turns off, which the
// baseline keeps for a later guardrails.enable.
func (c Config) ModeDisabledRules() []string {
	if c.Mode != ModeLegacy {
		return nil
	}
	var rules []string
	for _, rule := range BuiltinRules {
		if !contains(c.Guardrails.Enable, rule) {
			rules = append(rules, rule)
		}
	}
	if contains(rules, RuleNoCodeComments) {
		rules = append(rules, RuleCommentSyntaxUnknown)
	}
	if contains(rules, RuleFeatureIsolation) {
		rules = append(rules, RuleImportSyntaxUnknown)
	}
	return rules
}

// WithoutRules returns the baseline without the entries of rules.
func (b Baseline) WithoutRules(rules []string) Baseline {
	kept := Baseline{}
	for key, count := range b {
		if !contains(rules, key.Rule) {
			kept[key] = count
		}
	}
	return kept
}

var sourceExtensions = map[string]bool{
	".go": true, ".kt": true, ".kts": true, ".java": true, ".scala": true, ".groovy": true,
	".ts": true, ".tsx": true, ".js": true, ".jsx": true, ".mjs": true, ".cjs": true, ".vue": true, ".svelte": true,
	".py": true, ".rb": true, ".php": true, ".rs": true, ".c": true, ".h": true, ".cc": true, ".cpp": true, ".hpp": true,
	".cs": true, ".fs": true, ".swift": true, ".m": true, ".mm": true, ".dart": true, ".ex": true, ".exs": true,
	".erl": true, ".clj": true, ".hs": true, ".lua": true, ".r": true, ".jl": true, ".zig": true, ".sh": true,
}

// IsSourcePath reports whether a project-relative path is application code,
// as opposed to docs, configuration, or dev-trust's own files.
func IsSourcePath(p string) bool {
	clean := path.Clean(p)
	if strings.HasPrefix(clean, ".dev-trust/") || strings.HasPrefix(clean, "odd/") {
		return false
	}
	return sourceExtensions[strings.ToLower(path.Ext(clean))]
}

// DetectMode is legacy when any of files is application code, else new.
// Shell scripts (setup, CI) do not make a project legacy.
func DetectMode(files []string) string {
	for _, f := range files {
		if ext := strings.ToLower(path.Ext(f)); ext == ".sh" || ext == ".bash" {
			continue
		}
		if IsSourcePath(f) {
			return ModeLegacy
		}
	}
	return ModeNew
}

func modeName(mode string) string {
	if mode == "" {
		return "unset"
	}
	return mode
}
