package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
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
// push, gh pr create and gh pr merge (and the other forms guardedDelivery
// reads) while the project's delivery verdict is not passed, naming the
// reasons and their next commands. A commit or push with --no-verify is
// denied whenever dev-trust is on, because it skips the git hooks that check
// it. A delivery whose git top level cannot be found is denied. Every other
// command is allowed. The answer is Cursor's {"permission":"allow"|"deny",
// "user_message","agent_message"}.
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
	deny := func(message string) error {
		return writeTrustJSON(stdout, map[string]string{"permission": "deny", "user_message": message, "agent_message": message})
	}
	hit, guarded := guardedDelivery(payload.Command, cwd)
	if !guarded {
		return writeTrustJSON(stdout, allow)
	}
	if strings.TrimSpace(cwd) == "" {
		return deny(fmt.Sprintf("dev-trust: %s is blocked: the hook payload names no working directory, so the project's delivery verdict cannot be decided; run it from the project and rerun 'dev-trust verify --cwd <project-root>'", hit.action))
	}
	if hit.dir != "" {
		if !filepath.IsAbs(hit.dir) {
			hit.dir = filepath.Join(cwd, hit.dir)
		}
		cwd = hit.dir
	}
	top, err := gitShowTopLevel(cwd)
	if err != nil {
		return deny(fmt.Sprintf("dev-trust: %s is blocked: the git top level of %s cannot be found, so the delivery verdict cannot be decided; run it inside the project and rerun 'dev-trust verify --cwd <project-root>'", hit.action, cwd))
	}
	root, err := filepath.EvalSymlinks(top)
	if err != nil {
		root = top
	}
	verdict, err := evaluateTrustDelivery(root)
	if err != nil {
		return deny(fmt.Sprintf("dev-trust: %s is blocked: the delivery verdict could not be decided (%v); fix it and rerun 'dev-trust verify --cwd %s'", hit.action, err, root))
	}
	_ = persistTrustDelivery(root, verdict)
	if verdict == nil {
		return writeTrustJSON(stdout, allow)
	}
	if hit.noVerify {
		return deny(fmt.Sprintf("dev-trust: %s is blocked: --no-verify skips the git hooks that check every commit and push in %s; run the command without --no-verify and fix what the hooks report ('dev-trust verify --cwd %s')", hit.action, root, root))
	}
	if verdict.Outcome == trust.OutcomePassed {
		return writeTrustJSON(stdout, allow)
	}
	return deny(fmt.Sprintf("dev-trust: %s is blocked until delivery passes in %s (verdict: %s).\n%s", hit.action, root, verdict.Outcome, trustDeliveryReasonList(root, verdict)))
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

// guardHit is a delivery the guard found in a command line: what it does,
// the directory a git -C names, and whether it skips the git hooks.
type guardHit struct {
	action   string
	dir      string
	noVerify bool
}

// guardMaxDepth bounds the nested command lines (sh -c, eval, aliases,
// here-strings) the guard reads.
const guardMaxDepth = 4

var (
	noVerifyPattern        = regexp.MustCompile(`--no-verify\b`)
	pushOrCommitPattern    = regexp.MustCompile(`\b(push|commit)\b`)
	interpreterDelivery    = regexp.MustCompile(`(?i)\bgit\b[\s\S]*\bpush\b|\bsend-pack\b|\bgh\b[\s\S]*\bpr\b|mergePullRequest|createPullRequest`)
	shellAssignmentPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
)

// guardedDelivery reports whether a shell command line delivers work in any
// of its simple commands: git push (also send-pack, http-push, subtree push
// and git aliases that push), gh pr create|new|merge, and gh api calls that
// merge or open a pull request. It sees through wrappers (nice, timeout,
// env, sudo, xargs...), absolute paths, sh -c, scripts piped or here-string
// fed to a shell, eval, shell aliases, a variable standing for git, and
// interpreter one-liners (python -c, node -e, perl -e, ruby -e) whose code
// mentions git push or gh pr. A commit or push with --no-verify is always a
// hit. cwd is where git aliases are looked up.
func guardedDelivery(line, cwd string) (guardHit, bool) {
	rest, scripts := stripHereDocuments(line)
	if text := strings.Join(append([]string{rest}, scripts...), "\n"); noVerifyPattern.MatchString(text) && pushOrCommitPattern.MatchString(text) {
		action := "git commit --no-verify"
		if hit, ok := guardedDeliveryDepth(line, cwd, 0); ok {
			action = hit.action + " --no-verify"
			return guardHit{action: action, dir: hit.dir, noVerify: true}, true
		}
		return guardHit{action: action, noVerify: true}, true
	}
	return guardedDeliveryDepth(line, cwd, 0)
}

func guardedDeliveryDepth(line, cwd string, depth int) (guardHit, bool) {
	if depth > guardMaxDepth {
		return guardHit{}, false
	}
	line, scripts := stripHereDocuments(line)
	for _, script := range scripts {
		if hit, ok := guardedDeliveryDepth(script, cwd, depth+1); ok {
			return hit, true
		}
	}
	commands := shellSimpleCommands(line)
	aliases := map[string][]string{}
	for i, raw := range commands {
		words, viaXargs := stripCommandPrefix(raw)
		if len(words) == 0 {
			continue
		}
		if words[0] == "alias" {
			for _, def := range words[1:] {
				if name, value, ok := strings.Cut(def, "="); ok {
					aliases[name] = shellWordsOf(value)
				}
			}
			continue
		}
		if expansion, ok := aliases[words[0]]; ok && len(expansion) > 0 {
			words, _ = stripCommandPrefix(append(append([]string(nil), expansion...), words[1:]...))
			if len(words) == 0 {
				continue
			}
		}
		// stdin is what the other simple commands of the line print, as
		// far as the guard can tell: their arguments.
		stdin := func() string {
			var lines []string
			for j, other := range commands {
				if j != i && len(other) > 1 {
					lines = append(lines, strings.ReplaceAll(strings.Join(other[1:], " "), `\n`, "\n"))
				}
			}
			return strings.Join(lines, "\n")
		}
		args := words[1:]
		if viaXargs {
			args = append(append([]string(nil), args...), shellWordsOf(stdin())...)
		}
		program := filepath.Base(words[0])
		switch {
		case strings.HasPrefix(words[0], "$"):
			if dir, ok := gitDelivers(args, cwd, depth); ok {
				return guardHit{action: "git push", dir: dir}, true
			}
			if sub, ok := ghDelivers(args); ok {
				return guardHit{action: "gh " + sub}, true
			}
		case program == "git" && !helpRequested(args):
			if dir, ok := gitDelivers(args, cwd, depth); ok {
				return guardHit{action: "git push", dir: dir}, true
			}
		case program == "gh" && !helpRequested(args):
			if sub, ok := ghDelivers(args); ok {
				return guardHit{action: "gh " + sub}, true
			}
		case program == "sh" || program == "bash" || program == "zsh" || program == "dash" || program == "ksh":
			if script, ok := shellScriptOf(args, stdin); ok {
				if hit, ok := guardedDeliveryDepth(script, cwd, depth+1); ok {
					return hit, true
				}
			}
		case program == "eval":
			if hit, ok := guardedDeliveryDepth(strings.Join(args, " "), cwd, depth+1); ok {
				return hit, true
			}
		case interpreterProgram(program):
			if code, ok := interpreterCode(args); ok && interpreterDelivery.MatchString(code) {
				return guardHit{action: program + " running git push or gh pr"}, true
			}
		}
	}
	return guardHit{}, false
}

// shellScriptOf is the script a shell runs: the -c argument, a here-string,
// or stdin when no script file is named. A named script file is not read.
func shellScriptOf(args []string, stdin func() string) (string, bool) {
	var hereStrings []string
	readsStdin := true
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "<<<" && i+1 < len(args):
			hereStrings = append(hereStrings, args[i+1])
			i++
		case strings.HasPrefix(arg, "<<<"):
			hereStrings = append(hereStrings, strings.TrimPrefix(arg, "<<<"))
		case strings.HasPrefix(arg, "<<"):
		case arg == "-c" || (strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.Contains(arg, "c")):
			if i+1 < len(args) {
				return args[i+1], true
			}
			return "", false
		case arg == "-s" || strings.HasPrefix(arg, "-"):
		case strings.HasPrefix(arg, "<"):
			readsStdin = false
		default:
			readsStdin = false
			i = len(args)
		}
	}
	if len(hereStrings) > 0 {
		return strings.Join(hereStrings, "\n"), true
	}
	if readsStdin {
		return stdin(), true
	}
	return "", false
}

func interpreterProgram(program string) bool {
	for _, name := range []string{"python", "node", "nodejs", "perl", "ruby", "deno", "bun", "php"} {
		if program == name || (strings.HasPrefix(program, name) && strings.Trim(strings.TrimPrefix(program, name), "0123456789.") == "") {
			return true
		}
	}
	return false
}

// interpreterCode is the code of an interpreter one-liner: the argument of
// -c, -e, -E, -r, --eval or --command, also at the end of a cluster such as
// perl -ne.
func interpreterCode(args []string) (string, bool) {
	for i, arg := range args {
		switch arg {
		case "-c", "-e", "-E", "-r", "--eval", "--command", "-p", "--print":
			if i+1 < len(args) {
				return args[i+1], true
			}
		}
		if value, ok := strings.CutPrefix(arg, "--eval="); ok {
			return value, true
		}
		if len(arg) > 2 && arg[0] == '-' && arg[1] != '-' && strings.ContainsAny(arg[len(arg)-1:], "ce") && i+1 < len(args) {
			return args[i+1], true
		}
	}
	return "", false
}

// commandWrappers are programs that run the rest of their words as a
// command, with the options of each that take a value.
var commandWrappers = map[string]map[string]bool{
	"env":     {"-u": true, "--unset": true, "-C": true, "--chdir": true},
	"command": {},
	"exec":    {"-a": true},
	"sudo":    {"-u": true, "-g": true, "-h": true, "-p": true, "-C": true, "-D": true, "-r": true, "-t": true, "-U": true, "-T": true, "--user": true, "--group": true, "--host": true, "--prompt": true, "--chdir": true},
	"nohup":   {},
	"time":    {"-f": true, "-o": true, "--format": true, "--output": true},
	"nice":    {"-n": true, "--adjustment": true},
	"timeout": {"-s": true, "--signal": true, "-k": true, "--kill-after": true},
	"stdbuf":  {"-i": true, "-o": true, "-e": true, "--input": true, "--output": true, "--error": true},
	"xargs":   {"-n": true, "-I": true, "-L": true, "-P": true, "-d": true, "-a": true, "-E": true, "-s": true, "--max-args": true, "--replace": true, "--max-lines": true, "--max-procs": true, "--delimiter": true, "--arg-file": true, "--eof": true, "--max-chars": true, "--process-slot-var": true},
	"ionice":  {"-c": true, "-n": true, "-p": true, "-P": true, "-u": true, "--class": true, "--classdata": true, "--pid": true, "--pgid": true, "--uid": true},
	"chrt":    {"-T": true, "-P": true, "-D": true, "--sched-runtime": true, "--sched-period": true, "--sched-deadline": true},
}

// wrapperPositionals are the words a wrapper takes before the command: the
// duration of timeout and the priority of chrt.
var wrapperPositionals = map[string]int{"timeout": 1, "chrt": 1}

// stripCommandPrefix drops leading variable assignments and the wrappers
// that run the rest of the words as a command, with their options; env -S
// splits its string into words. viaXargs reports that xargs runs the
// command, so its stdin becomes more arguments.
func stripCommandPrefix(words []string) (rest []string, viaXargs bool) {
	for len(words) > 0 {
		if shellAssignmentPattern.MatchString(words[0]) {
			words = words[1:]
			continue
		}
		name := filepath.Base(words[0])
		valued, ok := commandWrappers[name]
		if !ok {
			return words, viaXargs
		}
		viaXargs = viaXargs || name == "xargs"
		words = words[1:]
		positionals := wrapperPositionals[name]
		for len(words) > 0 {
			word := words[0]
			switch {
			case word == "--":
				words = words[1:]
				positionals = 0
			case name == "env" && (word == "-S" || word == "--split-string") && len(words) > 1:
				words = append(shellWordsOf(words[1]), words[2:]...)
				continue
			case name == "env" && shellAssignmentPattern.MatchString(word):
				words = words[1:]
				continue
			case strings.HasPrefix(word, "-") && len(word) > 1:
				words = words[1:]
				if valued[word] && len(words) > 0 {
					words = words[1:]
				}
				continue
			case positionals > 0:
				words = words[1:]
				positionals--
				continue
			}
			break
		}
	}
	return words, viaXargs
}

// gitBuiltins are git commands an alias cannot shadow, so they need no
// alias lookup.
var gitBuiltins = map[string]bool{"status": true, "log": true, "diff": true, "add": true, "commit": true, "fetch": true, "pull": true, "checkout": true, "switch": true, "branch": true, "merge": true, "rebase": true, "show": true, "reset": true, "restore": true, "stash": true, "tag": true, "rev-parse": true, "config": true, "remote": true, "clone": true, "init": true, "worktree": true, "ls-files": true, "grep": true, "blame": true, "cherry-pick": true, "revert": true, "mv": true, "rm": true, "clean": true, "describe": true, "submodule": true, "help": true, "version": true, "rev-list": true, "cat-file": true, "for-each-ref": true, "symbolic-ref": true, "update-index": true, "apply": true, "am": true, "format-patch": true, "shortlog": true, "bisect": true, "notes": true, "reflog": true, "gc": true, "fsck": true, "archive": true, "bundle": true, "sparse-checkout": true, "maintenance": true, "range-diff": true, "whatchanged": true, "ls-remote": true, "ls-tree": true, "show-ref": true, "hash-object": true, "write-tree": true, "read-tree": true, "commit-tree": true, "merge-base": true, "name-rev": true, "var": true}

// gitDelivers reports whether git's arguments push: push, send-pack,
// http-push, subtree push, or an alias (from -c alias.<name>=... or the
// repository's git config) whose definition pushes. It skips git's global
// options and returns the -C directory when one is given.
func gitDelivers(args []string, cwd string, depth int) (string, bool) {
	dir := ""
	inline := map[string]string{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-C" && i+1 < len(args):
			dir = filepath.Join(dir, args[i+1])
			if filepath.IsAbs(args[i+1]) {
				dir = args[i+1]
			}
			i++
		case arg == "-c" && i+1 < len(args):
			if key, value, ok := strings.Cut(args[i+1], "="); ok && strings.HasPrefix(strings.ToLower(key), "alias.") {
				inline[strings.ToLower(strings.TrimPrefix(key, "alias."))] = value
			}
			i++
		case (arg == "--git-dir" || arg == "--work-tree" || arg == "--namespace" || arg == "--config-env" || arg == "--exec-path") && i+1 < len(args):
			i++
		case strings.HasPrefix(arg, "-"):
		default:
			rest := args[i+1:]
			switch arg {
			case "push", "send-pack", "http-push":
				return dir, true
			case "subtree":
				for _, word := range rest {
					if !strings.HasPrefix(word, "-") {
						return dir, word == "push"
					}
				}
				return "", false
			}
			if gitBuiltins[arg] {
				return "", false
			}
			definition, found := inline[strings.ToLower(arg)]
			if !found {
				definition = gitAliasDefinition(cwd, dir, arg)
			}
			if definition == "" {
				return "", false
			}
			line := "git " + definition
			if script, isShell := strings.CutPrefix(strings.TrimSpace(definition), "!"); isShell {
				line = script
			}
			if hit, ok := guardedDeliveryDepth(line+" "+strings.Join(rest, " "), cwd, depth+1); ok {
				return firstNonEmpty(hit.dir, dir), true
			}
			return "", false
		}
	}
	return "", false
}

// gitAliasDefinition is the git alias name's definition in the repository
// at cwd (joined with dir), or "" when there is none.
func gitAliasDefinition(cwd, dir, name string) string {
	where := cwd
	if dir != "" {
		where = dir
		if !filepath.IsAbs(dir) && cwd != "" {
			where = filepath.Join(cwd, dir)
		}
	}
	if strings.TrimSpace(where) == "" {
		return ""
	}
	out, err := exec.Command("git", "-C", where, "config", "--get", "alias."+name).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// ghDelivers reports whether gh's arguments run pr create (or its alias
// new) or pr merge, or a gh api call that merges (merge in the endpoint,
// a mergePullRequest mutation) or opens a pull request (createPullRequest,
// or fields sent to a /pulls endpoint).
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
	if len(words) >= 1 && words[0] == "api" {
		return ghAPIDelivers(args)
	}
	if len(words) == 2 && words[0] == "pr" {
		switch words[1] {
		case "create", "new":
			return "pr create", true
		case "merge":
			return "pr merge", true
		}
	}
	return "", false
}

func ghAPIDelivers(args []string) (string, bool) {
	endpoint, sendsFields, post := "", false, false
	seenAPI := false
	for _, arg := range args {
		lower := strings.ToLower(arg)
		if strings.Contains(lower, "mergepullrequest") {
			return "api merge", true
		}
		if strings.Contains(lower, "createpullrequest") {
			return "api pr create", true
		}
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		lower := strings.ToLower(arg)
		switch {
		case arg == "-X" || arg == "--method":
			if i+1 < len(args) && strings.EqualFold(args[i+1], "POST") {
				post = true
			}
			i++
		case strings.HasPrefix(lower, "--method=") || strings.HasPrefix(lower, "-x"):
			post = post || strings.HasSuffix(lower, "post")
		case arg == "-f" || arg == "-F" || arg == "--field" || arg == "--raw-field" || arg == "--input":
			sendsFields = true
			i++
		case strings.HasPrefix(arg, "-"):
		case !seenAPI && arg == "api":
			seenAPI = true
		case endpoint == "":
			endpoint = lower
		}
	}
	if strings.Contains(endpoint, "merge") {
		return "api merge", true
	}
	if strings.HasSuffix(strings.TrimSuffix(endpoint, "/"), "/pulls") && (post || sendsFields) {
		return "api pr create", true
	}
	return "", false
}

// shellWordsOf splits text into words the way the guard reads a simple
// command, across all its simple commands.
func shellWordsOf(text string) []string {
	var words []string
	for _, command := range shellSimpleCommands(text) {
		words = append(words, command...)
	}
	return words
}

// shellSimpleCommands splits a shell command line into its simple commands
// (separated by ;, &, &&, |, ||, newlines, parentheses, $( and backquotes),
// each as its words with quotes removed; ${...} stays in its word. It is a
// reader for the guard, not a full shell parser.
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
		case r == '$' && i+1 < len(runes) && runes[i+1] == '{':
			inWord = true
			for ; i < len(runes); i++ {
				word.WriteRune(runes[i])
				if runes[i] == '}' {
					break
				}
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

// helpRequested reports whether a git or gh command only asks for its help.
func helpRequested(args []string) bool {
	for _, arg := range args {
		if arg == "--help" || arg == "-h" {
			return true
		}
	}
	return false
}

// hereDocumentStart is a here-document operator (<<WORD, <<-WORD, quoted or
// not), not a here-string (<<<).
var hereDocumentStart = regexp.MustCompile(`(^|[^<])<<(-?)[ \t]*(['"]?)([A-Za-z_][A-Za-z0-9_]*)['"]?`)

// stripHereDocuments removes the bodies of here-documents from a command
// line, so text written to a file (cat > f <<EOF) is not read as commands.
// The body of a here-document fed to a shell (sh, bash, zsh, dash, ksh) is
// a script that shell runs: it is returned to be checked too. A body fed to
// an interpreter (python -, node, ...) is returned when it mentions a
// delivery, as a one-liner would be.
func stripHereDocuments(line string) (string, []string) {
	lines := strings.Split(line, "\n")
	var kept, scripts []string
	for i := 0; i < len(lines); i++ {
		current := lines[i]
		kept = append(kept, current)
		matches := hereDocumentStart.FindAllStringSubmatchIndex(current, -1)
		for _, m := range matches {
			tabs := current[m[4]:m[5]] == "-"
			delimiter := current[m[8]:m[9]]
			var body []string
			for i++; i < len(lines); i++ {
				candidate := lines[i]
				if tabs {
					candidate = strings.TrimLeft(candidate, "\t")
				}
				if candidate == delimiter {
					break
				}
				body = append(body, lines[i])
			}
			commands := shellSimpleCommands(current[:m[1]])
			if len(commands) == 0 {
				continue
			}
			words, _ := stripCommandPrefix(commands[len(commands)-1])
			if len(words) == 0 {
				continue
			}
			text := strings.Join(body, "\n")
			switch program := filepath.Base(words[0]); {
			case program == "sh" || program == "bash" || program == "zsh" || program == "dash" || program == "ksh":
				scripts = append(scripts, text)
			case interpreterProgram(program) && interpreterDelivery.MatchString(text):
				scripts = append(scripts, "git push")
			}
		}
	}
	return strings.Join(kept, "\n"), scripts
}
