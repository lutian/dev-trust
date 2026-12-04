package trust

// Outcomes every dev-trust JSON output reports in its outcome field. Blocked
// and failed exit 1, paused exits 3, needs_decision exits 4, and a usage
// error exits 2.
const (
	OutcomePassed        = "passed"
	OutcomeFailed        = "failed"
	OutcomeBlocked       = "blocked"
	OutcomePaused        = "paused"
	OutcomeNeedsDecision = "needs_decision"
	OutcomeSkipped       = "skipped"
	OutcomeUsageError    = "usage_error"
	// OutcomeAccepted marks a violation a reviewer accepted with an approved
	// review (check --approved-by); it does not fail the check.
	OutcomeAccepted = "accepted"
	// OutcomeAwaitingApproval marks a weakening committed on the branch that
	// a local check reports as a notice: the pull request check decides it
	// with --approved-by.
	OutcomeAwaitingApproval = "awaiting_approval"
)
