package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const remoteURL = "https://github.com/acme/widget/pull/7"
const remoteBase = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const remoteHead = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
const remotePatch = "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-old\n+new\n"
const remoteInjection = "@everyone [click](https://evil.test) <img src=x>\n```\n    ```\n\x1b[31m\u202e"

// The public CLI uses the real gh adapter and real subprocess model runners.
func TestCouncilRemoteProcess(t *testing.T) {
	if len(os.Args) < 4 || os.Args[2] != "--" {
		return
	}
	args := os.Args
	mode := args[len(args)-1]
	if mode == "gh" {
		data, _ := io.ReadAll(os.Stdin)
		f, _ := os.OpenFile(os.Getenv("REMOTE_CALLS"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		json.NewEncoder(f).Encode(struct {
			Args  []string
			Input string
		}{args[3 : len(args)-1], string(data)})
		f.Close()
		joined := strings.Join(args[3:len(args)-1], " ")
		if strings.Contains(joined, "--method POST") {
			os.WriteFile(os.Getenv("REMOTE_POST"), data, 0600)
			if os.Getenv("REMOTE_FAIL_POST") == "yes" {
				os.Exit(1)
			}
			if os.Getenv("REMOTE_CHANGE_AFTER_POST") == "yes" {
				os.WriteFile(os.Getenv("REMOTE_DRIFT"), []byte("changed"), 0600)
			}
			fmt.Print(`{"html_url":"https://github.com/acme/widget/pull/7#issuecomment-42"}`)
		} else if strings.Contains(joined, "application/vnd.github.diff") {
			fmt.Print(remotePatch)
		} else {
			title := "Untrusted PR title"
			if b, _ := os.ReadFile(os.Getenv("REMOTE_DRIFT")); len(b) > 0 {
				title = "changed"
			}
			if os.Getenv("REMOTE_CHANGE_AT_POST") == "yes" {
				calls, _ := os.ReadFile(os.Getenv("REMOTE_CALLS"))
				if strings.Count(string(calls), "application/vnd.github+json") >= 4 {
					title = "changed immediately before POST"
				}
			}
			m := map[string]any{"id": 17, "number": 7, "state": "open", "title": title, "body": os.Getenv("REMOTE_BODY"), "changed_files": 1,
				"base": map[string]any{"sha": remoteBase, "ref": "main", "repo": map[string]any{"id": 1, "full_name": "acme/widget"}},
				"head": map[string]any{"sha": remoteHead, "ref": "feature", "repo": map[string]any{"id": 2, "full_name": "fork/widget"}}}
			json.NewEncoder(os.Stdout).Encode(m)
		}
		os.Exit(0)
	}
	councilRestoreMockEnv(args[4])
	provider := args[6]
	var req struct {
		Role      string
		Reviews   []struct{ Role, Status, Limitations string }
		Candidate struct{ Base, Head, Diff, Spec, Evidence string }
	}
	b := councilMockInput(provider, args[7:])
	if json.Unmarshal(b, &req) != nil || req.Candidate.Base != remoteBase || req.Candidate.Head != remoteHead || req.Candidate.Diff != remotePatch || !strings.Contains(req.Candidate.Evidence, "Untrusted PR title") {
		os.Exit(8)
	}
	councilMockModel(provider, req.Role, args[7:])
	if req.Candidate.Spec != os.Getenv("REMOTE_SPEC") {
		os.Exit(7)
	}
	f, _ := os.OpenFile(os.Getenv("REMOTE_MODELS"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	fmt.Fprintln(f, req.Role)
	f.Close()
	if os.Getenv("REMOTE_INVALID") == "yes" {
		councilProviderReply(provider, `{}`)
		os.Exit(0)
	}
	if req.Role == "judge" {
		if len(req.Reviews) != 4 || req.Reviews[0].Role != "security" || req.Reviews[1].Role != "performance" || req.Reviews[2].Role != "architecture" || req.Reviews[3].Role != "business" {
			os.Exit(9)
		}
		if os.Getenv("REMOTE_CHANGE") == "yes" {
			os.WriteFile(os.Getenv("REMOTE_DRIFT"), []byte("changed"), 0600)
		}
		verdict, summary, blockers := "approved", "OK", []string{}
		if os.Getenv("REMOTE_BLOCK") == "yes" {
			verdict, blockers = "blocked", []string{"Fix technical defect"}
		}
		if os.Getenv("REMOTE_INJECT") == "yes" {
			summary = remoteInjection + strings.Repeat("x", 1000)
		}
		councilProviderObject(provider, map[string]any{"verdict": verdict, "summary": summary, "blockers": blockers, "recommendations": []string{"Improve tests"}, "suggested_changes": []string{"Simplify branch"}})
	} else if os.Getenv("REMOTE_COVERAGE") == "yes" {
		class := map[string]string{"security": "high", "performance": "medium", "architecture": "optional_improvement", "business": "ambiguity"}[req.Role]
		long := strings.Repeat("\U0001f600", 1000)
		councilProviderObject(provider, map[string]any{"status": "incomplete", "limitations": req.Role + " coverage missing " + long, "findings": []map[string]string{{"class": class, "location": "a.txt:1" + long, "detail": "Observed issue " + long, "remediation": "Validate contract " + long}}})
	} else if req.Role == "security" && os.Getenv("REMOTE_INCOMPLETE") == "yes" {
		councilProviderReply(provider, `{"status":"incomplete","findings":[],"limitations":"The patch does not include the authorization contract; verify it before merging."}`)
	} else if req.Role == "business" && os.Getenv("REMOTE_REQUIREMENT") == "yes" {
		councilProviderReply(provider, `{"status":"complete","findings":[{"class":"requirement_failure","location":"a.txt:1","detail":"Missing required behavior","remediation":"Implement it"}]}`)
	} else {
		councilProviderReply(provider, `{"status":"complete","findings":[]}`)
	}
	os.Exit(0)
}

func remoteFixture(t *testing.T) (string, string, string, string) {
	t.Helper()
	councilHome(t)
	dir := t.TempDir()
	exe, _ := os.Executable()
	for key, name := range map[string]string{"REMOTE_CALLS": "calls", "REMOTE_POST": "post", "REMOTE_MODELS": "models", "REMOTE_DRIFT": "drift"} {
		t.Setenv(key, filepath.Join(dir, name))
	}
	// gh never contacts a network, and an unexpected git invocation fails.
	wrapper := fmt.Sprintf("#!/bin/sh\nexec %q -test.run=^TestCouncilRemoteProcess$ -- \"$@\" gh\n", exe)
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(wrapper), 0700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "git"), []byte("#!/bin/sh\nexit 99\n"), 0700)
	t.Setenv("PATH", dir)
	config := councilMockCLIs(t, dir, "TestCouncilRemoteProcess", "remote-council", "ok")
	return config, filepath.Join(dir, "calls"), filepath.Join(dir, "post"), filepath.Join(dir, "models")
}

func TestCouncilRemoteRunsWithoutAdapter(t *testing.T) {
	_, _, _, _ = remoteFixture(t)
	out, err := runTrustCapture("council", "pr", remoteURL)
	if ExitCode(err) != 1 || err == nil || err.Error() != "council: needs_review" || !strings.Contains(out, "council: needs_review\n") {
		t.Fatalf("remote council without adapter: exit=%d out=%q err=%v", ExitCode(err), out, err)
	}
}

func TestCouncilRemotePublishesReasonedNonApproval(t *testing.T) {
	_, calls, post, models := remoteFixture(t)
	councilTestEnv(t, "REMOTE_INCOMPLETE", "yes")
	out, err := runTrustCapture("council", "pr", remoteURL, "--comment")
	const limitation = "The patch does not include the authorization contract; verify it before merging."
	if ExitCode(err) != 1 || err == nil || err.Error() != "council: needs_review" || !strings.Contains(out, "council: needs_review\n") || !strings.Contains(out, limitation) || !strings.Contains(out, remoteURL+"#issuecomment-42") {
		t.Fatalf("exit=%d stdout=%q error=%v", ExitCode(err), out, err)
	}
	if b, err := os.ReadFile(models); err != nil || string(b) != "security\nperformance\narchitecture\nbusiness\njudge\n" {
		t.Fatalf("model roles=%q: %v", b, err)
	}
	if b, err := os.ReadFile(post); err != nil || !strings.Contains(string(b), "council: needs_review") || !strings.Contains(string(b), limitation) {
		t.Fatalf("comment=%q: %v", b, err)
	}
	if b, err := os.ReadFile(calls); err != nil || strings.Count(string(b), `"POST"`) != 1 || !strings.Contains(string(b), "repos/acme/widget/issues/7/comments") {
		t.Fatalf("unexpected GitHub calls=%q: %v", b, err)
	}
}

func TestCouncilRemoteIncompleteCoverage(t *testing.T) {
	for _, comment := range []bool{false, true} {
		t.Run(fmt.Sprint(comment), func(t *testing.T) {
			_, calls, post, _ := remoteFixture(t)
			councilTestEnv(t, "REMOTE_COVERAGE", "yes")
			councilTestEnv(t, "REMOTE_INJECT", "yes")
			args := []string{"council", "pr", remoteURL}
			if comment {
				args = append(args, "--comment")
			}
			out, err := runTrustCapture(args...)
			if ExitCode(err) != 1 || err == nil || err.Error() != "council: needs_review" {
				t.Fatalf("out=%q err=%v", out, err)
			}
			for _, text := range []string{"security coverage missing", "performance coverage missing", "architecture coverage missing", "business coverage missing", "Observed issue", "Validate contract", "a.txt:1", "[truncated]"} {
				if !strings.Contains(out, text) {
					t.Fatalf("missing %q in report: %q", text, out)
				}
			}
			if strings.ContainsAny(out, "\x1b\r\u202e") || len(out) >= 64<<10 {
				t.Fatalf("unsafe/unbounded report: %d bytes", len(out))
			}
			c, _ := os.ReadFile(calls)
			posts := strings.Count(string(c), `--method","POST`)
			if (!comment && posts != 0) || (comment && posts != 1) {
				t.Fatalf("posts=%d calls=%s", posts, c)
			}
			if comment {
				var payload struct{ Body string }
				b, err := os.ReadFile(post)
				if err != nil || json.Unmarshal(b, &payload) != nil || len(payload.Body) >= 64<<10 || strings.ContainsAny(payload.Body, "\x1b\r\u202e") {
					t.Fatalf("unsafe/unbounded comment (%d bytes): %v", len(payload.Body), err)
				}
			}
		})
	}
}

func TestCouncilRemoteReview(t *testing.T) {
	for _, tc := range []struct {
		name, body, spec, verdict   string
		block, requirement, comment bool
	}{
		{name: "partial", verdict: "needs_review"},
		{name: "partial-comment", verdict: "needs_review", comment: true},
		{name: "technical-block", verdict: "blocked", block: true, comment: true},
		{name: "criteria", body: "## Acceptance criteria\n- Return the requested value\n", spec: "- Return the requested value", verdict: "approved", comment: true},
		{name: "portuguese", body: "## Critérios de aceite\n1. Retornar o valor solicitado\n", spec: "1. Retornar o valor solicitado", verdict: "approved"},
		{name: "requirement-block", body: "## Acceptance criteria\n- Return the requested value\n", spec: "- Return the requested value", verdict: "blocked", requirement: true, comment: true},
		{name: "explicit-precedence", body: "## Acceptance criteria\n- Return the requested value\n", spec: "Local operator requirements", verdict: "approved", comment: true},
		{name: "placeholders", body: "## Acceptance criteria\n<!-- - Return the requested value -->\n- TODO describe real criteria\n- N/A\n- [ ] TBD\n", verdict: "needs_review"},
		{name: "empty", body: "## Acceptance criteria\n\n## Changes\n- Return the requested value\n", verdict: "needs_review"},
		{name: "fenced", body: "```markdown\n## Acceptance criteria\n- Return the requested value\n```", verdict: "needs_review"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, calls, post, models := remoteFixture(t)
			councilTestEnv(t, "REMOTE_BODY", tc.body)
			councilTestEnv(t, "REMOTE_SPEC", tc.spec)
			if tc.block {
				councilTestEnv(t, "REMOTE_BLOCK", "yes")
			}
			if tc.requirement {
				councilTestEnv(t, "REMOTE_REQUIREMENT", "yes")
			}
			args := []string{"council", "pr", remoteURL}
			if tc.name == "explicit-precedence" {
				p := filepath.Join(t.TempDir(), "spec.md")
				os.WriteFile(p, []byte(tc.spec), 0600)
				args = append(args, "--spec", p)
			}
			if tc.comment {
				args = append(args, "--comment")
			}
			out, err := runTrustCapture(args...)
			wantExit := 0
			if tc.verdict == "blocked" || tc.verdict == "needs_review" {
				wantExit = 1
			}
			if ExitCode(err) != wantExit || !strings.Contains(out, "council: "+tc.verdict+"\n") || !strings.Contains(out, remoteHead) || !strings.Contains(out, remoteBase) {
				t.Fatalf("exit=%d out=%q err=%v", ExitCode(err), out, err)
			}
			for _, s := range []string{"Summary:", "Blocking problems", "Recommended improvements", "Suggested changes"} {
				if !strings.Contains(out, s) {
					t.Fatalf("missing %s: %q", s, out)
				}
			}
			if tc.spec == "" && (!strings.Contains(out, "Business requirements were not validated") || strings.Contains(out, "council: approved")) {
				t.Fatal(out)
			}
			m, _ := os.ReadFile(models)
			wantRoles := "security\nperformance\narchitecture\nbusiness\njudge\n"
			if string(m) != wantRoles {
				t.Fatalf("roles=%q", m)
			}
			c, _ := os.ReadFile(calls)
			posts := strings.Count(string(c), `--method","POST`)
			if tc.comment {
				if posts != 1 || !strings.Contains(out, remoteURL+"#issuecomment-42") || !strings.Contains(string(c), "repos/acme/widget/issues/7/comments") {
					t.Fatalf("calls=%s out=%s", c, out)
				}
				var payload struct{ Body string }
				p, _ := os.ReadFile(post)
				if json.Unmarshal(p, &payload) != nil {
					t.Fatal(string(p))
				}
				if !strings.Contains(payload.Body, remoteHead) || !strings.Contains(payload.Body, remoteBase) || !strings.Contains(payload.Body, "    council: "+tc.verdict) {
					t.Fatal(payload.Body)
				}
				terminalReport := strings.Split(out, "Comment: ")[0]
				wantBody := "## dev-trust Council\n\nInformational review only; not a merge decision or formal GitHub review.\n\n"
				for _, line := range strings.Split(strings.TrimSuffix(terminalReport, "\n"), "\n") {
					wantBody += "    " + line + "\n"
				}
				if payload.Body != wantBody {
					t.Fatalf("comment differs from terminal report: %q", payload.Body)
				}
			} else if posts != 0 {
				t.Fatal(string(c))
			}
		})
	}
}

func TestCouncilRemoteRejectsBeforeNetwork(t *testing.T) {
	for _, kind := range []string{"url", "removed-runners", "unknown", "duplicate", "duplicate-spec", "missing-value", "empty-spec", "directory-spec", "large-spec", "missing-provider"} {
		t.Run(kind, func(t *testing.T) {
			_, calls, _, models := remoteFixture(t)
			args := []string{"council", "pr", remoteURL}
			exit := 2
			switch kind {
			case "url":
				args[2] = "https://evil.test/acme/widget/pull/7"
			case "removed-runners":
				args = append(args, "--runners", "/obsolete")
			case "duplicate-spec":
				args = append(args, "--spec", "one", "--spec", "two")
			case "unknown":
				args = append(args, "--cwd", ".")
			case "duplicate":
				args = append(args, "--comment", "--comment")
			case "missing-value":
				args = append(args, "--spec")
			case "missing-provider":
				t.Setenv("PATH", t.TempDir())
				exit = 1
			default:
				p := t.TempDir()
				if kind != "directory-spec" {
					p = filepath.Join(p, "spec.md")
					s := " \n"
					if kind == "large-spec" {
						s = strings.Repeat("x", (512<<10)+1)
					}
					os.WriteFile(p, []byte(s), 0600)
				}
				args = append(args, "--spec", p)
				exit = 1
			}
			out, err := runTrustCapture(args...)
			if ExitCode(err) != exit || out != "" {
				t.Fatalf("exit=%d out=%q err=%v", ExitCode(err), out, err)
			}
			for _, p := range []string{calls, models} {
				if b, _ := os.ReadFile(p); len(b) != 0 {
					t.Fatalf("unexpected calls: %s", b)
				}
			}
		})
	}
}

func TestCouncilRemoteHelp(t *testing.T) {
	_, calls, _, models := remoteFixture(t)
	for _, args := range [][]string{{"--help"}, {"council", "--help"}, {"council", "pr", "--help"}} {
		out, err := runTrustCapture(args...)
		if err != nil || !strings.Contains(out, "council pr <github-pr-url>") || !strings.Contains(out, "--comment") || strings.Contains(out, "--runners") {
			t.Fatalf("help: %q %v", out, err)
		}
		for _, text := range []string{"four specialists", "judge", "needs_review", "blocked", "evidence", "scores"} {
			if !strings.Contains(strings.ToLower(out), text) {
				t.Fatalf("missing help explanation %q: %q", text, out)
			}
		}
	}
	for _, p := range []string{calls, models} {
		if b, _ := os.ReadFile(p); len(b) != 0 {
			t.Fatalf("help invoked processes: %s", b)
		}
	}
}

func TestCouncilRemotePublicationBoundary(t *testing.T) {
	for _, kind := range []string{"changed", "changed-before-post", "changed-after-post", "injection", "ambiguous", "malformed"} {
		t.Run(kind, func(t *testing.T) {
			_, calls, post, _ := remoteFixture(t)
			if kind == "malformed" {
				councilTestEnv(t, "REMOTE_INVALID", "yes")
			}
			if kind == "changed" {
				councilTestEnv(t, "REMOTE_CHANGE", "yes")
			}
			if kind == "changed-before-post" {
				councilTestEnv(t, "REMOTE_CHANGE_AT_POST", "yes")
			}
			if kind == "changed-after-post" {
				councilTestEnv(t, "REMOTE_CHANGE_AFTER_POST", "yes")
			}
			if kind == "injection" {
				councilTestEnv(t, "REMOTE_INJECT", "yes")
			}
			if kind == "ambiguous" {
				councilTestEnv(t, "REMOTE_FAIL_POST", "yes")
			}
			out, err := runTrustCapture("council", "pr", remoteURL, "--comment")
			c, _ := os.ReadFile(calls)
			posts := strings.Count(string(c), `--method","POST`)
			if kind == "changed" || kind == "changed-before-post" || kind == "malformed" {
				if ExitCode(err) != 1 || out != "" || posts != 0 {
					t.Fatalf("out=%q err=%v calls=%s", out, err, c)
				}
				return
			}
			if posts != 1 {
				t.Fatalf("posts=%d calls=%s", posts, c)
			}
			if kind == "changed-after-post" {
				want := "council: comment posted at " + remoteURL + "#issuecomment-42; could not confirm the reviewed snapshot is still current (not retried): GitHub pull request changed since review"
				if ExitCode(err) != 1 || out != "" || err.Error() != want {
					t.Fatalf("out=%q err=%v", out, err)
				}
				return
			}
			if kind == "ambiguous" {
				if ExitCode(err) != 1 || out != "" || !strings.Contains(err.Error(), "inspect the PR before rerunning") {
					t.Fatalf("out=%q err=%v", out, err)
				}
				return
			}
			if ExitCode(err) != 1 || err == nil || err.Error() != "council: needs_review" {
				t.Fatal(err)
			}
			var payload struct{ Body string }
			b, _ := os.ReadFile(post)
			json.Unmarshal(b, &payload)
			for _, line := range strings.Split(strings.TrimSuffix(payload.Body, "\n"), "\n") {
				if line != "" && !strings.HasPrefix(line, "    ") && !strings.HasPrefix(line, "## ") && !strings.HasPrefix(line, "Reviewed ") && !strings.HasPrefix(line, "Informational ") {
					t.Fatalf("active line %q", line)
				}
			}
			if strings.ContainsAny(payload.Body, "\x1b\r\u202e") || len(payload.Body) > 65536 || !strings.Contains(payload.Body, "[truncated]") {
				t.Fatalf("unsafe/unbounded %q", payload.Body)
			}
		})
	}
}
