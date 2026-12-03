package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lutian/dev-trust/internal/runtime"
	"github.com/lutian/dev-trust/internal/trust"
)

func stopPayload(root, session string) string {
	encoded, _ := json.Marshal(map[string]any{"session_id": session, "cwd": root, "hook_event_name": "Stop", "stop_hook_active": true})
	return string(encoded)
}

func runStopHook(t *testing.T, agent, payload string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := runTrustStopHook([]string{"stop-hook", "--agent", agent}, strings.NewReader(payload), &out)
	return out.String(), err
}

func TestInstallTrustStopHookScopesCodexHooksToWorkspace(t *testing.T) {
	home, workspace := t.TempDir(), t.TempDir()
	result, err := installTrustStopHook(workspace, runtime.Codex)
	if err != nil || !result.Changed {
		t.Fatalf("workspace install = %+v, %v", result, err)
	}
	if len(result.Files) != 1 || result.Files[0] != filepath.Join(workspace, ".codex", "hooks.json") {
		t.Fatalf("workspace hook paths = %+v", result.Files)
	}
	if _, err := os.Stat(filepath.Join(home, ".codex", "hooks.json")); !os.IsNotExist(err) {
		t.Fatalf("global hook was touched: %v", err)
	}
}

func TestTrustStopHookBlocksTheStopWhileTrustCheckFails(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	writeProjectFile(t, root, "web/a.ts", "const a = 1 // why\n")

	for _, agent := range []string{"claude-code", "codex"} {
		out, err := runStopHook(t, agent, stopPayload(root, "s-"+agent))
		if err != nil {
			t.Fatalf("%s: err = %v", agent, err)
		}
		var decision struct{ Decision, Reason string }
		if err := json.Unmarshal([]byte(out), &decision); err != nil {
			t.Fatalf("%s: stdout %q is not one JSON object: %v", agent, out, err)
		}
		if decision.Decision != "block" {
			t.Fatalf("%s: decision = %q", agent, decision.Decision)
		}
		for _, want := range []string{
			"dev-trust: 'dev-trust check --cwd " + root + "' still fails",
			"[no-code-comments] ",
			"\n  web/a.ts:1",
			"trust-loop",
		} {
			if !strings.Contains(decision.Reason, want) {
				t.Fatalf("%s: reason %q, want %q", agent, decision.Reason, want)
			}
		}
	}
}

func TestTrustStopHookIsSilentWhenTrustIsOffOrEventDoesNotApply(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clean := newTrustGitRoot(t)
	enableTrust(t, clean, "version: 1\nenabled: true\n")
	writeProjectFile(t, clean, "web/a.ts", "export const a = 1\n")
	off := newTrustGitRoot(t)
	writeProjectFile(t, off, "web/a.ts", "const a = 1 // why\n")
	outside := t.TempDir()

	for name, root := range map[string]string{"trust off": off, "not a repository": outside} {
		out, err := runStopHook(t, "claude-code", stopPayload(root, "s1"))
		if err != nil || out != "" {
			t.Fatalf("%s: out %q, err %v; want silent", name, out, err)
		}
	}
	if out, err := runStopHook(t, "claude-code", `{"session_id":"s1","cwd":"`+clean+`","hook_event_name":"SessionStart"}`); err != nil || out != "" {
		t.Fatalf("SessionStart: out %q, err %v; want silent", out, err)
	}
}

func TestCodexTrustStopHookRequiresAConfiguredRealFlow(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	ensureFeatureMap(t, root)
	writeProjectFile(t, root, "web/a.ts", "export const a = 1\n")
	out, err := runStopHook(t, "codex", stopPayload(root, "s-no-driver"))
	if err != nil || !strings.Contains(out, `"decision":"block"`) || !strings.Contains(out, "Configure a real-flow driver") {
		t.Fatalf("Codex without drivers: out %q, err %v", out, err)
	}
}

func TestTrustStopHookLetsTheAgentStopForARealDecision(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := skillProject(t, fixBugsEval)
	writeProjectFile(t, root, "skills/fix-bugs/SKILL.md", skillV2)
	writeEvalRecord(t, root, trust.EvalNeedsDecision, skillV2)

	if out, err := runStopHook(t, "claude-code", stopPayload(root, "s1")); err != nil || out != "" {
		t.Fatalf("needs your decision: out %q, err %v; want silent", out, err)
	}

	writeEvalRecord(t, root, trust.EvalPaused, skillV2)
	if out, err := runStopHook(t, "claude-code", stopPayload(root, "s1")); err != nil || out != "" {
		t.Fatalf("paused by the usage limit: out %q, err %v; want silent", out, err)
	}
}

func TestTrustStopHookGivesUpAfterTheSameFailureThreeTimes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	writeProjectFile(t, root, "web/a.ts", "const a = 1 // why\n")

	for i := 1; i <= 3; i++ {
		if out, _ := runStopHook(t, "claude-code", stopPayload(root, "s1")); !strings.Contains(out, `"block"`) {
			t.Fatalf("stop %d: out %q, want a block", i, out)
		}
	}
	if out, err := runStopHook(t, "claude-code", stopPayload(root, "s1")); err != nil || out != "" {
		t.Fatalf("stop 4 with the same failure: out %q, err %v; want silent", out, err)
	}
	if out, _ := runStopHook(t, "claude-code", stopPayload(root, "s2")); !strings.Contains(out, `"block"`) {
		t.Fatalf("another session: out %q, want a block", out)
	}

	writeProjectFile(t, root, "web/b.ts", "const b = 1 // why\n")
	if out, _ := runStopHook(t, "claude-code", stopPayload(root, "s1")); !strings.Contains(out, `"block"`) {
		t.Fatalf("a different failure: out %q, want a block again", out)
	}
}

func cursorStopPayload(root, conversation, status, event string) string {
	encoded, _ := json.Marshal(map[string]any{
		"conversation_id": conversation,
		"hook_event_name": event,
		"workspace_roots": []string{root},
		"status":          status,
		"loop_count":      0,
	})
	return string(encoded)
}

func TestTrustStopHookFollowsUpOnCursorWhenTheCheckFails(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	writeProjectFile(t, root, "web/a.ts", "const a = 1 // why\n")

	for _, event := range []string{"stop", "Stop"} {
		out, err := runStopHook(t, "cursor", cursorStopPayload(root, "conv-"+event, "completed", event))
		if err != nil {
			t.Fatalf("%s: err = %v", event, err)
		}
		var follow struct {
			Followup string `json:"followup_message"`
		}
		if err := json.Unmarshal([]byte(out), &follow); err != nil {
			t.Fatalf("%s: stdout %q is not one JSON object: %v", event, out, err)
		}
		if strings.Contains(out, `"decision"`) || follow.Followup == "" {
			t.Fatalf("%s: stdout %q, want followup_message and no decision", event, out)
		}
		for _, want := range []string{
			"dev-trust: 'dev-trust check --cwd " + root + "' still fails",
			"[no-code-comments] ",
			"\n  web/a.ts:1",
			"trust-loop",
		} {
			if !strings.Contains(follow.Followup, want) {
				t.Fatalf("%s: followup %q, want %q", event, follow.Followup, want)
			}
		}
	}

	for i := 1; i <= 2; i++ {
		if out, _ := runStopHook(t, "cursor", cursorStopPayload(root, "conv-stop", "completed", "stop")); !strings.Contains(out, `"followup_message"`) {
			t.Fatalf("cursor stop %d: out %q, want a follow-up", i+1, out)
		}
	}
	if out, err := runStopHook(t, "cursor", cursorStopPayload(root, "conv-stop", "completed", "stop")); err != nil || out != "" {
		t.Fatalf("cursor stop 4 with the same failure: out %q, err %v; want silent", out, err)
	}
}

func TestTrustStopHookIsSilentWhenCursorDidNotComplete(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	writeProjectFile(t, root, "web/a.ts", "const a = 1 // why\n")
	off := newTrustGitRoot(t)
	writeProjectFile(t, off, "web/a.ts", "const a = 1 // why\n")

	for _, status := range []string{"aborted", "error"} {
		out, err := runStopHook(t, "cursor", cursorStopPayload(root, "conv-1", status, "stop"))
		if err != nil || out != "" {
			t.Fatalf("%s: out %q, err %v; want silent", status, out, err)
		}
	}
	empty, _ := json.Marshal(map[string]any{"conversation_id": "conv-1", "hook_event_name": "stop", "workspace_roots": []string{}, "status": "completed"})
	if out, err := runStopHook(t, "cursor", string(empty)); err != nil || out != "" {
		t.Fatalf("empty workspace: out %q, err %v; want silent", out, err)
	}
	if out, err := runStopHook(t, "cursor", cursorStopPayload(off, "conv-1", "completed", "stop")); err != nil || out != "" {
		t.Fatalf("trust off: out %q, err %v; want silent", out, err)
	}
}

const screenDriver = "version: 1\nenabled: true\ndrivers:\n  - name: web\n    kind: playwright\n    app: web\n    flow: web/e2e/a.spec.ts\n"

func TestTrustStopHookFollowsUpOnCursorUntilTheFlowIsRecorded(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	enableTrust(t, root, screenDriver)
	writeProjectFile(t, root, "web/a.ts", "export const a = 1\n")

	out, err := runStopHook(t, "cursor", cursorStopPayload(root, "conv-record", "completed", "stop"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"video and a screenshot",
		"A text log is not evidence.",
		"driver web (playwright) needs both a video and a screenshot for this tree",
		"dev-trust run --cwd " + root,
		"dev-trust evidence --cwd " + root,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("followup %q, want %q", out, want)
		}
	}
	if strings.Contains(out, `"decision"`) {
		t.Fatalf("cursor stdout %q, want followup_message only", out)
	}
	if claude, err := runStopHook(t, "claude-code", stopPayload(root, "s-record")); err != nil || !strings.Contains(claude, `"decision":"block"`) {
		t.Fatalf("claude requires delivery proof: out %q, err %v", claude, err)
	}

	for i := 0; i < 2; i++ {
		if again, _ := runStopHook(t, "cursor", cursorStopPayload(root, "conv-record", "completed", "stop")); !strings.Contains(again, "video and a screenshot") {
			t.Fatalf("follow-up %d: %q", i+2, again)
		}
	}
	if last, err := runStopHook(t, "cursor", cursorStopPayload(root, "conv-record", "completed", "stop")); err != nil || last != "" {
		t.Fatalf("fourth follow-up: out %q, err %v; want silent", last, err)
	}
}

func TestTrustStopHookIsSilentOnCursorWhenTheRunRecordedTheTree(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	enableTrust(t, root, screenDriver)
	writeProjectFile(t, root, "web/a.ts", "export const a = 1\n")
	head := commitAll(t, root, "record the flow")
	state := gitRun(t, root, "rev-parse", "--git-path", "dev-trust")
	if !filepath.IsAbs(state) {
		state = filepath.Join(root, state)
	}
	dir := filepath.Join(state, "runs", "checkout", "20260101T000000.000000000Z")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	video := filepath.Join(dir, "video.webm")
	shot := filepath.Join(dir, "screen.png")
	for _, file := range []string{video, shot} {
		if err := os.WriteFile(file, trustMediaFixture(t, file), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	report := `{
  "schema": "dev-trust.run/v1",
  "feature": "checkout",
  "commit": "` + head + `",
  "dirty": false,
  "passed": true,
  "artifacts": "` + dir + `",
  "manifest": {"inputs": [], "artifacts": []},
  "results": [{
    "name": "web",
    "kind": "playwright",
    "passed": true,
    "artifacts": ["` + video + `", "` + shot + `"],
    "seconds": 1
  }]
}
`
	if err := os.WriteFile(filepath.Join(dir, "report.json"), []byte(report), 0o644); err != nil {
		t.Fatal(err)
	}
	evidence := filepath.Join(state, "evidence", "checkout", "20260101T000000.000000000Z")
	if err := os.MkdirAll(evidence, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(evidence, "EVIDENCE.md"), []byte("Commit `"+head+"`.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	record := `{"schema":"dev-trust.evidence/v1","outcome":"passed","feature":"checkout","commit":"` + head + `"}`
	if err := os.WriteFile(filepath.Join(evidence, "evidence.json"), []byte(record), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, agent := range []string{"claude-code", "codex", "cursor"} {
		if out, err := runStopHook(t, agent, deliveryPayload(agent, root, "done-"+agent)); err != nil || out != "" {
			t.Fatalf("%s recorded tree: out %q, err %v; want silent", agent, out, err)
		}
		if got := deliveryState(t, root); got["status"] != "passed" || got["commit"] != head || got["dirty"] != false {
			t.Fatalf("%s verdict: %+v", agent, got)
		}
	}
	if err := os.Remove(video); err != nil {
		t.Fatal(err)
	}
	if out, err := runStopHook(t, "claude-code", stopPayload(root, "removed-media")); err != nil || out == "" {
		t.Fatalf("removed media: %q %v", out, err)
	}
	if got := deliveryState(t, root); got["status"] != "blocked" {
		t.Fatalf("stale pass: %+v", got)
	}
	if err := os.WriteFile(video, trustMediaFixture(t, video), 0644); err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, root, "web/a.ts", "export const a = 2\n")
	if out, err := runStopHook(t, "codex", stopPayload(root, "dirty-tree")); err != nil || out == "" {
		t.Fatalf("dirty: %q %v", out, err)
	}
	if got := deliveryState(t, root); got["status"] != "blocked" || got["dirty"] != true {
		t.Fatalf("dirty verdict: %+v", got)
	}
	commitAll(t, root, "change the candidate")
	if out, err := runStopHook(t, "cursor", deliveryPayload("cursor", root, "new-head")); err != nil || out == "" {
		t.Fatalf("new HEAD: %q %v", out, err)
	}
	if got := deliveryState(t, root); got["status"] != "blocked" || got["commit"] == head {
		t.Fatalf("old commit: %+v", got)
	}

}

func TestTrustStopHookFollowsUpOnCursorWhenEvidenceIsMissing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	enableTrust(t, root, screenDriver)
	writeProjectFile(t, root, "web/a.ts", "export const a = 1\n")
	head := commitAll(t, root, "record the flow")
	state := gitRun(t, root, "rev-parse", "--git-path", "dev-trust")
	if !filepath.IsAbs(state) {
		state = filepath.Join(root, state)
	}
	dir := filepath.Join(state, "runs", "checkout", "20260101T000000.000000000Z")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	report := `{
  "schema": "dev-trust.run/v1",
  "feature": "checkout",
  "commit": "` + head + `",
  "dirty": false,
  "passed": true,
  "artifacts": "` + dir + `",
  "manifest": {"inputs": [], "artifacts": []},
  "results": [{
    "name": "web",
    "kind": "playwright",
    "passed": true,
		"artifacts": ["` + filepath.Join(dir, "video.webm") + `", "` + filepath.Join(dir, "screen.png") + `"],
    "seconds": 1
  }]
}
`
	if err := os.WriteFile(filepath.Join(dir, "report.json"), []byte(report), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, file := range []string{filepath.Join(dir, "video.webm"), filepath.Join(dir, "screen.png")} {
		if err := os.WriteFile(file, trustMediaFixture(t, file), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, err := runStopHook(t, "cursor", cursorStopPayload(root, "conv-evidence", "completed", "stop"))
	if err != nil || !strings.Contains(out, "trust evidence is missing") || !strings.Contains(out, "feature checkout has no trust evidence") {
		t.Fatalf("out %q, err %v", out, err)
	}
	if codex, err := runStopHook(t, "codex", stopPayload(root, "s-codex-evidence")); err != nil || !strings.Contains(codex, `"decision":"block"`) || !strings.Contains(codex, "trust evidence is missing") {
		t.Fatalf("codex: out %q, err %v", codex, err)
	}
	if claude, err := runStopHook(t, "claude-code", stopPayload(root, "s-evidence")); err != nil || !strings.Contains(claude, `"decision":"block"`) {
		t.Fatalf("claude requires delivery proof: out %q, err %v", claude, err)
	}
}

func TestTrustSessionHookTellsCursorTheLoopWhenTrustIsOn(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	var out bytes.Buffer
	err := runTrustSessionHook([]string{"session-hook", "--agent", "cursor"}, strings.NewReader(cursorStopPayload(root, "conv-open", "completed", "sessionStart")), &out)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Context string `json:"additional_context"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("stdout %q: %v", out.String(), err)
	}
	for _, want := range []string{"dev-trust enabled", "trust run", "video and a screenshot", "text log is not evidence", "trust evidence", "trust eval", "cursor-agent"} {
		if !strings.Contains(got.Context, want) {
			t.Fatalf("context %q, want %q", got.Context, want)
		}
	}

	off := newTrustGitRoot(t)
	out.Reset()
	if err := runTrustSessionHook([]string{"session-hook", "--agent", "cursor"}, strings.NewReader(cursorStopPayload(off, "conv-off", "completed", "sessionStart")), &out); err != nil || out.Len() != 0 {
		t.Fatalf("trust off: out %q, err %v", out.String(), err)
	}
	out.Reset()
	if err := runTrustSessionHook([]string{"session-hook", "--agent", "cursor"}, strings.NewReader(cursorStopPayload(root, "conv-stop", "completed", "stop")), &out); err != nil || out.Len() != 0 {
		t.Fatalf("stop event: out %q, err %v", out.String(), err)
	}
}

func TestTrustSessionHookTellsCodexTheLoopWhenTrustIsOn(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	var out bytes.Buffer
	payload := `{"session_id":"s-codex","cwd":"` + root + `","hook_event_name":"SessionStart","source":"startup"}`
	if err := runTrustSessionHook([]string{"session-hook", "--agent", "codex"}, strings.NewReader(payload), &out); err != nil {
		t.Fatal(err)
	}
	var got struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("stdout %q: %v", out.String(), err)
	}
	if got.HookSpecificOutput.HookEventName != "SessionStart" || !strings.Contains(got.HookSpecificOutput.AdditionalContext, "trust run") || !strings.Contains(got.HookSpecificOutput.AdditionalContext, "trust eval") || !strings.Contains(got.HookSpecificOutput.AdditionalContext, "codex exec") {
		t.Fatalf("Codex context = %+v", got)
	}
}

func TestTrustStopHookRejectsAnUnknownAgent(t *testing.T) {
	if _, err := runStopHook(t, "opencode", stopPayload(t.TempDir(), "s1")); err == nil || !strings.Contains(err.Error(), "--agent must be claude-code, codex, or cursor") {
		t.Fatalf("err = %v", err)
	}
}

// S33 (L39b): Cursor also runs the Claude Code stop hook from
// ~/.claude/settings.json. That hook stays silent on a Cursor payload, so a
// stop verifies once; the Cursor hook still follows up.
func TestClaudeCodeStopHookIsSilentOnACursorPayload(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	writeProjectFile(t, root, "web/a.ts", "const a = 1 // why\n")

	for name, extra := range map[string]map[string]any{
		"cursor_version":  {"cursor_version": "2026.12.02"},
		"workspace_roots": {"workspace_roots": []string{root}},
		"both":            {"cursor_version": "2026.12.02", "workspace_roots": []string{root}, "conversation_id": "conv-1", "status": "completed"},
	} {
		payload := map[string]any{"session_id": "s-" + name, "cwd": root, "hook_event_name": "Stop", "stop_hook_active": false}
		for k, v := range extra {
			payload[k] = v
		}
		encoded, _ := json.Marshal(payload)
		if out, err := runStopHook(t, "claude-code", string(encoded)); err != nil || out != "" {
			t.Fatalf("%s: claude-code stop hook out %q, err %v; want silent on a Cursor payload", name, out, err)
		}
	}
	if out, err := runStopHook(t, "claude-code", stopPayload(root, "s-claude")); err != nil || !strings.Contains(out, `"decision":"block"`) {
		t.Fatalf("claude-code payload: out %q, err %v; want a block", out, err)
	}
	if out, err := runStopHook(t, "cursor", cursorStopPayload(root, "conv-2", "completed", "stop")); err != nil || !strings.Contains(out, "followup_message") {
		t.Fatalf("cursor payload: out %q, err %v; want the Cursor follow-up", out, err)
	}
}

// commitSkippingHooks commits past the pre-commit hook `on` installs, as a
// user does when the work was made before or outside the agent.
func commitSkippingHooks(t *testing.T, root, message string) {
	t.Helper()
	for _, args := range [][]string{{"add", "-A"}, {"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--no-verify", "-m", message}} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
}

func requireSilentStops(t *testing.T, root, when string) {
	t.Helper()
	for _, agent := range []string{"claude-code", "codex"} {
		if out, err := runStopHook(t, agent, stopPayload(root, when+"-"+agent)); err != nil || out != "" {
			t.Fatalf("%s %s: out = %q, err = %v; want a silent stop", agent, when, out, err)
		}
	}
	if out, err := runStopHook(t, "cursor", cursorStopPayload(root, when+"-cursor", "completed", "stop")); err != nil || out != "" {
		t.Fatalf("cursor %s: out = %q, err = %v; want a silent stop", when, out, err)
	}
}

func requireBlockedStop(t *testing.T, root, when string) {
	t.Helper()
	out, err := runStopHook(t, "claude-code", stopPayload(root, when))
	if err != nil || !strings.Contains(out, `"decision":"block"`) || !strings.Contains(out, "feature-map-stale") {
		t.Fatalf("%s: out = %q, err = %v; want a block naming feature-map-stale", when, out, err)
	}
}

func TestTrustStopHookYieldsWhileNothingOutsideDevTrustChangedSinceInstall(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "web/a.ts", "const a = 1\n")
	commitAll(t, root, "app")
	writeProjectFile(t, root, "web/wip.ts", "const wip = 1\n")
	if out, err := runTrustCapture("on", "--cwd", root); err != nil {
		t.Fatalf("on: %v\n%s", err, out)
	}
	if out, _ := runTrustCapture("check", "--cwd", root); !strings.Contains(out, "feature-map-stale") {
		t.Fatalf("check after on = %q, want the onboarding finding feature-map-stale", out)
	}

	requireSilentStops(t, root, "after-install")
	writeProjectFile(t, root, ".dev-trust/architecture.yaml", "layers: []\n")
	commitSkippingHooks(t, root, "track dev-trust")
	requireSilentStops(t, root, "after-dev-trust-only-changes")

	writeProjectFile(t, root, "web/wip.ts", "const wip = 2\n")
	requireBlockedStop(t, root, "after-editing-work")
	writeProjectFile(t, root, "web/wip.ts", "const wip = 1\n")
	requireSilentStops(t, root, "after-reverting-the-edit")

	writeProjectFile(t, root, "web/b.ts", "const b = 1\n")
	commitSkippingHooks(t, root, "new work")
	requireBlockedStop(t, root, "after-committing-new-work")
}

func TestTrustStopHookYieldsAfterOnRepairsAnInstallThatHasNoRecord(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "web/a.ts", "const a = 1\n")
	writeProjectFile(t, root, "landing/index.html", "<p>wip</p>\n")
	if out, err := runTrustCapture("on", "--cwd", root); err != nil {
		t.Fatalf("on: %v\n%s", err, out)
	}
	state, err := trustStateDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(state, trustInstallFile)); err != nil {
		t.Fatal(err)
	}
	requireBlockedStop(t, root, "old-install")

	if out, err := runTrustCapture("on", "--cwd", root); err != nil {
		t.Fatalf("on again: %v\n%s", err, out)
	}

	requireSilentStops(t, root, "after-rerunning-the-install")
}

func TestTrustStopHookKeepsBlockingWhenOnRunsAgainAfterAChange(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "web/a.ts", "const a = 1\n")
	if out, err := runTrustCapture("on", "--cwd", root); err != nil {
		t.Fatalf("on: %v\n%s", err, out)
	}
	writeProjectFile(t, root, "web/b.ts", "const b = 1\n")
	if out, err := runTrustCapture("on", "--cwd", root); err != nil {
		t.Fatalf("second on: %v\n%s", err, out)
	}
	requireBlockedStop(t, root, "after-on-again")

	if err := os.RemoveAll(filepath.Join(root, ".dev-trust")); err != nil {
		t.Fatal(err)
	}
	if out, err := runTrustCapture("on", "--cwd", root); err != nil {
		t.Fatalf("on after deleting the config: %v\n%s", err, out)
	}
	requireBlockedStop(t, root, "after-recreating-the-config")
}

func TestTrustStopHookKeepsBlockingWhenOnRunsInALinkedWorktreeAfterAChange(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "web/a.ts", "const a = 1\n")
	if out, err := runTrustCapture("on", "--cwd", root); err != nil {
		t.Fatalf("on: %v\n%s", err, out)
	}
	commitSkippingHooks(t, root, "install")
	wt := filepath.Join(t.TempDir(), "wt")
	if out, err := exec.Command("git", "-C", root, "worktree", "add", "-q", wt).CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v: %s", err, out)
	}
	wt, err := filepath.EvalSymlinks(wt)
	if err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, wt, "web/b.ts", "const b = 1\n")
	requireBlockedStop(t, wt, "work-in-worktree")

	if out, err := runTrustCapture("on", "--cwd", wt); err != nil {
		t.Fatalf("on in the worktree: %v\n%s", err, out)
	}

	requireBlockedStop(t, wt, "after-on-in-worktree")
}

func TestTrustStopHookBlocksWhenTheWorkTreeCannotBeSnapshotted(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads unreadable files")
	}
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "web/a.ts", "const a = 1\n")
	if out, err := runTrustCapture("on", "--cwd", root); err != nil {
		t.Fatalf("on: %v\n%s", err, out)
	}
	writeProjectFile(t, root, "web/b.ts", "const b = 1\n")
	locked := filepath.Join(root, "web/locked.ts")
	writeProjectFile(t, root, "web/locked.ts", "x\n")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o644) })

	out, err := runStopHook(t, "claude-code", stopPayload(root, "unreadable-file"))
	if err != nil || !strings.Contains(out, `"decision":"block"`) {
		t.Fatalf("unreadable file: out = %q, err = %v; want a block", out, err)
	}
}

func TestTrustStopHookBlocksOnACheckErrorEvenWhileQuiet(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "web/a.ts", "const a = 1\n")
	if out, err := runTrustCapture("on", "--cwd", root); err != nil {
		t.Fatalf("on: %v\n%s", err, out)
	}
	writeProjectFile(t, root, ".dev-trust/trust.yaml", "garbage: [\n")

	out, err := runStopHook(t, "claude-code", stopPayload(root, "broken-config"))

	if err != nil || !strings.Contains(out, `"decision":"block"`) || !strings.Contains(out, "check-error") {
		t.Fatalf("broken config: out = %q, err = %v; want a check-error block", out, err)
	}
}
