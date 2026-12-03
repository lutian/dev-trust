package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/lutian/dev-trust/internal/agenthooks"
	"github.com/lutian/dev-trust/internal/filemerge"
	"github.com/lutian/dev-trust/internal/runtime"
	"github.com/lutian/dev-trust/internal/trust"
)

const trustStopHookStateSchema = "dev-trust.stop-hook/v1"

// trustStopHookMaxRepeats is how many times one session is sent back to the
// same unchanged failure before the hook lets the agent stop and report it.
const trustStopHookMaxRepeats = 3

type trustStopHookPayload struct {
	SessionID      string   `json:"session_id"`
	ConversationID string   `json:"conversation_id"`
	Cwd            string   `json:"cwd"`
	WorkspaceRoots []string `json:"workspace_roots"`
	CursorVersion  string   `json:"cursor_version"`
	HookEventName  string   `json:"hook_event_name"`
	StopHookActive bool     `json:"stop_hook_active"`
	Status         string   `json:"status"`
	LoopCount      int      `json:"loop_count"`
}

type trustStopHookState struct {
	Schema  string `json:"schema"`
	Failure string `json:"failure"`
	Repeats int    `json:"repeats"`
}

// runTrustStopHook is the Stop hook of dev-trust's loop: while the
// project's `dev-trust check` fails with a block an agent can fix, it
// tells the agent to go on. Claude Code and Codex print one
// {"decision":"block"} object. Cursor prints {"followup_message"} and only
// after a completed run. All runtimes evaluate and persist the same delivery
// observation before applying the bounded continuation policy.
func runTrustStopHook(args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) != 3 || args[1] != "--agent" || !knownTrustStopHookAgent(args[2]) {
		// refusal:by-design operator-knowledge: only the installer knows which runtime runs the hook; install writes the exact command.
		return usageProblem("usage: dev-trust stop-hook --agent <claude-code|codex|cursor>", args, "--agent must be claude-code, codex, or cursor")
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, maxStopHookPayloadBytes))
	if err != nil {
		return fmt.Errorf("trust stop-hook: read hook payload: %w; the hook payload must be the runtime's JSON event: reinstall the hooks with 'dev-trust on --cwd <project-root>'", err)
	}
	var payload trustStopHookPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return fmt.Errorf("trust stop-hook: decode hook payload: %w; the hook payload must be the runtime's JSON event: reinstall the hooks with 'dev-trust on --cwd <project-root>'", err)
	}
	if args[2] == "cursor" {
		return runCursorTrustStopHook(payload, stdout)
	}
	if payload.HookEventName != "Stop" || strings.TrimSpace(payload.Cwd) == "" {
		return nil
	}
	if args[2] == "claude-code" && payload.fromCursor() {
		// Cursor also runs the hooks in ~/.claude/settings.json; its own
		// stop hook already decides this stop.
		return nil
	}
	reason, err := trustDeliveryContinuation(payload.Cwd, payload.SessionID, payload.StopHookActive)
	if err != nil || reason == "" {
		return err
	}
	encoded, err := json.Marshal(map[string]string{"decision": "block", "reason": reason})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, string(encoded))
	return err
}

// fromCursor reports whether a payload comes from Cursor, which sends
// cursor_version and workspace_roots and Claude Code never does.
func (p trustStopHookPayload) fromCursor() bool {
	return strings.TrimSpace(p.CursorVersion) != "" || len(p.WorkspaceRoots) > 0
}

func knownTrustStopHookAgent(agent string) bool {
	return agent == "claude-code" || agent == "codex" || agent == "cursor"
}

// runCursorTrustStopHook follows Cursor's stop hook: a follow-up is submitted
// only when the run completed. Aborted and errored runs stay silent.
func runCursorTrustStopHook(payload trustStopHookPayload, stdout io.Writer) error {
	if (payload.HookEventName != "stop" && payload.HookEventName != "Stop") || payload.Status != "completed" {
		return nil
	}
	if len(payload.WorkspaceRoots) == 0 || strings.TrimSpace(payload.WorkspaceRoots[0]) == "" {
		return nil
	}
	root := payload.WorkspaceRoots[0]
	sessionID := payload.ConversationID
	looping := payload.LoopCount > 0
	reason, err := trustDeliveryContinuation(root, sessionID, looping)
	if err != nil || reason == "" {
		return err
	}
	encoded, err := json.Marshal(map[string]string{"followup_message": reason})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, string(encoded))
	return err
}

// trustDeliveryGap returns why the tree is not proven yet, with its reason
// code: proof-changed when a covering run's artifacts no longer match its
// manifest, proof-missing otherwise. An empty reason means it is proven.
func trustDeliveryGap(root string, cfg trust.Config) (string, string) {
	const missingCode = "proof-missing"
	if len(cfg.Drivers) == 0 {
		reason := fmt.Sprintf("dev-trust: no real-flow driver is configured in %s. Do not stop. Configure a real-flow driver in .dev-trust/trust.yaml, map it to the feature in the feature map, run 'dev-trust run --cwd %s --feature <name>', and create trust evidence for the run.", root, root)
		return missingCode, reason
	}
	scope, err := trustChangeScope(root, cfg, "")
	if err != nil {
		return missingCode, fmt.Sprintf("dev-trust: the feature map could not be read (%v). Do not stop. Fix it, run 'dev-trust check --cwd %s', then prove the change.", err, root)
	}
	if scope.Scoped && len(scope.Drivers) == 0 {
		return "", ""
	}
	head, _ := gitOutput(root, "rev-parse", "HEAD")
	head = strings.TrimSpace(head)
	status, statusErr := gitOutput(root, "status", "--porcelain")
	dirty := statusErr != nil || strings.TrimSpace(status) != ""
	covering := trustCoveringFeatures(root, head, dirty, scope.Drivers)
	if len(covering) > 0 && !dirty {
		if feature, gaps := trustCoveringManifestGaps(root, covering); len(gaps) > 0 {
			return "proof-changed", fmt.Sprintf("dev-trust: a trust run's artifacts changed after the run, so they are no longer the proof it recorded. Do not stop. Rerun 'dev-trust run --cwd %s --feature %s --changed', then 'dev-trust evidence --cwd %s --feature %s --spec <spec-file> --risk \"<summary>\"'. Never edit or delete a run's artifacts.\n%s", root, feature, root, feature, strings.Join(gaps, "\n"))
		}
	}
	if len(covering) > 0 && !dirty {
		lessons, err := trustLessonGaps(root, cfg, covering[0], "")
		if err != nil {
			return missingCode, fmt.Sprintf("dev-trust: the trust runs could not be read (%v). Do not stop. Fix them, then rerun 'dev-trust run --cwd %s --feature %s --changed'.", err, root, covering[0])
		}
		if len(lessons) > 0 {
			return missingCode, fmt.Sprintf("dev-trust: a trust run on this branch found a bug that has no lesson yet. Do not stop. Follow the trust-loop skill: a bug needs a test that reproduces it and a skill so it does not happen again.\n%s", strings.Join(lessons, "\n"))
		}
	}
	if len(covering) > 0 && !dirty {
		if gaps := trustUnprovenAffectedSpecs(root, cfg, scope.Drivers, covering); len(gaps) > 0 {
			return missingCode, fmt.Sprintf("dev-trust: the trust run passed, but specs of the features this change affects are not proven by a named test case. Do not stop. Follow the trust-feedback-loop skill: name each test case with the S# it proves.\n%s", strings.Join(gaps, "\n"))
		}
	}
	if len(covering) > 0 && !dirty && trustEvidenceCovers(root, covering, head) {
		return "", ""
	}
	var reason string
	if len(covering) == 0 {
		var missing []string
		recording := false
		for _, spec := range scope.Drivers {
			if spec.NeedsRecording() {
				recording = true
				missing = append(missing, fmt.Sprintf("driver %s (%s) needs both a video and a screenshot for this tree", spec.Name, spec.Kind))
			} else {
				missing = append(missing, fmt.Sprintf("driver %s (%s) has no passing trust run for this tree", spec.Name, spec.Kind))
			}
		}
		reason = fmt.Sprintf("dev-trust: this tree has no passing trust run. Do not stop (trust-loop and trust-feedback-loop skills): run 'dev-trust run --cwd %s --feature <name> --changed' until it passes (it runs only the drivers the feature map links to this change), then 'dev-trust evidence --cwd %s --feature <name> --spec <spec-file> --risk \"<summary>\"'.", root, root)
		if recording {
			reason += " A playwright or android driver leaves a video and a screenshot of the real application screen (ffprobe from FFmpeg on PATH validates the video); a page drawn for the test is not the flow. A text log is not evidence. Pick controls from the feature map."
		}
		reason += "\n" + strings.Join(missing, "\n")
	} else if dirty {
		reason = fmt.Sprintf("dev-trust: the trust run recorded uncommitted changes. Commit them, rerun 'dev-trust run --cwd %s --feature %s --changed' on that commit, then 'dev-trust evidence --cwd %s --feature %s --spec <spec-file> --risk \"<summary>\"'. A text log is not evidence.", root, covering[0], root, covering[0])
	} else {
		feature := covering[0]
		var missing []string
		for _, covered := range covering {
			if !evidenceCoversFeature(root, covered, head) {
				if len(missing) == 0 {
					feature = covered
				}
				missing = append(missing, fmt.Sprintf("feature %s has no trust evidence for %s", covered, head))
			}
		}
		reason = fmt.Sprintf("dev-trust: the trust run passed and trust evidence is missing. Do not stop. Run 'dev-trust evidence --cwd %s --feature %s --spec <spec-file> --risk \"<summary>\"'.\n%s", root, feature, strings.Join(missing, "\n"))
	}
	return missingCode, reason
}

// trustCoveringManifestGaps rechecks the manifest of each covering feature's
// latest run and returns the first feature with gaps and those gaps.
func trustCoveringManifestGaps(root string, covering []string) (string, []string) {
	for _, feature := range covering {
		run, runDir, err := latestTrustRun(root, feature)
		if err != nil || runDir == "" {
			continue
		}
		rerun := fmt.Sprintf("'dev-trust run --cwd %s --feature %s --changed'", root, feature)
		if gaps := trustManifestGaps(run, runDir, rerun); len(gaps) > 0 {
			return feature, gaps
		}
	}
	return "", nil
}

// trustUnprovenAffectedSpecs lists, for every spec linked by a feature that
// lists an affected driver, why it is neither proven by a passing named case
// in the covering runs nor justified in the unproven specs file.
func trustUnprovenAffectedSpecs(root string, cfg trust.Config, affected []trust.DriverSpec, covering []string) []string {
	featureMap, found, err := trust.LoadFeatureMap(root, cfg)
	if err != nil || !found {
		return nil
	}
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(trust.UnprovenSpecsRelPath)))
	if err != nil && !os.IsNotExist(err) {
		return []string{fmt.Sprintf("%s could not be read (%v); fix it and rerun 'dev-trust check --cwd %s'.", trust.UnprovenSpecsRelPath, err, root)}
	}
	unproven, err := trust.ParseUnprovenSpecs(content)
	if err != nil {
		return []string{fmt.Sprintf("%v; fix it and rerun 'dev-trust check --cwd %s'.", err, root)}
	}
	var results []trust.DriverResult
	for _, feature := range covering {
		if report, _, err := latestTrustRun(root, feature); err == nil {
			results = append(results, report.Results...)
		}
	}
	names := map[string]bool{}
	for _, spec := range affected {
		names[spec.Name] = true
	}
	var gaps []string
	seen := map[string]bool{}
	for _, f := range featureMap.Features {
		listsAffected := false
		for _, name := range f.Drivers {
			listsAffected = listsAffected || names[name]
		}
		if !listsAffected {
			continue
		}
		for _, ref := range f.Specs {
			file, id, ok := strings.Cut(ref, "#")
			if !ok || seen[ref] {
				continue
			}
			seen[ref] = true
			proof := trust.ProveSpecs(file, []string{id}, featureMap, cfg.Drivers, results, unproven)[0]
			if proof.Covered() {
				continue
			}
			gaps = append(gaps, fmt.Sprintf("spec %s is not proven: no passing test case named %s ran in the covering trust run. Add or name a test case '%s: ...' in a driver the feature map links to it (%s), assert exactly what the spec states, and rerun 'dev-trust run --cwd %s --feature %s --changed', or justify the spec in %s.", ref, id, id, strings.Join(specDrivers(featureMap, ref), ", "), root, covering[0], trust.UnprovenSpecsRelPath))
		}
	}
	return gaps
}

// specDrivers lists the drivers of every feature that links ref.
func specDrivers(m trust.FeatureMap, ref string) []string {
	var drivers []string
	seen := map[string]bool{}
	for _, f := range m.Features {
		links := false
		for _, s := range f.Specs {
			links = links || s == ref
		}
		for _, name := range f.Drivers {
			if links && !seen[name] {
				seen[name] = true
				drivers = append(drivers, name)
			}
		}
	}
	return drivers
}

func trustCoveringFeatures(root, head string, dirty bool, drivers []trust.DriverSpec) []string {
	state, err := trustStateDir(root)
	if err != nil {
		return nil
	}
	features, err := os.ReadDir(filepath.Join(state, "runs"))
	if err != nil {
		return nil
	}
	var covering []string
	for _, feature := range features {
		if !feature.IsDir() {
			continue
		}
		report, _, err := latestTrustRun(root, feature.Name())
		if err != nil || report.Schema == "" {
			continue
		}
		if report.Passed && !report.Interrupted && report.Commit == head && report.Dirty == dirty && deliveryRunCovers(report, drivers) {
			covering = append(covering, feature.Name())
		}
	}
	return covering
}

func trustEvidenceCovers(root string, features []string, commit string) bool {
	for _, feature := range features {
		if !evidenceCoversFeature(root, feature, commit) {
			return false
		}
	}
	return true
}

func evidenceCoversFeature(root, feature, commit string) bool {
	if commit == "" {
		return false
	}
	state, err := trustStateDir(root)
	if err != nil {
		return false
	}
	found := false
	_ = filepath.WalkDir(filepath.Join(state, "evidence", feature), func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || entry.Name() != "evidence.json" {
			return nil
		}
		record, err := readTrustEvidenceRecord(path)
		if err == nil && record.Outcome == trust.OutcomePassed && record.Feature == feature && record.Commit == commit {
			found = true
			return os.ErrExist
		}
		return nil
	})
	return found
}

func deliveryRunCovers(report trustRunReport, drivers []trust.DriverSpec) bool {
	got := map[string]trust.DriverResult{}
	for _, result := range report.Results {
		got[result.Name] = result
	}
	for _, spec := range drivers {
		result, ok := got[spec.Name]
		if !ok || !result.Passed || result.Kind != spec.Kind {
			return false
		}
		if spec.NeedsRecording() && !hasVideoAndScreenshot(result) {
			return false
		}
	}
	return true
}

func screenRecorded(report trustRunReport, screen []trust.DriverSpec) bool {
	got := map[string]trust.DriverResult{}
	for _, result := range report.Results {
		got[result.Name] = result
	}
	for _, spec := range screen {
		result, ok := got[spec.Name]
		if !ok || !result.Passed || !hasVideoAndScreenshot(result) {
			return false
		}
	}
	return true
}

// trustStopHookHold repeats one reason at most trustStopHookMaxRepeats times
// per session, then lets the agent stop and report it.
func trustStopHookHold(stopHookActive, persist bool, statePath, reason string) (string, error) {
	failure := sha256.Sum256([]byte(reason))
	if !persist {
		if stopHookActive {
			return "", nil
		}
		return reason, nil
	}
	state := readTrustStopHookState(statePath)
	sum := hex.EncodeToString(failure[:])
	if state.Failure == sum {
		state.Repeats++
	} else {
		state = trustStopHookState{Failure: sum, Repeats: 1}
	}
	if state.Repeats > trustStopHookMaxRepeats {
		return "", nil
	}
	state.Schema = trustStopHookStateSchema
	if err := writeTrustStopHookState(statePath, state); err != nil {
		return "", err
	}
	return reason, nil
}

func trustStopHookStatePath(sessionID string) (string, bool) {
	if !stopHookSessionIDPattern.MatchString(sessionID) {
		return "", false
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}
	return filepath.Join(home, ".dev-trust", "trust-stop-hook", "v1", sessionID+".json"), true
}

func readTrustStopHookState(path string) trustStopHookState {
	var state trustStopHookState
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &state) != nil || state.Schema != trustStopHookStateSchema {
		return trustStopHookState{}
	}
	return state
}

func writeTrustStopHookState(path string, state trustStopHookState) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("trust stop-hook: %w", err)
	}
	encoded, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if _, err := filemerge.WriteFileAtomic(path, encoded, 0o644); err != nil {
		return fmt.Errorf("trust stop-hook: %w", err)
	}
	return nil
}

// installTrustStopHook adds the trust Stop hook for one runtime, so the agent
// that learns the loop is also held in it. Codex reads both user and trusted
// project hooks, so workspace-scoped installs stay local.
func installTrustStopHook(targetDir string, agent runtime.ID) (agenthooks.Result, error) {
	return agenthooks.InstallTrustStopHook(targetDir, agent)
}
