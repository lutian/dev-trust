package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/lutian/dev-trust/internal/trust"
)

const cursorSessionContext = `This project has dev-trust enabled. Do the work inside that loop and do not finish before it is done:
1. Run dev-trust check and fix every line it prints.
2. Prove the change with dev-trust run. Follow the trust-loop and trust-feedback-loop skills.
3. A playwright or android driver leaves a video and a screenshot of the real application screen. A page drawn for the test is not the flow. A text log is not evidence. Read the feature map before choosing a control. If it is missing, create it from the code. trust check fails until it exists.
4. Run dev-trust evidence for that run, then report the result.
5. A bug you had to fix becomes a skill, proven with dev-trust eval. Inside Cursor that exam runs cursor-agent.
`

func runTrustSessionHook(args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) != 3 || args[1] != "--agent" || (args[2] != "cursor" && args[2] != "codex") {
		return fmt.Errorf("trust session-hook: --agent must be cursor or codex")
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, maxStopHookPayloadBytes))
	if err != nil {
		return fmt.Errorf("trust session-hook: read hook payload: %w", err)
	}
	var payload trustStopHookPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return fmt.Errorf("trust session-hook: decode hook payload: %w", err)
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
	var output any = map[string]string{"additional_context": cursorSessionContext}
	if args[2] == "codex" {
		context := strings.ReplaceAll(cursorSessionContext, "Inside Cursor that exam runs cursor-agent.", "Inside Codex pass --agent codex to dev-trust eval; the exam runs codex exec.")
		output = map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": "SessionStart", "additionalContext": context}}
	}
	encoded, err := json.Marshal(output)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, string(encoded))
	return err
}
