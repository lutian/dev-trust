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
)

func councilHome(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("APPDATA", filepath.Join(home, "config"))
}

func TestCLICouncilProcess(t *testing.T) {
	if len(os.Args) < 4 || os.Args[len(os.Args)-3] != "cli-council" {
		return
	}
	role, scenario := os.Args[len(os.Args)-2], os.Args[len(os.Args)-1]
	var req struct {
		Candidate struct{ Base, Head, Diff, Spec, Evidence, Mode string }
	}
	b, _ := io.ReadAll(os.Stdin)
	if json.Unmarshal(b, &req) != nil || req.Candidate.Base == req.Candidate.Head || !strings.Contains(req.Candidate.Spec, "S1") || req.Candidate.Diff == "" {
		os.Exit(3)
	}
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
		fmt.Print(`{}`)
	} else if role == "judge" {
		switch scenario {
		case "blocked":
			fmt.Print(`{"verdict":"blocked","summary":"No","blockers":["Fix"],"recommendations":[],"suggested_changes":[]}`)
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
			json.NewEncoder(os.Stdout).Encode(map[string]any{"verdict": "approved_with_notes", "summary": summary, "blockers": []string{}, "recommendations": recommendations, "suggested_changes": []string{"Use\rcode"}})
		case "notes":
			fmt.Print(`{"verdict":"approved_with_notes","summary":"OK","blockers":[],"recommendations":["Follow up"],"suggested_changes":[]}`)
		default:
			fmt.Print(`{"verdict":"approved","summary":"OK","blockers":[],"recommendations":[],"suggested_changes":[]}`)
		}
	} else {
		fmt.Print(`{"status":"complete","findings":[]}`)
	}
	os.Exit(0)
}

func councilConfig(t *testing.T, scenario string) string {
	t.Helper()
	exe, _ := os.Executable()
	commands := map[string][]string{}
	for _, r := range []string{"security", "performance", "architecture", "business", "judge"} {
		commands[r] = []string{exe, "-test.run=^TestCLICouncilProcess$", "--", "cli-council", r, scenario}
	}
	b, _ := json.Marshal(commands)
	p := filepath.Join(t.TempDir(), "runners.json")
	if err := os.WriteFile(p, b, 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCouncilToggleAndManual(t *testing.T) {
	councilHome(t)
	root := prProject(t)
	config := councilConfig(t, "ok")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"status"}, "council: off\n"},
		{[]string{"run", "--spec", "odd/tasks/items.md", "--base-ref", "main", "--runners", config}, "council: approved\n"},
		{[]string{"on", "--runners", config}, "council: on\n"},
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
			t.Setenv("COUNCIL_TEST_LOG", log)
			t.Setenv("COUNCIL_TEST_ROOT", root)
			if scenario != "evidence" {
				passingRun(t, root)
			}
			if scenario != "off" {
				config := councilConfig(t, scenario)
				if out, err := runTrustCapture("council", "on", "--cwd", root, "--runners", config); err != nil {
					t.Fatalf("on: %s %v", out, err)
				}
			}
			if scenario != "off" && scenario != "evidence" {
				t.Setenv("COUNCIL_EXPECT_EVIDENCE", "yes")
				t.Setenv("COUNCIL_EXPECT_BASE", gitRun(t, root, "rev-parse", "main"))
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

func TestCouncilRejectsUnsafeConfigurationAndKeepsToggle(t *testing.T) {
	root := prProject(t)
	config := councilConfig(t, "ok")
	if _, err := runTrustCapture("council", "on", "--cwd", root, "--runners", config); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(root, "runners.json")
	b, _ := os.ReadFile(config)
	if err := os.WriteFile(inside, b, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "linked.json")
	if err := os.Symlink(inside, link); err != nil {
		t.Skip("symlinks unavailable")
	}
	for _, p := range []string{"relative.json", inside, link} {
		out, err := runTrustCapture("council", "on", "--cwd", root, "--runners", p)
		if err == nil || ExitCode(err) != 1 || out != "" {
			t.Fatalf("%s: %q %v", p, out, err)
		}
		out, err = runTrustCapture("council", "status", "--cwd", root)
		if err != nil || out != "council: on\n" {
			t.Fatalf("toggle changed: %q %v", out, err)
		}
	}
}

func TestCouncilMalformedSettingsFailClosed(t *testing.T) {
	root := prProject(t)
	config := councilConfig(t, "ok")
	if _, err := runTrustCapture("council", "on", "--cwd", root, "--runners", config); err != nil {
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
	for _, bad := range []string{`{}`, `{"enabled":true,"enabled":false,"runners":""}`, `{"enabled":false}`, "not json"} {
		if err := os.WriteFile(p, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		for _, action := range []string{"status", "off", "on"} {
			args := []string{"council", action, "--cwd", root}
			if action == "on" {
				args = append(args, "--runners", config)
			}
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
			config := councilConfig(t, "ok")
			// Mode comes only from the trust configuration, never from runner argv.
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
				t.Setenv("COUNCIL_EXPECT_MODE", expected)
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
			out, err := runTrustCapture("council", "run", "--cwd", root, "--spec", spec, "--runners", config)
			if err != nil || out != councilOKOutput {
				t.Fatalf("%q %v", out, err)
			}
			// An outside or untracked spec cannot be substituted for the committed one.
			external := filepath.Join(t.TempDir(), "external.md")
			os.WriteFile(external, []byte("S1"), 0600)
			out, err = runTrustCapture("council", "run", "--cwd", root, "--spec", external, "--runners", config)
			if err == nil || err.Error() != "council: spec must be inside checkout" || out != "" {
				t.Fatalf("%q %v", out, err)
			}
		})
	}
}

func TestCouncilRejectsCommittedSymlinkSpecification(t *testing.T) {
	root := prProject(t)
	config := councilConfig(t, "ok")
	if err := os.Symlink("odd/tasks/items.md", filepath.Join(root, "linked-spec.md")); err != nil {
		t.Skip("symlinks unavailable")
	}
	commitAll(t, root, "linked spec")
	out, err := runTrustCapture("council", "run", "--cwd", root, "--spec", "linked-spec.md", "--runners", config)
	if err == nil || ExitCode(err) != 1 || err.Error() != "council: spec must be a committed regular file" || out != "" {
		t.Fatalf("%q %v", out, err)
	}
}

func TestCouncilUsageAndDisabledConfigReuse(t *testing.T) {
	root := prProject(t)
	config := councilConfig(t, "ok")
	for _, args := range [][]string{
		{"council"}, {"council", "bogus", "--cwd", root},
		{"council", "run", "--cwd", root}, {"council", "off", "--cwd", root, "--runners", config},
		{"council", "on", "--cwd", root, "--cwd", root},
	} {
		out, err := runTrustCapture(args...)
		if ExitCode(err) != 2 || out != "" {
			t.Fatalf("%v: %q %v", args, out, err)
		}
	}
	for _, action := range []string{"on", "off"} {
		args := []string{"council", action, "--cwd", root}
		if action == "on" {
			args = append(args, "--runners", config)
		}
		if _, err := runTrustCapture(args...); err != nil {
			t.Fatal(err)
		}
	}
	out, err := runTrustCapture("council", "run", "--cwd", root, "--spec", "odd/tasks/items.md")
	if err == nil || err.Error() != "council: runners need an absolute path" || out != "" || ExitCode(err) != 1 {
		t.Fatalf("%q %v", out, err)
	}
}

const councilOKOutput = "council: approved\nSummary: \"OK\"\n\n### 1. Blocking problems (required fixes)\n- None.\n\n### 2. Recommended improvements\n- None.\n\n### 3. Suggested changes\n- None.\n"

func TestCouncilLocalReport(t *testing.T) {
	for _, scenario := range []string{"ok", "blocked", "report", "long-report", "invalid", "drift"} {
		for _, mode := range []string{"manual", "pr", "json"} {
			t.Run(scenario+"/"+mode, func(t *testing.T) {
				root := prProject(t)
				gh := useFakeGH(t)
				config := councilConfig(t, scenario)
				t.Setenv("COUNCIL_TEST_ROOT", root)
				var out string
				var err error
				if mode == "manual" {
					out, err = runTrustCapture("council", "run", "--cwd", root, "--spec", "odd/tasks/items.md", "--runners", config)
				} else {
					passingRun(t, root)
					if _, e := runTrustCapture("council", "on", "--cwd", root, "--runners", config); e != nil {
						t.Fatal(e)
					}
					if mode == "json" {
						out, err = runPR(t, root, "--json")
					} else {
						out, err = runPR(t, root)
					}
				}
				allow := scenario != "blocked" && scenario != "invalid" && scenario != "drift"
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
					for _, section := range []string{"Summary:", "### 1. Blocking problems (required fixes)", "### 2. Recommended improvements", "### 3. Suggested changes"} {
						if !strings.Contains(out, section) {
							t.Fatalf("missing %q: %q", section, out)
						}
					}
					if mode == "manual" && scenario == "ok" && out != councilOKOutput {
						t.Fatalf("output=%q", out)
					}
					if scenario == "blocked" {
						if !strings.Contains(out, "council: blocked\nSummary: \"No\"") || !strings.Contains(out, "- \"Fix\"\n") || err.Error() != "council: blocked" {
							t.Fatalf("blocked: %q %v", out, err)
						}
					}
					if scenario == "report" {
						for _, text := range []string{`Summary: "Review\nsummary\x1b[31m\u202e"`, `- "Keep\tchecking"`, `- "Use\rcode"`} {
							if !strings.Contains(out, text) {
								t.Fatalf("missing escaped %q: %q", text, out)
							}
						}
						if strings.ContainsAny(out, "\x1b\r\t\u202e") {
							t.Fatalf("unescaped controls: %q", out)
						}
					}
					if scenario == "long-report" {
						if len(out) > 64<<10 || !strings.Contains(out, "[truncated]") || !strings.Contains(out, "3 additional items omitted") {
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
			config := councilConfig(t, "ok")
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
			out, err := runTrustCapture("council", "run", "--cwd", root, "--spec", literal, "--runners", config)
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
	t.Setenv("COUNCIL_TEST_LOG", log)
	t.Setenv("COUNCIL_EXPECT_FEATURE", "items")
	out, err := runTrustCapture("council", "run", "--cwd", root, "--spec", "odd/tasks/items.md", "--feature", "items", "--runners", councilConfig(t, "ok"))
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
				if _, err := runTrustCapture("council", "on", "--cwd", root, "--runners", councilConfig(t, "ok")); err != nil {
					t.Fatal(err)
				}
				local := gitRun(t, root, "show-ref")
				oid := gitRun(t, root, "rev-parse", "HEAD")
				if branch == "feat" {
					oid = gitRun(t, root, "rev-parse", "main")
				}
				ref := "refs/heads/" + branch
				log := filepath.Join(t.TempDir(), "calls")
				t.Setenv("COUNCIL_TEST_LOG", log)
				if when == "before" {
					gitRun(t, root, "--git-dir="+remote, "update-ref", ref, oid)
				} else {
					t.Setenv("COUNCIL_REMOTE", remote)
					t.Setenv("COUNCIL_DRIFT_REF", ref)
					t.Setenv("COUNCIL_DRIFT_OID", oid)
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
