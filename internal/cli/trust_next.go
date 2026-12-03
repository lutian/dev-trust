package cli

import (
	"fmt"
	"strings"

	"github.com/lutian/dev-trust/internal/trust"
)

// annotateTrustViolations gives each violation the exact command that fixes
// or rechecks it (Next) and says whether an agent can act on it. A message
// without a command of its own gets one, so the human line names the fix.
func annotateTrustViolations(root, baseRef string, violations []trust.Violation) {
	check := "dev-trust check --cwd " + root
	for i := range violations {
		v := &violations[i]
		v.Actionable = v.Outcome == ""
		if v.Outcome == trust.OutcomeAccepted {
			// A reviewer accepted it: nothing to fix or rerun.
			continue
		}
		if command := firstQuotedCommand(v.Message); command != "" {
			v.Next = command
			continue
		}
		v.Next = check
		switch v.Rule {
		case trust.RuleBaselineGrowth, trust.RuleGuardrailsWeakened:
			if baseRef == "" {
				v.Message += fmt.Sprintf("; undo it and rerun '%s'", check)
				continue
			}
			restore := fmt.Sprintf("git -C %s checkout %s -- %s", root, baseRef, v.Path)
			what := "fix the new code instead of tolerating it"
			if v.Rule == trust.RuleGuardrailsWeakened {
				what = "weakening the guardrails is a reviewer's decision, not the agent's"
			}
			v.Message += fmt.Sprintf("; %s: restore %s with '%s' and rerun '%s'", what, v.Path, restore, check)
			v.Next = restore + " && " + check
		case trust.RuleFeatureMapStale, trust.RuleStubContractDrift:
			fix := "fix it following the trust-feature-map skill"
			if v.Rule == trust.RuleStubContractDrift {
				fix = "make the recording match the contract (or fix the contract)"
			}
			if strings.Contains(v.Message, "; ") {
				fix = ""
			}
			if fix != "" {
				v.Message += "; " + fix
			}
			v.Message += fmt.Sprintf(" and rerun '%s'", check)
		}
	}
}

// firstQuotedCommand returns the first 'dev-trust ...' or `dev-trust ...`
// command a message names, or "".
func firstQuotedCommand(message string) string {
	best, at := "", -1
	for _, quote := range []string{"'", "`"} {
		start := strings.Index(message, quote+"dev-trust ")
		if start < 0 || (at >= 0 && start > at) {
			continue
		}
		rest := message[start+1:]
		end := strings.Index(rest, quote)
		if end < 0 {
			continue
		}
		best, at = rest[:end], start
	}
	return best
}

// trustHookLocationCap is how many locations of one block a hook reason
// lists before it says how many more there are.
const trustHookLocationCap = 10

// compactTrustCheckReason renders the blocks an agent can fix for a hook:
// the recheck command once, then each rule and message once with the
// root-relative locations it applies to, capped per group.
func compactTrustCheckReason(root string, violations []trust.Violation) string {
	check := "dev-trust check --cwd " + root
	type group struct {
		rule, message string
		locations     []string
	}
	var groups []*group
	index := map[string]*group{}
	count := 0
	for _, v := range violations {
		if v.Outcome != "" {
			continue
		}
		count++
		message := v.Message
		for _, tail := range []string{" and rerun '" + check + "'", "; rerun '" + check + "'", ", and rerun '" + check + "'"} {
			message = strings.ReplaceAll(message, tail, "")
		}
		message = strings.ReplaceAll(message, root+"/", "")
		key := v.Rule + "\x00" + message
		g, ok := index[key]
		if !ok {
			g = &group{rule: v.Rule, message: message}
			index[key] = g
			groups = append(groups, g)
		}
		location := v.Path
		if v.Line != 0 {
			location = fmt.Sprintf("%s:%d", v.Path, v.Line)
		}
		g.locations = append(g.locations, location)
	}
	if count == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "dev-trust: '%s' still fails (%s). Do not stop yet: fix each block below (follow the trust-loop skill), rerun the check, and finish only when it passes or a block says needs your decision. Paths are relative to the project root.", check, plural(count, "block"))
	for _, g := range groups {
		fmt.Fprintf(&b, "\n[%s] %s\n  ", g.rule, g.message)
		shown := g.locations
		if len(shown) > trustHookLocationCap {
			shown = shown[:trustHookLocationCap]
		}
		b.WriteString(strings.Join(shown, ", "))
		if more := len(g.locations) - len(shown); more > 0 {
			fmt.Fprintf(&b, " and %d more (the check lists them all)", more)
		}
	}
	return b.String()
}
