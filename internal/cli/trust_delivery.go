package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/lutian/dev-trust/internal/filemerge"
	"github.com/lutian/dev-trust/internal/trust"
)

type trustDeliveryReason struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	Actionable bool   `json:"actionable"`
	// Next is the exact command that fixes or rechecks the reason.
	Next string `json:"next,omitempty"`
}

type trustDeliveryVerdict struct {
	Schema                string                `json:"schema"`
	Root                  string                `json:"root"`
	Commit                string                `json:"commit"`
	Dirty                 bool                  `json:"dirty"`
	Status                string                `json:"status"`
	Outcome               string                `json:"outcome"`
	Reasons               []trustDeliveryReason `json:"reasons"`
	ContinuationExhausted bool                  `json:"continuation_exhausted"`
	// violations are the check's blocks behind the reasons, for the hooks.
	violations []trust.Violation
}

func evaluateTrustDelivery(root string) (*trustDeliveryVerdict, error) {
	var out bytes.Buffer
	checkErr := runTrustCheck(root, trustOptions{json: true, deferCommitted: !trustInCI()}, &out)
	cfg, found, loadErr := trust.Load(root)
	// A project switched off (enabled: false, as 'dev-trust off' sets) is
	// quiet: off is a decision, and trust check still reports it against the
	// base, which the CI gate runs. A deleted config is not off and blocks.
	if loadErr == nil && found && !cfg.Enabled {
		return nil, nil
	}
	if checkErr == nil && loadErr == nil && !found {
		return nil, nil
	}
	head, _ := gitOutput(root, "rev-parse", "HEAD")
	status, statusErr := gitOutput(root, "status", "--porcelain")
	v := &trustDeliveryVerdict{Schema: "dev-trust.delivery/v1", Root: root,
		Commit: strings.TrimSpace(head), Dirty: statusErr != nil || strings.TrimSpace(status) != "",
		Status: "blocked", Outcome: trust.OutcomeBlocked, Reasons: []trustDeliveryReason{}}
	if checkErr != nil {
		var report trustCheckReport
		if json.Unmarshal(out.Bytes(), &report) != nil || len(report.Violations) == 0 {
			v.Reasons = append(v.Reasons, trustDeliveryReason{Code: "check-error", Message: checkErr.Error(), Actionable: true, Next: "dev-trust check --cwd " + root})
			return v, nil
		}
		for _, violation := range report.Violations {
			message := fmt.Sprintf("%s %s: %s", violation.Path, violation.Rule, violation.Message)
			if violation.Line != 0 {
				message = fmt.Sprintf("%s:%d %s: %s", violation.Path, violation.Line, violation.Rule, violation.Message)
			}
			v.Reasons = append(v.Reasons, trustDeliveryReason{Code: violation.Rule, Message: message, Actionable: violation.Outcome == "", Next: violation.Next})
		}
		v.violations = report.Violations
		v.Outcome = violationsOutcome(report.Violations)
		if v.Outcome == trust.OutcomePaused {
			v.Status = "paused"
		}
		return v, nil
	}
	if loadErr != nil {
		return nil, loadErr
	}
	if code, reason := trustDeliveryGap(root, cfg); reason != "" {
		v.Reasons = append(v.Reasons, trustDeliveryReason{Code: code, Message: reason, Actionable: true, Next: firstQuotedCommand(reason)})
		return v, nil
	}
	v.Status, v.Outcome = "passed", trust.OutcomePassed
	return v, nil
}

func trustDeliveryContinuation(cwd, sessionID string, looping bool) (string, error) {
	top, err := gitShowTopLevel(cwd)
	if err != nil {
		return "", nil
	}
	root, err := filepath.EvalSymlinks(top)
	if err != nil {
		return "", err
	}
	verdict, err := evaluateTrustDelivery(root)
	if err != nil {
		return "", err
	}
	if verdict == nil {
		return "", persistTrustDelivery(root, nil)
	}
	reason, suffix := "", ""
	switch {
	case len(verdict.violations) > 0:
		reason = compactTrustCheckReason(root, verdict.violations)
	case len(verdict.Reasons) > 0 && verdict.Reasons[0].Actionable:
		first := verdict.Reasons[0]
		reason = fmt.Sprintf("dev-trust [%s]: %s", first.Code, strings.TrimPrefix(first.Message, "dev-trust: "))
		if first.Code == "proof-missing" || first.Code == "proof-changed" {
			suffix = "-delivery"
		}
	}
	if reason != "" {
		quiet, err := trustQuietApplies(root, verdict)
		if err != nil {
			return "", err
		}
		if quiet {
			return "", persistTrustDelivery(root, verdict)
		}
	}
	statePath, persist := trustStopHookStatePath(sessionID + suffix)
	if reason != "" {
		held, holdErr := trustStopHookHold(looping, persist, statePath, reason)
		if holdErr != nil {
			return "", holdErr
		}
		verdict.ContinuationExhausted = held == ""
		reason = held
	} else if persist && verdict.Status == "passed" {
		for _, suffix := range []string{"", "-delivery"} {
			if p, ok := trustStopHookStatePath(sessionID + suffix); ok {
				if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
					return "", err
				}
			}
		}
	}
	if err := persistTrustDelivery(root, verdict); err != nil {
		return "", err
	}
	return reason, nil
}

// persistTrustDelivery writes verdict to delivery.json under the git trust
// state directory, or removes the file when trust is off (nil verdict).
func persistTrustDelivery(root string, verdict *trustDeliveryVerdict) error {
	state, err := trustStateDir(root)
	if err != nil {
		return err
	}
	path := filepath.Join(state, "delivery.json")
	if verdict == nil {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(state, 0755); err != nil {
		return err
	}
	data, err := json.Marshal(verdict)
	if err != nil {
		return err
	}
	if _, err := filemerge.WriteFileAtomic(path, data, 0644); err != nil {
		return fmt.Errorf("trust delivery: persist verdict: %w; make %s writable and rerun 'dev-trust verify --cwd %s'", err, state, root)
	}
	return nil
}
