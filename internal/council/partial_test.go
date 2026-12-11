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

// Only this deterministic fixture is executed; it never invokes a provider.
func TestPartialProcess(t *testing.T) {
	args := fixtureArgs()
	if len(args) < 2 {
		return
	}
	scenario, log := args[0], args[1]
	data, err := io.ReadAll(os.Stdin)
	var input struct {
		Role, Instructions string
		Candidate          council.Candidate
		Reviews            []council.Review
	}
	cwd, cwdErr := os.Getwd()
	entries, dirErr := os.ReadDir(cwd)
	want := council.Candidate{Mode: "legacy", Base: "base", Head: "head", Diff: "candidate patch", Evidence: "test evidence"}
	if err != nil || cwdErr != nil || dirErr != nil || len(entries) != 0 || json.Unmarshal(data, &input) != nil || input.Candidate != want {
		os.Exit(2)
	}
	role := input.Role
	f, err := os.OpenFile(log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(2)
	}
	fmt.Fprintf(f, "%s %d\n", role, os.Getpid())
	f.Close()
	if !strings.Contains(input.Instructions, "business reviewer must assess observable") || !strings.Contains(input.Instructions, "findings, not proof") {
		os.Exit(2)
	}
	if role == "judge" {
		if len(input.Reviews) != 4 {
			os.Exit(2)
		}
		for i, r := range input.Reviews {
			if r.Role != []string{"security", "performance", "architecture", "business"}[i] || (r.Status != "complete" && !(scenario == "incomplete" && r.Role == "security" && r.Status == "incomplete" && r.Limitations == "Missing technical context")) || len(r.Findings) != 0 {
				os.Exit(2)
			}
		}
		if !strings.Contains(input.Instructions, "not full approval") || !strings.Contains(input.Instructions, `approved|approved_with_notes|blocked`) {
			os.Exit(2)
		}
		switch scenario {
		case "blocked":
			fixtureOutput(`{"verdict":"blocked","summary":"Technical blocker","blockers":["Concrete regression"],"recommendations":[],"suggested_changes":["Fix regression"]}`)
		case "notes":
			fixtureOutput(`{"verdict":"approved_with_notes","summary":"Technical findings","blockers":[],"recommendations":["Measure load"],"suggested_changes":[]}`)
		case "wire-partial":
			fixtureOutput(`{"verdict":"partial","summary":"Partial","blockers":[],"recommendations":[],"suggested_changes":[]}`)
		case "inconsistent":
			fixtureOutput(`{"verdict":"approved","summary":"Wrong","blockers":["Regression"],"recommendations":[],"suggested_changes":[]}`)
		case "duplicate":
			fixtureOutput(`{"verdict":"blocked","verdict":"approved","summary":"Wrong","blockers":[],"recommendations":[],"suggested_changes":[]}`)
		default:
			fixtureOutput(`{"verdict":"approved","summary":"All checks passed.","blockers":[],"recommendations":[],"suggested_changes":[]}`)
		}
	} else {
		if len(input.Reviews) != 0 {
			os.Exit(2)
		}
		if role == "architecture" && !strings.Contains(input.Instructions, "legacy profile") {
			os.Exit(2)
		}
		if role == "security" {
			switch scenario {
			case "stderr":
				fmt.Fprint(os.Stderr, "PRIVATE_PROVIDER_DIAGNOSTIC")
				os.Exit(7)
			case "large-output":
				fixtureOutput(strings.Repeat("x", (64<<10)+1))
				os.Exit(0)
			case "malformed":
				fixtureOutput(`{"status":"complete"}`)
				os.Exit(0)
			case "incomplete":
				fixtureOutput(`{"status":"incomplete","findings":[],"limitations":"Missing technical context"}`)
				os.Exit(0)
			}
		}
		fixtureOutput(`{"status":"complete","findings":[]}`)
	}
	os.Exit(0)
}

func partialRunners(t *testing.T, scenario string) (council.Runners, string) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "calls")
	runners := fixtureRunners(t, trust.ProviderClaudeCode, "TestPartialProcess", scenario, log)
	return runners, log
}

func TestRunPartial(t *testing.T) {
	for _, tc := range []struct{ scenario, verdict, errText string }{
		{"approved", council.VerdictNeedsReview, ""}, {"notes", council.VerdictNeedsReview, ""}, {"blocked", "blocked", ""},
		{"wire-partial", "", "judge: invalid verdict"},
		{"inconsistent", "", "judge: inconsistent or incomplete verdict"},
		{"duplicate", "", "judge runner: expected valid response JSON"},
		{"stderr", "", "security runner: exit status 7"},
		{"large-output", "", "security runner: output exceeds 64 KiB"},
		{"malformed", "", "security: invalid review"},
		{"incomplete", council.VerdictNeedsReview, ""},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			runners, log := partialRunners(t, tc.scenario)
			c := council.Candidate{Mode: "legacy", Base: "base", Head: "head", Diff: "candidate patch", Evidence: "test evidence"}
			got, err := council.RunPartial(context.Background(), c, runners)
			if tc.errText != "" {
				if err == nil || err.Error() != tc.errText || !reflect.DeepEqual(got, council.Report{}) {
					t.Fatalf("got %+v, %v", got, err)
				}
				return
			}
			if err != nil || got.Verdict != tc.verdict || len(got.Reviews) != 4 {
				t.Fatalf("got %+v, %v", got, err)
			}
			judgeSummary := "Needs review: material evidence is insufficient.\nTechnical assessment (not approval): All checks passed."
			if tc.scenario == "notes" {
				judgeSummary = "Needs review: material evidence is insufficient.\nTechnical assessment (not approval): Technical findings"
			}
			gaps := "Business requirements were not validated.\n"
			if tc.scenario == "blocked" {
				judgeSummary = "Technical blocker"
			} else if tc.scenario == "incomplete" {
				gaps += "security review incomplete: Missing technical context\n"
			}
			if want := gaps + judgeSummary; got.Summary != want {
				t.Fatalf("summary = %q, want %q", got.Summary, want)
			}
			if tc.scenario == "blocked" && (!reflect.DeepEqual(got.Blockers, []string{"Concrete regression"}) || !reflect.DeepEqual(got.SuggestedChanges, []string{"Fix regression", "Supply business requirements and acceptance criteria, then rerun the council."})) {
				t.Fatalf("blocker changed: %+v", got)
			}
			if tc.scenario == "notes" && !reflect.DeepEqual(got.Recommendations, []string{"Measure load"}) {
				t.Fatalf("recommendations lost: %+v", got)
			}
			data, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(lines) != 5 {
				t.Fatalf("calls: %s", data)
			}
			pids := map[string]bool{}
			for i, role := range []string{"security", "performance", "architecture", "business", "judge"} {
				fields := strings.Fields(lines[i])
				if len(fields) != 2 || fields[0] != role || pids[fields[1]] {
					t.Fatalf("not independent ordered processes: %s", data)
				}
				pids[fields[1]] = true
			}
		})
	}
}

func TestPartialInputAndStrictPreservation(t *testing.T) {
	runners, log := partialRunners(t, "approved")
	for _, tc := range []struct {
		name   string
		c      council.Candidate
		strict bool
		want   string
	}{
		{"strict-empty-spec", council.Candidate{Diff: "patch"}, true, "council needs a non-empty specification and diff"},
		{"strict-blank-spec", council.Candidate{Diff: "patch", Spec: " \n"}, true, "council needs a non-empty specification and diff"},
		{"supplied-spec", council.Candidate{Diff: "patch", Spec: "criteria"}, false, "partial council requires a blank specification"},
		{"empty-diff", council.Candidate{}, false, "council needs a non-empty diff"},
		{"large-input", council.Candidate{Diff: strings.Repeat("x", council.MaxInput+1)}, false, "candidate exceeds 512 KiB; narrow the review scope"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := council.RunPartial
			if tc.strict {
				run = council.Run
			}
			got, err := run(context.Background(), tc.c, runners)
			if err == nil || err.Error() != tc.want || !reflect.DeepEqual(got, council.Report{}) {
				t.Fatalf("got %+v, %v", got, err)
			}
			if _, err := os.Stat(log); !os.IsNotExist(err) {
				t.Fatalf("validation invoked runner: %v", err)
			}
		})
	}
}
