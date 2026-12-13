package council_test

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/lutian/dev-trust/internal/council"
	"github.com/lutian/dev-trust/internal/trust"
)

func TestCouncilProcess(t *testing.T) {
	args := fixtureArgs()
	if len(args) == 0 {
		return
	}
	scenario := args[0]
	data, err := io.ReadAll(os.Stdin)
	cwd, cwdErr := os.Getwd()
	entries, dirErr := os.ReadDir(cwd)
	var input struct {
		Role, Instructions string
		Candidate          struct{ Diff, Spec string }
		Reviews            []json.RawMessage
	}
	if err != nil || cwdErr != nil || dirErr != nil || len(entries) != 0 || json.Unmarshal(data, &input) != nil || input.Candidate.Spec != "acceptance criteria" || input.Candidate.Diff != "candidate patch" {
		os.Exit(2)
	}
	role := input.Role
	if role == "judge" {
		if len(input.Reviews) != 4 {
			os.Exit(2)
		}
		if scenario == "duplicate-verdict" {
			fixtureOutput(`{"score":8,"verdict":"blocked","verdict":"approved","summary":"Candidate passed","blockers":[],"recommendations":[],"suggested_changes":[]}`)
		} else if scenario == "alias-verdict" {
			fixtureOutput(`{"score":8,"verdict":"blocked","VERDICT":"approved","summary":"Candidate passed","blockers":[],"recommendations":[],"suggested_changes":[]}`)
		} else if scenario == "invalid-verdict" {
			fixtureOutput(`{"score":8,"verdict":"maybe","summary":"unknown"}`)
		} else {
			fixtureOutput(`{"score":8,"verdict":"approved_with_notes","summary":"Candidate passed","blockers":[],"recommendations":["Follow up"],"suggested_changes":[]}`)
		}
	} else {
		if len(input.Reviews) != 0 {
			os.Exit(2)
		}
		if role == "architecture" && !strings.Contains(input.Instructions, "perfil de arquitetura orientado a agentes") {
			os.Exit(2)
		}
		switch {
		case role == "business" && scenario == "requirement":
			fixtureOutput(`{"score":7,"status":"complete","findings":[{"class":"requirement_failure","location":"flow.go:12","detail":"Requirement absent","remediation":"Implement the rule"}]}`)
		case role == "business" && scenario == "marked-requirement":
			fixtureOutput(`{"score":7,"status":"complete","findings":[{"class":"rule_gap","location":"flow.go:12","detail":"[FALHA DE REQUISITO] Missing rule","remediation":"Implement the rule"}]}`)
		case role == "security" && scenario == "duplicate-status":
			fixtureOutput(`{"score":7,"status":"incomplete","status":"complete","findings":[]}`)
		case role == "security" && scenario == "alias-status":
			fixtureOutput(`{"score":7,"status":"incomplete","STATUS":"complete","findings":[]}`)
		case role == "business" && scenario == "duplicate-finding":
			fixtureOutput(`{"score":7,"status":"complete","findings":[{"class":"requirement_failure","class":"rule_gap","location":"flow.go:12","detail":"Missing rule","remediation":"Implement the rule"}]}`)
		case role == "business" && scenario == "alias-finding":
			fixtureOutput(`{"score":7,"status":"complete","findings":[{"class":"requirement_failure","CLASS":"rule_gap","location":"flow.go:12","detail":"Missing rule","remediation":"Implement the rule"}]}`)
		case role == "security" && scenario == "deep-json":
			fixtureOutput(`{"findings":` + strings.Repeat("[", 65) + `0` + strings.Repeat("]", 65) + `,"status":"complete"}`)
		case role == "business" && scenario == "incomplete":
			fixtureOutput(`{"score":7,"status":"incomplete","findings":[],"limitations":"Missing context"}`)
		case role == "security" && scenario == "malformed":
			fixtureOutput(`{"score":7,"status":"complete"}`)
		default:
			fixtureOutput(`{"score":7,"status":"complete","findings":[]}`)
		}
	}
	os.Exit(0)
}

func TestRun(t *testing.T) {
	candidate := council.Candidate{Mode: "greenfield", Diff: "candidate patch", Spec: "acceptance criteria"}
	for _, tc := range []struct {
		scenario, verdict, errContains string
		count                          int
	}{
		{"ok", "approved_with_notes", "", 4},
		{"requirement", "blocked", "", 4},
		{"marked-requirement", "blocked", "", 4},
		{"duplicate-status", "", "security runner: expected valid response JSON", 0},
		{"alias-status", "", "security runner: expected valid response JSON", 0},
		{"duplicate-finding", "", "business runner: expected valid response JSON", 0},
		{"alias-finding", "", "business runner: expected valid response JSON", 0},
		{"duplicate-verdict", "", "judge runner: expected valid response JSON", 0},
		{"alias-verdict", "", "judge runner: expected valid response JSON", 0},
		{"deep-json", "", "security runner: expected valid response JSON", 0},
		{"incomplete", council.VerdictNeedsReview, "", 4},
		{"malformed", "", "security: invalid review", 0},
		{"invalid-verdict", "", "judge: invalid verdict", 0},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			loaded := fixtureRunners(t, trust.ProviderClaudeCode, "TestCouncilProcess", tc.scenario)
			got, err := council.Run(context.Background(), candidate, loaded)
			if tc.errContains != "" {
				if err == nil || !strings.Contains(err.Error(), tc.errContains) || !reflect.DeepEqual(got, council.Report{}) {
					t.Fatalf("got %+v, %v", got, err)
				}
				return
			}
			if err != nil || got.Verdict != tc.verdict || len(got.Reviews) != tc.count {
				t.Fatalf("got %+v, %v", got, err)
			}
			wantSummary := "Candidate passed"
			if tc.scenario == "requirement" || tc.scenario == "marked-requirement" {
				wantSummary = "Candidate passed\nBloqueado: a revisão de negócio identificou uma falha de requisito."
			}
			if tc.scenario == "incomplete" {
				wantSummary = "Candidate passed\nPrecisa de revisão: as evidências materiais são insuficientes; a avaliação acima não é aprovação.\nRevisão de Regras de negócio incompleta: Missing context"
			}
			if got.Summary != wantSummary {
				t.Fatalf("strict summary changed: got %q, want %q", got.Summary, wantSummary)
			}
			if (tc.scenario == "requirement" || tc.scenario == "marked-requirement") && !strings.Contains(strings.Join(got.Blockers, "\n"), "Falha de requisito em flow.go:12:") {
				t.Fatalf("missing mandatory blocker: %+v", got)
			}
		})
	}
}

func TestSourceGapReportIsOutputOnly(t *testing.T) {
	machineGaps := "Contexto de código incompleto:\n[" + "source_missing" + "] src/dep.js"
	displayGaps := "Contexto de código incompleto:\nsrc/dep.js: Código ausente, indisponível ou arquivo não regular."
	candidate := council.Candidate{Mode: "greenfield", Diff: "candidate patch", Spec: "acceptance criteria",
		SourceGaps: machineGaps, SourceGapReport: displayGaps}
	encoded, err := json.Marshal(candidate)
	var wire struct {
		SourceGaps string `json:"source_gaps"`
	}
	if err == nil {
		err = json.Unmarshal(encoded, &wire)
	}
	if err != nil || wire.SourceGaps != machineGaps || strings.Contains(string(encoded), displayGaps) {
		t.Fatalf("model input must carry stable evidence but omit display text: %s %v", encoded, err)
	}

	runners := fixtureRunners(t, trust.ProviderClaudeCode, "TestCouncilProcess", "ok")
	got, err := council.Run(context.Background(), candidate, runners)
	if err != nil || got.Verdict != council.VerdictNeedsReview || !strings.Contains(got.Summary, displayGaps) || strings.Contains(got.Summary, machineGaps) {
		t.Fatalf("localized details should appear only in the report: %+v %v", got, err)
	}
}

func TestSourceCountsTowardInputBudget(t *testing.T) {
	r := fixtureRunners(t, trust.ProviderClaudeCode, "TestCouncilProcess", "ok")
	got, err := council.Run(context.Background(), council.Candidate{Diff: "candidate patch", Spec: "acceptance criteria", Source: strings.Repeat("\"", council.MaxInput/2)}, r)
	if err == nil || err.Error() != "candidate exceeds 512 KiB; narrow the review scope" || !reflect.DeepEqual(got, council.Report{}) {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}
