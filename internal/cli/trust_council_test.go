package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lutian/dev-trust/internal/trust"
)

func councilHome(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("APPDATA", filepath.Join(home, "config"))
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "claude"))
	t.Setenv("CURSOR_AGENT", "")
	t.Setenv("CODEX_THREAD_ID", "")
}

func TestCLICouncilProcess(t *testing.T) {
	if len(os.Args) < 7 || os.Args[2] != "--" || os.Args[3] != "cli-council" {
		return
	}
	scenario, provider := os.Args[5], os.Args[6]
	councilRestoreMockEnv(os.Args[4])
	var req struct {
		Role      string
		Reviews   []struct{ Role, Status, Limitations string }
		Candidate struct{ Base, Head, Diff, Spec, Evidence, Mode string }
	}
	b := councilMockInput(provider, os.Args[7:])
	if json.Unmarshal(b, &req) != nil || req.Candidate.Base == req.Candidate.Head || !strings.Contains(req.Candidate.Spec, "S1") || req.Candidate.Diff == "" {
		os.Exit(3)
	}
	role := req.Role
	if role == "judge" && scenario == "incomplete" {
		if len(req.Reviews) != 4 || req.Reviews[0].Role != "security" || req.Reviews[0].Status != "incomplete" || req.Reviews[3].Role != "business" {
			os.Exit(10)
		}
	}
	councilMockModel(provider, role, os.Args[7:])
	if feature := os.Getenv("COUNCIL_EXPECT_FEATURE"); feature != "" && req.Candidate.Evidence != "Untrusted review context: feature = "+feature {
		os.Exit(8)
	}
	if role == "judge" && os.Getenv("COUNCIL_DRIFT_REF") != "" {
		if exec.Command("git", "--git-dir="+os.Getenv("COUNCIL_REMOTE"), "update-ref", os.Getenv("COUNCIL_DRIFT_REF"), os.Getenv("COUNCIL_DRIFT_OID")).Run() != nil {
			os.Exit(9)
		}
	}
	if log := os.Getenv("COUNCIL_TEST_LOG"); log != "" {
		f, _ := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		fmt.Fprintln(f, role)
		f.Close()
	}
	if role == "security" && scenario == "drift" {
		os.WriteFile(filepath.Join(os.Getenv("COUNCIL_TEST_ROOT"), "drift.txt"), []byte("changed"), 0600)
	}
	if expected := os.Getenv("COUNCIL_EXPECT_BASE"); expected != "" && req.Candidate.Base != expected {
		os.Exit(4)
	}
	if expected := os.Getenv("COUNCIL_EXPECT_MODE"); expected != "" && req.Candidate.Mode != expected {
		os.Exit(5)
	}
	if os.Getenv("COUNCIL_EXPECT_EVIDENCE") == "yes" && !strings.Contains(req.Candidate.Evidence, "dev-trust.evidence/v1") {
		os.Exit(6)
	}
	if role == "security" && scenario == "base-drift" {
		cmd := exec.Command("git", "-C", os.Getenv("COUNCIL_TEST_ROOT"), "update-ref", "refs/remotes/origin/main", req.Candidate.Head)
		if cmd.Run() != nil {
			os.Exit(7)
		}
	}
	if role == "security" && scenario == "upstream-drift" {
		cmd := exec.Command("git", "-C", os.Getenv("COUNCIL_TEST_ROOT"), "config", "branch.feat.merge", "refs/heads/main")
		if cmd.Run() != nil {
			os.Exit(7)
		}
	}
	if scenario == "invalid" {
		councilProviderReply(provider, `{}`)
	} else if role == "judge" {
		switch scenario {
		case "blocked":
			councilProviderReply(provider, `{"score":8,"verdict":"blocked","summary":"No","blockers":["Fix"],"recommendations":[],"suggested_changes":[]}`)
		case "report", "long-report":
			summary := "Review\nsummary\x1b[31m\u202e"
			recommendations := []string{"Keep\tchecking"}
			if scenario == "long-report" {
				summary = strings.Repeat("x", 300)
				recommendations = make([]string, 9)
				for i := range recommendations {
					recommendations[i] = summary
				}
			}
			councilProviderObject(provider, map[string]any{"verdict": "approved_with_notes", "score": 8, "summary": summary, "blockers": []string{}, "recommendations": recommendations, "suggested_changes": []string{"Use\rcode"}})
		case "notes":
			councilProviderReply(provider, `{"score":8,"verdict":"approved_with_notes","summary":"OK","blockers":[],"recommendations":["Follow up"],"suggested_changes":[]}`)
		default:
			councilProviderReply(provider, `{"score":8,"verdict":"approved","summary":"OK","blockers":[],"recommendations":[],"suggested_changes":[]}`)
		}
	} else if role == "security" && scenario == "incomplete" {
		councilProviderReply(provider, `{"score":7,"status":"incomplete","findings":[{"class":"high","location":"a.txt:1","detail":"Confirmed unsafe access","remediation":"Check authorization"}],"limitations":"Authorization contract unavailable; validate access before merging."}`)
	} else {
		councilProviderReply(provider, `{"score":7,"status":"complete","findings":[]}`)
	}
	os.Exit(0)
}

// Fixture state is explicitly passed to the mock CLI, never through the
// production provider environment allowlist.
func councilTestEnv(t *testing.T, key, value string) {
	t.Helper()
	t.Setenv(key, value)
	if p := os.Getenv("COUNCIL_MOCK_SETTINGS"); p != "" {
		councilMockSettings(t, p)
	}
}

func councilMockSettings(t *testing.T, p string) {
	t.Helper()
	values := map[string]string{}
	for _, entry := range os.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "COUNCIL_") || strings.HasPrefix(key, "REMOTE_") {
			values[key] = value
		}
	}
	data, err := json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func councilRestoreMockEnv(p string) {
	data, err := os.ReadFile(p)
	var values map[string]string
	if err != nil || json.Unmarshal(data, &values) != nil {
		os.Exit(30)
	}
	for key, value := range values {
		os.Setenv(key, value)
	}
}

func councilMockInput(provider string, args []string) []byte {
	if provider == "cursor" {
		return []byte(args[len(args)-1])
	}
	data, _ := io.ReadAll(os.Stdin)
	return data
}

func councilMockModel(provider, role string, args []string) {
	if expected := os.Getenv("COUNCIL_EXPECT_PROVIDER"); expected != "" && provider != expected {
		os.Exit(33)
	}
	settings, err := (trust.EvalSettings{}).ForProvider(trust.EvalProvider(provider))
	if err != nil {
		os.Exit(31)
	}
	index := map[string]int{"security": 0, "performance": 1, "architecture": 2, "business": 0, "judge": 2}[role]
	for i, arg := range args {
		if arg == "--model" && i+1 < len(args) && args[i+1] == settings.Models[index] {
			return
		}
	}
	os.Exit(32)
}

func councilProviderObject(provider string, value any) {
	data, _ := json.Marshal(value)
	councilProviderReply(provider, string(data))
}

func councilProviderReply(provider, inner string) {
	if provider == "codex" {
		json.NewEncoder(os.Stdout).Encode(map[string]any{"type": "item.completed", "item": map[string]string{"type": "agent_message", "text": inner}})
		fmt.Println(`{"type":"turn.completed"}`)
	} else {
		json.NewEncoder(os.Stdout).Encode(map[string]any{"type": "result", "is_error": false, "result": inner})
	}
}

func councilMockCLIs(t *testing.T, dir, test, marker, scenario string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(dir, "fixture.json")
	t.Setenv("COUNCIL_MOCK_SETTINGS", settings)
	councilMockSettings(t, settings)
	for name, provider := range map[string]string{"claude": "claude-code", "codex": "codex", "cursor-agent": "cursor"} {
		wrapper := fmt.Sprintf("#!/bin/sh\nexec %q -test.run=^%s$ -- %s %q %q %q \"$@\"\n", exe, test, marker, settings, scenario, provider)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(wrapper), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return settings
}

func councilConfig(t *testing.T, scenario string) string {
	t.Helper()
	return councilMockCLIs(t, t.TempDir(), "TestCLICouncilProcess", "cli-council", scenario)
}

func TestCouncilLocalEnablesWithoutAdapter(t *testing.T) {
	root := prProject(t)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Symlink(git, filepath.Join(dir, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	out, err := runTrustCapture("council", "on", "--cwd", root)
	if err != nil || out != "council: on\n" {
		t.Fatalf("enable council without adapter: exit=%d out=%q err=%v", ExitCode(err), out, err)
	}
}

func TestCouncilProviderSelection(t *testing.T) {
	for _, tc := range []struct{ name, cursor, codex, provider string }{
		{"default", "", "", "claude-code"},
		{"codex", "", "thread", "codex"},
		{"cursor", "1", "", "cursor"},
		{"cursor-first", "1", "thread", "cursor"},
		{"cursor-exact", "true", "thread", "codex"},
	} {
		for _, mode := range []string{"local", "remote"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				var args []string
				if mode == "local" {
					root := prProject(t)
					councilConfig(t, "ok")
					args = []string{"council", "run", "--cwd", root, "--spec", "odd/tasks/items.md"}
				} else {
					remoteFixture(t)
					args = []string{"council", "pr", remoteURL}
				}
				t.Setenv("CURSOR_AGENT", tc.cursor)
				t.Setenv("CODEX_THREAD_ID", tc.codex)
				councilTestEnv(t, "COUNCIL_EXPECT_PROVIDER", tc.provider)
				out, err := runTrustCapture(args...)
				if (mode == "local" && err != nil) || (mode == "remote" && (ExitCode(err) != 1 || err.Error() != "council: needs_review")) {
					t.Fatalf("%q %v", out, err)
				}
				if mode == "local" && out != councilOKOutputFor(tc.provider) {
					t.Fatalf("%q", out)
				}
				if mode == "remote" && !strings.Contains(out, "## Veredito: Precisa de revisão\n") {
					t.Fatalf("%q", out)
				}
			})
		}
	}
}

func TestCouncilToggleAndManual(t *testing.T) {
	councilHome(t)
	root := prProject(t)
	councilConfig(t, "ok")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"status"}, "council: off\n"},
		{[]string{"run", "--spec", "odd/tasks/items.md", "--base-ref", "main"}, "council: approved\n"},
		{[]string{"on"}, "council: on\n"},
		{[]string{"status"}, "council: on\n"},
		{[]string{"run", "--spec", "odd/tasks/items.md", "--base-ref", "main"}, "council: approved\n"},
		{[]string{"off"}, "council: off\n"},
		{[]string{"status"}, "council: off\n"},
	} {
		args := append([]string{"council", tc.args[0], "--cwd", root}, tc.args[1:]...)
		out, err := runTrustCapture(args...)
		want := tc.want
		if tc.args[0] == "run" {
			want = councilOKOutput
		}
		if ExitCode(err) != 0 || err != nil || out != want {
			t.Fatalf("%v: %q %v", args, out, err)
		}
	}
	if out := gitRun(t, root, "status", "--porcelain"); out != "" {
		t.Fatal(out)
	}
}

func TestCouncilPRGate(t *testing.T) {
	for _, scenario := range []string{"off", "ok", "notes", "blocked", "invalid", "drift", "base-drift", "upstream-drift", "evidence"} {
		t.Run(scenario, func(t *testing.T) {
			root := prProject(t)
			gh := useFakeGH(t)
			log := filepath.Join(t.TempDir(), "calls")
			councilTestEnv(t, "COUNCIL_TEST_LOG", log)
			councilTestEnv(t, "COUNCIL_TEST_ROOT", root)
			if scenario != "evidence" {
				passingRun(t, root)
			}
			if scenario != "off" {
				councilConfig(t, scenario)
				if out, err := runTrustCapture("council", "on", "--cwd", root); err != nil {
					t.Fatalf("on: %s %v", out, err)
				}
			}
			if scenario != "off" && scenario != "evidence" {
				councilTestEnv(t, "COUNCIL_EXPECT_EVIDENCE", "yes")
				councilTestEnv(t, "COUNCIL_EXPECT_BASE", gitRun(t, root, "rev-parse", "main"))
			}
			out, err := runPR(t, root, "--base-ref", "HEAD")
			if (scenario == "invalid" || scenario == "drift" || scenario == "base-drift" || scenario == "upstream-drift") && out != "" {
				t.Fatalf("stale/invalid candidate printed a report: %q", out)
			}
			allow := scenario == "off" || scenario == "ok" || scenario == "notes"
			if (err == nil) != allow || (len(gh.calls) > 0) != allow {
				t.Fatalf("err=%v gh=%v", err, gh.calls)
			}
			b, _ := os.ReadFile(log)
			if (scenario == "off" || scenario == "evidence") && len(b) != 0 {
				t.Fatalf("unexpected council: %s", b)
			}
			if strings.Contains(gh.body, "Follow up") {
				t.Fatal("raw review published")
			}
		})
	}
}

func TestCouncilRejectsRunnerOptionAndKeepsToggle(t *testing.T) {
	root := prProject(t)
	if _, err := runTrustCapture("council", "on", "--cwd", root); err != nil {
		t.Fatal(err)
	}
	p, err := councilStatePath(root)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(p)
	if err != nil || string(before) != `{"enabled":true}` {
		t.Fatalf("%s %v", before, err)
	}
	for _, action := range []string{"on", "off", "status", "run"} {
		out, err := runTrustCapture("council", action, "--cwd", root, "--runners", "/never-open")
		if ExitCode(err) != 2 || out != "" {
			t.Fatalf("%s: %q %v", action, out, err)
		}
		after, err := os.ReadFile(p)
		if err != nil || string(after) != string(before) {
			t.Fatalf("settings changed: %s %v", after, err)
		}
		out, err = runTrustCapture("council", "status", "--cwd", root)
		if err != nil || out != "council: on\n" {
			t.Fatalf("%q %v", out, err)
		}
	}
}

func TestCouncilLegacySettingsPreserveGate(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			root := prProject(t)
			councilConfig(t, "blocked")
			if _, err := runTrustCapture("council", "on", "--cwd", root); err != nil {
				t.Fatal(err)
			}
			p, _ := councilStatePath(root)
			// A nonexistent path cannot be resolved or opened; it is obsolete data.
			legacy := fmt.Sprintf(`{"enabled":%t,"runners":"/nonexistent/obsolete-adapter.json"}`, enabled)
			if err := os.WriteFile(p, []byte(legacy), 0600); err != nil {
				t.Fatal(err)
			}
			want := "council: off\n"
			if enabled {
				want = "council: on\n"
			}
			out, err := runTrustCapture("council", "status", "--cwd", root)
			if err != nil || out != want {
				t.Fatalf("%q %v", out, err)
			}
			passingRun(t, root)
			gh := useFakeGH(t)
			_, err = runPR(t, root)
			if enabled {
				if err == nil || err.Error() != "council: blocked" || len(gh.calls) != 0 {
					t.Fatalf("%v %v", err, gh.calls)
				}
			} else if err != nil || len(gh.calls) != 1 {
				t.Fatalf("%v %v", err, gh.calls)
			}
			after, _ := os.ReadFile(p)
			if string(after) != legacy {
				t.Fatal("read migrated settings implicitly")
			}
			for _, action := range []string{"off", "on"} {
				out, err := runTrustCapture("council", action, "--cwd", root)
				if err != nil || out != "council: "+action+"\n" {
					t.Fatalf("%q %v", out, err)
				}
				data, _ := os.ReadFile(p)
				if string(data) != fmt.Sprintf(`{"enabled":%t}`, action == "on") {
					t.Fatalf("%s", data)
				}
			}
		})
	}
}

func TestCouncilMalformedSettingsFailClosed(t *testing.T) {
	root := prProject(t)
	councilConfig(t, "ok")
	if _, err := runTrustCapture("council", "on", "--cwd", root); err != nil {
		t.Fatal(err)
	}
	dir, _ := os.UserConfigDir()
	entries, err := os.ReadDir(filepath.Join(dir, "dev-trust", "council"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("settings: %v %v", entries, err)
	}
	p := filepath.Join(dir, "dev-trust", "council", entries[0].Name())
	info, _ := os.Stat(p)
	if info.Mode().Perm() != 0600 {
		t.Fatalf("settings mode: %v", info.Mode())
	}
	passingRun(t, root)
	gh := useFakeGH(t)
	for _, bad := range []string{`{}`, `{"enabled":true,"enabled":false,"runners":""}`, `{"enabled":null}`, `{"enabled":true,"runners":"relative"}`, `{"enabled":true,"extra":1}`, `{"enabled":true,"runners":""}`, "not json"} {
		if err := os.WriteFile(p, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		for _, action := range []string{"status", "off", "on"} {
			args := []string{"council", action, "--cwd", root}
			out, err := runTrustCapture(args...)
			if err == nil || err.Error() != "council: malformed local settings" || ExitCode(err) != 1 || out != "" {
				t.Fatalf("%s: %q %v", action, out, err)
			}
		}
		if _, err := runPR(t, root); err == nil || err.Error() != "council: malformed local settings" || len(gh.calls) != 0 {
			t.Fatalf("pr: %v %v", err, gh.calls)
		}
		got, _ := os.ReadFile(p)
		if string(got) != bad {
			t.Fatal("malformed settings overwritten")
		}
	}
}

func TestCouncilCommittedSpecificationAndModes(t *testing.T) {
	for _, mode := range []string{"new", "legacy", "uninitialized"} {
		t.Run(mode, func(t *testing.T) {
			root := prProject(t)
			councilConfig(t, "ok")
			// Mode comes only from the trust configuration, never provider argv.
			if mode == "new" || mode == "legacy" {
				p := filepath.Join(root, ".dev-trust/trust.yaml")
				b, _ := os.ReadFile(p)
				b = append(b, []byte("\nmode: "+mode+"\n")...)
				if err := os.WriteFile(p, b, 0600); err != nil {
					t.Fatal(err)
				}
				commitAll(t, root, mode+" mode")
				expected := mode
				if mode == "new" {
					expected = "greenfield"
				}
				councilTestEnv(t, "COUNCIL_EXPECT_MODE", expected)
			} else {
				// An independent, uninitialized checkout needs no trust setup.
				root = t.TempDir()
				gitRun(t, root, "init", "-q")
				writeProjectFile(t, root, "spec.md", "# Specs\nS1: works\n")
				commitAll(t, root, "spec")
				writeProjectFile(t, root, "code.txt", "candidate")
				commitAll(t, root, "candidate")
			}
			spec := "odd/tasks/items.md"
			if mode == "uninitialized" {
				spec = "spec.md"
			}
			out, err := runTrustCapture("council", "run", "--cwd", root, "--spec", spec)
			if err != nil || out != councilOKOutput {
				t.Fatalf("%q %v", out, err)
			}
			// An outside or untracked spec cannot be substituted for the committed one.
			external := filepath.Join(t.TempDir(), "external.md")
			os.WriteFile(external, []byte("S1"), 0600)
			out, err = runTrustCapture("council", "run", "--cwd", root, "--spec", external)
			if err == nil || err.Error() != "council: spec must be inside checkout" || out != "" {
				t.Fatalf("%q %v", out, err)
			}
		})
	}
}

func TestCouncilRejectsCommittedSymlinkSpecification(t *testing.T) {
	root := prProject(t)
	councilConfig(t, "ok")
	if err := os.Symlink("odd/tasks/items.md", filepath.Join(root, "linked-spec.md")); err != nil {
		t.Skip("symlinks unavailable")
	}
	commitAll(t, root, "linked spec")
	out, err := runTrustCapture("council", "run", "--cwd", root, "--spec", "linked-spec.md")
	if err == nil || ExitCode(err) != 1 || err.Error() != "council: spec must be a committed regular file" || out != "" {
		t.Fatalf("%q %v", out, err)
	}
}

func TestCouncilUsageAndManualWhileDisabled(t *testing.T) {
	root := prProject(t)
	councilConfig(t, "ok")
	for _, args := range [][]string{
		{"council"}, {"council", "bogus", "--cwd", root},
		{"council", "run", "--cwd", root}, {"council", "off", "--cwd", root, "--runners", "/obsolete"},
		{"council", "on", "--cwd", root, "--cwd", root},
	} {
		out, err := runTrustCapture(args...)
		if ExitCode(err) != 2 || out != "" {
			t.Fatalf("%v: %q %v", args, out, err)
		}
	}
	for _, action := range []string{"on", "off"} {
		args := []string{"council", action, "--cwd", root}
		if _, err := runTrustCapture(args...); err != nil {
			t.Fatal(err)
		}
	}
	out, err := runTrustCapture("council", "run", "--cwd", root, "--spec", "odd/tasks/items.md")
	if err != nil || out != councilOKOutput || ExitCode(err) != 0 {
		t.Fatalf("%q %v", out, err)
	}
}

func councilScoreLine(provider string, security, performance, architecture, business, judge int) string {
	settings, _ := (trust.EvalSettings{}).ForProvider(trust.EvalProvider(provider))
	return fmt.Sprintf("Notas por modelo invocado: Segurança — `%s` %d/10 · Desempenho — `%s` %d/10 · Arquitetura — `%s` %d/10 · Regras de negócio — `%s` %d/10 · Juiz — `%s` %d/10", settings.Models[0], security, settings.Models[1], performance, settings.Models[2], architecture, settings.Models[0], business, settings.Models[2], judge)
}

var councilOKOutput = councilOKOutputFor("claude-code")

func councilOKOutputFor(provider string) string {
	return "## Veredito: Aprovado\n\n" + councilScoreLine(provider, 7, 7, 7, 7, 8) + "\n\nOK\n\n### Problemas bloqueantes\n\nNenhum informado.\n\n### Recomendações\n\nNenhum informado.\n\n### Próximos passos\n\nNenhum informado.\n\n### Análise dos especialistas\n\n#### Segurança — Revisão completa\n\nNenhum achado informado.\n\n#### Desempenho — Revisão completa\n\nNenhum achado informado.\n\n#### Arquitetura — Revisão completa\n\nNenhum achado informado.\n\n#### Regras de negócio — Revisão completa\n\nNenhum achado informado.\n"
}

func TestCouncilLocalReport(t *testing.T) {
	for _, scenario := range []string{"ok", "blocked", "report", "long-report", "incomplete", "invalid", "drift"} {
		for _, mode := range []string{"manual", "pr", "json"} {
			t.Run(scenario+"/"+mode, func(t *testing.T) {
				root := prProject(t)
				gh := useFakeGH(t)
				councilConfig(t, scenario)
				councilTestEnv(t, "COUNCIL_TEST_ROOT", root)
				var out string
				var err error
				if mode == "manual" {
					out, err = runTrustCapture("council", "run", "--cwd", root, "--spec", "odd/tasks/items.md")
				} else {
					passingRun(t, root)
					if _, e := runTrustCapture("council", "on", "--cwd", root); e != nil {
						t.Fatal(e)
					}
					if mode == "json" {
						out, err = runPR(t, root, "--json")
					} else {
						out, err = runPR(t, root)
					}
				}
				allow := scenario != "blocked" && scenario != "incomplete" && scenario != "invalid" && scenario != "drift"
				if (ExitCode(err) == 0) != allow {
					t.Fatalf("exit=%d err=%v output=%q", ExitCode(err), err, out)
				}
				if mode == "manual" && len(gh.calls) != 0 {
					t.Fatal("manual invoked GH")
				}
				if mode != "manual" && (len(gh.calls) > 0) != allow {
					t.Fatalf("GH calls=%v", gh.calls)
				}
				if mode == "json" {
					var obj map[string]any
					if json.Unmarshal([]byte(out), &obj) != nil || obj["schema"] != "dev-trust.pr/v1" {
						t.Fatalf("invalid machine output: %q", out)
					}
					if scenario == "incomplete" && (obj["outcome"] != "failed" || obj["error"] != "council: needs_review" || ExitCode(err) != 1) {
						t.Fatalf("JSON non-approval: %q %v", out, err)
					}
					if strings.Contains(out, "###") || strings.Contains(out, "Review") || strings.Contains(out, "Keep") {
						t.Fatalf("report in JSON: %q", out)
					}
				} else if scenario == "invalid" || scenario == "drift" {
					if strings.Contains(out, "council:") || strings.Contains(out, "Summary:") || strings.Contains(out, "###") {
						t.Fatalf("stale/invalid report: %q", out)
					}
					if mode == "manual" && out != "" {
						t.Fatalf("unexpected output: %q", out)
					}
				} else {
					for _, section := range []string{"## Veredito:", "### Problemas bloqueantes", "### Recomendações", "### Próximos passos"} {
						if !strings.Contains(out, section) {
							t.Fatalf("missing %q: %q", section, out)
						}
					}
					if mode == "manual" && scenario == "ok" && out != councilOKOutput {
						t.Fatalf("output=%q", out)
					}
					if scenario == "blocked" {
						want := "## Veredito: Bloqueado\n\n" + councilScoreLine("claude-code", 7, 7, 7, 7, 8) + "\n\nNo"
						if !strings.Contains(out, want) || !strings.Contains(out, "- Fix\n") || err.Error() != "council: blocked" {
							t.Fatalf("blocked: %q %v", out, err)
						}
					}
					if scenario == "incomplete" {
						if err == nil || err.Error() != "council: needs_review" || ExitCode(err) != 1 {
							t.Fatalf("non-approval: %q %v", out, err)
						}
						for _, text := range []string{"Veredito: Precisa de revisão", "Segurança", "Revisão incompleta", "Desempenho", "Arquitetura", "Regras de negócio", "Authorization contract unavailable", "a.\u200btxt:1", "Confirmed unsafe access", "Check authorization"} {
							if !strings.Contains(out, text) {
								t.Fatalf("missing %q: %q", text, out)
							}
						}
					}
					if scenario == "report" {
						for _, text := range []string{"Review\nsummary", "- Keep checking", "- Use\n  code"} {
							if !strings.Contains(out, text) {
								t.Fatalf("missing escaped %q: %q", text, out)
							}
						}
						if strings.ContainsAny(out, "\x1b\r\t\u202e") {
							t.Fatalf("unescaped controls: %q", out)
						}
					}
					if scenario == "long-report" {
						if strings.Contains(out, "[truncated]") || strings.Contains(out, "items omitted") || strings.Count(out, strings.Repeat("x", 300)) != 10 {
							t.Fatalf("unbounded/unmarked report (%d bytes): %q", len(out), out)
						}
					}
				}
				for _, text := range []string{"Review", "Keep", "Use", "Follow up", "Summary:", "### 1."} {
					if strings.Contains(gh.body, text) {
						t.Fatalf("review published to GH: %q", gh.body)
					}
				}
			})
		}
	}
}

func TestCouncilLiteralSpecificationPath(t *testing.T) {
	for _, symlink := range []bool{false, true} {
		t.Run(fmt.Sprint(symlink), func(t *testing.T) {
			root := prProject(t)
			councilConfig(t, "ok")
			literal, other := "spec[ab].md", "speca.md"
			regular, link := literal, other
			if symlink {
				regular, link = other, literal
			}
			writeProjectFile(t, root, regular, "S1: literal specification")
			if err := os.Symlink("S1", filepath.Join(root, link)); err != nil {
				t.Skip("symlinks unavailable")
			}
			commitAll(t, root, "literal spec paths")
			out, err := runTrustCapture("council", "run", "--cwd", root, "--spec", literal)
			if symlink {
				if ExitCode(err) != 1 || err == nil || err.Error() != "council: spec must be a committed regular file" || out != "" {
					t.Fatalf("%q %v", out, err)
				}
			} else if err != nil || out != councilOKOutput {
				t.Fatalf("%q %v", out, err)
			}
		})
	}
}

func TestCouncilCorrectionContext(t *testing.T) {
	root := prProject(t)
	log := filepath.Join(t.TempDir(), "calls")
	councilTestEnv(t, "COUNCIL_TEST_LOG", log)
	councilTestEnv(t, "COUNCIL_EXPECT_FEATURE", "items")
	councilConfig(t, "ok")
	out, err := runTrustCapture("council", "run", "--cwd", root, "--spec", "odd/tasks/items.md", "--feature", "items")
	if err != nil || out != councilOKOutput {
		t.Fatalf("%q %v", out, err)
	}
	before, _ := os.ReadFile(log)
	out, err = runTrustCapture("council", "run", "--cwd", root, "--spec", "odd/tasks/items.md", "--base-ref", "HEAD")
	if err == nil || err.Error() != "council: empty candidate diff" || ExitCode(err) != 1 || out != "" {
		t.Fatalf("%q %v", out, err)
	}
	after, _ := os.ReadFile(log)
	if string(before) != string(after) {
		t.Fatal("empty patch ran reviewers")
	}
}

func TestCouncilRemoteOnlyDrift(t *testing.T) {
	for _, branch := range []string{"feat", "main"} {
		for _, when := range []string{"before", "judge"} {
			t.Run(branch+"/"+when, func(t *testing.T) {
				root := prProject(t)
				passingRun(t, root)
				gh := useFakeGH(t)
				remote := gitRun(t, root, "remote", "get-url", "origin")
				councilConfig(t, "ok")
				if _, err := runTrustCapture("council", "on", "--cwd", root); err != nil {
					t.Fatal(err)
				}
				local := gitRun(t, root, "show-ref")
				oid := gitRun(t, root, "rev-parse", "HEAD")
				if branch == "feat" {
					oid = gitRun(t, root, "rev-parse", "main")
				}
				ref := "refs/heads/" + branch
				log := filepath.Join(t.TempDir(), "calls")
				councilTestEnv(t, "COUNCIL_TEST_LOG", log)
				if when == "before" {
					gitRun(t, root, "--git-dir="+remote, "update-ref", ref, oid)
				} else {
					councilTestEnv(t, "COUNCIL_REMOTE", remote)
					councilTestEnv(t, "COUNCIL_DRIFT_REF", ref)
					councilTestEnv(t, "COUNCIL_DRIFT_OID", oid)
				}
				out, err := runPR(t, root)
				if err == nil || err.Error() != "council: remote head or target changed" || ExitCode(err) != 1 || out != "" || len(gh.calls) != 0 {
					t.Fatalf("%q %v GH=%v", out, err, gh.calls)
				}
				b, _ := os.ReadFile(log)
				if (len(b) == 0) != (when == "before") {
					t.Fatalf("runner calls: %s", b)
				}
				if gitRun(t, root, "show-ref") != local {
					t.Fatal("local refs changed")
				}
			})
		}
	}
}
