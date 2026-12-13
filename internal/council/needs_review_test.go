package council_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/lutian/dev-trust/internal/council"
	"github.com/lutian/dev-trust/internal/trust"
)

// Only this deterministic fixture is executed, never a live provider.
func TestNeedsReviewProcess(t *testing.T) {
	args := fixtureArgs()
	if len(args) < 2 {
		return
	}
	scenario, log := args[0], args[1]
	var input struct {
		Role, Instructions string
		Candidate          council.Candidate
		Reviews            []council.Review
	}
	data, err := io.ReadAll(os.Stdin)
	if err != nil || json.Unmarshal(data, &input) != nil {
		os.Exit(2)
	}
	f, err := os.OpenFile(log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(2)
	}
	fmt.Fprintln(f, input.Role)
	f.Close()
	incompleteRole := scenario
	if scenario == "blocked" || scenario == "mandatory" || scenario == "incomplete-judge-needs" {
		incompleteRole = "security"
	}
	if input.Role == "judge" {
		if len(input.Reviews) != 4 {
			os.Exit(3)
		}
		for i, r := range input.Reviews {
			role := []string{"security", "performance", "architecture", "business"}[i]
			if r.Role != role {
				os.Exit(3)
			}
			if role == incompleteRole && (r.Status != "incomplete" || r.Limitations != "Missing contract" || len(r.Findings) != 1 || r.Findings[0].Detail != "Observed impact") {
				os.Exit(3)
			}
		}
		switch scenario {
		case "judge-needs", "incomplete-judge-needs":
			fixtureOutput(`{"score":8,"verdict":"needs_review","summary":"Missing runtime evidence","blockers":[],"recommendations":[],"suggested_changes":["Run the documented integration test"]}`)
		case "judge-no-steps":
			fixtureOutput(`{"score":8,"verdict":"needs_review","summary":"Missing runtime evidence","blockers":[],"recommendations":[],"suggested_changes":[]}`)
		case "blocked":
			fixtureOutput(`{"score":8,"verdict":"blocked","summary":"Confirmed regression","blockers":["flow.go:12: confirmed data loss; preserve the record"],"recommendations":[],"suggested_changes":[]}`)
		default:
			fixtureOutput(`{"score":8,"verdict":"approved","summary":"Candidate passed","blockers":[],"recommendations":[],"suggested_changes":[]}`)
		}
	} else {
		if len(input.Reviews) != 0 {
			os.Exit(3)
		}
		switch {
		case input.Role == "security" && scenario == "invalid-incomplete":
			fixtureOutput(`{"score":7,"status":"incomplete","findings":[],"limitations":" "}`)
		case input.Role == "security" && scenario == "invalid-finding":
			fixtureOutput(`{"score":7,"status":"incomplete","findings":[{"class":"invented","location":"flow.go:12","detail":"Observed impact","remediation":"Check contract"}],"limitations":"Missing contract"}`)
		case input.Role == "security" && scenario == "missing-findings":
			fixtureOutput(`{"score":7,"status":"incomplete","limitations":"Missing contract"}`)
		case input.Role == "business" && scenario == "mandatory":
			fixtureOutput(`{"score":7,"status":"incomplete","findings":[{"class":"requirement_failure","location":"flow.go:12","detail":"Observed impact","remediation":"Implement commitment"}],"limitations":"Missing other context"}`)
		case input.Role == incompleteRole:
			class := map[string]string{"security": "high", "performance": "medium", "architecture": "optional_improvement", "business": "ambiguity"}[input.Role]
			fixtureOutput(fmt.Sprintf(`{"score":7,"status":"incomplete","findings":[{"class":%q,"location":"flow.go:12","detail":"Observed impact","remediation":"Check contract"}],"limitations":"Missing contract"}`, class))
		default:
			fixtureOutput(`{"score":7,"status":"complete","findings":[]}`)
		}
	}
	os.Exit(0)
}

func TestIncompleteSpecialistsReachJudge(t *testing.T) {
	for _, scenario := range []string{"security", "performance", "architecture", "business", "judge-needs", "incomplete-judge-needs", "judge-no-steps", "blocked", "mandatory", "invalid-incomplete", "invalid-finding", "missing-findings"} {
		t.Run(scenario, func(t *testing.T) {
			log := filepath.Join(t.TempDir(), "calls")
			r := fixtureRunners(t, trust.ProviderClaudeCode, "TestNeedsReviewProcess", scenario, log)
			got, err := council.Run(context.Background(), council.Candidate{Diff: "patch", Spec: "criteria"}, r)
			wantError := map[string]string{
				"judge-no-steps":     "judge: inconsistent or incomplete verdict",
				"invalid-incomplete": "security: invalid review",
				"invalid-finding":    "security: invalid finding",
				"missing-findings":   "security: invalid review",
			}[scenario]
			data, readErr := os.ReadFile(log)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if wantError != "" {
				if err == nil || err.Error() != wantError || !reflect.DeepEqual(got, council.Report{}) {
					t.Fatalf("got %+v, %v; want %s", got, err, wantError)
				}
				if scenario != "judge-no-steps" && string(data) != "security\n" {
					t.Fatalf("continued after invalid response: %s", data)
				}
				return
			}
			want := council.VerdictNeedsReview
			if scenario == "blocked" || scenario == "mandatory" {
				want = "blocked"
			}
			if err != nil || got.Verdict != want || len(got.Reviews) != 4 {
				t.Fatalf("got %+v, %v", got, err)
			}
			if string(data) != "security\nperformance\narchitecture\nbusiness\njudge\n" {
				t.Fatalf("calls=%s", data)
			}
			if scenario != "judge-needs" && scenario != "mandatory" && !strings.Contains(got.Summary, "Missing contract") {
				t.Fatalf("lost limitation: %+v", got)
			}
			if scenario == "security" && !strings.Contains(got.Summary, "Candidate passed\nPrecisa de revisão:") {
				t.Fatalf("lost judge rationale when blocking approval: %+v", got)
			}
			if strings.Contains(scenario, "judge-needs") && (!strings.Contains(got.Summary, "Missing runtime evidence") || got.SuggestedChanges[0] != "Run the documented integration test") {
				t.Fatalf("lost judge rationale or next step: %+v", got)
			}
			if want != "blocked" && len(got.Blockers) != 0 {
				t.Fatalf("invented blocker: %+v", got)
			}
			if want == council.VerdictNeedsReview && len(got.SuggestedChanges) == 0 {
				t.Fatalf("no next validation: %+v", got)
			}
		})
	}
}
