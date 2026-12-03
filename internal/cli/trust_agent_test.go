package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lutian/dev-trust/internal/trust"
)

// fakeDeliveryAgentScript records its argv (each argument followed by a
// "<<arg>>" line, each run followed by "<<run>>") in $FAKE_LOG, prints the session id the way the real agent does, and on a
// resume writes $FAKE_FIX_BODY to $FAKE_FIX when both are set. It exits
// $FAKE_EXIT (default 0) after printing $FAKE_SAY to stderr.
const fakeDeliveryAgentScript = `#!/bin/sh
for a in "$@"; do printf '%s\n<<arg>>\n' "$a" >> "$FAKE_LOG"; done
printf '<<run>>\n' >> "$FAKE_LOG"
resume=no
json=no
for a in "$@"; do
  case "$a" in
    --resume|resume) resume=yes ;;
    --json|json|stream-json) json=yes ;;
  esac
done
case "${0##*/}" in
  cursor-agent|agent)
    printf '%s\n' '{"type":"system","subtype":"init","session_id":"chat-123"}'
    printf '%s\n' '{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"working on it"}]}}'
    printf '%s\n' '{"type":"result","subtype":"success","result":"done","session_id":"chat-123"}' ;;
  claude)
    if [ "$json" = yes ]; then printf '%s\n' '{"type":"result","result":"done","session_id":"sess-1"}'; else echo done; fi ;;
  codex)
    if [ "$json" = yes ]; then printf '%s\n' '{"type":"thread.started","thread_id":"thread-9"}'; else printf '%s\n' "OpenAI Codex v0.50.0 (research preview)" "--------" "workdir: $PWD" "model: gpt-5" "session id: 0199aaaa-bbbb-cccc-dddd-eeeeeeeeeeee" "--------" "user" "task" >&2; echo done; fi ;;
esac
if [ "$resume" = yes ] && [ -n "$FAKE_FIX" ]; then printf '%s' "$FAKE_FIX_BODY" > "$FAKE_FIX"; fi
if [ -n "$FAKE_SAY" ]; then echo "$FAKE_SAY" >&2; fi
exit "${FAKE_EXIT:-0}"
`

// fakeDeliveryAgentPath puts the fake agents and git, and nothing else, on PATH, and
// returns the argv log.
func fakeDeliveryAgentPath(t *testing.T) string {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not on PATH")
	}
	bin := t.TempDir()
	if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	if ffprobe, err := exec.LookPath("ffprobe"); err == nil {
		if err := os.Symlink(ffprobe, filepath.Join(bin, "ffprobe")); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"cursor-agent", "agent", "claude", "codex"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(fakeDeliveryAgentScript), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	log := filepath.Join(t.TempDir(), "argv.log")
	t.Setenv("FAKE_LOG", log)
	t.Setenv("FAKE_FIX", "")
	t.Setenv("FAKE_FIX_BODY", "")
	t.Setenv("FAKE_EXIT", "")
	t.Setenv("FAKE_SAY", "")
	return log
}

// fakeDeliveryAgentRuns returns each recorded invocation's argv.
func fakeDeliveryAgentRuns(t *testing.T, log string) [][]string {
	t.Helper()
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var runs [][]string
	for _, run := range strings.Split(string(data), "<<run>>\n") {
		if run == "" {
			continue
		}
		var argv []string
		for _, arg := range strings.Split(run, "\n<<arg>>\n") {
			if arg != "" {
				argv = append(argv, arg)
			}
		}
		runs = append(runs, argv)
	}
	return runs
}

// blockedUntilEvidence is a committed project with a passing recorded run and
// no evidence record: delivery is blocked (actionable) until evidence.json
// for HEAD exists. It returns the root and the evidence.json path and body
// that make it pass.
func blockedUntilEvidence(t *testing.T) (string, string, string) {
	t.Helper()
	root := newTrustGitRoot(t)
	enableTrust(t, root, screenDriver)
	writeProjectFile(t, root, "web/a.ts", "export const a = 1\n")
	head := commitAll(t, root, "record the flow")
	writeRecordedRun(t, root, head)
	state, err := trustStateDir(root)
	if err != nil {
		t.Fatal(err)
	}
	evidence := filepath.Join(state, "evidence", "checkout", "20260101T000000.000000000Z")
	if err := os.MkdirAll(evidence, 0o755); err != nil {
		t.Fatal(err)
	}
	record, _ := json.Marshal(map[string]any{"schema": "dev-trust.evidence/v1", "outcome": "passed", "feature": "checkout", "commit": head})
	return root, filepath.Join(evidence, "evidence.json"), string(record)
}

func runAgentCapture(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var stderr bytes.Buffer
	previous := trustStderr
	trustStderr = &stderr
	t.Cleanup(func() { trustStderr = previous })
	var stdout bytes.Buffer
	err := RunTrust(append([]string{"agent"}, args...), &stdout)
	return stdout.String(), stderr.String(), err
}

// S33: the wrapper resumes the same session with the reasons until delivery
// passes.
func TestTrustAgentResumesTheSessionUntilDeliveryPasses(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, fix, body := blockedUntilEvidence(t)
	log := fakeDeliveryAgentPath(t)
	t.Setenv("FAKE_FIX", fix)
	t.Setenv("FAKE_FIX_BODY", body)

	out, _, err := runAgentCapture(t, "--cwd", root, "--", "cursor-agent", "-p", "build the feature")

	if err != nil || ExitCode(err) != ExitPassed {
		t.Fatalf("agent: %v\n%s", err, out)
	}
	runs := fakeDeliveryAgentRuns(t, log)
	if len(runs) != 2 {
		t.Fatalf("runs = %q, want the first run and one resume", runs)
	}
	first := strings.Join(runs[0], " ")
	if !strings.Contains(first, "-p build the feature") || !strings.Contains(first, "--output-format stream-json") {
		t.Fatalf("first run argv = %q", runs[0])
	}
	resume := runs[1]
	if i := indexOf(resume, "--resume"); i < 0 || resume[i+1] != "chat-123" || indexOf(resume, "-p") < 0 {
		t.Fatalf("resume argv = %q", resume)
	}
	message := resume[len(resume)-1]
	if !strings.Contains(message, "has no trust evidence") || !strings.Contains(message, "dev-trust ") {
		t.Fatalf("resume message = %q, want the reason and its next command", message)
	}
	if !strings.Contains(out, "working on it") || !strings.Contains(out, "dev-trust agent: passed") {
		t.Fatalf("stdout = %q", out)
	}
	if got := deliveryState(t, root); got["status"] != "passed" {
		t.Fatalf("delivery.json = %v", got)
	}
}

// S33: after N resumes still blocked, the wrapper stops with exit 1 and the
// last reasons.
func TestTrustAgentGivesUpAfterMaxResumes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, _, _ := blockedUntilEvidence(t)
	log := fakeDeliveryAgentPath(t)

	out, _, err := runAgentCapture(t, "--cwd", root, "--max-resumes", "2", "--", "cursor-agent", "-p", "task")

	if ExitCode(err) != ExitFailed {
		t.Fatalf("exit = %d (%v), want %d", ExitCode(err), err, ExitFailed)
	}
	if n := len(fakeDeliveryAgentRuns(t, log)); n != 3 {
		t.Fatalf("runs = %d, want 1 + 2 resumes", n)
	}
	if !strings.Contains(out, "still blocked after 2 resumes") || !strings.Contains(out, "has no trust evidence") {
		t.Fatalf("stdout = %q", out)
	}
}

// S33: the default limit is 5 resumes.
func TestTrustAgentDefaultsToFiveResumes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, _, _ := blockedUntilEvidence(t)
	log := fakeDeliveryAgentPath(t)

	_, _, err := runAgentCapture(t, "--cwd", root, "--", "cursor-agent", "-p", "task")

	if ExitCode(err) != ExitFailed || len(fakeDeliveryAgentRuns(t, log)) != 6 {
		t.Fatalf("exit = %d, runs = %d; want 1 and 6", ExitCode(err), len(fakeDeliveryAgentRuns(t, log)))
	}
}

// S33: paused exits 3 and needs_decision exits 4, without resuming.
func TestTrustAgentStopsOnPausedAndNeedsDecision(t *testing.T) {
	for status, code := range map[trust.EvalStatus]int{trust.EvalPaused: ExitPaused, trust.EvalNeedsDecision: ExitNeedsDecision} {
		t.Run(string(status), func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			root := skillProject(t, fixBugsEval)
			writeProjectFile(t, root, "skills/fix-bugs/SKILL.md", skillV2)
			writeEvalRecord(t, root, status, skillV2)
			log := fakeDeliveryAgentPath(t)

			out, _, err := runAgentCapture(t, "--cwd", root, "--", "cursor-agent", "-p", "task")

			if ExitCode(err) != code {
				t.Fatalf("exit = %d (%v), want %d\n%s", ExitCode(err), err, code, out)
			}
			if n := len(fakeDeliveryAgentRuns(t, log)); n != 1 {
				t.Fatalf("runs = %d, want no resume", n)
			}
			if status == trust.EvalNeedsDecision && !strings.Contains(out, "skills/fix-bugs") {
				t.Fatalf("stdout = %q, want the decision", out)
			}
		})
	}
}

// S33: an agent that stops at its usage limit pauses the wrapper.
func TestTrustAgentPausesOnTheAgentsUsageLimit(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, _, _ := blockedUntilEvidence(t)
	log := fakeDeliveryAgentPath(t)
	t.Setenv("FAKE_EXIT", "1")
	t.Setenv("FAKE_SAY", "You've hit your usage limit. Try again later.")

	_, _, err := runAgentCapture(t, "--cwd", root, "--", "cursor-agent", "-p", "task")

	if ExitCode(err) != ExitPaused || len(fakeDeliveryAgentRuns(t, log)) != 1 {
		t.Fatalf("exit = %d (%v), runs = %d; want paused without resume", ExitCode(err), err, len(fakeDeliveryAgentRuns(t, log)))
	}
}

// S33: each agent is resumed with its own form and the session id it printed.
func TestTrustAgentPassesTheSessionIDOnResume(t *testing.T) {
	for _, tc := range []struct {
		name    string
		command []string
		want    func(first, resume []string) bool
	}{
		{"cursor-agent", []string{"cursor-agent", "-p", "task", "--output-format", "json"}, func(_, r []string) bool {
			i := indexOf(r, "--resume")
			return i >= 0 && r[i+1] == "chat-123" && indexOf(r, "-p") >= 0 && indexOf(r, "task") < 0
		}},
		{"claude", []string{"claude", "-p", "task", "--output-format", "json"}, func(first, r []string) bool {
			i, chosen := indexOf(r, "--resume"), indexOf(first, "--session-id")
			return i >= 0 && chosen >= 0 && r[i+1] == first[chosen+1] && indexOf(r, "-p") >= 0 && indexOf(r, "task") < 0
		}},
		{"claude-text", []string{"claude", "-p", "task"}, func(_, r []string) bool {
			i := indexOf(r, "--resume")
			return i >= 0 && len(r[i+1]) == 36 && indexOf(r, "--session-id") < 0
		}},
		{"codex-json", []string{"codex", "exec", "--json", "task"}, func(_, r []string) bool {
			return len(r) >= 4 && r[0] == "exec" && r[1] == "resume" && indexOf(r, "thread-9") >= 0 && indexOf(r, "--json") >= 0 && indexOf(r, "task") < 0
		}},
		{"codex-text", []string{"codex", "exec", "task"}, func(_, r []string) bool {
			return len(r) >= 4 && r[0] == "exec" && r[1] == "resume" && indexOf(r, "0199aaaa-bbbb-cccc-dddd-eeeeeeeeeeee") >= 0
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			root, _, _ := blockedUntilEvidence(t)
			log := fakeDeliveryAgentPath(t)

			_, _, err := runAgentCapture(t, append([]string{"--cwd", root, "--max-resumes", "1", "--"}, tc.command...)...)

			runs := fakeDeliveryAgentRuns(t, log)
			if ExitCode(err) != ExitFailed || len(runs) != 2 {
				t.Fatalf("exit = %d (%v), runs = %q", ExitCode(err), err, runs)
			}
			if !tc.want(runs[0], runs[1]) {
				t.Fatalf("resume argv = %q (first %q)", runs[1], runs[0])
			}
			if !strings.Contains(runs[1][len(runs[1])-1], "has no trust evidence") {
				t.Fatalf("resume message = %q", runs[1][len(runs[1])-1])
			}
		})
	}
}

// S33: --json prints the final delivery verdict.
func TestTrustAgentJSONPrintsTheFinalVerdict(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, fix, body := blockedUntilEvidence(t)
	fakeDeliveryAgentPath(t)
	t.Setenv("FAKE_FIX", fix)
	t.Setenv("FAKE_FIX_BODY", body)

	out, _, err := runAgentCapture(t, "--cwd", root, "--json", "--", "claude", "-p", "task")

	lines := strings.Split(strings.TrimSpace(out), "\n")
	got := decodeJSON(t, lines[len(lines)-1])
	if err != nil || got["schema"] != "dev-trust.delivery/v1" || got["outcome"] != "passed" {
		t.Fatalf("agent --json: %v %v", got, err)
	}
}

func TestTrustAgentRefusesAMissingCommand(t *testing.T) {
	_, _, err := runAgentCapture(t, "--cwd", t.TempDir())
	if ExitCode(err) != ExitUsage || !strings.Contains(err.Error(), "--") {
		t.Fatalf("err = %v", err)
	}
}

func indexOf(values []string, want string) int {
	for i, value := range values {
		if value == want {
			return i
		}
	}
	return -1
}

// writeFakeAgent replaces one fake agent on PATH with a script that logs its
// argv like fakeDeliveryAgentScript and then runs body.
func writeFakeAgent(t *testing.T, name, body string) {
	t.Helper()
	script := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n<<arg>>\\n' \"$a\" >> \"$FAKE_LOG\"; done\nprintf '<<run>>\\n' >> \"$FAKE_LOG\"\n" + body + "\n"
	bin := strings.Split(os.Getenv("PATH"), string(os.PathListSeparator))[0]
	if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// noFlagInjected fails when a resume carries a value the agent printed as a
// command-line option.
func noFlagInjected(t *testing.T, runs [][]string, injected string) {
	t.Helper()
	for _, run := range runs {
		for _, arg := range run {
			if arg == injected {
				t.Fatalf("argv %q carries the injected %q", run, injected)
			}
		}
	}
}

// S33 (L40): a session id the agent prints never becomes an option of the
// resume. Claude keeps the id dev-trust chose; cursor-agent and codex take it
// only from the CLI's own first event and stop when it is not a safe id.
func TestTrustAgentNeverResumesWithAnInjectedSessionID(t *testing.T) {
	for _, tc := range []struct {
		name     string
		agent    string
		body     string
		command  []string
		injected string
		// wantResume checks the resume argv; nil means the wrapper stops
		// with exit 1 before resuming.
		wantResume func(first, resume []string) bool
	}{
		{"claude text line", "claude", `echo "session id: --dangerously-skip-permissions"`, []string{"claude", "-p", "task"}, "--dangerously-skip-permissions",
			func(first, r []string) bool {
				i, chosen := indexOf(r, "--resume"), indexOf(first, "--session-id")
				return i >= 0 && chosen >= 0 && r[i+1] == first[chosen+1]
			}},
		{"claude json event", "claude", `printf '%s\n' '{"type":"result","result":"done","session_id":"--dangerously-skip-permissions"}'`, []string{"claude", "-p", "task", "--output-format", "json"}, "--dangerously-skip-permissions",
			func(first, r []string) bool {
				i, chosen := indexOf(r, "--resume"), indexOf(first, "--session-id")
				return i >= 0 && chosen >= 0 && r[i+1] == first[chosen+1]
			}},
		{"cursor init event", "cursor-agent", `printf '%s\n' '{"type":"system","subtype":"init","session_id":"--force"}'`, []string{"cursor-agent", "-p", "task"}, "--force", nil},
		{"cursor model text", "cursor-agent", `printf '%s\n' '{"type":"system","subtype":"init","session_id":"chat-12345"}' '{"session_id":"--force"}' '{"type":"assistant","message":{"content":[{"type":"text","text":"session id: --force"}]}}' '{"type":"result","subtype":"success","session_id":"chat-12345"}'`, []string{"cursor-agent", "-p", "task"}, "--force",
			func(_, r []string) bool { i := indexOf(r, "--resume"); return i >= 0 && r[i+1] == "chat-12345" }},
		{"codex thread event", "codex", `printf '%s\n' '{"type":"thread.started","thread_id":"--dangerously-bypass-approvals-and-sandbox"}'`, []string{"codex", "exec", "--json", "task"}, "--dangerously-bypass-approvals-and-sandbox", nil},
		{"codex bare json line", "codex", `printf '%s\n' '{"thread_id":"--dangerously-bypass-approvals-and-sandbox"}'`, []string{"codex", "exec", "--json", "task"}, "--dangerously-bypass-approvals-and-sandbox",
			func(_, r []string) bool { return indexOf(r, "--last") >= 0 }},
		{"codex text after the header", "codex", `printf '%s\n' "OpenAI Codex v0.50.0" "--------" "workdir: x" "--------" "user" "task" "codex" "session id: --dangerously-bypass-approvals-and-sandbox" >&2; echo "session id: --dangerously-bypass-approvals-and-sandbox"`, []string{"codex", "exec", "task"}, "--dangerously-bypass-approvals-and-sandbox",
			func(_, r []string) bool { return indexOf(r, "--last") >= 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			root, _, _ := blockedUntilEvidence(t)
			log := fakeDeliveryAgentPath(t)
			writeFakeAgent(t, tc.agent, tc.body)

			out, _, err := runAgentCapture(t, append([]string{"--cwd", root, "--max-resumes", "1", "--"}, tc.command...)...)

			runs := fakeDeliveryAgentRuns(t, log)
			noFlagInjected(t, runs, tc.injected)
			if tc.wantResume == nil {
				if ExitCode(err) != ExitFailed || len(runs) != 1 || err == nil || !strings.Contains(err.Error(), "session id") {
					t.Fatalf("exit = %d (%v), runs = %q; want exit 1 naming the unsafe session id before any resume\n%s", ExitCode(err), err, runs, out)
				}
				return
			}
			if len(runs) != 2 || !tc.wantResume(runs[0], runs[1]) {
				t.Fatalf("runs = %q (%v)", runs, err)
			}
			resume := runs[1]
			if dash := indexOf(resume, "--"); dash < 0 || dash != len(resume)-2 {
				t.Fatalf("resume argv = %q, want -- right before the message", resume)
			}
		})
	}
}

// S33 (L39a): with --json, stdout is only the verdict; the agent's own text
// goes to stderr.
func TestTrustAgentJSONKeepsStdoutForTheVerdict(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, fix, body := blockedUntilEvidence(t)
	fakeDeliveryAgentPath(t)
	t.Setenv("FAKE_FIX", fix)
	t.Setenv("FAKE_FIX_BODY", body)

	out, stderr, err := runAgentCapture(t, "--cwd", root, "--json", "--", "cursor-agent", "-p", "task")

	var got map[string]any
	if jsonErr := json.Unmarshal([]byte(out), &got); jsonErr != nil {
		t.Fatalf("stdout is not one JSON verdict (%v): %q", jsonErr, out)
	}
	if err != nil || got["outcome"] != "passed" || !strings.Contains(stderr, "working on it") {
		t.Fatalf("verdict %v (%v); stderr %q, want the agent's text there", got, err, stderr)
	}
}

func TestTrustAgentSessionIDHasALengthCap(t *testing.T) {
	if agentSessionIDPattern.MatchString(strings.Repeat("a", 129)) {
		t.Fatal("a 129-character session id is accepted")
	}
	if !agentSessionIDPattern.MatchString(strings.Repeat("a", 128)) {
		t.Fatal("a 128-character session id is refused")
	}
}

func TestTrustAgentDoesNotResumeWhileNothingOutsideDevTrustChangedSinceInstall(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "web/a.ts", "const a = 1\n")
	if out, err := runTrustCapture("on", "--cwd", root); err != nil {
		t.Fatalf("on: %v\n%s", err, out)
	}
	log := fakeDeliveryAgentPath(t)

	out, _, err := runAgentCapture(t, "--cwd", root, "--", "cursor-agent", "-p", "install dev-trust")

	if err != nil {
		t.Fatalf("agent: %v\n%s", err, out)
	}
	if n := len(fakeDeliveryAgentRuns(t, log)); n != 1 {
		t.Fatalf("runs = %d, want the first run and no resume", n)
	}
	if !strings.Contains(out, "dev-trust agent: nothing changed outside .dev-trust/ since dev-trust was installed") {
		t.Fatalf("stdout = %q", out)
	}
}
