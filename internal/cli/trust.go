package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/lutian/dev-trust/internal/trust"
	"github.com/lutian/dev-trust/skills"
)

const trustHelp = `dev-trust — Opt-in agent trust layer for a project

USAGE
  dev-trust <on|off> --cwd <project-root>
  dev-trust init --cwd <project-root>
  dev-trust status --cwd <project-root>
  dev-trust check --cwd <project-root> [--base-ref <ref>]
                 [--approved-by <login>] [--json]
  dev-trust baseline --cwd <project-root> --tighten
  dev-trust hooks <install|uninstall> --cwd <project-root>
  dev-trust pre-push --cwd <project-root> [--remote <name>]
  dev-trust env up --cwd <project-root> --feature <name> [--json]
  dev-trust env down --cwd <project-root> --feature <name>
  dev-trust run --cwd <project-root> --feature <name> [--changed]
               [--fresh] [--base-ref <ref>] [--json]
  dev-trust qa [--cwd <project-root>] <task-text|--feature <name>|--all|--list>
  dev-trust kit list [--cwd <project-root>] [--json]
  dev-trust kit show <stack>
  dev-trust kit save <stack> --cwd <project-root> --driver <name>
                     --detect <file>... --file <glob>...
                     [--requires <program>]... [--setup <command>]... [--force]
  dev-trust kit apply <stack> --cwd <project-root>
  dev-trust evidence --cwd <project-root> --feature <name> --spec <spec-file>
                    [--risk <summary>] [--base-ref <ref>] [--json]
  dev-trust verify --cwd <project-root> [--json]
  dev-trust agent [--cwd <project-root>] [--max-resumes <n>] [--json]
                  -- <agent-command>...
  dev-trust gate --cwd <project-root> --feature <name> [--base-ref <ref>]
                [--approved-by <login>]
  dev-trust pr --cwd <project-root> --feature <name> --spec <spec-file>
              --risk <summary> [--base <branch>] [--title <title>]
              [--base-ref <ref>] [--json]
  dev-trust council pr <github-pr-url> [--spec FILE] [--comment]
  dev-trust council run --cwd <project-root> --spec <file> [--feature <name>]
                    [--base-ref <ref>]
  dev-trust council on --cwd <project-root>
  dev-trust council <off|status> --cwd <project-root>
  dev-trust prune --cwd <project-root> --feature <name> [--base <branch>]
  dev-trust eval --cwd <project-root> --skill <skill-folder> --task <task-file>
                [--iterations 1-3] [--agent claude-code|cursor|codex] [--full] [--json]
  dev-trust eval --cwd <project-root> <--resume|--list> [--json]
  dev-trust ci init --cwd <project-root> [--dev-trust-repo <https-url>]
                   [--dev-trust-ref <branch-or-tag>] [--force]
  dev-trust stop-hook --agent <claude-code|codex|cursor>
  dev-trust session-hook --agent <codex|cursor>
  dev-trust shell-hook --agent cursor

COMMANDS
  on        Switch dev-trust on in a project: create .dev-trust/trust.yaml
            when missing (as init does) or set enabled: true, install the
            git hooks, and install the agent stop hook and skills for each
            runtime this user has (Claude Code, Codex, Cursor): its config
            folder exists, or its command (claude, codex, cursor-agent) is
            on PATH and on creates the folder; warns when
            dev-trust is not on PATH, since those hooks run it (install it
            with go install github.com/lutian/dev-trust/cmd/dev-trust@latest).
            For Codex it prints how to trust the hooks (approve them when
            codex asks; on never writes trust) and the config line that
            makes .git writable in the workspace-write sandbox:
            sandbox_workspace_write.writable_roots = ["<root>/.git"].
            For Cursor it notes that cursor-agent -p skips the stop hook and
            recommends dev-trust agent -- cursor-agent -p "<task>" for
            headless runs; with Cursor present, hooks install (and so on)
            also adds the Cursor shell guard to the project's
            .cursor/hooks.json (listed in .git/info/exclude when dev-trust
            creates the file)
  off       Switch it off: set enabled: false and remove the git hooks and the
            Cursor shell guard; the config, evidence and user-level agent
            hooks and skills stay, and do nothing in a project that is off
  init      Create .dev-trust/trust.yaml and record existing violations in
            .dev-trust/guardrails-baseline.txt; mode is legacy when the
            project already has application code, else new
  status    Report whether the trust layer is enabled and its mode
  check     Run the guardrails over tracked and unignored files; exits non-zero
            on violations beyond the baseline, baseline growth, weakened
            guardrails, a stale feature map, or an existing E2E test edited or
            deleted without a new entry in .dev-trust/test-changes.yaml,
            relative to the base revision, or a recorded stub response its
            OpenAPI contract does not allow. With --approved-by, only these
            are reported once as accepted with that reviewer's login instead
            of failing: a disabled or no longer enabled rule, a removed or
            changed custom rule or comment syntax, a loosened new-project
            profile, a loosened architecture, baseline growth and a new
            unproven-specs entry. An approval never accepts a secret_allow
            addition (secrets stay checked against the base's globs), a
            driver, environment, dependency, feature map, feature root, mode,
            e2e_tests or skill_evals change, enabled: false or a removed
            configuration: those fail saying so, fixed by restoring the
            setting from the base; every other violation still fails.
            Without --base-ref and outside CI (pre-commit, pre-push, the
            stop hook, evidence), a weakening --approved-by can accept whose file is
            committed unchanged is a notice (awaiting_approval) instead: the
            pull request check decides it. A copy of an earlier version of a
            skill dev-trust ships is a skill-outdated notice
  council   Defensive review: pr <github-pr-url> needs no clone or --cwd;
            uses the current eval provider (Cursor, then Codex, else Claude Code)
            and its built-in model trio: four specialists plus a judge, even
            without criteria. --spec overrides description criteria. needs_review
            means insufficient evidence; blocked means confirmed blockers. Both
            exit 1, never approval. Reports disclose coverage and limitations;
            Council does not run tests or invent results/scores. --comment posts
            one informational report to the same PR, including non-approval;
            without it no comment is posted. Local run and on/off gates remain
            separate. See README for evidence limits and provider/data policy.
  baseline  With --tighten, lower the baseline to the violations that remain
  hooks     Install or remove the trust block in the git pre-commit and
            pre-push hooks (honors core.hooksPath; runs before existing shell
            hooks; refuses non-shell, non-executable, or symlinked hooks), and
            the Cursor shell guard (installed only when Cursor is present;
            uninstall always removes it)
  pre-push  Read git pre-push refs on stdin and check the committed files of
            the checked-out branch against the newest commit the remote
            already has; refuses while tracked files have uncommitted changes
  env       Start or remove the feature's isolated Docker Compose project
            (environment.compose plus environment.dependencies: pinned real
            services such as databases, or HTTP stubs from an OpenAPI
            contract or recordings; each port variable gets a free host
            port; state lives under the git directory)
  run       Run every configured driver against the feature environment and
            store logs and report.json under the git directory; report.json also
            records the SHA-256 of the config, feature map, flow files and
            every artifact (the run manifest)
  qa        List or run feature-map flows fresh; QA reports are separate
            from delivery evidence. With no --cwd, use the current directory
  kit       Reuse a test base across projects: save copies a working driver
            and its test files into the per-developer kit store
            ($DEV_TRUST_KITS, else $XDG_DATA_HOME or ~/.local/share
            under dev-trust/kits); list shows the kits and which fit
            the project; apply copies a kit's files without replacing any
            the project has and prints the driver entry to add
  ci        Write .github/workflows/dev-trust.yml: on every pull request it
            builds dev-trust from --dev-trust-repo at --dev-trust-ref (default
            https://github.com/lutian/dev-trust at main), sets up what the drivers need, checks the
            guardrails against the base, runs the drivers in the feature
            environment ci, checks the delivery with gate, and uploads the
            evidence as an artifact. It runs as pull_request_target, so the
            steps come from the base branch's copy of the workflow and a pull
            request cannot change them; the guardrails are checked before any
            PR code runs; read-only token, no stored credentials, forks fail.
            PR code shares the runner afterwards, so review what it changes.
            Before the guardrails it asks GitHub for the pull request's
            reviews (pull-requests: read) and passes a non-author, non-bot
            owner, member or collaborator of the repository whose latest
            review approves the head commit as --approved-by to check and
            gate. dev-trust never exempts by itself: the other path is the
            ruleset's bypass list, whose merges GitHub records
  evidence  Build the PR evidence package from the latest run of --feature:
            a checklist of every S# in --spec (proven by a passing driver the
            feature map links to it, or justified in
            .dev-trust/unproven-specs.yaml), the driver results, videos and
            screenshots of drivers with screens (including command drivers with
            ui: true and artifact globs), a clean trust check, and the
            --risk summary, plus the run manifest; an artifact that changed
            or vanished after the run, or a run without a manifest, blocks. Videos must decode with ffprobe (FFmpeg on PATH);
            screenshots must decode as images. Missing ffprobe blocks proof. Lists every missing part and writes nothing until
            all are there; then writes EVIDENCE.md and evidence.json (the
            record the delivery decision reads) under the git directory
  gate      The delivery gate CI runs after the drivers: the latest run of
            --feature passed on this commit, still holds the artifacts its
            manifest recorded, covers every driver the change affects
            (against --base-ref), and proves each spec those
            drivers' features link by a passing case named with its S#, or
            a justification in .dev-trust/unproven-specs.yaml; with
            --approved-by, each spec justified by an entry the base does not
            have is reported as accepted with that reviewer's login
  verify    The delivery verdict on demand, for runtimes without a stop
            hook: the same decision the stop hook makes (check, a passing
            run of the change whose artifacts still match its manifest,
            lessons, proven specs, and an evidence.json for this commit),
            persisted to delivery.json; never holds the agent. A changed or
            deleted run artifact blocks with reason proof-changed and the
            rerun command as next. --json prints the dev-trust.delivery/v1
            verdict
  agent     Run an agent command in the project (stdin, stdout and stderr
            pass through; --cwd defaults to the current folder), then decide
            the delivery verdict as verify does. While it is blocked by
            reasons an agent can fix, resume the same session with the
            reasons and their next commands, up to --max-resumes times
            (default 5): cursor-agent --resume <chatId> -p -- <message>;
            codex exec resume <session-id> -- <message> (--last when no id
            was seen); claude --resume <session-id> -p -- <message>. The
            session id comes only from the agent CLI's own output: the first
            init or result event of cursor-agent's json or stream-json
            (session_id), the first thread.started event of codex exec --json
            (thread_id), or the "session id:" line of the header codex exec
            prints before any model output; for claude it is always the
            --session-id dev-trust passes (or the one you gave). An id that is
            not a letter or digit followed by 7 or more letters, digits, _ or
            - is never passed on: the wrapper stops with exit 1 naming it.
            For cursor-agent -p without --output-format, dev-trust adds
            stream-json and prints its text. Other commands run once and are
            not resumed. Exits 0 passed, 1 still blocked (the last reasons are
            printed), 3 paused (also when the agent stops at its usage limit),
            4 needs your decision. --json prints only the final
            dev-trust.delivery/v1 verdict on stdout; the agent's own output
            then goes to stderr
  pr        Open a pull request whose body is the evidence package: refuses
            unless the branch is pushed with no unpushed commits and the
            evidence is complete, then runs 'gh pr create' against --base
            (default main) with --title (default the last commit subject).
            It never pushes and never merges
  eval      Off by default (eval.mode unset or off): runs no agent and
            records the skill as unevaluated, which check lets through with
            a skill-unevaluated notice; --full runs the loop below anyway,
            eval.mode: on always; --list prints the eval status of every
            skill_evals entry.
            The loop proves a skill with agents: a coordinator writes the exam for
            --task with executable checks, a fresh exam every iteration; 3
            candidates, one per distinct model in eval.models of
            .dev-trust/trust.yaml (eval.agent is the command template, {model}
            the model; empty uses the agent's trio: claude-code haiku, sonnet,
            opus; codex gpt-6-luna, gpt-6.1-terra, gpt-6.2-sol; cursor
            composer-2.5, cursor-grok-4.6-high, grok-4.7-high; a model of
            another provider is refused), do the task with the skill in their own clones with an
            empty HOME; a criterion passes only when its check exits 0, a judge
            scores 0-10 capped by the checks, and the coordinator revises the
            skill, for up to 3 iterations (--iterations). Passes only when all
            3 candidates score 10/10; a passing revision is written back to
            SKILL.md. Scores, checks and transcripts with their SHA-256 go to
            .dev-trust/evals/<skill>/report.json and EVIDENCE.md, with the
            role, model and tokens of every agent run and the totals per
            iteration, also printed at the end.
            Runs claude headless by default (--agent claude-code).
            Inside Cursor or with --agent cursor, the exam runs cursor-agent;
            inside Codex or with --agent codex, it runs codex exec.
            A usage limit, or eval.budget_tokens spent by this skill version
            (resumes included), pauses the eval
            (exit 3; resume with --resume, after raising the budget), and a skill that still fails needs your
            decision. A new skill is first compared with the project's other
            skills: one doing the same or a similar job is merged into the
            existing skill, the merge is proven, and the new folder is
            removed; a taken name gets a free one. Candidates run Bash as
            your user: evaluate only skills you trust
  stop-hook Claude Code, Codex, and Cursor stop hook (installed with the
            trust-loop skill): reads the hook payload on stdin and, while
            trust check fails in the payload's project, keeps the agent in
            the loop with the lines to fix. Claude Code and Codex print
            {"decision":"block","reason":...}. Cursor prints
            {"followup_message":...} only after a completed run. After the
            check passes, all three runtimes require a passing run and evidence
            for the current clean commit, with both video and screenshot
            for screen drivers. Each evaluation persists delivery.json under
            the git trust state directory: passed, blocked, or paused.
            Silent when trust is off, proof exists, a human decision or
            usage limit requires stopping, or the same failure came back
            3 times. --agent claude-code is also silent on a payload from
            Cursor (cursor_version or workspace_roots), because Cursor runs
            ~/.claude/settings.json hooks too and its own stop hook decides. Silence never turns a blocked or paused verdict into
            passed. The record is an observation, not a reusable approval
  session-hook
            Codex and Cursor sessionStart hook (installed with the trust-loop skill).
            When the project has trust enabled, prints additional_context
            that puts the agent in the same development loop Claude Code
            follows. Silent otherwise. Claude Code is unchanged
  shell-hook
            Cursor beforeShellExecution hook (in the project's
            .cursor/hooks.json): denies git push (also send-pack, http-push,
            subtree push and git aliases that push), gh pr create and gh pr
            merge, and gh api calls that merge or open a pull request, while
            the delivery verdict is not passed, with the reasons and their
            next commands in user_message and agent_message. It reads chains
            (&&, ;, |), subshells, sh -c, scripts piped or here-string fed to
            a shell, eval, wrappers (nice, timeout, stdbuf, env, command,
            exec, sudo, xargs, time, nohup, ionice, chrt), absolute paths, a
            variable standing for git and python, node, perl or ruby
            one-liners that mention git push or gh pr. A commit or push with
            --no-verify is denied even when delivery passed: it skips the git
            hooks, and a pre-push hook cannot see it. A delivery whose git
            top level cannot be found is denied. Every other command is
            allowed, and everything in a project that is off. check reports
            cursor-guard-missing when on installed the guard and it is gone

OPTIONS
  --cwd <project-root>  Git work tree root of the project (required)
  --base-ref <ref>      Revision check compares the baseline and configuration
                        against (default: where the branch left the default
                        branch, or on it the parent of the oldest unpushed
                        commit; CI passes the pull request base);
                        for run, the base of the change --changed measures
  --changed             Run only the drivers the change affects: the drivers the
                        feature map links to a feature whose paths changed since
                        the branch left the default branch, plus drivers whose
                        flow file or definition changed; every driver when there
                        is no feature map or the base is unknown. The delivery
                        gate requires the same drivers
  --fresh               Run every selected driver again. Without it, run reuses
                        a driver's newest earlier passing result of the same
                        feature (REUSED in the output, artifacts copied into
                        the new run) when that run tested a commit of HEAD's
                        history without uncommitted changes, its artifacts are
                        intact, and the change since that commit does not
                        affect the driver by the --changed rule (a driver's
                        own flow file affects only that driver); any other
                        changed file outside every feature path that is not
                        Markdown or dev-trust bookkeeping, or a trust.yaml
                        change that
                        affects how drivers run, makes every driver run again;
                        a pass from a dirty run never hides an older one, and
                        the drivers a killed run finished stay reusable. Before
                        its drivers, run rebuilds the environment when a
                        compose build context changed since env up (REBUILT)
  --json                Print one JSON object with an outcome field: check
                        (dev-trust.check/v1), run (dev-trust.run/v1; with
                        nothing to run, the base and the empty driver list),
                        evidence (dev-trust.evidence/v1, missing[]), verify
                        (dev-trust.delivery/v1), eval
                        (dev-trust.eval-result/v1), env up (dev-trust.env/v1,
                        ports), pr (dev-trust.pr/v1, url), kit list
                        (dev-trust.kits/v1). Each check violation and delivery
                        reason has actionable (an agent can fix it) and next
                        (the exact command that fixes or rechecks it)
  --feature <name>      Feature environment name (lowercase letters, digits, dashes)
  --approved-by <login> check and gate: the GitHub login of a reviewer, not
                        the author, whose approved review accepts this change's
                        loosened code rules, architecture, baseline growth and
                        new unproven-specs entries (the CI workflow passes it);
                        secrets, secret_allow, driver or proof settings, the
                        layer switched off, failing drivers, specs without
                        proof or entry and bugs without a lesson never are
  --tighten             Required by baseline: the baseline may only shrink
  --remote <name>       Remote whose tracking refs base a new branch (default origin)
  --help, -h            Show this help

OUTCOMES AND EXIT CODES
  passed, skipped  0
  failed, blocked  1   (an agent can fix it)
  usage_error      2   (names the wrong flag or argument and that form's usage)
  paused           3   (a usage limit; rerun after it resets)
  needs_decision   4   (a person must decide)

The trust layer is off unless .dev-trust/trust.yaml exists and enables it.
init never replaces an existing configuration. check skips a disabled project
unless the base revision had it enabled. Guardrails: no-code-comments,
feature-isolation, react-no-use-effect, compose-no-side-effects,
fastapi-router-no-db; override them under guardrails: in .dev-trust/trust.yaml
(disable, feature_roots, custom, comment_syntax, import_syntax).
no-code-comments reads
every source file whatever its language; a project file of a language with
no known comment syntax fails closed with comment-syntax-unknown until
guardrails.comment_syntax declares its markers, for example
comment_syntax: {".xyz": {line: ["//"], block: [["/*", "*/"]]}}.
feature-isolation (mode new, every file under a feature root) and the
legacy architecture check read imports in any stack: TypeScript and
JavaScript, Python, Kotlin, Java, Groovy, Scala, Go (through go.mod), C#,
VB and F# (namespaces under the .csproj folder), Rust (crate, self, super,
mod), Swift (modules; @testable reaches internals), Dart, PHP (PSR-4 from
composer.json, require/include), Ruby, Elixir, C and C++ ("..." includes),
Haskell, Erlang, Lua, Perl, R, Julia, Clojure, Lisp, Zig, OCaml, Nim,
Crystal, Starlark, Solidity, PowerShell, shell, Tcl, Nix, Bicep and style
sheets. A package maps to its folder; a feature's public surface is its top
folder and anything in a nested folder is private. A source language with no
import reader fails closed with import-syntax-unknown until
guardrails.import_syntax declares it, for example
import_syntax: {".xyz": {patterns: ["^\\s*import\\s+([\\w.]+)"], separator: ".", roots: ["src"]}}
(the first group of a pattern is the imported name; roots are the folders
names are relative to; a name starting with ./ is relative to the file).
SQL, batch, make and build scripts and HTML or view templates have no
imports. A doc
comment (///, /** */) counts only right above a declaration outside a
function body, //! and /*! also at the top of a file; in Go, a comment
right above a declaration counts only when its first word is the declared
name. Docs, data, configuration, assets and lock files are not read, nor
examples such as .env.example or phpunit.xml.dist (read by their inner
extension when they have one). Files over 1 MiB
or containing NUL bytes are not checked. Relative to the base revision, check reports
baseline-growth when the baseline adds or raises an entry and
guardrails-weakened when the configuration disables the layer or a rule,
removes a feature root, or removes or changes a custom rule, a comment
syntax or an import syntax, and when the feature map drops coverage: a feature loses a driver
link, an ignore glob is added, a feature is removed while files still match
its paths, or paths or roots narrow so a file stops being covered. Adding
features or drivers, moving a feature with its files and removing a feature
whose files are gone pass.
`

const trustUsage = "usage: dev-trust <on|off> --cwd <project-root> | dev-trust <init|status> --cwd <project-root> | dev-trust check --cwd <project-root> [--base-ref <ref>] [--approved-by <login>] [--json] | dev-trust baseline --cwd <project-root> --tighten | dev-trust hooks <install|uninstall> --cwd <project-root> | dev-trust pre-push --cwd <project-root> [--remote <name>] | dev-trust env <up|down> --cwd <project-root> --feature <name> [--json] | dev-trust run --cwd <project-root> --feature <name> [--changed] [--fresh] [--base-ref <ref>] [--json] | dev-trust kit <list|show|save|apply> ... | dev-trust ci init --cwd <project-root> ... | dev-trust evidence --cwd <project-root> --feature <name> --spec <spec-file> ... | dev-trust gate --cwd <project-root> --feature <name> [--base-ref <ref>] [--approved-by <login>] | dev-trust verify --cwd <project-root> [--json] | dev-trust pr --cwd <project-root> ... | dev-trust council <run|on|off|status> --cwd <project-root> ... | dev-trust prune --cwd <project-root> --feature <name> [--base <branch>] | dev-trust eval --cwd <project-root> --skill <skill-folder> --task <task-file> ... | dev-trust stop-hook --agent <claude-code|codex|cursor> | dev-trust session-hook --agent <codex|cursor>"

type trustOptions struct {
	json    bool
	baseRef string
	tighten bool
	remote  string
	feature string
	// changed limits run to the drivers the change affects.
	changed bool
	// fresh makes run rerun every selected driver instead of reusing
	// earlier passing results.
	fresh bool
	// trackedOnly limits check to committed files (pre-push: untracked
	// files are not part of the push).
	trackedOnly bool
	// approvedBy is the login of a reviewer whose approved review accepts
	// the weakenings this change makes (check --approved-by).
	approvedBy string
	// deferCommitted turns a weakening a reviewer may approve into a notice
	// once it is committed: local checks (pre-commit, pre-push, the stop
	// hook, the evidence) leave it to the pull request check and its --approved-by.
	deferCommitted bool
}

// trustInCI reports whether dev-trust runs in CI, where a weakening is never
// deferred: the pull request check is the one that decides it.
func trustInCI() bool {
	return strings.TrimSpace(os.Getenv("CI")) != ""
}

// trustAwaitingReviewer is appended to a weakening deferred to the reviewer.
const trustAwaitingReviewer = "; it is committed on this branch, so a reviewer decides it: the pull request check accepts it with --approved-by"

// trustDeferCommitted moves out of blocking every violation a reviewer may
// approve whose file has no change outside HEAD: the branch commits it, so
// the pull request shows it to the reviewer. A violation of a changed,
// untracked or unreadable file stays blocking.
func trustDeferCommitted(root string, blocking []trust.Violation) (kept, deferred []trust.Violation) {
	for _, v := range blocking {
		if v.Approvable && trustCommittedFile(root, v.Path) {
			v.Outcome = trust.OutcomeAwaitingApproval
			v.Message += trustAwaitingReviewer
			deferred = append(deferred, v)
			continue
		}
		kept = append(kept, v)
	}
	return kept, deferred
}

// trustCommittedFile reports whether rel is tracked in HEAD and the work tree
// and index match it.
func trustCommittedFile(root, rel string) bool {
	if rel == "" || exec.Command("git", "-C", root, "cat-file", "-e", "HEAD:"+rel).Run() != nil {
		return false
	}
	return exec.Command("git", "-C", root, "diff", "--quiet", "HEAD", "--", rel).Run() == nil &&
		exec.Command("git", "-C", root, "diff", "--cached", "--quiet", "HEAD", "--", rel).Run() == nil
}

// trustLoginPattern is a GitHub user login: letters, digits and single
// inner hyphens, at most 39 characters. Bot accounts ("name[bot]") do not
// match.
var trustLoginPattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9]|-[A-Za-z0-9]){0,38}$`)

// trustApprovalRefused explains, on a weakening an approval cannot accept,
// why it still fails; annotateTrustViolations then appends the fix.
const trustApprovalRefused = "an approval cannot accept this weakening because it hides secrets or drops proof (an approval accepts only a disabled or loosened code rule, a removed custom rule, a loosened architecture, baseline growth and a new unproven-specs entry)"

func parseTrustOptions(command string, rest []string) (trustOptions, bool) {
	var opts trustOptions
	for i := 0; i < len(rest); i++ {
		switch {
		case (command == "check" || command == "run") && rest[i] == "--json" && !opts.json:
			opts.json = true
		case (command == "check" || command == "run") && rest[i] == "--base-ref" && opts.baseRef == "" && i+1 < len(rest) && strings.TrimSpace(rest[i+1]) != "":
			opts.baseRef = rest[i+1]
			i++
		case command == "check" && rest[i] == "--approved-by" && opts.approvedBy == "" && i+1 < len(rest) && strings.TrimSpace(rest[i+1]) != "":
			opts.approvedBy = rest[i+1]
			i++
		case command == "run" && rest[i] == "--changed" && !opts.changed:
			opts.changed = true
		case command == "run" && rest[i] == "--fresh" && !opts.fresh:
			opts.fresh = true
		case command == "baseline" && rest[i] == "--tighten" && !opts.tighten:
			opts.tighten = true
		case command == "run" && rest[i] == "--feature" && opts.feature == "" && i+1 < len(rest) && trust.ValidFeatureName(rest[i+1]):
			opts.feature = rest[i+1]
			i++
		case command == "pre-push" && rest[i] == "--remote" && opts.remote == "" && i+1 < len(rest) && strings.TrimSpace(rest[i+1]) != "":
			opts.remote = rest[i+1]
			i++
		default:
			return opts, false
		}
	}
	return opts, true
}

// RunTrust dispatches the trust command family.
func RunTrust(args []string, stdout io.Writer) error {
	if len(args) == 0 || (len(args) == 1 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help")) {
		_, _ = io.WriteString(stdout, trustHelp)
		return nil
	}
	if args[0] == "council" {
		if len(args) > 1 && args[1] == "pr" {
			return runTrustCouncilRemote(args, stdout)
		}
		return runTrustCouncil(args, stdout)
	}
	if args[0] == "hooks" {
		return runTrustHooks(args, stdout)
	}
	if args[0] == "env" {
		return runTrustEnv(args, stdout)
	}

	if args[0] == "qa" {
		return runTrustQA(args, stdout)
	}
	if args[0] == "kit" {
		return runTrustKit(args, stdout)
	}
	if args[0] == "ci" {
		return runTrustCI(args, stdout)
	}
	if args[0] == "evidence" {
		return runTrustEvidence(args, stdout)
	}
	if args[0] == "on" || args[0] == "off" {
		return runTrustOnOff(args, stdout)
	}
	if args[0] == "gate" {
		return runTrustGate(args, stdout)
	}
	if args[0] == "verify" {
		return runTrustVerify(args, stdout)
	}
	if args[0] == "pr" {
		return runTrustPR(args, stdout)
	}
	if args[0] == "prune" {
		return runTrustPrune(args, stdout)
	}
	if args[0] == "eval" {
		return runTrustEval(args, stdout)
	}
	if args[0] == "stop-hook" {
		return runTrustStopHook(args, os.Stdin, stdout)
	}
	if args[0] == "session-hook" {
		return runTrustSessionHook(args, os.Stdin, stdout)
	}
	if args[0] == "shell-hook" {
		return runTrustShellHook(args, os.Stdin, stdout)
	}
	if args[0] == "agent" {
		return runTrustAgent(args, stdout)
	}
	if len(args) < 3 || args[1] != "--cwd" || strings.TrimSpace(args[2]) == "" {
		return usageError(trustUsage, args)
	}
	opts, ok := parseTrustOptions(args[0], args[3:])
	if !ok {
		return usageError(trustUsage, args)
	}
	switch args[0] {
	case "check", "init", "status", "baseline", "pre-push":
	case "run":
		if opts.feature == "" {
			return usageError(trustUsage, args)
		}
	default:
		return usageError(trustUsage, args)
	}
	if opts.json {
		schema := map[string]string{"check": "dev-trust.check/v1", "run": "dev-trust.run/v1"}[args[0]]
		return trustJSONOnFailure(stdout, schema, func(stdout io.Writer) error {
			return runTrustProjectCommand(args, opts, stdout)
		})
	}
	return runTrustProjectCommand(args, opts, stdout)
}

// runTrustProjectCommand runs a parsed project command (check, init, status,
// baseline, pre-push, run).
func runTrustProjectCommand(args []string, opts trustOptions, stdout io.Writer) error {
	if opts.approvedBy != "" && !trustLoginPattern.MatchString(opts.approvedBy) {
		return usageProblem(trustUsage, args, fmt.Sprintf("--approved-by %q is not a GitHub login", opts.approvedBy))
	}
	root, err := trustProjectRoot(args[2])
	if err != nil {
		return err
	}
	switch args[0] {
	case "check":
		// Without --base-ref, check runs locally (pre-commit, the agent); the
		// pull request check passes --base-ref.
		opts.deferCommitted = opts.baseRef == "" && opts.approvedBy == "" && !trustInCI()
		return runTrustCheck(root, opts, stdout)
	case "baseline":
		return runTrustBaseline(root, opts, stdout)
	case "run":
		return runTrustRun(root, opts, stdout)
	case "pre-push":
		if opts.remote == "" {
			opts.remote = "origin"
		}
		return runTrustPrePush(root, opts.remote, stdout)
	case "init":
		return runTrustInit(root, stdout)
	default:
		return runTrustStatus(root, stdout)
	}
}

func runTrustStatus(root string, stdout io.Writer) error {
	cfg, found, err := trust.Load(root)
	if err != nil {
		return err
	}
	switch {
	case !found:
		_, _ = fmt.Fprintf(stdout, "trust: disabled (no %s; run 'dev-trust init --cwd <project-root>')\n", trust.ConfigRelPath)
	case !cfg.Enabled:
		_, _ = fmt.Fprintf(stdout, "trust: disabled (%s sets enabled: false)\n", trust.ConfigRelPath)
	default:
		mode := cfg.Mode
		if mode == "" {
			mode = "unset (every base rule)"
		}
		_, _ = fmt.Fprintf(stdout, "trust: enabled (%s, version %d, mode %s)\n", trust.ConfigRelPath, cfg.Version, mode)
	}
	return nil
}

func runTrustInit(root string, stdout io.Writer) error {
	files, err := trustProjectFiles(root, false)
	if err != nil {
		return err
	}
	existing, err := trust.Check(root, trust.Guardrails{}, files)
	if err != nil {
		return err
	}
	mode := trust.DetectMode(files)
	path, err := trust.InitWithMode(root, mode)
	if errors.Is(err, trust.ErrConfigExists) {
		return fmt.Errorf("trust init: %w; init never replaces it: see it with 'dev-trust status --cwd %s', or switch the layer on with 'dev-trust on --cwd %s'", err, root, root)
	}
	if err != nil {
		return err
	}
	if err := writeTrustBaseline(root, trust.BaselineFrom(existing)); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("trust init: %w; %s was removed, rerun 'dev-trust init --cwd %s'", err, trust.ConfigRelPath, root)
	}
	_, _ = fmt.Fprintf(stdout, "trust: initialized %s\n", path)
	if mode == trust.ModeLegacy {
		_, _ = fmt.Fprintf(stdout, "trust: mode: legacy (existing application code: keep its architecture; base rules apply only when listed in guardrails.enable)\n")
	} else {
		_, _ = fmt.Fprintf(stdout, "trust: mode: new (no application code yet: the agent-optimized profile applies)\n")
	}
	_, _ = fmt.Fprintf(stdout, "trust: baseline recorded %d existing violations in %s\n", len(existing), trust.BaselineRelPath)
	return nil
}

func runTrustBaseline(root string, opts trustOptions, stdout io.Writer) error {
	if !opts.tighten {
		return fmt.Errorf("trust baseline: the baseline may only shrink; rerun 'dev-trust baseline --cwd %s --tighten'", root)
	}
	cfg, found, err := trust.Load(root)
	if err != nil {
		return err
	}
	if !found || !cfg.Enabled {
		return fmt.Errorf("trust baseline: trust layer disabled; run 'dev-trust init --cwd %s' first", root)
	}
	old, err := readTrustBaseline(root)
	if err != nil {
		return err
	}
	files, err := trustProjectFiles(root, false)
	if err != nil {
		return err
	}
	violations, err := trust.Check(root, cfg.Guardrails, files)
	if err != nil {
		return err
	}
	tightened := trust.Tighten(old, violations)
	if err := writeTrustBaseline(root, tightened); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "trust baseline: tightened from %d to %d tolerated violations\n", baselineTotal(old), baselineTotal(tightened))
	return nil
}

type trustCheckReport struct {
	Schema     string            `json:"schema"`
	Outcome    string            `json:"outcome"`
	Violations []trust.Violation `json:"violations"`
	// Notices never block, such as a skill recorded while the eval loop
	// was off.
	Notices []trust.Violation `json:"notices,omitempty"`
}

func runTrustCheck(root string, opts trustOptions, stdout io.Writer) error {
	cfg, found, err := trust.Load(root)
	if err != nil {
		return err
	}
	base, err := loadTrustBase(root, opts.baseRef)
	if err != nil {
		return err
	}
	var meta []trust.Violation
	if base.configFound && base.config.Enabled {
		if !found {
			meta = append(meta, trust.Violation{Path: trust.ConfigRelPath, Rule: trust.RuleGuardrailsWeakened, Message: "trust layer configuration removed"})
		} else {
			meta = append(meta, trust.ConfigWeakening(base.config, cfg)...)
			meta = append(meta, trustArchitectureWeakening(root, base, cfg)...)
			meta = append(meta, trustUnprovenSpecsWeakening(root, base, opts.trackedOnly)...)
		}
	}
	if found && cfg.Enabled && cfg.Mode == trust.ModeLegacy && trustShallowHistory(root) {
		meta = append(meta, trust.Violation{Path: trust.ConfigRelPath, Rule: trust.RuleProjectMode, Message: fmt.Sprintf("the git history is shallow, so dev-trust cannot confirm this project had application code before it was adopted (mode: legacy); run 'git fetch --unshallow' (in CI, check out the full history) and rerun 'dev-trust check --cwd %s'", root)})
	} else if found && cfg.Enabled && cfg.Mode == trust.ModeLegacy && trustHistoryMode(root) == trust.ModeNew {
		meta = append(meta, trust.Violation{Path: trust.ConfigRelPath, Rule: trust.RuleProjectMode, Message: fmt.Sprintf("this project had no application code before dev-trust was adopted, so it is a new project; set mode: new in %s and rerun 'dev-trust check --cwd %s'", trust.ConfigRelPath, root)})
	}
	if !found || !cfg.Enabled {
		if len(meta) == 0 {
			if opts.json {
				return writeTrustCheckJSON(stdout, trust.OutcomeSkipped, nil, nil)
			}
			_, _ = io.WriteString(stdout, "trust check: skipped (trust layer disabled)\n")
			return nil
		}
		return reportTrustCheck(root, base.ref, opts, stdout, meta, nil, trust.BaselineResult{})
	}
	current, err := readTrustBaseline(root)
	if err != nil {
		return err
	}
	if base.configFound && base.config.Enabled {
		meta = append(meta, trust.BaselineGrowth(base.baseline, current)...)
	}
	files, err := trustProjectFiles(root, opts.trackedOnly)
	if err != nil {
		return err
	}
	violations, err := trust.Check(root, cfg.EffectiveGuardrails(), files)
	if err != nil {
		return err
	}
	if base.configFound && base.config.Enabled {
		meta = append(meta, trustFeatureMapWeakening(root, base, cfg, files, opts.trackedOnly)...)
		e2eViolations, err := checkE2EChanges(root, base, opts.trackedOnly)
		if err != nil {
			return err
		}
		meta = append(meta, e2eViolations...)
	}
	skillViolations, notices, err := checkSkillEvals(root, cfg, base, files, opts.trackedOnly)
	if err != nil {
		return err
	}
	meta = append(meta, skillViolations...)
	mapViolations, err := trust.CheckFeatureMap(root, cfg, files)
	if err != nil {
		return err
	}
	meta = append(meta, mapViolations...)
	var featureMap *trust.FeatureMap
	if m, mapFound, err := trust.LoadFeatureMap(root, cfg); err == nil && mapFound {
		featureMap = &m
	}
	profileViolations, err := trust.CheckNewProfile(root, cfg, featureMap, files)
	if err != nil {
		return err
	}
	meta = append(meta, profileViolations...)
	architectureViolations, err := trust.CheckArchitecture(root, cfg, files)
	if err != nil {
		return err
	}
	meta = append(meta, architectureViolations...)
	secretCfg := cfg
	if base.configFound && base.config.Enabled {
		// An approval never accepts a secret_allow addition, so only the
		// globs the base already had hide anything.
		secretCfg.Guardrails.SecretAllow = trustKeptSecretAllow(base.config.Guardrails.SecretAllow, cfg.Guardrails.SecretAllow)
	}
	secretViolations, err := trust.CheckSecrets(root, secretCfg, files)
	if err != nil {
		return err
	}
	meta = append(meta, secretViolations...)
	stubViolations, err := trust.CheckStubContracts(root, cfg)
	if err != nil {
		return fmt.Errorf("trust check: %w; fix the recordings folder and rerun 'dev-trust check --cwd %s'", err, root)
	}
	meta = append(meta, stubViolations...)
	meta = append(meta, cursorGuardViolations(root)...)
	result := trust.ApplyBaseline(violations, current.WithoutRules(cfg.ModeDisabledRules()))
	return reportTrustCheck(root, base.ref, opts, stdout, append(meta, result.Blocking...), notices, result)
}

func reportTrustCheck(root, baseRef string, opts trustOptions, stdout io.Writer, violations, notices []trust.Violation, result trust.BaselineResult) error {
	var blocking, accepted []trust.Violation
	for _, v := range violations {
		if opts.approvedBy != "" && v.Approvable {
			v.Outcome, v.ApprovedBy = trust.OutcomeAccepted, opts.approvedBy
			accepted = append(accepted, v)
			continue
		}
		if opts.approvedBy != "" && v.Rule == trust.RuleGuardrailsWeakened {
			v.Message += "; " + trustApprovalRefused
		}
		blocking = append(blocking, v)
	}
	if opts.deferCommitted && opts.approvedBy == "" {
		var deferred []trust.Violation
		blocking, deferred = trustDeferCommitted(root, blocking)
		notices = append(notices, deferred...)
	}
	annotateTrustViolations(root, baseRef, blocking)
	annotateTrustViolations(root, baseRef, accepted)
	if !opts.json {
		for _, v := range notices {
			if v.Line == 0 {
				_, _ = fmt.Fprintf(stdout, "notice: %s %s: %s\n", v.Path, v.Rule, v.Message)
				continue
			}
			_, _ = fmt.Fprintf(stdout, "notice: %s:%d %s: %s\n", v.Path, v.Line, v.Rule, v.Message)
		}
		for _, v := range accepted {
			location := v.Path
			if v.Line != 0 {
				location = fmt.Sprintf("%s:%d", v.Path, v.Line)
			}
			_, _ = fmt.Fprintf(stdout, "accepted (approved by %s): %s %s: %s\n", v.ApprovedBy, location, v.Rule, v.Message)
		}
	}
	if opts.json {
		if err := writeTrustCheckJSON(stdout, violationsOutcome(blocking), append(accepted, blocking...), notices); err != nil {
			return err
		}
	} else if len(blocking) == 0 {
		summary := "trust check: 0 guardrail violations"
		if result.Baselined > 0 || result.Tightenable > 0 {
			summary += fmt.Sprintf(" (%d baselined)", result.Baselined)
		}
		if result.Tightenable > 0 {
			summary += fmt.Sprintf("; the baseline can shrink by %d: run 'dev-trust baseline --cwd %s --tighten'", result.Tightenable, root)
		}
		_, _ = io.WriteString(stdout, summary+"\n")
	} else {
		for _, v := range blocking {
			if v.Line == 0 {
				_, _ = fmt.Fprintf(stdout, "%s %s: %s\n", v.Path, v.Rule, v.Message)
				continue
			}
			_, _ = fmt.Fprintf(stdout, "%s:%d %s: %s\n", v.Path, v.Line, v.Rule, v.Message)
		}
	}
	if len(blocking) > 0 {
		return withOutcome(violationsOutcome(blocking), fmt.Errorf("trust check: %d guardrail violations; fix them and rerun 'dev-trust check --cwd %s'", len(blocking), root))
	}
	return nil
}

type trustBase struct {
	ref         string
	configFound bool
	config      trust.Config
	baseline    trust.Baseline
}

// loadTrustBase reads the configuration and baseline at the base revision. A
// repository without commits has no base, so the first enablement passes.
func loadTrustBase(root, ref string) (trustBase, error) {
	explicit := ref != ""
	if !explicit {
		// The branch point, so a weakening committed on the branch is still
		// compared with what the default branch had; HEAD when it is unknown.
		ref = trustDefaultBase(root)
		if ref == "" {
			ref = "HEAD"
		}
	}
	if err := exec.Command("git", "-C", root, "rev-parse", "--verify", "--quiet", ref+"^{commit}").Run(); err != nil {
		if explicit {
			return trustBase{}, fmt.Errorf("trust check: base ref %q is not a commit; rerun 'dev-trust check --cwd %s --base-ref <commit>'", ref, root)
		}
		return trustBase{baseline: trust.Baseline{}}, nil
	}
	base := trustBase{ref: ref, baseline: trust.Baseline{}}
	content, found, err := gitShowAt(root, ref, trust.ConfigRelPath)
	if err != nil || !found {
		return base, err
	}
	cfg, err := trust.ParseConfig(content)
	if err != nil {
		return trustBase{}, fmt.Errorf("trust check: %s at %s: %w; rerun 'dev-trust check --cwd %s --base-ref <commit>' with a readable base", trust.ConfigRelPath, ref, err, root)
	}
	base.configFound, base.config = true, cfg
	content, found, err = gitShowAt(root, ref, trust.BaselineRelPath)
	if err != nil || !found {
		return base, err
	}
	base.baseline, err = trust.ParseBaseline(content)
	if err != nil {
		return trustBase{}, fmt.Errorf("trust check: baseline at %s: %w; rerun 'dev-trust check --cwd %s --base-ref <commit>' with a readable base", ref, err, root)
	}
	return base, nil
}

// checkSkillEvals blocks every SKILL.md that differs from the base revision
// (or is new) without a passing eval of its current content. Committed-only
// checks read both the skill and its record from HEAD.
func checkSkillEvals(root string, cfg trust.Config, base trustBase, files []string, trackedOnly bool) ([]trust.Violation, []trust.Violation, error) {
	if base.ref == "" {
		return nil, nil, nil
	}
	read := func(rel string) ([]byte, bool, error) {
		if trackedOnly {
			return gitShowAt(root, "HEAD", rel)
		}
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, fmt.Errorf("trust check: read %s: %w; rerun 'dev-trust check --cwd %s'", rel, err, root)
		}
		return content, true, nil
	}
	var violations, notices []trust.Violation
	for _, file := range files {
		if !trust.IsSkillFile(file) {
			continue
		}
		current, found, err := read(file)
		if err != nil || !found {
			if err != nil {
				return nil, nil, err
			}
			continue
		}
		previous, existed, err := gitShowAt(root, base.ref, file)
		if err != nil {
			return nil, nil, err
		}
		if existed && bytes.Equal(previous, current) {
			continue
		}
		name := path.Base(path.Dir(file))
		if shippedSkill(name, current) {
			continue
		}
		if shippedSkillVersions[name+" "+trust.SkillContentHash(current)] {
			notices = append(notices, trust.Violation{Path: file, Line: 1, Rule: trust.RuleSkillOutdated, Message: fmt.Sprintf("this is an earlier version of the %s skill dev-trust ships; replace it with the current one, which 'dev-trust on --cwd %s' installs in your agent's skills folder", name, root)})
			continue
		}
		dir := path.Dir(file)
		var record *trust.EvalRecord
		if content, found, err := read(trust.SkillEvalRecordRelPath(dir)); err != nil {
			return nil, nil, err
		} else if found {
			parsed, err := trust.ParseEvalRecord(content)
			if err != nil {
				return nil, nil, fmt.Errorf("trust check: %s is unreadable (%v); rerun 'dev-trust eval --cwd %s --skill %s --task <task-file>' to rewrite it", trust.SkillEvalRecordRelPath(dir), err, root, dir)
			}
			record = &parsed
		}
		if v, blocked := trust.CheckSkillEval(root, cfg, dir, current, record); blocked {
			violations = append(violations, v)
		} else if v.Rule != "" {
			notices = append(notices, v)
		}
	}
	return violations, notices, nil
}

// checkE2EChanges compares the E2E tests the base revision declares with the
// working tree (or HEAD for committed-only checks, which also read the
// justifications from HEAD) and asks for a fresh justification for each one
// edited or deleted.
func checkE2EChanges(root string, base trustBase, trackedOnly bool) ([]trust.Violation, error) {
	patterns := base.config.E2EPatterns()
	if len(patterns) == 0 {
		return nil, nil
	}
	listed, err := exec.Command("git", "-C", root, "ls-tree", "-r", "-z", "--name-only", base.ref).Output()
	if err != nil {
		return nil, fmt.Errorf("trust check: list the files at %s: %w; rerun 'dev-trust check --cwd %s --base-ref <commit>'", base.ref, err, root)
	}
	tests := map[string]bool{}
	for _, file := range strings.Split(string(listed), "\x00") {
		if file != "" && trust.MatchesAnyGlob(file, patterns) {
			tests[file] = true
		}
	}
	if len(tests) == 0 {
		return nil, nil
	}
	// Filter in Go rather than passing the tests as pathspecs, so names with
	// glob characters stay literal and many tests never overflow argv.
	args := []string{"-C", root, "diff", "--no-renames", "--name-status", "-z", base.ref}
	if trackedOnly {
		args = append(args, "HEAD")
	}
	diff, err := exec.Command("git", args...).Output()
	if err != nil {
		return nil, fmt.Errorf("trust check: compare the E2E tests with %s: %w; rerun 'dev-trust check --cwd %s'", base.ref, err, root)
	}
	fields := strings.Split(strings.TrimSuffix(string(diff), "\x00"), "\x00")
	var changed []trust.FileChange
	for i := 0; i+1 < len(fields); i += 2 {
		if tests[fields[i+1]] {
			changed = append(changed, trust.FileChange{Path: fields[i+1], Deleted: strings.HasPrefix(fields[i], "D")})
		}
	}
	if len(changed) == 0 {
		return nil, nil
	}
	baseContent, _, err := gitShowAt(root, base.ref, trust.TestChangesRelPath)
	if err != nil {
		return nil, err
	}
	baseChanges, err := trust.ParseTestChanges(baseContent)
	if err != nil {
		return nil, fmt.Errorf("trust check: %s at %s is unreadable (%v), so old justifications cannot be told from new ones; rerun 'dev-trust check --cwd %s --base-ref <commit>' with a base where it is readable", trust.TestChangesRelPath, base.ref, err, root)
	}
	var currentContent []byte
	if trackedOnly {
		currentContent, _, err = gitShowAt(root, "HEAD", trust.TestChangesRelPath)
		if err != nil {
			return nil, err
		}
	} else {
		currentContent, err = os.ReadFile(filepath.Join(root, filepath.FromSlash(trust.TestChangesRelPath)))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("trust check: read %s: %w; fix it and rerun 'dev-trust check --cwd %s'", trust.TestChangesRelPath, err, root)
		}
	}
	currentChanges, err := trust.ParseTestChanges(currentContent)
	if err != nil {
		return nil, fmt.Errorf("trust check: %w; fix it and rerun 'dev-trust check --cwd %s'", err, root)
	}
	return trust.CheckE2EChanges(root, changed, baseChanges, currentChanges), nil
}

func gitShowAt(root, ref, rel string) ([]byte, bool, error) {
	if err := exec.Command("git", "-C", root, "cat-file", "-e", ref+":"+rel).Run(); err != nil {
		return nil, false, nil
	}
	content, err := exec.Command("git", "-C", root, "show", ref+":"+rel).Output()
	if err != nil {
		return nil, false, fmt.Errorf("trust check: read %s at %s: %w; rerun 'dev-trust check --cwd %s'", rel, ref, err, root)
	}
	return content, true, nil
}

func readTrustBaseline(root string) (trust.Baseline, error) {
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(trust.BaselineRelPath)))
	if errors.Is(err, os.ErrNotExist) {
		return trust.Baseline{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("trust: read %s: %w; rerun 'dev-trust check --cwd %s'", trust.BaselineRelPath, err, root)
	}
	baseline, err := trust.ParseBaseline(content)
	if err != nil {
		return nil, fmt.Errorf("trust: %w; fix that line, or restore the file with 'git -C %s checkout HEAD -- %s', and rerun 'dev-trust check --cwd %s'", err, root, trust.BaselineRelPath, root)
	}
	return baseline, nil
}

// writeTrustBaseline renames a temporary sibling into place, so a symlink at
// the baseline path is replaced rather than followed.
func writeTrustBaseline(root string, b trust.Baseline) error {
	path := filepath.Join(root, filepath.FromSlash(trust.BaselineRelPath))
	fail := func(err error) error {
		return fmt.Errorf("trust: write %s: %w; rerun 'dev-trust baseline --cwd %s --tighten'", trust.BaselineRelPath, err, root)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".guardrails-baseline-*.txt")
	if err != nil {
		return fail(err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b.Format()); err != nil {
		_ = tmp.Close()
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		return fail(err)
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return fail(err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fail(err)
	}
	return nil
}

func baselineTotal(b trust.Baseline) int {
	total := 0
	for _, count := range b {
		total += count
	}
	return total
}

func writeTrustCheckJSON(stdout io.Writer, outcome string, violations, notices []trust.Violation) error {
	if violations == nil {
		violations = []trust.Violation{}
	}
	encoded, err := json.Marshal(trustCheckReport{Schema: "dev-trust.check/v1", Outcome: outcome, Violations: violations, Notices: notices})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "%s\n", encoded)
	return err
}

func trustProjectFiles(root string, trackedOnly bool) ([]string, error) {
	args := []string{"-C", root, "ls-files", "-z", "--cached"}
	if !trackedOnly {
		args = append(args, "--others", "--exclude-standard")
	}
	output, err := exec.Command("git", args...).Output()
	if err != nil {
		return nil, fmt.Errorf("list project files: %w; run 'git -C %s status' to see the git error, fix it and rerun 'dev-trust check --cwd %s'", err, root, root)
	}
	var files []string
	for _, rel := range strings.Split(string(output), "\x00") {
		if rel == "" {
			continue
		}
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		files = append(files, rel)
	}
	return files, nil
}

func trustProjectRoot(candidate string) (string, error) {
	canonical, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", fmt.Errorf("resolve project root %q: %w; pass --cwd the git work tree root ('git rev-parse --show-toplevel' prints it)", candidate, err)
	}
	canonical, err = filepath.Abs(canonical)
	if err != nil {
		return "", fmt.Errorf("resolve project root %q: %w; pass --cwd the git work tree root ('git rev-parse --show-toplevel' prints it)", candidate, err)
	}
	gitRoot, err := gitShowTopLevel(canonical)
	if err != nil {
		return "", fmt.Errorf("%q is not inside a git work tree: %w; run 'git -C %s init' or pass --cwd a git work tree root", candidate, err, candidate)
	}
	canonicalRoot, err := filepath.EvalSymlinks(gitRoot)
	if err != nil {
		return "", fmt.Errorf("resolve project root %q: %w; pass --cwd the git work tree root ('git -C %s rev-parse --show-toplevel' prints it)", gitRoot, err, candidate)
	}
	if canonicalRoot != canonical {
		return "", fmt.Errorf("%q is not the git work tree root; rerun 'dev-trust <init|status> --cwd %s'", candidate, canonicalRoot)
	}
	return canonical, nil
}

// shippedSkill reports whether content is, byte for byte, a skill dev-trust
// embeds and installs: it comes with the binary, so it needs no eval in the
// project. An edited copy is the project's own skill again.
// shippedSkillVersions holds "<skill> <hash>" for every SKILL.md text
// dev-trust has shipped (skills/shipped-versions.txt).
var shippedSkillVersions = parseShippedSkillVersions(skills.ShippedVersions)

func parseShippedSkillVersions(list string) map[string]bool {
	versions := map[string]bool{}
	for _, line := range strings.Split(list, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && !strings.HasPrefix(fields[0], "#") {
			versions[fields[1]+" "+fields[0]] = true
		}
	}
	return versions
}

func shippedSkill(name string, content []byte) bool {
	shipped, err := skills.FS.ReadFile(name + "/" + trust.SkillFileName)
	return err == nil && bytes.Equal(shipped, content)
}

// trustHistoryMode is the mode the project history supports: legacy when
// application code existed before the commit that adopted dev-trust (or,
// before that commit exists, when tracked code exists), else new. It is
// empty when the adopting commit is the first one, which shows no "before".
func trustShallowHistory(root string) bool {
	out, err := gitOutput(root, "rev-parse", "--is-shallow-repository")
	return err == nil && strings.TrimSpace(out) == "true"
}

func trustHistoryMode(root string) string {
	added, err := gitOutput(root, "log", "--diff-filter=A", "--format=%H", "--reverse", "--", trust.ConfigRelPath)
	if err != nil {
		return ""
	}
	first, _, _ := strings.Cut(added, "\n")
	if first == "" {
		tracked, err := gitOutput(root, "ls-files")
		if err != nil {
			return ""
		}
		return trust.DetectMode(strings.Split(tracked, "\n"))
	}
	parent, err := gitRevParse(root, first+"^")
	if err != nil {
		return ""
	}
	tree, err := gitOutput(root, "ls-tree", "-r", "--name-only", parent)
	if err != nil {
		return ""
	}
	return trust.DetectMode(strings.Split(tree, "\n"))
}

// trustArchitectureWeakening compares the architecture map at the base
// revision with the current one; a map the base cannot parse is skipped.
func trustArchitectureWeakening(root string, base trustBase, cfg trust.Config) []trust.Violation {
	if base.config.Architecture == "" || cfg.Architecture == "" || base.ref == "" {
		return nil
	}
	content, err := gitOutput(root, "show", base.ref+":"+path.Clean(base.config.Architecture))
	if err != nil {
		return nil
	}
	before, err := trust.ParseArchitecture([]byte(content), base.config.Architecture)
	if err != nil {
		return nil
	}
	current, found, err := trust.LoadArchitecture(root, cfg)
	if err != nil || !found {
		return nil
	}
	var violations []trust.Violation
	for _, detail := range trust.ArchitectureWeakening(before, current) {
		violations = append(violations, trust.Violation{Path: path.Clean(cfg.Architecture), Rule: trust.RuleGuardrailsWeakened, Message: fmt.Sprintf("%s; undo it, build the change inside the existing architecture, and rerun 'dev-trust check --cwd %s'", detail, root), Approvable: true})
	}
	return violations
}

// trustFeatureMapWeakening reports every edit of the feature map that drops
// coverage relative to the base revision. A moved or removed map is reported
// by the configuration comparison; an unreadable map on either side is left
// to the feature map check. An approval never accepts it.
func trustFeatureMapWeakening(root string, base trustBase, cfg trust.Config, files []string, trackedOnly bool) []trust.Violation {
	if base.ref == "" || base.config.FeatureMap == "" || cfg.FeatureMap == "" || path.Clean(base.config.FeatureMap) != path.Clean(cfg.FeatureMap) {
		return nil
	}
	rel := path.Clean(cfg.FeatureMap)
	content, found, err := gitShowAt(root, base.ref, rel)
	if err != nil || !found {
		return nil
	}
	before, err := trust.ParseFeatureMap(content, rel)
	if err != nil {
		return nil
	}
	if trackedOnly {
		content, found, err = gitShowAt(root, "HEAD", rel)
	} else {
		content, err = os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		found = err == nil
	}
	if err != nil || !found {
		return nil
	}
	current, err := trust.ParseFeatureMap(content, rel)
	if err != nil {
		return nil
	}
	movedFrom, err := trustMovedFiles(root, base.ref, trackedOnly)
	if err != nil {
		return []trust.Violation{{Path: rel, Rule: trust.RuleGuardrailsWeakened, Message: fmt.Sprintf("feature map %s: cannot tell which files moved since %s (%v); run 'git -C %s status', fix the git error and rerun 'dev-trust check --cwd %s'", rel, base.ref, err, root, root)}}
	}
	var violations []trust.Violation
	for _, detail := range trust.FeatureMapWeakening(before, current, files, movedFrom) {
		violations = append(violations, trust.Violation{Path: rel, Rule: trust.RuleGuardrailsWeakened, Message: fmt.Sprintf("feature map %s: %s; this drops coverage, so restore it with 'git checkout %s -- %s' and rerun 'dev-trust check --cwd %s'", rel, detail, base.ref, rel, root)})
	}
	return violations
}

// trustMovedFiles maps each file git detects as renamed since ref to its path
// at ref: in HEAD when trackedOnly, else in the working tree, untracked files
// included. Untracked files are marked intent-to-add in a scratch copy of the
// index, so the repository's own index is never written.
func trustMovedFiles(root, ref string, trackedOnly bool) (map[string]string, error) {
	args := []string{"-C", root, "diff", "-z", "--name-status", "--find-renames", ref}
	var env []string
	if trackedOnly {
		args = append(args, "HEAD")
	} else {
		scratch, err := os.MkdirTemp("", "dev-trust-index-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(scratch)
		index := filepath.Join(scratch, "index")
		indexPath, err := exec.Command("git", "-C", root, "rev-parse", "--path-format=absolute", "--git-path", "index").Output()
		if err != nil {
			return nil, err
		}
		if content, err := os.ReadFile(strings.TrimSpace(string(indexPath))); err == nil {
			if err := os.WriteFile(index, content, 0o600); err != nil {
				return nil, err
			}
		}
		env = append(os.Environ(), "GIT_INDEX_FILE="+index)
		add := exec.Command("git", "-C", root, "add", "--all", "--intent-to-add")
		add.Env = env
		if out, err := add.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
		}
	}
	diff := exec.Command("git", args...)
	diff.Env = env
	output, err := diff.Output()
	if err != nil {
		return nil, err
	}
	fields := strings.Split(string(output), "\x00")
	moved := map[string]string{}
	for i := 0; i < len(fields); i++ {
		status := fields[i]
		if status == "" {
			continue
		}
		if strings.HasPrefix(status, "R") && i+2 < len(fields) {
			moved[fields[i+2]] = fields[i+1]
			i += 2
			continue
		}
		i++
	}
	return moved, nil
}

// trustUnprovenSpecsWeakening reports every entry of the unproven specs file
// the base revision does not have: a spec justified instead of proven by a
// driver test case. An unreadable file on either side is skipped, as trust
// evidence reports it.
func trustUnprovenSpecsWeakening(root string, base trustBase, trackedOnly bool) []trust.Violation {
	if base.ref == "" {
		return nil
	}
	var content []byte
	if trackedOnly {
		content, _, _ = gitShowAt(root, "HEAD", trust.UnprovenSpecsRelPath)
	} else {
		content, _ = os.ReadFile(filepath.Join(root, filepath.FromSlash(trust.UnprovenSpecsRelPath)))
	}
	current, err := trust.ParseUnprovenSpecs(content)
	if err != nil {
		return nil
	}
	baseContent, _, err := gitShowAt(root, base.ref, trust.UnprovenSpecsRelPath)
	if err != nil {
		return nil
	}
	before, err := trust.ParseUnprovenSpecs(baseContent)
	if err != nil {
		return nil
	}
	var violations []trust.Violation
	for _, ref := range trust.AddedUnprovenSpecs(before, current) {
		id := ref
		if _, after, ok := strings.Cut(ref, "#"); ok {
			id = after
		}
		violations = append(violations, trust.Violation{Path: trust.UnprovenSpecsRelPath, Rule: trust.RuleGuardrailsWeakened, Message: fmt.Sprintf("%s was added to %s; prove the spec with a driver test case named '%s: ...' that asserts what it states instead, remove the entry, and rerun 'dev-trust check --cwd %s'", ref, trust.UnprovenSpecsRelPath, id, root), Approvable: true})
	}
	return violations
}

// trustKeptSecretAllow returns the secret_allow globs of current that base
// already had.
func trustKeptSecretAllow(base, current []string) []string {
	var kept []string
	for _, glob := range current {
		if slices.Contains(base, glob) {
			kept = append(kept, glob)
		}
	}
	return kept
}
