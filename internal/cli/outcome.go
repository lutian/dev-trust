package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/lutian/dev-trust/internal/trust"
)

// Exit codes of the dev-trust binary. Any other error exits 1.
const (
	ExitPassed        = 0
	ExitFailed        = 1
	ExitUsage         = 2
	ExitPaused        = 3
	ExitNeedsDecision = 4
)

// outcomeError carries the outcome of a command that did not pass, so the
// exit code never depends on the wording of the message.
type outcomeError struct {
	outcome string
	err     error
}

func (e *outcomeError) Error() string { return e.err.Error() }
func (e *outcomeError) Unwrap() error { return e.err }

// withOutcome tags err with outcome; a nil err stays nil.
func withOutcome(outcome string, err error) error {
	if err == nil {
		return nil
	}
	return &outcomeError{outcome: outcome, err: err}
}

// errorOutcome is the outcome an error stands for: the tagged one, else
// failed.
func errorOutcome(err error) string {
	if err == nil {
		return trust.OutcomePassed
	}
	var tagged *outcomeError
	if errors.As(err, &tagged) {
		return tagged.outcome
	}
	return trust.OutcomeFailed
}

// ExitCode maps an error returned by RunTrust to the process exit code.
func ExitCode(err error) int {
	switch errorOutcome(err) {
	case trust.OutcomePassed, trust.OutcomeSkipped:
		return ExitPassed
	case trust.OutcomeUsageError:
		return ExitUsage
	case trust.OutcomePaused:
		return ExitPaused
	case trust.OutcomeNeedsDecision:
		return ExitNeedsDecision
	default:
		return ExitFailed
	}
}

// violationsOutcome decides a list of blocking violations from their outcome
// fields: passed when there are none, paused when every one waits for the
// usage limit, needs_decision when every one waits for a person and at least
// one needs a decision, else blocked (an agent can fix them).
func violationsOutcome(violations []trust.Violation) string {
	if len(violations) == 0 {
		return trust.OutcomePassed
	}
	paused, decision := 0, 0
	for _, v := range violations {
		switch v.Outcome {
		case trust.OutcomePaused:
			paused++
		case trust.OutcomeNeedsDecision:
			decision++
		default:
			return trust.OutcomeBlocked
		}
	}
	if decision > 0 {
		return trust.OutcomeNeedsDecision
	}
	return trust.OutcomePaused
}

// trustJSONFailure is what a --json command prints when it stops before its
// report: the outcome and the error message.
type trustJSONFailure struct {
	Schema  string   `json:"schema"`
	Outcome string   `json:"outcome"`
	Error   string   `json:"error"`
	Missing []string `json:"missing,omitempty"`
}

func writeTrustJSON(stdout io.Writer, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "%s\n", encoded)
	return err
}

// writeTrustJSONFailure prints err as a --json failure of schema and returns
// it unchanged, so the exit code stays the error's.
func writeTrustJSONFailure(stdout io.Writer, schema string, err error, missing []string) error {
	_ = writeTrustJSON(stdout, trustJSONFailure{Schema: schema, Outcome: errorOutcome(err), Error: err.Error(), Missing: missing})
	return err
}

// trustWriteTracker records whether anything reached stdout.
type trustWriteTracker struct {
	w     io.Writer
	wrote bool
}

func (t *trustWriteTracker) Write(p []byte) (int, error) {
	t.wrote = t.wrote || len(p) > 0
	return t.w.Write(p)
}

// trustJSONOnFailure runs a --json command and, when it fails before
// printing its report, prints the failure as schema, so the caller always
// reads one JSON object. The error, and so the exit code, is unchanged.
func trustJSONOnFailure(stdout io.Writer, schema string, run func(io.Writer) error) error {
	tracker := &trustWriteTracker{w: stdout}
	err := run(tracker)
	if err != nil && !tracker.wrote {
		return writeTrustJSONFailure(stdout, schema, err, nil)
	}
	return err
}
