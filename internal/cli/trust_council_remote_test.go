package cli

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/lutian/dev-trust/internal/council"
	"github.com/lutian/dev-trust/internal/githubpr"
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
const remoteSource = "complete pinned source\n"
const remoteTree = "cccccccccccccccccccccccccccccccccccccccc"

func remoteBlobSHA() string {
	return fmt.Sprintf("%x", sha1.Sum([]byte(fmt.Sprintf("blob %d\x00%s", len(remoteSource), remoteSource))))
}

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
		} else if strings.Contains(joined, "/git/commits/") {
			if !strings.Contains(joined, "repos/fork/widget/git/commits/"+remoteHead) {
				os.Exit(11)
			}
			if os.Getenv("REMOTE_SOURCE_MISSING") == "yes" {
				os.Exit(1)
			}
			sha := remoteHead
			if os.Getenv("REMOTE_SOURCE_INVALID") == "yes" {
				sha = remoteBase
			}
			json.NewEncoder(os.Stdout).Encode(map[string]any{"sha": sha, "tree": map[string]string{"sha": remoteTree}})
		} else if strings.Contains(joined, "/git/trees/") {
			if !strings.Contains(joined, "repos/fork/widget/git/trees/"+remoteTree) {
				os.Exit(11)
			}
			json.NewEncoder(os.Stdout).Encode(map[string]any{"sha": remoteTree, "tree": []map[string]any{{"path": "a.txt", "type": "blob", "mode": "100644", "sha": remoteBlobSHA(), "size": len(remoteSource)}}})
		} else if strings.Contains(joined, "/git/blobs/") {
			if !strings.Contains(joined, "repos/fork/widget/git/blobs/"+remoteBlobSHA()) {
				os.Exit(11)
			}
			json.NewEncoder(os.Stdout).Encode(map[string]any{"sha": remoteBlobSHA(), "size": len(remoteSource), "encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(remoteSource))})
		} else if strings.Contains(joined, "application/vnd.github.diff") {
			fmt.Print(remotePatch)
		} else {
			title := "Untrusted PR title"
			if b, _ := os.ReadFile(os.Getenv("REMOTE_DRIFT")); len(b) > 0 {
				title = "changed"
			}
			if os.Getenv("REMOTE_CHANGE_AT_POST") == "yes" {
				calls, _ := os.ReadFile(os.Getenv("REMOTE_CALLS"))
				if strings.Count(string(calls), "repos/acme/widget/pulls/7") >= 5 {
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
		Candidate struct{ Base, Head, Diff, Spec, Evidence, Source string }
	}
	b := councilMockInput(provider, args[7:])
	if json.Unmarshal(b, &req) != nil || req.Candidate.Base != remoteBase || req.Candidate.Head != remoteHead || req.Candidate.Diff != remotePatch || !strings.Contains(req.Candidate.Evidence, "Untrusted PR title") {
		os.Exit(8)
	}
	var source struct {
		Repository, Revision string
		Files                []struct{ Path, Content, SHA string }
		Gaps                 []struct{ Path, Reason string }
	}
	if json.Unmarshal([]byte(req.Candidate.Source), &source) != nil || source.Repository != "fork/widget" || source.Revision != remoteHead {
		os.Exit(12)
	}
	if os.Getenv("REMOTE_SOURCE_MISSING") != "yes" && (len(source.Files) != 1 || source.Files[0].Path != "a.txt" || source.Files[0].Content != remoteSource || source.Files[0].SHA != remoteBlobSHA()) {
		os.Exit(13)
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
		councilProviderObject(provider, map[string]any{"verdict": verdict, "score": 10, "summary": summary, "blockers": blockers, "recommendations": []string{"Improve tests"}, "suggested_changes": []string{"Simplify branch"}})
		os.Exit(0)
	}
	score := map[string]int{"security": 0, "performance": 3, "architecture": 4, "business": 5}[req.Role]
	if os.Getenv("REMOTE_COVERAGE") == "yes" {
		class := map[string]string{"security": "high", "performance": "medium", "architecture": "optional_improvement", "business": "ambiguity"}[req.Role]
		long := strings.Repeat("\U0001f600", 1000)
		councilProviderObject(provider, map[string]any{"status": "incomplete", "score": score, "limitations": req.Role + " coverage missing " + long, "findings": []map[string]string{{"class": class, "location": "a.\u200btxt:1" + long, "detail": "Observed issue " + long, "remediation": "Validate contract " + long}}})
	} else if req.Role == "security" && os.Getenv("REMOTE_INCOMPLETE") == "yes" {
		councilProviderReply(provider, `{"score":0,"status":"incomplete","findings":[],"limitations":"The patch does not include the authorization contract; verify it before merging."}`)
	} else if req.Role == "business" && os.Getenv("REMOTE_REQUIREMENT") == "yes" {
		councilProviderReply(provider, `{"score":5,"status":"complete","findings":[{"class":"requirement_failure","location":"a.txt:1","detail":"Missing required behavior","remediation":"Implement it"}]}`)
	} else {
		councilProviderReply(provider, fmt.Sprintf(`{"score":%d,"status":"complete","findings":[]}`, score))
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

func TestCouncilRemoteDoesNotPublishClippedReport(t *testing.T) {
	_, calls, post, _ := remoteFixture(t)
	councilTestEnv(t, "REMOTE_COVERAGE", "yes")
	out, err := runTrustCapture("council", "pr", remoteURL, "--comment")
	if ExitCode(err) != 1 || err == nil || !strings.Contains(err.Error(), "limite") {
		t.Fatalf("exit=%d error=%v", ExitCode(err), err)
	}
	if !strings.Contains(out, "business coverage missing "+strings.Repeat("\U0001f600", 1000)) || strings.Contains(out, "[truncated]") || strings.Contains(out, "omitted]") {
		t.Fatalf("terminal report lost evidence (%d bytes)", len(out))
	}
	if b, err := os.ReadFile(calls); err != nil || strings.Contains(string(b), `"POST"`) {
		t.Fatalf("unexpected GitHub calls=%q: %v", b, err)
	}
	if _, err := os.Stat(post); !os.IsNotExist(err) {
		t.Fatalf("unexpected publication artifact: %v", err)
	}
}

func TestCouncilRemoteRunsWithoutAdapter(t *testing.T) {
	_, _, _, _ = remoteFixture(t)
	out, err := runTrustCapture("council", "pr", remoteURL)
	if ExitCode(err) != 1 || err == nil || err.Error() != "council: needs_review" || !strings.Contains(out, "## Veredito: Precisa de revisão\n") {
		t.Fatalf("remote council without adapter: exit=%d out=%q err=%v", ExitCode(err), out, err)
	}
}

func TestCouncilRemotePublishesReasonedNonApproval(t *testing.T) {
	_, calls, post, models := remoteFixture(t)
	councilTestEnv(t, "REMOTE_INCOMPLETE", "yes")
	out, err := runTrustCapture("council", "pr", remoteURL, "--comment")
	const limitation = "The patch does not include the authorization contract; verify it before merging."
	if ExitCode(err) != 1 || err == nil || err.Error() != "council: needs_review" || !strings.Contains(out, "## Veredito: Precisa de revisão\n") || !strings.Contains(out, limitation) || !strings.Contains(out, remoteURL+"#issuecomment-42") {
		t.Fatalf("exit=%d stdout=%q error=%v", ExitCode(err), out, err)
	}
	if b, err := os.ReadFile(models); err != nil || string(b) != "security\nperformance\narchitecture\nbusiness\njudge\n" {
		t.Fatalf("model roles=%q: %v", b, err)
	}
	body, readErr := os.ReadFile(post)
	if readErr != nil || !strings.Contains(string(body), "Veredito: Precisa de revisão") || !strings.Contains(string(body), limitation) {
		t.Fatalf("comment=%q: %v", body, readErr)
	}
	var comment struct{ Body string }
	if err := json.Unmarshal(body, &comment); err != nil {
		t.Fatalf("invalid comment payload: %v", err)
	}
	want := councilScoreLine("claude-code", 0, 3, 4, 5, 10)
	for _, report := range []string{out, comment.Body} {
		if strings.Count(report, want) != 1 {
			t.Errorf("missing model/score line %q in %q", want, report)
		}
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
			if ExitCode(err) != 1 || err == nil || (!comment && err.Error() != "council: needs_review") || (comment && !strings.Contains(err.Error(), "limite")) {
				t.Fatalf("out=%q err=%v", out, err)
			}
			for _, text := range []string{"security coverage missing", "performance coverage missing", "architecture coverage missing", "business coverage missing", "Observed issue", "Validate contract", "a.\u200btxt:1"} {
				if !strings.Contains(out, text) {
					t.Fatalf("missing %q in report: %q", text, out)
				}
			}
			if strings.ContainsAny(out, "\x1b\r\u202e") || strings.Contains(out, "[truncated]") || len(out) < 64<<10 {
				t.Fatalf("unsafe/unbounded report: %d bytes", len(out))
			}
			c, _ := os.ReadFile(calls)
			posts := strings.Count(string(c), `--method","POST`)
			if posts != 0 {
				t.Fatalf("posts=%d calls=%s", posts, c)
			}
			if _, e := os.Stat(post); !os.IsNotExist(e) {
				t.Fatalf("unexpected post artifact: %v", e)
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
			if ExitCode(err) != wantExit || !strings.Contains(out, remoteVerdictHeading(tc.verdict)) || !strings.Contains(out, remoteHead) || !strings.Contains(out, remoteBase) {
				t.Fatalf("exit=%d out=%q err=%v", ExitCode(err), out, err)
			}
			for _, s := range []string{"Veredito:", "Problemas bloqueantes", "Recomendações", "Próximos passos"} {
				if !strings.Contains(out, s) {
					t.Fatalf("missing %s: %q", s, out)
				}
			}
			if tc.spec == "" && (!strings.Contains(out, "Os requisitos de negócio não foram validados") || strings.Contains(out, "Veredito: Aprovado")) {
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
				if !strings.Contains(payload.Body, remoteHead) || !strings.Contains(payload.Body, remoteBase) || !strings.Contains(payload.Body, remoteVerdictHeading(tc.verdict)) {
					t.Fatal(payload.Body)
				}
				if !strings.HasPrefix(payload.Body, remoteVerdictHeading(tc.verdict)) || !strings.Contains(payload.Body, "<details>") || !strings.Contains(payload.Body, "<summary>Análise completa dos especialistas</summary>") || strings.Contains(out, "<details>") {
					t.Fatalf("comment/terminal layout: comment=%q terminal=%q", payload.Body, out)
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
				want := "council: comentário publicado em " + remoteURL + "#issuecomment-42; não foi possível confirmar se a revisão ainda corresponde ao estado atual do PR. Não publique novamente sem verificar o comentário existente: GitHub pull request changed since review"
				if ExitCode(err) != 1 || out != "" || err.Error() != want {
					t.Fatalf("out=%q err=%v", out, err)
				}
				return
			}
			if kind == "ambiguous" {
				if ExitCode(err) != 1 || out != "" || !strings.Contains(err.Error(), "Verifique o PR antes de tentar novamente") {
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
			if strings.ContainsAny(payload.Body, "\x1b\r\u202e") || len(payload.Body) > githubpr.MaxCommentBytes || strings.Contains(payload.Body, "[truncated]") ||
				strings.Contains(payload.Body, "@everyone") || strings.Contains(payload.Body, "<img") || strings.Contains(payload.Body, "[click]") ||
				!strings.Contains(payload.Body, strings.Repeat("x", 1000)) || !strings.HasPrefix(payload.Body, "## Veredito: Precisa de revisão") {
				t.Fatalf("unsafe or incomplete comment %q", payload.Body)
			}
		})
	}
}

func TestCouncilRemoteSourceBoundary(t *testing.T) {
	for _, kind := range []string{"pinned", "missing", "missing-blocked", "invalid"} {
		t.Run(kind, func(t *testing.T) {
			_, calls, post, models := remoteFixture(t)
			councilTestEnv(t, "REMOTE_BODY", "## Acceptance criteria\n- Return the requested value\n")
			councilTestEnv(t, "REMOTE_SPEC", "- Return the requested value")
			if strings.HasPrefix(kind, "missing") {
				councilTestEnv(t, "REMOTE_SOURCE_MISSING", "yes")
			}
			if kind == "invalid" {
				councilTestEnv(t, "REMOTE_SOURCE_INVALID", "yes")
			}
			if kind == "missing-blocked" {
				councilTestEnv(t, "REMOTE_BLOCK", "yes")
			}
			out, err := runTrustCapture("council", "pr", remoteURL, "--comment")
			c, _ := os.ReadFile(calls)
			m, _ := os.ReadFile(models)
			if kind == "invalid" {
				if ExitCode(err) != 1 || out != "" || len(m) != 0 || strings.Contains(string(c), `"POST"`) {
					t.Fatalf("out=%q err=%v models=%s calls=%s", out, err, m, c)
				}
				if _, e := os.Stat(post); !os.IsNotExist(e) {
					t.Fatalf("invalid source published: %v", e)
				}
				return
			}
			if string(m) != "security\nperformance\narchitecture\nbusiness\njudge\n" {
				t.Fatalf("models=%s err=%v", m, err)
			}
			if kind == "pinned" && (err != nil || !strings.Contains(out, "Veredito: Aprovado")) {
				t.Fatalf("out=%q err=%v", out, err)
			}
			if kind == "missing" && (ExitCode(err) != 1 || err.Error() != "council: needs_review" || !strings.Contains(out, "Contexto de código incompleto")) {
				t.Fatalf("out=%q err=%v", out, err)
			}
			if kind == "missing-blocked" && (err == nil || err.Error() != "council: blocked" || !strings.Contains(out, "Veredito: Bloqueado") || !strings.Contains(out, "Contexto de código incompleto")) {
				t.Fatalf("out=%q err=%v", out, err)
			}
			if strings.Count(string(c), `"POST"`) != 1 {
				t.Fatalf("calls=%s", c)
			}
		})
	}
}

func remoteVerdictHeading(verdict string) string {
	return map[string]string{"approved": "## Veredito: Aprovado\n", "blocked": "## Veredito: Bloqueado\n", "needs_review": "## Veredito: Precisa de revisão\n"}[verdict]
}

func TestCouncilSourceGapEvidencePreservesKnownAndUnknownReasons(t *testing.T) {
	for _, tc := range []struct {
		name, reason, display string
		inputCode, code      githubpr.SourceGapCode
	}{
		{name: "known reason", inputCode: githubpr.SourceGapCodeSourceMissing, code: githubpr.SourceGapCodeSourceMissing, reason: "source missing, non-regular or unavailable", display: "Código ausente, indisponível ou arquivo não regular."},
		{name: "unknown reason", inputCode: githubpr.SourceGapCodeUnknown, code: githubpr.SourceGapCodeUnknown, reason: "new resolver limitation: alias target unavailable", display: "Limitação na aquisição do contexto de código (unknown): new resolver limitation: alias target unavailable"},
		{name: "empty code preserves details as unknown", code: githubpr.SourceGapCodeUnknown, reason: "future source acquisition detail", display: "Limitação na aquisição do contexto de código (unknown): future source acquisition detail"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := council.Candidate{Diff: "patch", Spec: "criteria"}
			source := githubpr.SourceContext{Repository: "fork/widget", Revision: remoteHead,
				Files: []githubpr.SourceFile{}, Gaps: []githubpr.SourceGap{{Path: "src/dep.js", Code: tc.inputCode, Reason: tc.reason}}}
			if err := councilSourceCandidate(&candidate, source); err != nil {
				t.Fatal(err)
			}
			var encoded githubpr.SourceContext
			if err := json.Unmarshal([]byte(candidate.Source), &encoded); err != nil {
				t.Fatal(err)
			}
			if len(encoded.Gaps) != 1 || encoded.Gaps[0].Code != tc.code || encoded.Gaps[0].Reason != tc.reason || source.Gaps[0].Code != tc.inputCode ||
				!strings.Contains(candidate.SourceGaps, string(tc.code)) || !strings.Contains(candidate.SourceGaps, "src/dep.js") ||
				strings.Contains(candidate.SourceGaps, tc.reason) || candidate.SourceGapReport != "Contexto de código incompleto:\nsrc/dep.js: "+tc.display {
				t.Fatalf("gap identity/details lost or mixed: source=%s evidence=%q report=%q", candidate.Source, candidate.SourceGaps, candidate.SourceGapReport)
			}
			request, err := json.Marshal(candidate)
			if err != nil || strings.Contains(string(request), candidate.SourceGapReport) || strings.Contains(string(request), tc.display) {
				t.Fatalf("localized report leaked into model input: %s %v", request, err)
			}
		})
	}
}

func TestCouncilSourceGapTranslationDoesNotChangeBudget(t *testing.T) {
	const reason = "source missing, non-regular or unavailable"
	const gapPath = "src/dep.js"
	gap := githubpr.SourceGap{Path: gapPath, Code: githubpr.SourceGapCodeSourceMissing, Reason: reason}
	source := githubpr.SourceContext{Repository: "fork/widget", Revision: remoteHead,
		Files: []githubpr.SourceFile{{Path: "large.txt", SHA: remoteBlobSHA()}}, Gaps: []githubpr.SourceGap{gap}}
	candidate := council.Candidate{Diff: "patch", Spec: "criteria"}
	if err := councilSourceCandidate(&candidate, source); err != nil {
		t.Fatal(err)
	}
	encodedSource, _ := json.Marshal(candidate.Source)
	baseSize := len(candidate.Diff) + len(candidate.Spec) + len(candidate.Evidence) + len(candidate.SourceGaps) + len(encodedSource) - 2

	localized := councilSourceReason(gap.Code, reason)
	oldSource := source
	oldSource.Gaps = []githubpr.SourceGap{{Path: gapPath, Code: gap.Code, Reason: localized}}
	oldSourceJSON, _ := json.Marshal(oldSource)
	oldSourceString, _ := json.Marshal(string(oldSourceJSON))
	oldGaps := "Contexto de código incompleto:\n" + gapPath + ": " + localized
	oldSize := len(candidate.Diff) + len(candidate.Spec) + len(candidate.Evidence) + len(oldGaps) + len(oldSourceString) - 2
	if oldSize <= baseSize {
		t.Fatalf("localized form should cost more: raw=%d translated=%d", baseSize, oldSize)
	}

	contentSize := council.MaxInput - baseSize - 1
	source.Files[0].Content = strings.Repeat("x", contentSize)
	candidate = council.Candidate{Diff: "patch", Spec: "criteria"}
	if err := councilSourceCandidate(&candidate, source); err != nil {
		t.Fatal(err)
	}
	var included githubpr.SourceContext
	if err := json.Unmarshal([]byte(candidate.Source), &included); err != nil {
		t.Fatal(err)
	}
	encodedSource, _ = json.Marshal(candidate.Source)
	actualSize := len(candidate.Diff) + len(candidate.Spec) + len(candidate.Evidence) + len(candidate.SourceGaps) + len(encodedSource) - 2
	if len(included.Files) != 1 {
		t.Fatalf("localized detail changed source selection: got %d files; input=%d budget=%d", len(included.Files), actualSize, council.MaxInput)
	}
	if len(included.Files[0].Content) != contentSize || actualSize > council.MaxInput || oldSize+contentSize <= council.MaxInput {
		t.Fatalf("translation changed file selection: content=%d actual=%d translated=%d budget=%d", len(included.Files[0].Content), actualSize, oldSize+contentSize, council.MaxInput)
	}
}

func TestCouncilSourceEncodedBudgetAndAdvisories(t *testing.T) {
	for _, advisory := range []bool{false, true} {
		t.Run(fmt.Sprint(advisory), func(t *testing.T) {
			c := council.Candidate{Diff: "patch", Spec: "criteria"}
			source := githubpr.SourceContext{Repository: "fork/widget", Revision: remoteHead,
				Files: []githubpr.SourceFile{{Path: "a.txt", Content: strings.Repeat("\"", council.MaxInput/2), SHA: remoteBlobSHA()}},
				Gaps:  []githubpr.SourceGap{{Path: "deleted.txt", Code: githubpr.SourceGapCodeDeletedAtHead, Reason: "deleted at reviewed head; no head source", Advisory: advisory}}}
			if advisory {
				source.Files[0].Content = remoteSource
			}
			if err := councilSourceCandidate(&c, source); err != nil {
				t.Fatal(err)
			}
			encoded, _ := json.Marshal(c.Source)
			if len(c.Diff)+len(c.Spec)+len(c.Evidence)+len(c.SourceGaps)+len(encoded)-2 > council.MaxInput {
				t.Fatal("encoded input exceeds budget")
			}
			var got githubpr.SourceContext
			if err := json.Unmarshal([]byte(c.Source), &got); err != nil {
				t.Fatal(err)
			}
			if advisory {
				if c.SourceGaps != "" || len(got.Files) != 1 || got.Files[0].Content != remoteSource || len(got.Gaps) != 1 || !got.Gaps[0].Advisory {
					t.Fatalf("lost advisory/full file: %+v %+v", c, got)
				}
			} else if c.SourceGaps == "" || !strings.Contains(c.SourceGaps, string(githubpr.SourceGapCodeEncodedInputBudget)) ||
				c.SourceGapReport == "" || !strings.Contains(c.SourceGapReport, "limite de entrada codificada") ||
				len(got.Files) != 0 || len(got.Gaps) != 2 {
				t.Fatalf("missing explicit budget gap: %+v %+v", c, got)
			}
		})
	}
}
