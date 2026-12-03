package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/lutian/dev-trust/internal/trust"
)

// trustShellHookPayload is Cursor's beforeShellExecution event: the command
// the agent is about to run, its working directory and the workspace roots.
type trustShellHookPayload struct {
	HookEventName  string   `json:"hook_event_name"`
	Command        string   `json:"command"`
	Cwd            string   `json:"cwd"`
	WorkspaceRoots []string `json:"workspace_roots"`
}

// runTrustShellHook is Cursor's beforeShellExecution guard: it denies git
// push, gh pr create and gh pr merge (also inside chains, pipes, subshells
// and sh -c) while the project's delivery verdict is not passed, naming the
// reasons and their next commands, and allows every other command. The
// answer is Cursor's {"permission":"allow"|"deny","user_message",
// "agent_message"}.
func runTrustShellHook(args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) != 3 || args[1] != "--agent" || args[2] != "cursor" {
		return usageProblem("usage: dev-trust shell-hook --agent cursor", args, "--agent must be cursor")
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, maxStopHookPayloadBytes))
	if err != nil {
		return fmt.Errorf("trust shell-hook: read hook payload: %w; the hook payload must be Cursor's JSON event: reinstall the hooks with 'dev-trust on --cwd <project-root>'", err)
	}
	var payload trustShellHookPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return fmt.Errorf("trust shell-hook: decode hook payload: %w; the hook payload must be Cursor's JSON event: reinstall the hooks with 'dev-trust on --cwd <project-root>'", err)
	}
	cwd := payload.Cwd
	if strings.TrimSpace(cwd) == "" && len(payload.WorkspaceRoots) > 0 {
		cwd = payload.WorkspaceRoots[0]
	}
	allow := map[string]string{"permission": "allow"}
	action, dir, guarded := guardedDeliveryCommand(payload.Command)
	if !guarded || strings.TrimSpace(cwd) == "" {
		return writeTrustJSON(stdout, allow)
	}
	if dir != "" {
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(cwd, dir)
		}
		cwd = dir
	}
	top, err := gitShowTopLevel(cwd)
	if err != nil {
		return writeTrustJSON(stdout, allow)
	}
	root, err := filepath.EvalSymlinks(top)
	if err != nil {
		root = top
	}
	verdict, err := evaluateTrustDelivery(root)
	if err != nil {
		message := fmt.Sprintf("dev-trust: %s is blocked: the delivery verdict could not be decided (%v); fix it and rerun 'dev-trust verify --cwd %s'", action, err, root)
		return writeTrustJSON(stdout, map[string]string{"permission": "deny", "user_message": message, "agent_message": message})
	}
	if verdict == nil || verdict.Outcome == trust.OutcomePassed {
		_ = persistTrustDelivery(root, verdict)
		return writeTrustJSON(stdout, allow)
	}
	_ = persistTrustDelivery(root, verdict)
	message := fmt.Sprintf("dev-trust: %s is blocked until delivery passes in %s (verdict: %s).\n%s", action, root, verdict.Outcome, trustDeliveryReasonList(root, verdict))
	return writeTrustJSON(stdout, map[string]string{"permission": "deny", "user_message": message, "agent_message": message})
}

// trustDeliveryReasonList lists a verdict's reasons with their next commands
// and ends with the verify command that rechecks delivery.
func trustDeliveryReasonList(root string, verdict *trustDeliveryVerdict) string {
	var b strings.Builder
	for _, reason := range verdict.Reasons {
		fmt.Fprintf(&b, "- [%s] %s\n", reason.Code, reason.Message)
		if reason.Next != "" {
			fmt.Fprintf(&b, "  next: %s\n", reason.Next)
		}
	}
	fmt.Fprintf(&b, "Then rerun 'dev-trust verify --cwd %s'.", root)
	return b.String()
}

// guardedDeliveryCommand reports whether a shell command line delivers work
// (git push, gh pr create, gh pr merge) in any of its simple commands, and
// the directory a git -C names.
func guardedDeliveryCommand(line string) (string, string, bool) {
	return guardedDeliveryCommandDepth(line, 0)
}

func guardedDeliveryCommandDepth(line string, depth int) (string, string, bool) {
	if depth > 3 {
		return "", "", false
	}
	for _, words := range shellSimpleCommands(line) {
		words = stripCommandPrefix(words)
		if len(words) == 0 {
			continue
		}
		switch filepath.Base(words[0]) {
		case "git":
			if dir, ok := gitPushes(words[1:]); ok {
				return "git push", dir, true
			}
		case "gh":
			if sub, ok := ghDelivers(words[1:]); ok {
				return "gh pr " + sub, "", true
			}
		case "sh", "bash", "zsh", "dash":
			for i := 1; i+1 < len(words); i++ {
				if words[i] == "-c" || (strings.HasPrefix(words[i], "-") && !strings.HasPrefix(words[i], "--") && strings.HasSuffix(words[i], "c")) {
					if action, dir, ok := guardedDeliveryCommandDepth(words[i+1], depth+1); ok {
						return action, dir, true
					}
					break
				}
			}
		case "eval":
			if action, dir, ok := guardedDeliveryCommandDepth(strings.Join(words[1:], " "), depth+1); ok {
				return action, dir, true
			}
		}
	}
	return "", "", false
}

var shellAssignmentPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// stripCommandPrefix drops leading variable assignments and wrappers that run
// the rest of the words as a command (env, command, sudo, nohup, time, exec).
func stripCommandPrefix(words []string) []string {
	for len(words) > 0 {
		switch {
		case shellAssignmentPattern.MatchString(words[0]):
			words = words[1:]
		case words[0] == "env" || words[0] == "command" || words[0] == "sudo" || words[0] == "nohup" || words[0] == "time" || words[0] == "exec":
			words = words[1:]
			for len(words) > 0 && (strings.HasPrefix(words[0], "-") || shellAssignmentPattern.MatchString(words[0])) {
				words = words[1:]
			}
		default:
			return words
		}
	}
	return words
}

// gitPushes reports whether git's arguments run push, skipping git's global
// options, and returns the -C directory when one is given.
func gitPushes(args []string) (string, bool) {
	dir := ""
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-C" && i+1 < len(args):
			dir = filepath.Join(dir, args[i+1])
			if filepath.IsAbs(args[i+1]) {
				dir = args[i+1]
			}
			i++
		case (arg == "-c" || arg == "--git-dir" || arg == "--work-tree" || arg == "--namespace" || arg == "--config-env") && i+1 < len(args):
			i++
		case strings.HasPrefix(arg, "-"):
		default:
			return dir, arg == "push"
		}
	}
	return "", false
}

// ghDelivers reports whether gh's arguments run pr create (or its alias new)
// or pr merge.
func ghDelivers(args []string) (string, bool) {
	var words []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "-R" || arg == "--repo" {
			i++
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		words = append(words, arg)
		if len(words) == 2 {
			break
		}
	}
	if len(words) == 2 && words[0] == "pr" {
		switch words[1] {
		case "create", "new":
			return "create", true
		case "merge":
			return "merge", true
		}
	}
	return "", false
}

// shellSimpleCommands splits a shell command line into its simple commands
// (separated by ;, &, &&, |, ||, newlines, parentheses, $( and backquotes),
// each as its words with quotes removed. It is a reader for the guard, not a
// full shell parser.
func shellSimpleCommands(line string) [][]string {
	var commands [][]string
	var words []string
	var word strings.Builder
	inWord := false
	flushWord := func() {
		if inWord {
			words = append(words, word.String())
			word.Reset()
			inWord = false
		}
	}
	flushCommand := func() {
		flushWord()
		if len(words) > 0 {
			commands = append(commands, words)
			words = nil
		}
	}
	runes := []rune(line)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case r == '\\' && i+1 < len(runes):
			i++
			word.WriteRune(runes[i])
			inWord = true
		case r == '\'':
			inWord = true
			for i++; i < len(runes) && runes[i] != '\''; i++ {
				word.WriteRune(runes[i])
			}
		case r == '"':
			inWord = true
			for i++; i < len(runes) && runes[i] != '"'; i++ {
				if runes[i] == '\\' && i+1 < len(runes) {
					i++
				}
				word.WriteRune(runes[i])
			}
		case r == '$' && i+1 < len(runes) && runes[i+1] == '(':
			flushCommand()
			i++
		case r == ';' || r == '&' || r == '|' || r == '\n' || r == '(' || r == ')' || r == '`' || r == '{' || r == '}':
			flushCommand()
		case r == ' ' || r == '\t' || r == '\r':
			flushWord()
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	flushCommand()
	return commands
}
