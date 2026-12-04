package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/lutian/dev-trust/internal/trust"
)

// trustSessionContext is the loop an agent follows in a project with
// dev-trust on; %[1]s is the project root.
const trustSessionContext = `This project has dev-trust enabled (root %[1]s). Do the work inside that loop and do not finish before it is done (trust-loop and trust-feedback-loop skills):
1. 'dev-trust check --cwd %[1]s': fix every line it prints.
2. 'dev-trust run --cwd %[1]s --feature <name> --changed': prove the change. A playwright or android driver leaves a video and a screenshot of the real application screen; a page drawn for the test is not the flow and a text log is not evidence. Pick controls from the feature map; if it is missing, create it from the code (the check fails until it exists).
3. 'dev-trust evidence --cwd %[1]s --feature <name> --spec <spec-file> --risk "<summary>"' for that run, then report the result.
4. A bug you had to fix becomes a skill, recorded with 'dev-trust eval --cwd %[1]s --skill <skill-folder> --task <task-file>' (unevaluated while eval.mode is off; the proof loop runs only with eval.mode: on). Inside Cursor that exam runs cursor-agent.
`

func runTrustSessionHook(args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) != 3 || args[1] != "--agent" || (args[2] != "cursor" && args[2] != "codex") {
		return usageProblem("usage: dev-trust session-hook --agent <codex|cursor>", args, "--agent must be cursor or codex")
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, maxStopHookPayloadBytes))
	if err != nil {
		return fmt.Errorf("trust session-hook: read hook payload: %w; the hook payload must be the runtime's JSON event: reinstall the hooks with 'dev-trust on --cwd <project-root>'", err)
	}
	var payload trustStopHookPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return fmt.Errorf("trust session-hook: decode hook payload: %w; the hook payload must be the runtime's JSON event: reinstall the hooks with 'dev-trust on --cwd <project-root>'", err)
	}
	if payload.HookEventName != "sessionStart" && payload.HookEventName != "SessionStart" {
		return nil
	}
	workspace := payload.Cwd
	if args[2] == "cursor" {
		if len(payload.WorkspaceRoots) == 0 {
			return nil
		}
		workspace = payload.WorkspaceRoots[0]
	}
	if strings.TrimSpace(workspace) == "" {
		return nil
	}
	top, err := gitShowTopLevel(workspace)
	if err != nil {
		return nil
	}
	cfg, found, err := trust.Load(top)
	if err != nil || !found || !cfg.Enabled {
		return nil
	}
	sessionContext := fmt.Sprintf(trustSessionContext, top)
	var output any = map[string]string{"additional_context": sessionContext}
	if args[2] == "codex" {
		context := strings.ReplaceAll(sessionContext, "Inside Cursor that exam runs cursor-agent.", "Inside Codex pass --agent codex to dev-trust eval; the exam runs codex exec.")
		output = map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": "SessionStart", "additionalContext": context}}
	}
	encoded, err := json.Marshal(output)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, string(encoded))
	return err
}
