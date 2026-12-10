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
)

func TestCouncilProcess(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-3] != "council-process" {
		return
	}
	role, scenario := os.Args[len(os.Args)-2], os.Args[len(os.Args)-1]
	data, err := io.ReadAll(os.Stdin)
	cwd, cwdErr := os.Getwd()
	entries, dirErr := os.ReadDir(cwd)
	var input struct {
		Role, Instructions string
		Candidate          struct{ Diff, Spec string }
		Reviews            []json.RawMessage
	}
	if err != nil || cwdErr != nil || dirErr != nil || len(entries) != 0 || json.Unmarshal(data, &input) != nil || input.Role != role || input.Candidate.Spec != "acceptance criteria" || input.Candidate.Diff != "candidate patch" {
		os.Exit(2)
	}
	if role == "judge" {
		if len(input.Reviews) != 4 {
			os.Exit(2)
		}
		if scenario == "duplicate-verdict" {
			fmt.Print(`{"verdict":"blocked","verdict":"approved","summary":"Candidate passed","blockers":[],"recommendations":[],"suggested_changes":[]}`)
		} else if scenario == "alias-verdict" {
			fmt.Print(`{"verdict":"blocked","VERDICT":"approved","summary":"Candidate passed","blockers":[],"recommendations":[],"suggested_changes":[]}`)
		} else if scenario == "invalid-verdict" {
			fmt.Print(`{"verdict":"maybe","summary":"unknown"}`)
		} else {
			fmt.Print(`{"verdict":"approved_with_notes","summary":"Candidate passed","blockers":[],"recommendations":["Follow up"],"suggested_changes":[]}`)
		}
	} else {
		if len(input.Reviews) != 0 {
			os.Exit(2)
		}
		if role == "architecture" && !strings.Contains(input.Instructions, "agent-first") {
			os.Exit(2)
		}
		switch {
		case role == "business" && scenario == "requirement":
			fmt.Print(`{"status":"complete","findings":[{"class":"requirement_failure","location":"flow.go:12","detail":"Requirement absent","remediation":"Implement the rule"}]}`)
		case role == "business" && scenario == "marked-requirement":
			fmt.Print(`{"status":"complete","findings":[{"class":"rule_gap","location":"flow.go:12","detail":"[FALHA DE REQUISITO] Missing rule","remediation":"Implement the rule"}]}`)
		case role == "security" && scenario == "duplicate-status":
			fmt.Print(`{"status":"incomplete","status":"complete","findings":[]}`)
		case role == "security" && scenario == "alias-status":
			fmt.Print(`{"status":"incomplete","STATUS":"complete","findings":[]}`)
		case role == "business" && scenario == "duplicate-finding":
			fmt.Print(`{"status":"complete","findings":[{"class":"requirement_failure","class":"rule_gap","location":"flow.go:12","detail":"Missing rule","remediation":"Implement the rule"}]}`)
		case role == "business" && scenario == "alias-finding":
			fmt.Print(`{"status":"complete","findings":[{"class":"requirement_failure","CLASS":"rule_gap","location":"flow.go:12","detail":"Missing rule","remediation":"Implement the rule"}]}`)
		case role == "security" && scenario == "deep-json":
			fmt.Print(`{"findings":` + strings.Repeat("[", 65) + `0` + strings.Repeat("]", 65) + `,"status":"complete"}`)
		case role == "business" && scenario == "incomplete":
			fmt.Print(`{"status":"incomplete","findings":[],"limitations":"Missing context"}`)
		case role == "security" && scenario == "malformed":
			fmt.Print(`{"status":"complete"}`)
		default:
			fmt.Print(`{"status":"complete","findings":[]}`)
		}
	}
	os.Exit(0)
}

func TestRun(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "runner-config.json")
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
		{"incomplete", "", "business review incomplete: Missing context", 0},
		{"malformed", "", "security: invalid review", 0},
		{"invalid-verdict", "", "judge: invalid verdict", 0},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			runners := map[string][]string{}
			for _, role := range []string{"security", "performance", "architecture", "business", "judge"} {
				runners[role] = []string{exe, "-test.run=^TestCouncilProcess$", "--", "council-process", role, tc.scenario}
			}
			config, _ := json.Marshal(runners)
			if err := os.WriteFile(log, config, 0600); err != nil {
				t.Fatal(err)
			}
			loaded, err := council.LoadRunners(log)
			if err != nil {
				t.Fatal(err)
			}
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
				wantSummary = "Blocked: the business review found a requirement failure."
			}
			if got.Summary != wantSummary {
				t.Fatalf("strict summary changed: got %q, want %q", got.Summary, wantSummary)
			}
			if (tc.scenario == "requirement" || tc.scenario == "marked-requirement") && !strings.Contains(strings.Join(got.Blockers, "\n"), "Requirement failure at flow.go:12:") {
				t.Fatalf("missing mandatory blocker: %+v", got)
			}
		})
	}
}
