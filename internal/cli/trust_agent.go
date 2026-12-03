package cli

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/lutian/dev-trust/internal/trust"
)

const trustAgentUsage = "usage: dev-trust agent [--cwd <project-root>] [--max-resumes <n>] [--json] -- <agent-command>..."

// trustAgentDefaultResumes is how many times the wrapper resumes a session
// whose delivery is still blocked.
const trustAgentDefaultResumes = 5

// trustStderr receives the wrapper's progress lines and the agent's stderr.
var trustStderr io.Writer = os.Stderr

// trustAgentKind is the agent a wrapped command runs, from its argv[0].
type trustAgentKind string

const (
	agentCursor trustAgentKind = "cursor"
	agentCodex  trustAgentKind = "codex"
	agentClaude trustAgentKind = "claude"
	agentOther  trustAgentKind = ""
)

// agentUsageLimitPattern matches the account usage-limit messages of Claude
// Code, Codex and Cursor. It is consulted only when the agent exits non-zero.
var agentUsageLimitPattern = regexp.MustCompile(`(?i)you['’]?ve hit your [^.\n]*limit|\b(5-hour|weekly|daily|opus|sonnet|session)\b[^.\n]{0,20}\blimit reached|usage limit|quota exceeded|out of (usage|credits)`)

// agentSessionIDPattern is a session id the wrapper passes back to an agent:
// it cannot start with "-", so it is never read as an option.
var agentSessionIDPattern = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z_-]{7,127}$`)

// codexHeaderSessionPattern is the session line of the header codex exec
// prints to stderr before any model output when it does not print JSON.
var codexHeaderSessionPattern = regexp.MustCompile(`^session id:\s*(\S+)$`)

// codexHeaderRule is the line that opens and closes codex exec's header.
const codexHeaderRule = "--------"

// runTrustAgent runs an agent command in the project and, when it exits,
// decides the delivery verdict as verify does. While the verdict is blocked
// by reasons an agent can fix, it resumes the same session with those reasons
// and their next commands, up to --max-resumes times. Exit codes follow the
// verdict: 0 passed, 1 still blocked, 3 paused (also when the agent stops at
// its usage limit), 4 needs your decision.
func runTrustAgent(args []string, stdout io.Writer) error {
	cwd, maxResumes, asJSON := ".", trustAgentDefaultResumes, false
	var command []string
	seen := map[string]bool{}
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			command = args[i+1:]
			break
		}
		if seen[arg] {
			return usageProblem(trustAgentUsage, args, fmt.Sprintf("%s is given twice", arg))
		}
		seen[arg] = true
		switch {
		case arg == "--json":
			asJSON = true
		case arg == "--cwd" && i+1 < len(args) && strings.TrimSpace(args[i+1]) != "" && args[i+1] != "--":
			cwd = args[i+1]
			i++
		case arg == "--max-resumes" && i+1 < len(args):
			n, err := strconv.Atoi(args[i+1])
			if err != nil || n < 0 {
				return usageProblem(trustAgentUsage, args, fmt.Sprintf("--max-resumes %q is not a whole number of 0 or more", args[i+1]))
			}
			maxResumes = n
			i++
		default:
			return usageProblem(trustAgentUsage, args, fmt.Sprintf("unknown or incomplete option %q (put the agent command after --)", arg))
		}
	}
	if len(command) == 0 {
		return usageProblem(trustAgentUsage, args, "the agent command is missing after --")
	}
	root, err := trustProjectRoot(cwd)
	if err != nil {
		return err
	}
	run := newAgentRun(command)
	run.stdout = stdout
	if asJSON {
		// stdout holds only the JSON verdict.
		run.stdout = trustStderr
	}
	interrupted := false
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt)
	defer signal.Stop(signals)
	finish := func(verdict *trustDeliveryVerdict, err error) error {
		if asJSON && verdict != nil {
			if jsonErr := writeTrustJSON(stdout, verdict); jsonErr != nil {
				return jsonErr
			}
		} else if asJSON {
			return writeTrustJSONFailure(stdout, "dev-trust.delivery/v1", err, nil)
		}
		return err
	}
	argv := run.firstArgv()
	for resumes := 0; ; resumes++ {
		exitCode, output, err := run.execute(root, argv)
		select {
		case <-signals:
			interrupted = true
		default:
		}
		if err != nil {
			return finish(nil, fmt.Errorf("dev-trust agent: run %s: %w; check the command and rerun 'dev-trust agent --cwd %s -- %s'", command[0], err, root, shellWords(command)))
		}
		if interrupted {
			return finish(nil, fmt.Errorf("dev-trust agent: interrupted; the session was not resumed; rerun 'dev-trust verify --cwd %s' to see the verdict", root))
		}
		if exitCode != 0 && agentUsageLimitPattern.Match(output) {
			paused := withOutcome(trust.OutcomePaused, fmt.Errorf("dev-trust agent: the agent stopped at its usage limit (exit %d); nothing is approved while it is paused; rerun after it resets", exitCode))
			if !asJSON {
				_, _ = fmt.Fprintln(stdout, "dev-trust agent: paused by the agent's usage limit")
			}
			return finish(nil, paused)
		}
		verdict, err := evaluateTrustDelivery(root)
		if err != nil {
			return finish(nil, err)
		}
		if err := persistTrustDelivery(root, verdict); err != nil {
			return finish(nil, err)
		}
		if verdict == nil {
			if !asJSON {
				_, _ = fmt.Fprintln(stdout, "dev-trust agent: skipped (trust layer disabled)")
			}
			return finish(&trustDeliveryVerdict{Schema: "dev-trust.delivery/v1", Root: root, Status: trust.OutcomeSkipped, Outcome: trust.OutcomeSkipped, Reasons: []trustDeliveryReason{}}, nil)
		}
		switch verdict.Outcome {
		case trust.OutcomePassed:
			if !asJSON {
				_, _ = fmt.Fprintf(stdout, "dev-trust agent: passed (%s) after %d resumes\n", shortCommit(verdict.Commit), resumes)
			}
			return finish(verdict, nil)
		case trust.OutcomePaused:
			if !asJSON {
				_, _ = fmt.Fprintf(stdout, "dev-trust agent: paused\n%s\n", trustDeliveryReasonList(root, verdict))
			}
			return finish(verdict, withOutcome(trust.OutcomePaused, fmt.Errorf("dev-trust agent: delivery paused by the usage limit; rerun 'dev-trust verify --cwd %s' after it resets", root)))
		case trust.OutcomeNeedsDecision:
			if !asJSON {
				_, _ = fmt.Fprintf(stdout, "dev-trust agent: needs your decision\n%s\n", trustDeliveryReasonList(root, verdict))
			}
			return finish(verdict, withOutcome(trust.OutcomeNeedsDecision, fmt.Errorf("dev-trust agent: delivery needs your decision on each reason above; then rerun 'dev-trust verify --cwd %s'", root)))
		}
		quiet, err := trustQuietApplies(root, verdict)
		if err != nil {
			return finish(nil, err)
		}
		if quiet {
			if !asJSON {
				_, _ = fmt.Fprintln(stdout, "dev-trust agent: nothing changed outside .dev-trust/ since dev-trust was installed; delivery is checked from the first change")
			}
			return finish(verdict, nil)
		}
		if resumes >= maxResumes || !trustVerdictActionable(verdict) || !run.canResume() {
			if !asJSON {
				_, _ = fmt.Fprintf(stdout, "dev-trust agent: still blocked after %d resumes\n%s\n", resumes, trustDeliveryReasonList(root, verdict))
			}
			return finish(verdict, withOutcome(trust.OutcomeBlocked, fmt.Errorf("dev-trust agent: delivery blocked; fix each reason above and rerun 'dev-trust verify --cwd %s'", root)))
		}
		if run.unsafeSession != "" {
			if !asJSON {
				_, _ = fmt.Fprintf(stdout, "dev-trust agent: not resumed: unsafe session id\n%s\n", trustDeliveryReasonList(root, verdict))
			}
			return finish(verdict, withOutcome(trust.OutcomeBlocked, fmt.Errorf("dev-trust agent: the agent reported session id %q, which is not a safe session id (a letter or digit, then 7 or more letters, digits, _ or -), so the session was not resumed; fix each reason above in that session and rerun 'dev-trust verify --cwd %s'", run.unsafeSession, root)))
		}
		message := fmt.Sprintf("dev-trust: delivery is still blocked in %s. Fix each reason below the way its next command says, prove the change, and finish only when 'dev-trust verify --cwd %s' passes. Do not weaken .dev-trust/ or edit run artifacts.\n%s", root, root, trustDeliveryReasonList(root, verdict))
		argv = run.resumeArgv(message)
		session := run.session
		if session == "" {
			session = "the latest session"
		}
		_, _ = fmt.Fprintf(trustStderr, "dev-trust agent: delivery blocked (%d reasons); resuming %s (%d/%d)\n", len(verdict.Reasons), session, resumes+1, maxResumes)
	}
}

// trustVerdictActionable reports whether an agent can fix at least one
// reason of a blocked verdict.
func trustVerdictActionable(verdict *trustDeliveryVerdict) bool {
	for _, reason := range verdict.Reasons {
		if reason.Actionable {
			return true
		}
	}
	return false
}

// agentRun is one wrapped agent command and the session it runs.
type agentRun struct {
	kind    trustAgentKind
	command []string
	// session is the id the agent's CLI reported (or dev-trust or the user
	// chose); empty means resume the latest session.
	session string
	// unsafeSession is an id the CLI reported that is not a safe session id;
	// the wrapper then stops instead of resuming.
	unsafeSession string
	// fixedSession keeps session whatever the agent prints (claude, whose id
	// dev-trust or the user chose).
	fixedSession bool
	// jsonEvents is set when the agent's stdout is its CLI's JSON events, the
	// only place a session id is read from (codex's header aside).
	jsonEvents bool
	// render turns the stream-json dev-trust added into the agent's text.
	render bool
	// stdout receives the agent's output.
	stdout io.Writer
}

func newAgentRun(command []string) *agentRun {
	run := &agentRun{command: command}
	switch filepath.Base(command[0]) {
	case "cursor-agent", "agent":
		run.kind = agentCursor
	case "codex":
		run.kind = agentCodex
	case "claude":
		run.kind = agentClaude
	}
	return run
}

func (r *agentRun) canResume() bool { return r.kind != agentOther }

// firstArgv is the command as the user gave it, plus what lets the wrapper
// learn the session id: stream-json for a headless cursor-agent that prints
// text (rendered back to text), and a chosen --session-id for claude.
func (r *agentRun) firstArgv() []string {
	argv := append([]string(nil), r.command...)
	switch r.kind {
	case agentCursor:
		if id := flagValue(argv, "--resume"); id != "" {
			r.setSession(id)
		}
		if hasFlag(argv, "-p", "--print") && flagValue(argv, "--output-format") == "" {
			argv = append(argv, "--output-format", "stream-json")
			r.render = true
		}
		format := flagValue(argv, "--output-format")
		r.jsonEvents = format == "json" || format == "stream-json"
	case agentClaude:
		r.fixedSession = true
		if id := firstNonEmpty(flagValue(argv, "--session-id"), flagValue(argv, "--resume"), flagValue(argv, "-r")); id != "" {
			r.setSession(id)
		} else if !hasFlag(argv, "-c", "--continue") {
			r.session = newUUID()
			argv = append(argv, "--session-id", r.session)
		}
	case agentCodex:
		if execAt := argIndex(argv, "exec"); execAt >= 0 {
			r.jsonEvents = hasFlag(argv[execAt+1:], "--json", "--experimental-json")
		}
	}
	return argv
}

// setSession keeps id as the session to resume when it is a safe session
// id, and records it as unsafe otherwise.
func (r *agentRun) setSession(id string) {
	if agentSessionIDPattern.MatchString(id) {
		r.session, r.unsafeSession = id, ""
		return
	}
	r.unsafeSession = id
}

// resumeArgv is the command that resumes the session with message:
// cursor-agent --resume <chatId> -p <message>; codex exec resume <id>
// <message> (or --last); claude --resume <id> -p <message>.
func (r *agentRun) resumeArgv(message string) []string {
	switch r.kind {
	case agentCodex:
		return codexResumeArgv(r.command, r.session, message)
	case agentCursor, agentClaude:
		valueFlags := cursorValueFlags
		if r.kind == agentClaude {
			valueFlags = claudeValueFlags
		}
		args, _ := dropPrompt(r.command[1:], valueFlags)
		args = dropFlags(args, map[string]bool{"--resume": true, "-r": true, "--session-id": true}, map[string]bool{"--continue": true, "-c": true})
		if r.kind == agentCursor {
			args = dropFlags(args, map[string]bool{"--worktree": true, "-w": true}, nil)
		}
		argv := []string{r.command[0]}
		if r.session != "" {
			argv = append(argv, "--resume", r.session)
		} else {
			argv = append(argv, "--continue")
		}
		argv = append(argv, args...)
		if !hasFlag(argv, "-p", "--print") {
			argv = append(argv, "-p")
		}
		if r.render && flagValue(argv, "--output-format") == "" {
			argv = append(argv, "--output-format", "stream-json")
		}
		return append(argv, "--", message)
	}
	return nil
}

var cursorValueFlags = map[string]bool{"--api-key": true, "-H": true, "--header": true, "-e": true, "--endpoint": true, "--output-format": true, "--mode": true, "--model": true, "--sandbox": true, "--workspace": true, "--add-dir": true, "--plugin-dir": true, "--worktree-base": true, "--resume": true}

var claudeValueFlags = map[string]bool{"--output-format": true, "--input-format": true, "--model": true, "--fallback-model": true, "--permission-mode": true, "--allowedTools": true, "--allowed-tools": true, "--disallowedTools": true, "--disallowed-tools": true, "--tools": true, "--mcp-config": true, "--append-system-prompt": true, "--system-prompt": true, "--settings": true, "--add-dir": true, "--agents": true, "--agent": true, "--session-id": true, "--max-turns": true, "--max-budget-usd": true, "--plugin-dir": true, "--setting-sources": true, "--json-schema": true, "--betas": true, "--resume": true, "-r": true, "--name": true, "-n": true, "--effort": true}

var codexValueFlags = map[string]bool{"-c": true, "--config": true, "--enable": true, "--disable": true, "--remote": true, "--remote-auth-token-env": true, "-i": true, "--image": true, "-m": true, "--model": true, "--local-provider": true, "-p": true, "--profile": true, "-s": true, "--sandbox": true, "-C": true, "--cd": true, "--add-dir": true, "--thread-source": true, "--cyber-access-program": true, "--output-schema": true, "--color": true, "-o": true, "--output-last-message": true, "-a": true, "--ask-for-approval": true}

// codexResumeFlags are the codex exec options codex exec resume also takes.
var codexResumeFlags = map[string]bool{"-c": true, "--config": true, "--enable": true, "--disable": true, "--remote": true, "--remote-auth-token-env": true, "--strict-config": true, "-i": true, "--image": true, "-m": true, "--model": true, "--dangerously-bypass-approvals-and-sandbox": true, "--dangerously-bypass-hook-trust": true, "--thread-source": true, "--cyber-access-program": true, "--skip-git-repo-check": true, "--trust": true, "--ephemeral": true, "--ignore-user-config": true, "--ignore-rules": true, "--output-schema": true, "--json": true, "-o": true, "--output-last-message": true}

// codexResumeArgv keeps codex's options before exec, carries the exec options
// resume takes, turns --sandbox into its config key, moves -C, --add-dir,
// --profile and the local-provider options before exec (codex's own
// options), and drops the rest with a note on stderr.
func codexResumeArgv(command []string, session, message string) []string {
	execAt := argIndex(command, "exec")
	if execAt < 0 {
		execAt = len(command)
	}
	global := append([]string(nil), command[1:execAt]...)
	var execArgs []string
	if execAt < len(command) {
		execArgs, _ = dropPrompt(command[execAt+1:], codexValueFlags)
	}
	var carried []string
	for i := 0; i < len(execArgs); i++ {
		flag := []string{execArgs[i]}
		name, value, inline := strings.Cut(execArgs[i], "=")
		if codexValueFlags[name] && !inline && i+1 < len(execArgs) {
			value = execArgs[i+1]
			flag = append(flag, value)
			i++
		}
		switch {
		case codexResumeFlags[name]:
			carried = append(carried, flag...)
		case name == "-s" || name == "--sandbox":
			carried = append(carried, "-c", "sandbox_mode="+strconv.Quote(value))
		case name == "-C" || name == "--cd" || name == "--add-dir" || name == "-p" || name == "--profile" || name == "--oss" || name == "--local-provider" || name == "--approve-for-me" || name == "-a" || name == "--ask-for-approval":
			global = append(global, flag...)
		default:
			_, _ = fmt.Fprintf(trustStderr, "dev-trust agent: codex exec resume does not take %s; resuming without it\n", name)
		}
	}
	argv := append([]string{command[0]}, global...)
	argv = append(argv, "exec", "resume")
	argv = append(argv, carried...)
	if session != "" {
		argv = append(argv, session)
	} else {
		argv = append(argv, "--last")
	}
	return append(argv, "--", message)
}

// dropPrompt removes the prompt from args: the word after --, else the word
// right after -p/--print when it is not an option, else the last word that is
// neither an option nor an option's value.
func dropPrompt(args []string, valueFlags map[string]bool) ([]string, string) {
	prompt, dashes := -1, -1
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			dashes = i
			if i+1 < len(args) {
				prompt = i + 1
			}
			i = len(args)
		case (arg == "-p" || arg == "--print") && !valueFlags[arg] && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-"):
			prompt = i + 1
			i = len(args)
		case strings.HasPrefix(arg, "-"):
			if valueFlags[arg] && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
			}
		default:
			prompt = i
		}
	}
	if prompt < 0 {
		return append([]string(nil), args...), ""
	}
	var out []string
	for i, arg := range args {
		if i != prompt && i != dashes {
			out = append(out, arg)
		}
	}
	return out, args[prompt]
}

// dropFlags removes the options in valued (with their value when one follows)
// and the switches in bare.
func dropFlags(args []string, valued, bare map[string]bool) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		name, _, inline := strings.Cut(args[i], "=")
		switch {
		case valued[name]:
			if !inline && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
			}
		case bare[args[i]]:
		default:
			out = append(out, args[i])
		}
	}
	return out
}

func hasFlag(args []string, names ...string) bool {
	for _, arg := range args {
		for _, name := range names {
			if arg == name || strings.HasPrefix(arg, name+"=") {
				return true
			}
		}
	}
	return false
}

// flagValue is the value of the option name (--name value or --name=value).
func flagValue(args []string, name string) string {
	for i, arg := range args {
		if arg == name && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
			return args[i+1]
		}
		if value, ok := strings.CutPrefix(arg, name+"="); ok {
			return value
		}
	}
	return ""
}

func argIndex(values []string, want string) int {
	for i, value := range values {
		if value == want {
			return i
		}
	}
	return -1
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// execute runs argv in root with stdin, stdout and stderr passed through. It
// returns the exit code and the tail of the output, and records the session
// id the agent printed.
func (r *agentRun) execute(root string, argv []string) (int, []byte, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = root
	cmd.Stdin = trustStdin
	tail := &tailBuffer{limit: 64 << 10}
	sessions := &sessionSink{kind: r.kind, json: r.jsonEvents}
	out := r.stdout
	if r.render {
		out = &streamJSONRenderer{w: out}
	}
	stdoutLines := &lineSplitter{line: sessions.stdoutLine}
	stderrLines := &lineSplitter{line: sessions.stderrLine}
	cmd.Stdout = io.MultiWriter(out, tail, stdoutLines)
	cmd.Stderr = io.MultiWriter(trustStderr, tail, stderrLines)
	err := cmd.Run()
	stdoutLines.flush()
	stderrLines.flush()
	if !r.fixedSession && sessions.found {
		r.setSession(sessions.id)
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), tail.Bytes(), nil
	}
	if err != nil {
		return 0, nil, err
	}
	return 0, tail.Bytes(), nil
}

// tailBuffer keeps the last limit bytes written.
type tailBuffer struct {
	mu    sync.Mutex
	buf   []byte
	limit int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.limit {
		t.buf = t.buf[len(t.buf)-t.limit:]
	}
	return len(p), nil
}

func (t *tailBuffer) Bytes() []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]byte(nil), t.buf...)
}

// sessionSink finds the session id in the agent CLI's own output, never in
// the model's text: the first init or result event of cursor-agent's JSON
// (session_id), the first thread.started event of codex exec --json
// (thread_id), or the "session id:" line of the header codex exec prints to
// stderr before any model output. Claude is never read: dev-trust keeps the
// id it chose. The first id found wins, safe or not; the caller validates it.
type sessionSink struct {
	mu    sync.Mutex
	kind  trustAgentKind
	json  bool
	found bool
	id    string
	// header is codex's stderr header state: 0 before its opening rule, 1
	// inside it, 2 after it or once stderr printed anything else first.
	// stdout is a separate pipe, so its order against stderr is not known.
	header int
}

func (s *sessionSink) take(id string) {
	s.found, s.id = true, id
}

func (s *sessionSink) stdoutLine(line []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return
	}
	if s.found || !s.json || line[0] != '{' {
		return
	}
	var event struct {
		Type      string `json:"type"`
		Subtype   string `json:"subtype"`
		SessionID string `json:"session_id"`
		ThreadID  string `json:"thread_id"`
	}
	if json.Unmarshal(line, &event) != nil {
		return
	}
	switch s.kind {
	case agentCursor:
		if (event.Type == "system" && event.Subtype == "init") || event.Type == "result" {
			if event.SessionID != "" {
				s.take(event.SessionID)
			}
		}
	case agentCodex:
		if event.Type == "thread.started" && event.ThreadID != "" {
			s.take(event.ThreadID)
		}
	}
}

func (s *sessionSink) stderrLine(line []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	text := strings.TrimSpace(string(line))
	if s.kind != agentCodex || s.json || s.found || s.header == 2 || text == "" {
		return
	}
	switch {
	case s.header == 0 && text == codexHeaderRule:
		s.header = 1
	case s.header == 0 && strings.HasPrefix(text, "OpenAI Codex"):
	case s.header == 1 && text == codexHeaderRule:
		s.header = 2
	case s.header == 1:
		if m := codexHeaderSessionPattern.FindStringSubmatch(text); m != nil {
			s.take(m[1])
		}
	default:
		s.header = 2
	}
}

// lineSplitter calls line with each complete line written to it.
type lineSplitter struct {
	mu      sync.Mutex
	pending []byte
	line    func([]byte)
}

func (l *lineSplitter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pending = append(l.pending, p...)
	for {
		i := bytes.IndexByte(l.pending, '\n')
		if i < 0 {
			break
		}
		l.line(l.pending[:i])
		l.pending = l.pending[i+1:]
	}
	if len(l.pending) > 1<<20 {
		l.pending = nil
	}
	return len(p), nil
}

func (l *lineSplitter) flush() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.pending) > 0 {
		l.line(l.pending)
	}
	l.pending = nil
}

// streamJSONRenderer prints the text of cursor-agent's stream-json assistant
// events, so a run dev-trust switched to stream-json still reads as text.
// Lines that are not JSON pass through.
type streamJSONRenderer struct {
	w       io.Writer
	pending []byte
}

func (r *streamJSONRenderer) Write(p []byte) (int, error) {
	r.pending = append(r.pending, p...)
	for {
		i := bytes.IndexByte(r.pending, '\n')
		if i < 0 {
			break
		}
		line := r.pending[:i]
		r.pending = r.pending[i+1:]
		if err := r.render(line); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

func (r *streamJSONRenderer) render(line []byte) error {
	var event struct {
		Type    string `json:"type"`
		Message struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &event) != nil {
		_, err := r.w.Write(append(append([]byte(nil), line...), '\n'))
		return err
	}
	if event.Type != "assistant" {
		return nil
	}
	for _, part := range event.Message.Content {
		if part.Type == "text" && part.Text != "" {
			if _, err := fmt.Fprintln(r.w, part.Text); err != nil {
				return err
			}
		}
	}
	return nil
}
