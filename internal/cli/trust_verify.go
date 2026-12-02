package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/lutian/dev-trust/internal/trust"
)

const trustVerifyUsage = "usage: dev-trust verify --cwd <project-root> [--json]"

// runTrustVerify returns the delivery verdict the stop hook decides, on
// demand, for runtimes without a stop hook. It persists the same
// delivery.json and never holds the agent: the caller decides.
func runTrustVerify(args []string, stdout io.Writer) error {
	var cwd string
	asJSON := false
	for i := 1; i < len(args); i++ {
		switch {
		case args[i] == "--json" && !asJSON:
			asJSON = true
		case args[i] == "--cwd" && cwd == "" && i+1 < len(args) && strings.TrimSpace(args[i+1]) != "":
			cwd = args[i+1]
			i++
		default:
			return usageError(trustVerifyUsage, args)
		}
	}
	if cwd == "" {
		return usageError(trustVerifyUsage, args)
	}
	if asJSON {
		return trustJSONOnFailure(stdout, "dev-trust.delivery/v1", func(stdout io.Writer) error {
			return verifyTrustDelivery(cwd, true, stdout)
		})
	}
	return verifyTrustDelivery(cwd, false, stdout)
}

// verifyTrustDelivery evaluates, persists and prints the delivery verdict.
func verifyTrustDelivery(cwd string, asJSON bool, stdout io.Writer) error {
	root, err := trustProjectRoot(cwd)
	if err != nil {
		return err
	}
	verdict, err := evaluateTrustDelivery(root)
	if err != nil {
		return err
	}
	if err := persistTrustDelivery(root, verdict); err != nil {
		return err
	}
	if verdict == nil {
		if asJSON {
			return writeTrustJSON(stdout, trustDeliveryVerdict{Schema: "dev-trust.delivery/v1", Root: root, Status: trust.OutcomeSkipped, Outcome: trust.OutcomeSkipped, Reasons: []trustDeliveryReason{}})
		}
		_, _ = io.WriteString(stdout, "trust verify: skipped (trust layer disabled)\n")
		return nil
	}
	if asJSON {
		if err := writeTrustJSON(stdout, verdict); err != nil {
			return err
		}
	} else if verdict.Outcome == trust.OutcomePassed {
		_, _ = fmt.Fprintf(stdout, "trust verify: passed (%s)\n", shortCommit(verdict.Commit))
	} else {
		_, _ = fmt.Fprintf(stdout, "trust verify: %s\n", verdict.Outcome)
		for _, reason := range verdict.Reasons {
			_, _ = fmt.Fprintf(stdout, "%s\n", reason.Message)
		}
	}
	switch verdict.Outcome {
	case trust.OutcomePassed:
		return nil
	case trust.OutcomePaused:
		return withOutcome(verdict.Outcome, fmt.Errorf("trust verify: delivery paused by the usage limit; rerun 'dev-trust verify --cwd %s' after it resets", root))
	case trust.OutcomeNeedsDecision:
		return withOutcome(verdict.Outcome, fmt.Errorf("trust verify: delivery needs your decision on each reason above; then rerun 'dev-trust verify --cwd %s'", root))
	default:
		return withOutcome(trust.OutcomeBlocked, fmt.Errorf("trust verify: delivery blocked; fix each reason above and rerun 'dev-trust verify --cwd %s'", root))
	}
}
