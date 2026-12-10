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
		if scenario == "invalid-verdict" {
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
			if tc.scenario == "requirement" && !strings.Contains(strings.Join(got.Blockers, "\n"), "flow.go:12") {
				t.Fatalf("missing mandatory blocker: %+v", got)
			}
		})
	}
}
