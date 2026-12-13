# dev-trust

dev-trust keeps a coding agent working until a task is actually delivered: the code follows your guardrails, the change has been driven through the running app like a user would, every acceptance criterion has a passing test that names it, and the evidence is attached to the pull request. You turn it on per project. It works with Claude Code, Codex and Cursor, and with no agent at all through git hooks and CI.

```bash
git clone https://github.com/lutian/dev-trust.git
cd dev-trust
go install ./cmd/dev-trust
dev-trust on --cwd /path/to/your/project
```

## Contents

1. [Why dev-trust](#why-dev-trust)
2. [Requirements](#requirements)
3. [Install](#install)
4. [Turn it on and off per project](#turn-it-on-and-off-per-project)
5. [Using dev-trust with your agent](#using-dev-trust-with-your-agent) (Claude Code, Codex, Cursor)
6. [Configuration: `.dev-trust/trust.yaml`](#configuration-dev-trusttrustyaml)
7. [Daily workflow for one task](#daily-workflow-for-one-task)
8. [Skill evals](#skill-evals) (the eval loop is off by default; how to turn it on and off)
9. [Eval observability and metrics](#eval-observability-and-metrics) (tokens, models and cost of every round)
10. [CI gate](#ci-gate)
11. [Exit codes and JSON output](#exit-codes-and-json-output)
12. [Limits and security notes](#limits-and-security-notes)
13. [Troubleshooting](#troubleshooting)
14. [Uninstall](#uninstall)

For QA: [Run regression flows on demand](#run-regression-flows-on-demand).

## Why dev-trust

An agent can write code quickly. Without checks, it can also say "done" when the code breaks a project rule, was never run, or only passes a test written to pass. dev-trust gives a task one fixed bar: **the change is delivered only when it is good code, safe, does what the spec promises, and leaves evidence.** The evidence is the same proof that validated the work.

### The loop

```text
code ──► check guardrails ──► drive the real app (drivers) ──► evidence ──► delivered
              ▲                         │
              │                    a driver fails = a bug
              │                         ▼
              └──── fix + a test that reproduces it + a skill (lesson) ──► prove again
```

| Step | What dev-trust does |
|------|---------------------|
| Guardrails | `dev-trust check` blocks rule violations, secrets, weakened settings, a stale feature map and edited E2E tests. |
| Drive the app | `dev-trust run` runs your **drivers** (Playwright, Android/Maestro, HTTP steps, or any command) against the app, and records logs, screenshots, videos and a SHA-256 manifest. |
| Proof per spec | Each acceptance criterion `S#` must be proven by a passing test case whose name contains it, for example `S3: trims the name`. |
| Bug → lesson | A driver that fails on your branch found a bug. Delivery stays blocked until you commit a test that reproduces it, a skill that prevents it next time (proven by `dev-trust eval`), and a later run passes. |
| Evidence | `dev-trust evidence` writes `EVIDENCE.md` and `evidence.json`: the spec checklist, the driver results, the media and the manifest. |

### The delivery gate

The same decision runs in four places:

| Where | Command | Effect |
|-------|---------|--------|
| Agent stop hook (Claude Code, Codex, Cursor) | `dev-trust stop-hook` | The agent cannot finish its turn while delivery is blocked. It is told the exact command to run next. |
| On demand | `dev-trust verify`, or `dev-trust agent -- <agent command>` | The same verdict for runtimes without a stop hook. `agent` also resumes the agent's session until it passes. |
| Git hooks | pre-commit, pre-push | `dev-trust check` runs before each commit and push. |
| CI | `dev-trust gate` | The required check on the pull request. This is the authority. |

The agent never merges. A pull request is opened only with your authorization, and you merge.

## Review council

The council reviews a local commit range or a GitHub PR URL. It uses the same
provider and default model trio as the eval loop, without an adapter or runner
config. Use an authenticated Claude Code, Codex, or Cursor CLI on `PATH`.
Inside Cursor (`CURSOR_AGENT=1`) or Codex (`CODEX_THREAD_ID` set) the session
selects the provider; otherwise the default is Claude Code. The council does not
switch providers on failure. It reuses a supported CLI login file or provider
API credentials, not the user's agent settings, hooks, or MCP configuration.

| Provider | Default models |
|----------|----------------|
| Claude Code | Haiku, Sonnet, Opus |
| Codex | `gpt-6-luna`, `gpt-6.1-terra`, `gpt-6.2-sol` |
| Cursor | `composer-2.5`, `cursor-grok-4.6-high`, `grok-4.7-high` |

Every review gathers **four specialists** (security, performance, architecture,
business), then a **judge** assesses all four reports. The three technical
specialists use distinct models. The business specialist reuses the first, and
the judge uses the last. An incomplete specialist report retains its available
findings and limitations; it does not skip the remaining specialists or judge.

| Verdict | Meaning | Exit |
|---------|---------|------|
| `approved` / `approved_with_notes` | Evidence supports approval, possibly with recommendations; not permission to merge | 0 |
| `needs_review` (Needs review) | Material evidence or business criteria are missing; **not approval** | 1 |
| `blocked` | Confirmed blocking problems require fixes, even if other coverage is incomplete | 1 |

Reports are in Brazilian Portuguese by default and use the supplied patch,
criteria and available evidence. GitHub PR reviews also receive bounded source
context pinned to the reviewed HEAD. Reviewers trace the new or fixed flows to
predict evidence-backed failures without requiring a prior incident. They accept
stated contracts for external projects as assumptions and disclose that the
external implementation was not verified.

The verdict shows each invoked model and its assessment score out of 10,
including the judge. Scores are not measurements and do not determine approval.
Council does not run tests; passing supplied validation is not proof of
unreviewed behavior.

Reviews run in empty temporary
workspaces. Claude runs without tools, Codex uses read-only mode with shell
and app tools disabled, and Cursor uses sandboxed Ask mode. Cursor passes the
request as one command-line argument and rejects requests above 96 KiB instead
of truncating the material.

### Review a local project

```bash
dev-trust council run --cwd . --spec odd/tasks/items.md --base-ref main
# Optional: require the council before this checkout can create a PR via dev-trust.
dev-trust council on --cwd .
dev-trust council status --cwd .
dev-trust council off --cwd .
```

The automatic local gate is **off by default**, independent of `dev-trust on/off`.
Manual review does not require enabling it. The toggle is stored per checkout in
`dev-trust/council/<SHA256-of-canonical-checkout-path>.json` under the OS user
config directory. Missing settings mean off; malformed settings fail closed.

Manual `run` requires a clean checkout (including untracked files), a nonempty
committed diff at HEAD, and a committed regular specification file inside the
checkout. It reads specification bytes from that commit, not a mutable local
snapshot. `--base-ref` selects the merge base with HEAD; the default is `HEAD^`.
`--feature` is passed as labeled untrusted context in the candidate's `evidence`,
not as a scope filter. Local reviews see that diff, specification and, for the
local PR gate, a bounded successful-evidence summary: **not the whole repository
or running application**. GitHub URL reviews additionally read bounded supporting
source at the immutable PR HEAD, without broadening review beyond the changes.
Council cannot prove behavior or replace tests. Large candidates over 512 KiB fail; split the work for manual review, not
by narrowing the PR gate. Mode `new` uses agent-first greenfield architecture
instructions, `legacy` uses legacy guidance, and uninitialized projects are neutral.

When enabled, **only `dev-trust pr`** runs this additional gate, after successful
existing evidence generation and before calling `gh`. Approval or approval with
notes allows creation; `needs_review`, blocked, malformed or failed reviews stop
it without calling `gh pr create`.
The PR candidate is always the target branch's merge base to expected HEAD,
resolved from the feature upstream's remote target ref (which must be available
locally); a narrower evidence `--base-ref` cannot shrink it. Enabled PR runs also
use a read-only, bounded `git ls-remote` lookup of the configured upstream remote's
exact head and target refs after evidence and again after review; missing,
ambiguous, failed or changed refs block. No automatic fetch or checkout occurs.
This is not atomic server enforcement: refs can change after the final lookup,
and direct `gh` remains outside this gate. HEAD, cleanliness, target/base, branch,
upstream and settings are checked
again after the review; drift requires fresh evidence/review. Raw model
output is **never automatically published** in PR bodies or comments. Manual
`council run` and non-JSON PR runs print the judge's local report after candidate
revalidation: the complete Portuguese report: verdict, rationale, blocking
findings, recommendations, next steps, and every specialist's status, findings
and limitations. A `needs_review` or blocked review prints its report before
returning `council: needs_review` or `council: blocked` as an error. Invalid or
stale reviews print no council report. `pr --json` returns a single
machine-readable response without review text.

Reports preserve the judge's rationale, every specialist finding and limitation,
and all next validation steps. Model text is rendered as safe Markdown text, not
trusted HTML, links, mentions, or terminal control sequences. The complete
terminal report is not shortened. GitHub comments lead with the verdict and
rationale, then priorities and next steps; complete specialist reports are in an
expandable section. A comment is posted only if the complete rendered body fits
the GitHub comment limit. If it does not fit, the full report is printed locally
and no partial comment is posted. The report is informational, not automatically
applied code or published evidence. Success exits 0, review/configuration failures exit 1 and
usage errors exit 2.

This is opt-in **local** defense, not a GitHub ruleset: raw `gh`, APIs, other
checkouts and users bypass it. Existing hooks, `check`, `gate`, `verify` and CI do
not acquire this council gate. Only send material your provider is allowed to
process. The council is for defensive review, not exploit reproduction.

### Review a GitHub PR without a clone

```bash
# From any directory, with an authenticated gh CLI:
dev-trust council pr https://github.com/OWNER/REPO/pull/123
# Explicit publication to the same PR (may notify participants):
dev-trust council pr https://github.com/OWNER/REPO/pull/123 --comment
# Operator criteria take precedence over the PR description:
dev-trust council pr https://github.com/OWNER/REPO/pull/123 --spec /path/to/requirements.md
```

Only open **GitHub.com** PRs with an inspectable textual patch are supported.
URLs must be HTTPS, with no credentials, query or fragment. Binary, patchless,
truncated or unsupported diffs fail closed. Source files changed by the patch and
bounded relative JS/TS dependencies are read from the PR's immutable head commit;
they support understanding the diff and do not expand what is being reviewed.
Files are never checked out or executed. Symlinks, submodules, unsafe paths,
dynamic resolution, aliases and configured package mappings are not followed;
unavailable or unresolvable material context is disclosed and prevents approval.
This command does not run PR tests or install dependencies. Local `council on/off`
settings are neither read nor changed.

`--spec FILE` reads a local nonempty regular file (at most 512 KiB, bounded
during reading); invalid explicit files fail rather than falling back. Otherwise
the description uses this deliberately conservative grammar:

- Strip HTML comments (`<!--` through `-->`, or end of input if unclosed).
  Ignore triple-backtick/tilde fenced regions.
- After trimming whitespace and case-folding, a heading must equal exactly
  `## Acceptance criteria` or `## Critérios de aceite`. Any following line
  starting with `#` ends that section (another recognized heading starts one).
- Only single-line bullets `-`, `+`, `*` or decimal-number markers `1.` /
  `1)`, followed by ASCII spaces, count. An optional `[ ]`, `[x]` or `[X]`
  checkbox followed by spaces is removed for validation. At least three
  whitespace-separated words containing letters are required.
- Reject items containing `<`, `>`, backticks or tildes, or starting with
  TODO, TBD, N/A, none, not applicable, placeholder, a definir or não se aplica
  (case-insensitive, at a word boundary). Empty, comment-only, fenced,
  placeholder-only and prose-only sections do not establish requirements.
- The qualifying original bullet lines, joined with newlines, become the spec.
  Continuation lines and surrounding prose are not inferred as requirements.
  Use an explicit spec for criteria outside this narrow grammar.

With or without criteria, all four specialists and the judge run. Without
criteria, the business specialist assesses only observable evidence, not invented
requirements. The report explicitly says business requirements were not validated
and returns **needs_review**, never approval. Material source or review gaps also
prevent approval and identify what needs validation. Confirmed
technical blockers and requirement failures produce **blocked**, with any missing
coverage still disclosed. Neither outcome is proof of correctness.

The terminal report includes the reviewed head/base SHAs, verdict, summary,
blocking problems, recommendations and suggestions. `--comment` publishes this
informational report even for needs-review or blocked verdicts, as one general comment
on the same PR, **not** GitHub approve/request-changes and never a merge decision.
The judge's rationale comes first, followed by priorities and validation steps.
The terminal expands all specialist evidence; the GitHub Markdown comment keeps
that complete evidence in an expandable section. No finding or description is
silently shortened or omitted. Model-authored Markdown, HTML, links and mentions
are neutralized, and terminal control sequences are removed. A successful
publication prints the validated comment URL.

A complete comment must fit **65,536 bytes**, including Markdown and reviewed
SHAs. If it does not fit, the command revalidates the snapshot, prints the full
terminal report and a Portuguese limit error, exits 1 and makes **no POST**.
It never splits a review into multiple comments or publishes only part of it.

Source context is read from the PR head repository (including forks) by immutable
commit and verified Git objects, never from a mutable branch or checkout. Changed
text files and resolvable relative JS/TS dependencies are supporting evidence
only: unchanged code is not additional review scope. Only whole files are sent.
The **512 KiB** candidate budget reserves the diff, spec and metadata first and
counts the complete encoded source, including escaping and context metadata.
Acquisition is also bounded by 64 paths, 256 requests, eight dependency levels
and two minutes. Dynamic/alias resolution is not exhaustive; third-party packages
are not treated as missing repository files.

Missing, unavailable, non-text or over-budget source is disclosed in Portuguese
and materially missing context deterministically prevents approval, even if the
judge approves; confirmed blockers still take precedence. Deleted-at-head paths
and general resolution limits are advisory disclosures, not automatic failures.
Specialists can still identify material missing dependencies. If even the context
metadata cannot fit, the candidate is rejected rather than clipped. Invalid source
identity, unsafe paths or integrity errors stop review without a report or POST.
Source is untrusted evidence, never permission for model tools, network access,
execution or checkout.

Install and authenticate `gh` for github.com: metadata/diff/source access is required
(including access to private repositories); `--comment` additionally needs
permission to create issue comments (for example Issues or Pull requests write
with a fine-grained token, subject to repository policy). PR title, description,
patch, selected spec and acquired source context are sent to the selected provider: private source
may leave GitHub and your machine, incur costs and be retained under provider
policies. Check these policies before running a review.

Metadata is pinned around fetching the patch and revalidated after review and
before publication/display; changed inputs suppress a stale report or POST.
GitHub provides **no atomic preflight/post guarantee**: a PR can change between
the check and POST. If publication succeeded but revalidation fails, the error
includes the posted comment URL without displaying a stale verdict. A failed or
ambiguous comment attempt is never retried automatically; **inspect the PR before
rerunning** to avoid duplicates. Rerunning
with `--comment` is a new publication request.

Exit codes: **0** approval/approval with notes (not permission to merge), **1**
needs-review, blocked or any fetch/review/revalidation/publication failure, **2**
invalid usage. A confirmed comment URL is printed even when the verdict exits 1.
Without `--comment` there is no POST. Remote review is independent of the local
gate toggle.

## Requirements

| Need | When |
|------|------|
| Go 1.25.10 or newer (from `go.mod`) | Always, to install dev-trust. |
| git | Always. dev-trust works on git work trees. |
| `gh` (GitHub CLI), logged in | For `dev-trust pr` and `dev-trust council pr`. |
| Node.js and Playwright | Only for `kind: playwright` drivers. |
| Android SDK, an emulator (AVD) and Maestro | Only for `kind: android` drivers. |
| Docker with Compose | Only when `trust.yaml` has an `environment` (`dev-trust env up`). |
| FFmpeg (`ffprobe` on `PATH`) | Only for drivers with screens: videos must decode. |
| Claude Code, Codex or Cursor CLI | For agent hooks, `dev-trust eval`, and Council reviews. |

## Install

Two ways: let your agent install it for you, or follow steps 1-4 by hand.

### Install with your agent

Paste this prompt into Claude Code, Codex or Cursor, opened in the project where you want dev-trust:

```text
Install dev-trust and turn it on in this project. Read the skill at
https://raw.githubusercontent.com/lutian/dev-trust/main/skills/install-dev-trust/SKILL.md
and follow it step by step. Ask me only where the skill says to ask.
```

If you already cloned dev-trust, point the agent at the file in your clone instead:

```text
Install dev-trust and turn it on in this project. Read
/path/to/dev-trust/skills/install-dev-trust/SKILL.md and follow it step by step.
Ask me only where the skill says to ask.
```

The raw URL works once the skill is on the repository's `main` branch. Until then, use the clone.

What the skill makes the agent do:

| Step | What happens |
|------|--------------|
| 1. Find the project | `git rev-parse --show-toplevel` in the folder you named, or the current one. |
| 2. Check the requirements | Go 1.25.10 or newer and git. Optional driver tools are not installed. |
| 3. Install | `go install github.com/lutian/dev-trust/cmd/dev-trust@latest`, or `go install ./cmd/dev-trust` inside a clone. |
| 4. PATH | Adds Go's bin folder to your shell profile when `dev-trust` is not found, and tells you which file it changed. |
| 5. Turn it on | `dev-trust on --cwd <root>`, then relays every note `on` prints. |
| 6. Verify | `dev-trust status` and `dev-trust check`. It lists what `check` reports, with each `next` command, and does not fix it. |
| 7. Report | Where the binary is, the mode, the runtimes set up, what you still have to do, and how to turn it off. |

Where it stops and asks you:

- the folder is not a git work tree (it never runs `git init`);
- Go is missing or too old (it never installs system packages on its own);
- adding the Codex sandbox line to `~/.codex/config.toml` (it shows you the exact line first);
- any commit, push, or `dev-trust ci init`.

It cannot approve the Codex hooks for you: that is your step, see [Codex](#codex). It never edits `trust.yaml`, the baseline, `unproven-specs.yaml` or `secret_allow` to make a check pass.

### 1. Clone and install from the clone

```bash
git clone https://github.com/lutian/dev-trust.git
cd dev-trust
go install ./cmd/dev-trust
```

### 2. Or install without cloning

```bash
go install github.com/lutian/dev-trust/cmd/dev-trust@latest
```

### 3. Put Go's bin folder on your PATH

`go install` writes the binary to `$(go env GOPATH)/bin` (usually `~/go/bin`), or to `$GOBIN` when it is set. The agent hooks and the git hooks call `dev-trust` by name, so it must be on `PATH`:

```bash
export PATH="$(go env GOPATH)/bin:$PATH"   # add this line to ~/.bashrc or ~/.zshrc
```

### 4. Verify

```bash
command -v dev-trust     # prints the path of the binary
dev-trust help           # prints the commands, options and exit codes
```

There is no `version` command. `dev-trust help` is the check.

### 5. Update

Install the new version the way you installed it, then run `on` again in each project so the user-level skills and hooks match the new binary:

```bash
go install github.com/lutian/dev-trust/cmd/dev-trust@latest   # or, in your clone: git pull && go install ./cmd/dev-trust
dev-trust on --cwd /path/to/your/project                      # once per project that uses dev-trust
```

`on` is idempotent: it refreshes `~/.claude/skills/trust-*`, `~/.codex/skills/trust-*`, `~/.cursor/skills/trust-*` and the hooks, and keeps your own edits of a shipped skill as `SKILL.md.before-dev-trust`. `go install …@latest` can lag a few minutes behind a push while the Go module proxy refreshes; `@main` fetches the newest commit.

## Turn it on and off per project

### On

```bash
dev-trust on --cwd /path/to/your/project
```

`--cwd` is the root of the project's git work tree. `on` does the following:

| What | Where |
|------|-------|
| Creates the config when it is missing (as `dev-trust init` does), or sets `enabled: true` | `.dev-trust/trust.yaml` |
| Picks the mode: `legacy` when the project already has application code, else `new` | `mode:` in `trust.yaml` |
| Records the existing violations so only new ones block | `.dev-trust/guardrails-baseline.txt` |
| Installs the git hooks (honors `core.hooksPath`) | `pre-commit` and `pre-push` |
| With Cursor present: installs the shell guard that blocks `git push` and `gh pr create` until delivery passes, and lists the file in `.git/info/exclude` when it creates it | `.cursor/hooks.json` in the project (beforeShellExecution) |
| Installs the stop hook and the four skills (`trust-loop`, `trust-feedback-loop`, `trust-feature-map`, `trust-architecture`) for each runtime you have | your home folder, see below |
| Removes the hooks gentle-ai installed before dev-trust left it (`gentle-ai trust stop-hook`, `gentle-ai trust session-hook`), which fail on every stop, and prints each one it removed | the same hook files |

A runtime counts as present when its config folder exists, or when its command (`claude`, `codex`, `cursor-agent`) is on `PATH`. In that case `on` creates the folder.

| Runtime | Files `on` writes in your home folder |
|---------|---------------------------------------|
| Claude Code | `~/.claude/settings.json` (Stop hook), `~/.claude/skills/trust-*/` |
| Codex | `~/.codex/hooks.json` (SessionStart and Stop hooks), `~/.codex/skills/trust-*/` (`$CODEX_HOME` when set) |
| Cursor | `~/.cursor/hooks.json` (sessionStart and stop hooks), `~/.cursor/skills/trust-*/`, `~/.cursor/rules/dev-trust.mdc` |

These hooks and skills are **user-level**: one install serves every project. In a project where dev-trust is off, they do nothing. `on` is idempotent. If you edited a shipped skill, `on` keeps your copy as `SKILL.md.before-dev-trust` and tells you so. `on` warns when `dev-trust` is not on `PATH`, because the hooks would fail.

#### Notes per runtime (printed by `on`)

- **Codex hook trust.** Codex runs only hooks you approve, and skips the dev-trust hooks until you do; `on` never writes that trust. Once per machine: open `codex`, type `/hooks`, and trust the `dev-trust session-hook` and `dev-trust stop-hook` entries. Codex asks again only when a hook changes. Headless runs can use `dev-trust agent -- codex exec "<task>"`. Use `--dangerously-bypass-hook-trust` only in a disposable sandbox.
- **Codex sandbox.** The workspace-write sandbox keeps `.git` read-only, so the agent cannot commit or record runs. Add this line at the top of `~/.codex/config.toml`, before any `[table]`, or pass it to codex with `-c`:

  ```toml
  sandbox_workspace_write.writable_roots = ["/path/to/your/project/.git"]
  ```

- **Headless Cursor.** `cursor-agent -p` runs the session hook but not the stop hook. For headless runs use `dev-trust agent -- cursor-agent -p "<task>"`, which checks delivery when the agent exits and resumes the same chat with the reasons until it passes. The project's shell guard blocks `git push`, `gh pr create` and `gh pr merge` while delivery is not passed. In interactive Cursor, the stop hook cannot block: it sends the gap back as the next message.

### Off

```bash
dev-trust off --cwd /path/to/your/project
```

`off` sets `enabled: false` and removes the project's git hooks and the Cursor shell guard. It keeps the config, the evidence and the user-level hooks and skills. Run `on` again to switch it back.

On a branch, turning the layer off counts as a weakened guardrail against the default branch, so `dev-trust check` and the CI gate still report it. An approval cannot accept it.

### Other per-project commands

```bash
dev-trust status --cwd .                      # enabled or disabled, and the mode
dev-trust init --cwd .                        # create the config only; never replaces one
dev-trust hooks install --cwd .               # (re)install the git hooks, and the Cursor shell guard when Cursor is present
dev-trust hooks uninstall --cwd .             # remove the git hooks and the Cursor shell guard
```

## Using dev-trust with your agent

The same delivery verdict applies to every agent. What changes is how each one gets told "not yet". Pick your agent below.

### At a glance

| | Claude Code | Codex | Cursor |
|---|---|---|---|
| `on` installs | Stop hook, skills | SessionStart and Stop hooks, skills | sessionStart and stop hooks, skills, the always-on rule, the project shell guard |
| One-time setup | none | approve the hooks with `/hooks` once per machine; the sandbox `writable_roots` line | accept "Workspace Trust Required" once per project |
| Interactive: stop hook | blocks, the agent keeps working | blocks once approved | sends the gap back as the next message |
| Headless | `claude -p` runs the stop hook | `codex exec` runs the hooks once approved | `cursor-agent -p` never runs the stop hook |
| Headless command | `dev-trust agent -- claude -p "<task>"` | `dev-trust agent -- codex exec "<task>"` | `dev-trust agent -- cursor-agent -p --force "<task>"` |
| Push blocked before delivery | pre-push hook, CI | pre-push hook, CI | shell guard, pre-push hook, CI |

Whatever the agent does, the pre-commit and pre-push hooks run `check`, and the CI gate is the authority.

### `dev-trust agent`: the headless wrapper

```bash
dev-trust agent [--cwd <project-root>] [--max-resumes <n>] [--json] -- <agent-command>...
```

It runs the agent command in the project (`--cwd` defaults to the current folder), then decides the delivery verdict as `verify` does. While delivery is blocked by reasons an agent can fix, it resumes **the same session** with the reasons and their `next` commands, up to `--max-resumes` times (default 5):

```text
dev-trust agent: delivery blocked (2 reasons); resuming e552ee31-72be-48ec-a144-59ef1281020f (1/1)
```

| Agent | How it resumes |
|-------|----------------|
| `claude` | `claude --resume <session-id> -p -- <message>`. dev-trust passes its own `--session-id` (or keeps yours). |
| `codex` | `codex exec resume <session-id> -- <message>`, with the id from `codex exec --json` (`thread_id`) or the `session id:` header line; `--last` when no id was seen. |
| `cursor-agent` | `cursor-agent --resume <chatId> -p -- <message>`. For `-p` without `--output-format`, dev-trust adds `stream-json` and prints the text. |

Any other command runs once and is not resumed. A session id that is not a letter or digit followed by 7 or more letters, digits, `_` or `-` is never passed on: the wrapper stops with exit 1. Exit codes: 0 passed, 1 still blocked (the last reasons are printed), 3 paused (also when the agent hits its usage limit), 4 needs your decision. With `--json`, stdout holds only the final `dev-trust.delivery/v1` verdict and the agent's own output goes to stderr.

### Claude Code

**What `on` installs.** A Stop hook in `~/.claude/settings.json` and the four `trust-*` skills in `~/.claude/skills/`.

**One-time setup.** None. Claude Code runs the hook as soon as `on` writes it.

**Interactive.** Give the task as usual. When the agent tries to finish while delivery is blocked (for example `proof-missing` after its commit), the stop hook returns `{"decision":"block",...}` with the reason and the `next` command. The agent keeps working: it runs `dev-trust run --changed` and `dev-trust evidence` on its own, and the next stop is allowed once `verify` passes. Claude Code labels every block as a "stop hook problem", even though the hook exited 0 with valid JSON. That label is expected. While nothing outside `.dev-trust/` changed since dev-trust was installed, the hook lets the agent stop and `dev-trust agent` does not resume, so installing does not turn into onboarding. A check that cannot run (`check-error`, such as a broken `trust.yaml`) still blocks. `on` records the project once, your uncommitted work included, and never overwrites that record, which every linked worktree shares: running `on` again after a change, even after deleting `.dev-trust/` or in a new worktree, does not silence the hook. An install made before this record existed gets it on its next `on`.

**Headless.**

```bash
claude -p "<task>"                              # the stop hook still runs
dev-trust agent -- claude -p "<task>"           # plus a final verdict and session resumes
```

**What is enforced.** The stop hook in both modes, the git hooks, and CI. The hook stays silent when a person must decide, a usage limit was hit, or the same failure came back 3 times; silence never means delivered, so check the exit code of `dev-trust agent` or run `dev-trust verify`.

### Codex

**What `on` installs.** SessionStart and Stop hooks in `~/.codex/hooks.json` and the skills in `~/.codex/skills/` (`$CODEX_HOME` when set). The session hook puts the agent in the same loop Claude Code follows.

**One-time setup.**

1. **Approve the hooks, once per machine.** Open `codex`, type `/hooks`, and trust the `dev-trust session-hook` and `dev-trust stop-hook` entries. Until you do, Codex skips them. It asks again only when a hook changes. `on` never writes that trust for you.
2. **Let the sandbox write `.git`.** The workspace-write sandbox keeps `.git` read-only, so the agent cannot commit or record runs. Add the line `on` prints at the top of `~/.codex/config.toml`, before any `[table]`:

   ```toml
   sandbox_workspace_write.writable_roots = ["/path/to/your/project/.git"]
   ```

   Or pass it for one run: `codex exec -c 'sandbox_workspace_write.writable_roots=["/path/to/your/project/.git"]' "<task>"`.

**Interactive.** The same loop as Claude Code: while delivery is blocked, the stop hook answers `{"decision":"block",...}` and the agent continues with the `next` command.

**Headless.**

```bash
dev-trust agent -- codex exec "<task>"
```

The wrapper checks delivery after Codex stops and resumes the session while it is blocked, with or without approved hooks.

**What is enforced.** With approved hooks: the stop hook, the git hooks and CI. Without them: only `dev-trust agent` (when you use it), the git hooks and CI. The resume step for `codex exec` was tested with stand-in scripts, not yet against a live Codex.

### Cursor

**What `on` installs.** In your home folder: sessionStart and stop hooks in `~/.cursor/hooks.json`, the skills in `~/.cursor/skills/`, and the always-on rule `~/.cursor/rules/dev-trust.mdc`. In the project: the shell guard `dev-trust shell-hook --agent cursor` as a beforeShellExecution hook in `.cursor/hooks.json`, listed in `.git/info/exclude` when dev-trust creates the file. `off` and `hooks uninstall` remove the guard.

**One-time setup.** The first interactive `cursor-agent` in a project stops at Cursor's **"Workspace Trust Required"** prompt. Accept it once per project; `--force` does not skip it.

**Interactive.** After a commit the stop hook sends the gap as a follow-up message, for example `dev-trust [proof-missing] ...`. The agent then runs `run`, `evidence` and `verify`, and the next stop is allowed. Interactive Cursor also runs the Claude Code hook from `~/.claude/settings.json`; that one stays silent for Cursor so the verdict runs once.

**Headless.**

```bash
dev-trust agent -- cursor-agent -p --force "<task>"
```

`cursor-agent -p` never calls the stop hook, so this wrapper is what keeps a headless Cursor run going until delivery passes. Headless runs load the project's shell guard with no trust prompt.

**The shell guard.** While the verdict is not passed, it denies `git push` (also `send-pack`, `http-push`, `subtree push` and git aliases that push), `gh pr create`, `gh pr merge`, and `gh api` calls that merge or open a pull request. It also reads chains, pipes, subshells, `sh -c`, scripts fed to a shell, `eval`, wrappers such as `nice`, `timeout` or `xargs`, and interpreter one-liners. The agent sees the reasons and their `next` commands:

```json
{"permission":"deny","user_message":"dev-trust: git push is blocked until delivery passes in /path/to/project (verdict: blocked).\n- [proof-missing] ...\n  next: ..."}
```

A commit or push with `--no-verify` is always denied, because it skips the git hooks. If the guard is removed from `.cursor/hooks.json`, `check` reports `cursor-guard-missing`; `dev-trust on` puts it back.

**What is enforced, and the honest limits.**

| Mode | Enforced by |
|------|-------------|
| Interactive | stop hook follow-ups, the always-on rule, the shell guard, the git hooks, CI |
| Headless `-p` | `dev-trust agent` (when you use it), the always-on rule, the shell guard, the git hooks, CI |

The guard reads command text, so some forms still get past it: `bash script.sh` and `source`, `git commit -n`, `-c core.hooksPath` after delivery passes, encoded or downloaded input fed to `sh`, and commands whose words are built from variables. The backstops are the pre-push hook and the required CI check.

## Configuration: `.dev-trust/trust.yaml`

`on` writes the smallest config:

```yaml
version: 1
enabled: true
mode: new
```

Unknown fields are rejected, so a typo fails loudly. The sections below add to it.

### Mode: `new` or `legacy`

| Mode | Meaning |
|------|---------|
| `new` | A project built from scratch follows an agent-optimized profile: one folder per feature under `guardrails.feature_roots`, a test next to each feature, a driver per feature in the feature map, no generic folders (`utils`, `helpers`, `common`, `misc`, `shared`, `base`), a file line cap (300 by default), no explanatory comments, plus the stack rules. |
| `legacy` | An existing project keeps its own architecture. The agent extracts it into `.dev-trust/architecture.yaml` (layers, folders, allowed imports) and `check` blocks changes against it. The opinionated stack rules are off unless listed in `guardrails.enable`. The baseline is kept. |

Never change the mode to escape a rule. Changing it is a weakening that no approval accepts.

### Guardrails

Built-in rules: `no-code-comments`, `feature-isolation`, `react-no-use-effect`, `compose-no-side-effects`, `fastapi-router-no-db`.

```yaml
guardrails:
  feature_roots: [src]              # folders whose children are features
  max_file_lines: 400               # new mode; default 300
  disable: [react-no-use-effect]    # a weakening: needs an approval in CI
  enable: [no-code-comments]        # legacy mode: opt in rule by rule
  custom:
    - id: custom-no-print           # must start with custom-
      pattern: 'print\('
      paths: ['**/*.py']
      message: use logging
  comment_syntax:                   # for a language dev-trust does not know
    ".xyz": {line: ["//"], block: [["/*", "*/"]]}
  import_syntax:                    # imports of a language dev-trust cannot read
    ".xyz": {patterns: ['^\s*use\s+([\w.]+)'], separator: ".", roots: ["src"]}
    ".abc": {patterns: []}          # a language with no imports
```

- `no-code-comments` reads every source file in about 50 languages. A doc comment counts only right above a declaration, outside a function body. In Go, its first word must be the declared name.
- A source file whose extension has no known comment syntax fails as `comment-syntax-unknown` until `comment_syntax` declares it. Docs, data, config, snapshots, diagrams (`.mmd`), per-environment copies (`.env.production`, `Dockerfile.develop`, `postgres.Dockerfile`) and assets are out of scope. A copy to fill in or a draft (`.example`, `.sample`, `.template`, `.dist`, `.draft`) is read by its inner extension.
- `feature-isolation` (new mode, every file under a feature root) and the legacy architecture check read imports in any stack: TypeScript and JavaScript, Python, Kotlin, Java, Groovy, Scala, Go (through `go.mod`), C#, VB and F#, Rust, Swift, Dart, PHP (PSR-4), Ruby, Elixir, C and C++, Haskell, Erlang, Lua, Perl, R, Julia, Clojure, Lisp, Zig, OCaml, Nim, Crystal, Starlark, Solidity, PowerShell, shell, Tcl, Nix, Bicep and style sheets. A package maps to its folder. A feature's public surface is its top folder; anything in a nested folder is private.
- A source language with no import reader fails as `import-syntax-unknown` until `import_syntax` declares it. The first group of each pattern is the imported name, `separator` splits it into folders, and `roots` are the folders names are relative to; a name starting with `./` is relative to the file. `patterns: []` says the language has no imports. SQL, batch, make and build scripts, and HTML or view templates already count as having no imports. Removing or changing a declared syntax is a weakening.
- `check` also blocks secrets in the change and committed `.env` or credential files. `secret_allow` globs exist, but only the base branch's globs apply, and an approval never accepts adding one.
- `allow_generic_folders` opts a generic folder name back in for new mode. Adding to it is a weakening.

### Drivers

A driver drives the running app and reports test cases. Four kinds:

```yaml
drivers:
  - name: greet                       # lowercase letters, digits, dashes
    kind: command                     # any stack: run a command
    run: [python3, src/greet/test_greet.py]
    junit: ["test-results/*.xml"]     # its test cases are the proof per S#
    timeout: 2m                       # default 30m
  - name: checkout
    kind: command
    run: [flutter, test, integration_test/checkout_test.dart]
    ui: true                          # a screen: needs video and screenshot
    artifacts: ["build/screenshots/**/*.png", "build/videos/**/*.mp4"]
  - name: web
    kind: playwright
    app: web                          # the folder with package.json
    flow: web/e2e/add-name.spec.ts
  - name: app
    kind: android
    app: android                      # the Gradle project folder
    flow: android/.maestro/add.yaml   # a Maestro flow
  - name: items
    kind: http
    flow: e2e/items.yaml
```

An `http` flow is a list of steps:

```yaml
base_url: http://127.0.0.1:${TRUST_API_PORT}
steps:
  - name: "S1: create an item"
    method: POST
    path: /items
    json: {name: a}
    expect: {status: 201}
```

Drivers with screens (`playwright`, `android`, `command` with `ui: true`) must leave both a video and a screenshot. A text log is not evidence.

### Environment (optional)

```yaml
environment:
  compose: compose.yaml
  ports: [TRUST_API_PORT]          # each gets a free host port
  dependencies:
    - name: postgres               # real infrastructure, pinned image
      port: TRUST_PG_PORT
      image: postgres:16.4
      container_port: 5432
      env: {POSTGRES_PASSWORD: trust}
      mounts: [{from: db/seed, to: /docker-entrypoint-initdb.d}]
      healthcheck: [pg_isready, -U, postgres]
    - name: bff                    # a service owned elsewhere, stubbed
      port: TRUST_BFF_PORT
      openapi: contracts/bff.yaml  # or recordings: <folder>
```

`dev-trust env up --cwd . --feature <name>` starts an isolated Compose project per feature. `env down` removes it.

### Feature map and specs

The feature map says where each feature is, what it is for, how it is used, which specs it implements and which drivers prove it. The agent keeps it current with the `trust-feature-map` skill.

```yaml
# .dev-trust/trust.yaml
feature_map: .dev-trust/feature-map.yaml
```

```yaml
# .dev-trust/feature-map.yaml
version: 1
roots: [src]                        # every file here must belong to a feature
features:
  - name: greet
    summary: Prints a greeting
    where: src/greet/greet.py <name>
    usage: Run it with a name; it prints Hello, <name>!
    paths: [src/greet]
    specs: ["odd/tasks/greet.md#S1", "odd/tasks/greet.md#S2", "odd/tasks/greet.md#S3"]
    drivers: [greet]
```

A spec file is any Markdown document. Each line that starts with `-`, `*` or `#` followed by `S<n>` is a spec:

```markdown
## Specs
- S1 — `greet.py Ana` prints `Hello, Ana!`.
- S2 — `greet.py` with no name prints `Hello, world!`.
- S3 — `greet.py "  Ana "` prints `Hello, Ana!`.
```

A spec is proven only by a passing test case whose name contains its ID (`S3: trims the name`, or `[S3]`) in a driver that the map links to that spec. A skipped case proves nothing.

### Unproven specs and test changes

A spec no driver can prove (for example docs only) goes in `.dev-trust/unproven-specs.yaml`. Adding an entry is a weakening that needs an approving review in CI:

```yaml
version: 1
specs:
  - spec: odd/tasks/greet.md#S4
    reason: docs-only; no command to drive
```

Driver flows, and the files `e2e_tests` globs match, are protected E2E tests. Editing or deleting one needs a justification naming the spec that requires it:

```yaml
# .dev-trust/trust.yaml
e2e_tests: ["src/**/test_*.py"]
```

```yaml
# .dev-trust/test-changes.yaml
version: 1
changes:
  - path: src/greet/test_greet.py
    spec: odd/tasks/greet.md#S2
    reason: S2 now capitalizes World
```

### Skill evals and the `eval` section

```yaml
skill_evals:
  - skill: skills/trim-input        # a folder with SKILL.md
    task: evals/trim-input.md       # the task the candidates do
eval:
  mode: on                                  # run the eval loop; default off: record only, 0 tokens
  agent: [claude, -p, --model, "{model}"]   # optional; must contain {model}
  models: [haiku, sonnet, opus]             # 3 distinct models; default: the agent's trio
  coordinator: sonnet                       # writes exams, judges; default: last model
  limit_patterns: ["usage limit reached"]   # output that means "usage ran out"
  budget_tokens: 2000000                    # optional; max tokens per skill version, resumes included
```

A changed `SKILL.md` listed in `skill_evals` blocks `check` as `skill-unproven` until `dev-trust eval` records its current content: with `eval.mode` off (the default) as `unevaluated`, which passes with a `skill-unevaluated` notice; with `eval.mode: on` only a passing eval. See [Skill evals](#skill-evals). A project copy of a skill dev-trust ships is not a changed skill: the current text passes silently, and an earlier shipped version (listed in `skills/shipped-versions.txt`) passes with a `skill-outdated` notice to replace it with the copy `dev-trust on` installs, so updating dev-trust never blocks a project.

## Run regression flows on demand

From the project root, list the flows QA can run, then pick one by its feature-map name:

```bash
dev-trust qa --list
dev-trust qa --feature checkout
```

The project must have dev-trust enabled and a [feature map](#feature-map-and-specs) that links each flow to its configured [drivers](#drivers). Install the tools those drivers need. If the project defines a dev-trust environment, start it before running the flow:

```bash
dev-trust env up --cwd . --feature checkout
dev-trust qa --feature checkout
dev-trust env down --cwd . --feature checkout
```

You can also describe the task (`dev-trust qa "purchase with a credit card"`) or run every listed flow (`dev-trust qa --all`). Text matching uses the feature map and its linked specs; if there's no match or a tie, use the exact name from `--list`. For `--all`, start each listed flow's environment first if the project defines one. Add `--cwd /path/to/project` to run from another directory.

QA always runs the selected drivers fresh and does not require a clean Git tree. The command prints each result and the path to its separate QA report (typically `.git/dev-trust/qa/run-*/report.json`). Open it for driver results, recorded artifacts such as screenshots or videos, and spec coverage. A driver failure gives a nonzero exit status. QA reports do not replace the delivery run or PR evidence.

## Daily workflow for one task

This is the loop the `trust-loop` skill makes the agent follow. You can run every step by hand too.

### 1. Write the spec

Put the acceptance criteria in a Markdown file as `S1`, `S2`, … and link them to the feature in the feature map.

### 2. Implement on a branch, with tests named by spec

```bash
git checkout -b feat/trim
```

Name each test case after the spec it proves, for example `S3: trims the name`.

### 3. Check

```bash
dev-trust check --cwd .
```

```text
odd/tasks/greet.md feature-map-stale: spec odd/tasks/greet.md#S3 is linked by no feature in .dev-trust/feature-map.yaml; link it in the feature map under the feature that implements it and rerun 'dev-trust check --cwd /path/to/project'
Error: trust check: 1 guardrail violations; fix them and rerun 'dev-trust check --cwd /path/to/project'
```

Fix each line and rerun until it prints `trust check: 0 guardrail violations`. Without `--base-ref`, `check` compares the config and the baseline with the commit where your branch left the default branch. Pass `--base-ref <ref>` to compare with another revision.

### 4. Commit, then run the drivers the change affects

```bash
git add -A && git commit -m "feat(greet): trim the name"
dev-trust env up --cwd . --feature greet       # only when trust.yaml has an environment
dev-trust run --cwd . --feature greet --changed
```

```text
PASS greet (command) 0.1s
artifacts: /path/to/project/.git/dev-trust/runs/greet/20261203T125504.029855094Z
```

`--changed` runs only the drivers the feature map links to the features whose files changed since the branch left the default branch, plus drivers whose flow or definition changed. With no feature map or an unknown base, it runs every driver. Without `--changed`, `run` runs every driver.

`run` does not repeat a driver whose proof still holds. When an earlier run of the same feature passed that driver at a commit in HEAD's history, without uncommitted changes and with its artifacts intact, and the change since that commit does not affect the driver (the same rule as `--changed`), `run` prints `REUSED <driver> (<kind>) from <commit>` and copies that result and its artifacts into the new run. A driver's own flow file affects only that driver. Any other changed file outside every feature path (a subflow several flows include, shared code outside `roots`, `go.mod`, a lockfile, a Dockerfile, a stub recording), or a change to `trust.yaml` outside `drivers`, `guardrails`, `skill_evals`, `eval`, `mode`, `architecture` and `e2e_tests`, can change any driver, so it makes every driver run again; Markdown files and dev-trust's bookkeeping files (baseline, unproven specs, test changes, eval records, the feature map and the architecture map) do not. Files git ignores, such as `.env`, are not seen, as with `--changed`. So a commit that touches only a skill, a doc or another feature's files costs no rerun, and after a failure only the failed and affected drivers run again. Only the newest earlier result of a driver counts, so an older pass never hides a newer failure. A pass from a run that proves no commit (uncommitted changes, or a run killed before it recorded a manifest) does not count as the newest result, so it never hides an older reliable pass; its failures still count. A run that is killed mid-way keeps, after each driver, the manifest of the drivers that finished, so their passes stay reusable and the next run repeats only the rest. The evidence marks such a driver `PASS (reused from <commit>)`. `env up` records a fingerprint of every compose build context (the files git sees in each service's `build` folder); when the working tree no longer matches it, `run` rebuilds the images first and prints `REBUILT <feature> environment`, so drivers never test images older than the code. A run that recorded no checked environment build (an older dev-trust) is never reused. `evidence` follows the same rule for specs: a spec the run does not prove stays proven by the newest reusable passing result of a linked driver the run did not include (marked `PASS (reused from <commit>)`), so a scoped run never has to repeat a driver the change does not affect. `--fresh` runs every selected driver again. CI starts without earlier runs, so it runs every selected driver.

### 5. Build the evidence

```bash
dev-trust evidence --cwd . --feature greet --spec odd/tasks/greet.md --risk "Risk: none"
```

```text
evidence: complete, wrote /path/to/project/.git/dev-trust/evidence/greet/<timestamp>/EVIDENCE.md
```

`evidence` needs a clean, committed tree. It lists every missing part and writes nothing until all are present. `--risk` is required: `Risk: none`, or the high-risk areas the change touches.

### 6. Verify

```bash
dev-trust verify --cwd .
```

```text
trust verify: passed (c3280f17e652)
```

This is the stop hook's decision. When it blocks, read the reason and its `next` command:

```bash
dev-trust verify --cwd . --json
```

```json
{"schema":"dev-trust.delivery/v1","status":"blocked","outcome":"blocked",
 "reasons":[{"code":"proof-missing","actionable":true,
   "next":"dev-trust run --cwd /path/to/project --feature <name> --changed", "message":"..."}]}
```

What blocks delivery:

| Reason | Meaning | Fix |
|--------|---------|-----|
| a `check` violation | guardrails are not clean | fix it and rerun `check` |
| `proof-missing`: no passing run | the tree changed after the last run | `run --changed`, then `evidence` |
| `proof-missing`: a bug with no lesson | a driver failed earlier on this branch | commit a test that reproduces it and a skill, run `eval`, then `run` again |
| `proof-missing`: a spec without proof | a linked `S#` has no passing named case | add or rename the test case, rerun |
| `proof-changed` | a run artifact was edited or deleted after the run | rerun `run --changed`, then `evidence`; never touch run artifacts |

Only a failure the driver itself marks `environment` (no device, an emulator that did not boot or whose package service is not ready) needs just a rerun. So does any driver failure that a later run of that driver passes on the same commit, even after reruns that failed again, or when only Markdown or dev-trust records changed in between: the host was slow or not ready, the code was not. A failure the code had to change to pass is a bug. dev-trust decides that, not the agent.

### 7. The stop hook

In Claude Code and Codex, while delivery is blocked the stop hook answers `{"decision":"block","reason":...}` and the agent keeps working. Cursor gets `{"followup_message":...}` after a completed run. Headless Cursor never calls it; use `dev-trust agent` there (see [Using dev-trust with your agent](#using-dev-trust-with-your-agent)). It stays silent when the project is off, the proof exists, a person must decide, a usage limit was hit, or the same failure came back 3 times. Silence never means delivered. Each verdict is saved as `.git/dev-trust/delivery.json`.

### 8. Open the pull request (only when you authorize publishing)

```bash
git push -u origin feat/trim
dev-trust pr --cwd . --feature greet --spec odd/tasks/greet.md --risk "Risk: none"
```

`pr` refuses unless the branch is pushed with no unpushed commits and the evidence is complete. It runs `gh pr create` with the evidence package as the body (`--base` defaults to `main`, `--title` to the last commit subject). When the package is over GitHub's 65,536-character limit, the body holds its first sections and the rest follows as comments on the new pull request, split at section headings. It never pushes and never merges.

Once the pull request is open, `pr` shrinks the local runs, which keep a video of every flow and otherwise grow by
hundreds of MB per pull request:

| What | After `pr` |
|------|------------|
| The feature's newest run | Kept whole: `verify`, the hooks and `gate` re-check it |
| An older run a driver is still reused from by `run --changed` | Kept whole |
| Every other run of the feature | Only its `report.json` stays (lessons read failed runs) |
| The feature's evidence folders | Only the newest stays |
| Other features whose newest run tested a commit the base branch already contains | Removed with their evidence |

It prints `trust prune: freed <n> MB (...)`. A pruning error never fails `pr`; it prints the error and the command to
run again. `dev-trust prune --cwd . --feature greet [--base main]` does the same on demand. Features are recognized as
delivered by `origin/<base>` as last fetched, so pull or fetch after a merge; a squash merge is never recognized and
its runs stay until removed by hand.

### 9. Clean up

```bash
dev-trust env down --cwd . --feature greet
```

### Other commands

| Command | Use |
|---------|-----|
| `dev-trust baseline --cwd . --tighten` | Lower the baseline after fixing old violations. It can only shrink. |
| `dev-trust kit list\|show\|save\|apply` | Reuse a test setup across projects of the same stack (stored in `~/.local/share/dev-trust/kits`, or `$DEV_TRUST_KITS`). |
| `dev-trust pre-push --cwd .` | What the pre-push hook runs. |
| `dev-trust agent [--cwd .] [--max-resumes N] [--json] -- <agent command>` | Run an agent, then the delivery verdict, resuming its session while blocked. See [`dev-trust agent`](#dev-trust-agent-the-headless-wrapper). |
| `dev-trust shell-hook --agent cursor` | The Cursor shell guard. Cursor runs it from `.cursor/hooks.json`; you never run it by hand. |
| `dev-trust stop-hook --agent <claude-code\|codex\|cursor>`, `dev-trust session-hook --agent <codex\|cursor>` | The agent hooks `on` installs. |

## Skill evals

When a run finds a bug, the lesson becomes a skill. `dev-trust eval` records it, and, when you turn the loop on, proves with three models that the skill works before the agent relies on it.

```bash
dev-trust eval --cwd . --skill skills/trim-input --task evals/trim-input.md
```

### The eval loop is off by default

The eval loop is expensive. One eval runs a coordinator that writes an exam, **three candidates** on three models that each do the whole task in their own clone, a judge, and a revision of the skill, for **up to 3 iterations**: up to about 20 agent runs per skill, and every candidate is a full agentic session. A big skill or a big task can spend millions of tokens. So the loop only runs when you ask for it.

| `eval.mode` | What `dev-trust eval` does | What `check` says about the skill |
|-------------|----------------------------|-----------------------------------|
| unset or `off` (default) | Runs **no agent** (no coordinator, exam, candidates or judge) and records the skill as `unevaluated` for its current content in `.dev-trust/evals/<skill>.json`. Spends 0 tokens. | Lets that version through with a `skill-unevaluated` notice. |
| `on` | Runs the full loop below, within `eval.budget_tokens` if set. | Lets the version through once the loop passes; blocks as `skill-unproven` while it is paused or needs your decision. A version recorded `unevaluated` earlier keeps its notice until you prove it. |

With the loop off, the lesson of a bug still becomes a skill right away; the skill only carries a flag saying nobody proved it yet:

```text
trust eval: trim-input recorded as unevaluated: the eval loop is off (eval.mode in .dev-trust/trust.yaml), so no agent ran; prove it later with 'dev-trust eval --cwd . --skill skills/trim-input --task evals/trim-input.md --full'
notice: skills/trim-input/SKILL.md:1 skill-unevaluated: this version of the skill has not been through the eval loop (eval.mode is off); prove it with 'dev-trust eval --cwd . --skill skills/trim-input --task evals/trim-input.md --full'
```

A pass of the same content is never downgraded to `unevaluated`. The agents never turn the loop on, pass `--full` or raise the budget on their own (the `trust-loop` skill forbids it): spending tokens on a proof is your decision.

### Turn the eval loop on

Set `mode: on` in the `eval` section of `.dev-trust/trust.yaml`, and put a spend limit next to it:

```yaml
eval:
  mode: on
  budget_tokens: 2000000   # optional: max tokens per skill version, resumes included; 0 or unset = no limit
```

From then on every `dev-trust eval` runs the loop. There is no separate command: the setting lives in the project's config, so it is reviewed and committed like any other change.

### Turn the eval loop off

Set `mode: off`, or delete the `mode:` line (off is the default):

```yaml
eval:
  mode: off
```

`dev-trust eval` goes back to recording skills as `unevaluated`. Records that already passed stay passed. To stop a loop that is running, press Ctrl+C: the stored record is unchanged and the same command resumes it.

### Prove chosen skills later

Leave the loop off and prove only the skills worth it:

```bash
dev-trust eval --cwd . --list                     # every skill_evals entry with its status
dev-trust eval --cwd . --list --json              # the same as dev-trust.eval-list/v1
dev-trust eval --cwd . --skill skills/trim-input --task evals/trim-input.md --full   # run the loop for this one
```

`--list` prints one line per skill, such as `trust eval: skills/trim-input unevaluated (task evals/trim-input.md)`. The statuses: `passed`, `unevaluated` (flagged, never proven), `paused`, `needs-decision`, `stale` (the record is of another version of the skill), `none` (no record), `missing` (no `SKILL.md`). `--full` runs the loop whatever `eval.mode` says and still honors `eval.budget_tokens`; `--resume` always runs the loop.

### Limit what the loop spends

`eval.budget_tokens` caps what one version of a skill may spend. Before each agent run the eval adds up the tokens already spent, the runs of a paused eval of the same version included; once they reach the budget, no new run starts and the eval pauses (exit 3):

```text
trust eval: paused: the token budget is spent (2004112 of 2000000 tokens); nothing is approved while it is paused; raise eval.budget_tokens in .dev-trust/trust.yaml and rerun 'dev-trust eval --cwd . --resume'
```

Runs already going finish, so the three parallel candidates may overshoot it by one batch. A resume on a spent budget pauses again without running anything, so spending more always means raising the budget yourself. A rerun after `needs_decision` starts a fresh budget.

### How the loop works


1. A coordinator writes a fresh exam for the task, with executable checks.
2. Three candidates, one per model in `eval.models`, do the task with the skill, each in its own clone with an empty home folder.
3. A criterion passes only when its check exits 0. A judge scores each candidate 0-10, capped at `10 × passed checks ÷ total`.
4. The eval passes only when all 3 candidates score 10/10. Otherwise the coordinator revises the skill and tries again, up to 3 iterations (`--iterations 1-3`).

| Result | Exit | What to do |
|--------|------|------------|
| passed | 0 | Commit the skill, `.dev-trust/evals/<skill>.json` and `.dev-trust/evals/<skill>/`. |
| paused | 3 | The usage limit was hit: rerun `dev-trust eval --cwd . --resume` after it resets; the same exam continues. Or the token budget is spent: raise `eval.budget_tokens`, then `--resume`. |
| needs_decision | 4 | It still failed after the last iteration. A person decides. |

### Models per agent

The models belong to the agent that runs the eval. Leave `eval.models` empty to use its trio, or list 3 of its models:

| Agent | Allowed models | Default trio (the last one is the coordinator) |
|-------|----------------|-----------------------------------------------|
| `claude-code` | haiku, sonnet, opus (`claude-opus-…` IDs too) | `haiku, sonnet, opus` |
| `codex` | gpt-6, gpt-6.1, gpt-6.2 in terra, luna or sol (`gpt-6.1-terra-high`…) | `gpt-6-luna, gpt-6.1-terra, gpt-6.2-sol` |
| `cursor` | grok 4.6, grok 4.7, composer 2.5 (`cursor-grok-4.6-…`, `grok-4.7-…`, `composer-2.5…`) | `composer-2.5, cursor-grok-4.6-high, grok-4.7-high` |

A model or coordinator of another provider is refused before any agent runs. A custom `eval.agent` template has no provider: list its 3 models yourself.

### Tokens and models of every run

Every agent run of the loop is metered. See [Eval observability and metrics](#eval-observability-and-metrics).

Scores, checks and transcripts with their SHA-256 go to `.dev-trust/evals/<skill>/report.json` and `EVIDENCE.md`. It runs `claude` headless by default; `--agent codex` uses `codex exec`, and `--agent cursor` uses `cursor-agent`. A new skill that does the same job as an existing one is merged into it. Candidates run shell commands as your user: evaluate only skills you trust.

## Eval observability and metrics

Every agent run of the eval loop is recorded, so you know what each round cost and which models ran it. With the loop off, nothing runs and nothing is spent, so there is nothing to meter.

### What is recorded per run

| Field | Meaning |
|-------|---------|
| `iteration` | The round: `0` is the setup (dedupe, merge), then `1` to `3` |
| `role` | `dedupe`, `merge`, `exam` (coordinator writes the exam), `candidate`, `judge`, `revise` |
| `task` | The task file the run worked on (empty for `revise`) |
| `candidate` | The candidate's number, 1 to 3; absent for the coordinator's roles |
| `model` | The model that ran |
| `status` | `done`, `failed` or `limited` |
| `tokens` | `input` (uncached), `output`, `cache_read`, `cache_write` |
| `total_tokens` | The sum of the four, what the budget counts |
| `cost_usd` | The cost in dollars, only when the agent reports it |
| `usage_reported` | `false` when the agent did not report its usage (counted as 0) |

What each agent reports:

| Agent | Tokens | Cost |
|-------|--------|------|
| Claude Code | yes, every model the run used | yes (`total_cost_usd`) |
| Codex | yes (`turn.completed`) | no |
| Cursor | yes | no |
| Custom `eval.agent` template | no | no |

### Where to see it

**1. In the terminal, at the end of every `eval`**, even one that failed, paused or needs a decision:

```text
trust eval: usage setup: 2140 tokens in 1 call (opus)
trust eval: usage iteration 1: 1840211 tokens in 6 calls (opus, haiku, sonnet)
trust eval: usage iteration 2: 1512090 tokens in 5 calls (opus, haiku, sonnet)
trust eval: usage total: 3354441 tokens (input 41230, output 98211, cache read 3010440, cache write 204560) in 12 calls, $4.87 reported
```

**2. In `.dev-trust/evals/<skill>/report.json`**, written when the eval passes, pauses inside the iterations, or needs a decision. `calls` lists every run and `usage` holds the totals:

```json
{
  "calls": [
    {"iteration": 1, "role": "exam", "task": "evals/trim-input.md", "model": "opus", "status": "done",
     "tokens": {"input": 3120, "output": 2210, "cache_read": 40110, "cache_write": 9800},
     "total_tokens": 55240, "cost_usd": 0.21, "usage_reported": true},
    {"iteration": 1, "role": "candidate", "task": "evals/trim-input.md", "candidate": 1, "model": "haiku", "...": "..."}
  ],
  "usage": {
    "calls": 12, "total_tokens": 3354441, "cost_usd": 4.87,
    "tokens": {"input": 41230, "output": 98211, "cache_read": 3010440, "cache_write": 204560},
    "iterations": [
      {"iteration": 1, "calls": 6, "models": ["opus", "haiku", "sonnet"], "total_tokens": 1840211, "cost_usd": 2.61, "tokens": {"...": 0}}
    ]
  }
}
```

**3. In `.dev-trust/evals/<skill>/EVIDENCE.md`**, under "Token usage": one table per iteration (calls, models, tokens, input, output, cache, cost) and one row per call (iteration, role, task, candidate, model, status, tokens, cost). It is committed with the skill, so the cost of a proof shows up in the pull request.

**4. In `dev-trust eval --json`**, in the `usage` field (the same shape as `usage` in `report.json`), for scripts and CI.

**5. In a paused eval's record**, `.dev-trust/evals/<skill>.json`: `calls` keeps the runs already paid for (the budget keeps counting them on resume), and `budget_spent: true` says the budget, not the usage limit, paused it.

### Querying the metrics

```bash
R=.dev-trust/evals/trim-input/report.json
jq '.usage.total_tokens, .usage.cost_usd' $R                                   # total of the eval
jq -r '.usage.iterations[] | "\(.iteration): \(.total_tokens) tokens, \(.models|join(", "))"' $R   # per round
jq -r '.calls | group_by(.model)[] | "\(.[0].model): \(map(.total_tokens)|add)"' $R              # per model
jq -r '.calls | group_by(.role)[] | "\(.[0].role): \(map(.total_tokens)|add)"' $R                # per role
```

Use the totals to size `eval.budget_tokens`: a budget a little above the total of a typical passing eval stops a runaway one without blocking the normal ones.

## CI gate

### 1. Write the workflow

```bash
dev-trust ci init --cwd .
```

This writes `.github/workflows/dev-trust.yml`. Options: `--dev-trust-repo <https-url>` and `--dev-trust-ref <branch-or-tag>` (default `https://github.com/lutian/dev-trust` at `main`), `--force` to replace the file. If a command driver needs a toolchain, `ci init` warns so you can add it to the workflow (for example `warning: add the toolchain for command drivers to the workflow: greet (python3)`).

### 2. What the workflow does

- It runs on `pull_request_target`, so the steps come from the **base branch's** copy of the workflow. A pull request cannot change them. Merge the workflow into the default branch first.
- Read-only token (`contents: read`, `pull-requests: read`), no stored secrets, `persist-credentials: false`, no Go cache.
- Pull requests from forks **fail** in the first step. A skipped job would count as a passing required check.
- It checks the guardrails against the base before any PR code runs, then runs every driver, then `dev-trust gate`, and uploads the evidence as an artifact.

### 3. Make the check required

dev-trust never changes repository settings. On GitHub: **Settings → Rules → Rulesets → New branch ruleset**, target the default branch, enable **Require status checks to pass**, and add the check `trust`.

### 4. Exemptions

dev-trust never exempts a change by itself. Two paths let a person accept one:

| Path | Who | How |
|------|-----|-----|
| Approved review (teams) | An `OWNER`, `MEMBER` or `COLLABORATOR` of the repository who is not the PR author and not a bot | Their latest review approves the head commit. The workflow passes `--approved-by <login>` to `check` and `gate`, which report the accepted items with the approver's name. |
| Ruleset bypass (anyone) | A person on the ruleset's bypass list, such as an admin | The gate fails and they merge anyway. GitHub records the bypass. |

What an approval can and cannot accept:

| Can accept | Never accepts |
|------------|---------------|
| a disabled or loosened code rule | secrets, and any `secret_allow` addition |
| a removed or changed custom rule or comment syntax | a driver change or removal |
| a loosened new-project profile or architecture | environment or dependency changes |
| baseline growth | feature map changes that drop coverage (moved, removed, lost driver or spec link, new `ignore`) |
| a new `unproven-specs.yaml` entry | feature root, mode, `e2e_tests` or `skill_evals` changes |
| | `enabled: false` or a removed config |
| | failing drivers, specs without proof or entry, bugs without a lesson |

Locally, `--approved-by` changes only that run's output. Agents must never pass it.

A weakening from the "Can accept" column that the branch already commits does not stall local work: `check` without `--base-ref`, the pre-commit and pre-push hooks, the stop hook and `evidence` report it as a notice ending in `it is committed on this branch, so a reviewer decides it: the pull request check accepts it with --approved-by` (outcome `awaiting_approval` in JSON; `evidence` lists it as `awaiting reviewer approval`). It still blocks while its file has uncommitted changes, in `check --base-ref` (the pull request check), and whenever `CI` is set. `EVIDENCE.md` lists it under `Awaiting reviewer approval`. The pre-commit hook still blocks committing a new entry, so the user commits it and the reviewer decides it.

## Exit codes and JSON output

| Outcome | Exit | Meaning |
|---------|------|---------|
| `passed`, `skipped` | 0 | Done. |
| `failed`, `blocked` | 1 | An agent can fix it. |
| `usage_error` | 2 | A wrong flag or argument. The message names it and shows that command's usage. |
| `paused` | 3 | A usage limit. Rerun after it resets. |
| `needs_decision` | 4 | A person must decide. |

```bash
$ dev-trust check --cwd . --jsn
Error: dev-trust check: unknown flag --jsn; usage: dev-trust check --cwd <project-root> [--base-ref <ref>] [--approved-by <login>] [--json]
$ echo $?
2
```

`--json` prints one object with a `schema` and an `outcome`:

| Command | Schema |
|---------|--------|
| `check` | `dev-trust.check/v1` (`violations[]`) |
| `run` | `dev-trust.run/v1` (with nothing to run: the base and an empty driver list) |
| `evidence` | `dev-trust.evidence/v1` (`missing[]`) |
| `verify` | `dev-trust.delivery/v1` (`status`, `reasons[]`) |
| `agent` | `dev-trust.delivery/v1`, the final verdict; the agent's output goes to stderr |
| `eval` | `dev-trust.eval-result/v1` |
| `env up` | `dev-trust.env/v1` (`ports`) |
| `pr` | `dev-trust.pr/v1` (`url`) |
| `kit list` | `dev-trust.kits/v1` |

Each violation and delivery reason has `actionable` (an agent can fix it) and `next` (the exact command that fixes or rechecks it). When a command fails before its report (not a git work tree, a malformed config), it still prints one object with `schema`, `outcome` and `error`.

## Limits and security notes

- **Local evidence is not tamper-proof.** The run manifest catches artifacts changed after a run, but someone with write access to `.git/dev-trust/` can forge a run or `evidence.json`. CI's own run is the authority; make the `trust` check required.
- **PR code shares the CI runner.** The guardrail check runs before any PR code, but after that the PR's code (package scripts, command drivers, `env up`) runs on the same runner and could tamper with later steps. `pull_request_target` also shares the default branch's cache scope. Review what a pull request changes.
- **Headless Cursor** (`cursor-agent -p`) does not run the stop hook. Run it through `dev-trust agent`; the shell guard, the git hooks and CI back it up. See [Cursor](#cursor).
- **The Cursor shell guard reads command text.** `bash script.sh`, `source`, `git commit -n`, `-c core.hooksPath` after delivery passes, encoded or downloaded input fed to `sh`, and words built from variables still get past it. The pre-push hook and the required CI check are the backstops.
- **Codex** skips the hooks until you approve them with `/hooks`, and its sandbox needs `.git` as a writable root. See [Codex](#codex).
- **Evals run agents as your user.** Evaluate only skills you trust.
- Files over 1 MiB or with NUL bytes are not checked by the guardrails.

## Troubleshooting

| You see | Fix |
|---------|-----|
| `dev-trust: dev-trust is not on PATH` (from a git hook) | Add `$(go env GOPATH)/bin` to `PATH`, or `dev-trust hooks uninstall --cwd .`. |
| `feature-roots-required` | New mode: set `guardrails.feature_roots` to the folders whose children are features. |
| `feature-map-stale: the feature map is missing` | Create `.dev-trust/feature-map.yaml` and set `feature_map:` in `trust.yaml`. |
| `feature-map-stale: spec … is linked by no feature` | Add the spec to the feature that implements it. |
| `feature-without-test` | Add a test next to the feature's code with a recognizable test declaration (`def test_…(`, `func Test…(`, `it(`, `@Test`, …). |
| `architecture-missing` (legacy mode) | Extract `.dev-trust/architecture.yaml` with the `trust-architecture` skill and set `architecture:` in `trust.yaml`. |
| `comment-syntax-unknown` | Declare the extension under `guardrails.comment_syntax`. |
| `import-syntax-unknown` | Declare the extension under `guardrails.import_syntax`, or `patterns: []` when the language has no imports. |
| `cursor-guard-missing` | `.cursor/hooks.json` no longer runs the shell guard. Run `dev-trust on --cwd .` to put it back. |
| `guardrails-weakened`, `baseline-growth` | Undo the change that weakened the guard, or get an approving review in CI if it is approvable. |
| `guardrails-weakened` (notice, `awaiting_approval`) | Not a block locally: the branch commits an approvable weakening, and the pull request check decides it with `--approved-by`. Keep working. |
| `e2e-test-changed` | Restore the test, or add an entry to `.dev-trust/test-changes.yaml` naming the spec. |
| `skill-unproven` | Run the `dev-trust eval` command the message gives. |
| `skill-unevaluated` (notice) | Not a block: the skill was recorded while `eval.mode` was off. Prove it with the `--full` command it gives when the tokens are worth it. |
| `skill-outdated` (notice) | Not a block: the project keeps an earlier version of a skill dev-trust ships. Replace it with the copy `dev-trust on` installs in your agent's skills folder. |
| `the eval needs 3 candidates on 3 distinct models` | Set `eval.models` to 3 distinct models, or remove it to use the agent's trio. |
| `eval.models: "…" is not a <agent> model` | List models of the agent that runs the eval, or remove `eval.models` to use its trio. |
| `secret`, `credential-file` | Remove it, read it from the environment, and rotate it. |
| `proof-missing` | Follow its `next`: usually `run --changed`, then `evidence`. |
| `proof-changed` | Rerun the driver; never edit run artifacts. |
| `trust pr: <branch> is not pushed` | `git push -u origin <branch>`, then rerun `pr`. |
| Videos rejected / `ffprobe` missing | Install FFmpeg so `ffprobe` is on `PATH`. |
| Codex agent cannot commit | Add the `writable_roots` line shown by `on` to `~/.codex/config.toml`. |
| Codex stop hook never runs | Open `codex`, type `/hooks`, and trust the `dev-trust session-hook` and `dev-trust stop-hook` entries. |
| Cursor stops at "Workspace Trust Required" | Accept it once in the project. `--force` does not skip it. |
| Claude Code says "stop hook problem" | Expected on every block. Read the reason; the agent continues. |
| `dev-trust agent` stops with an unsafe session id | The agent printed an id dev-trust will not pass on. Rerun; report it if it repeats. |

## Uninstall

### From one project

```bash
dev-trust off --cwd .                 # enabled: false, git hooks and Cursor shell guard removed
rm -rf .dev-trust .git/dev-trust      # optional: config, evals and local runs
rm -f .github/workflows/dev-trust.yml # optional: the CI gate
```

### From your user

`off` keeps the user-level hooks and skills because other projects may use them. To remove them:

1. Delete the dev-trust hook entries (the commands that start with `dev-trust stop-hook` or `dev-trust session-hook`) from `~/.claude/settings.json`, `~/.codex/hooks.json` and `~/.cursor/hooks.json`.
2. Remove the skills and the Cursor rule:

   ```bash
   rm -rf ~/.claude/skills/trust-{loop,feedback-loop,feature-map,architecture}
   rm -rf ~/.codex/skills/trust-{loop,feedback-loop,feature-map,architecture}
   rm -rf ~/.cursor/skills/trust-{loop,feedback-loop,feature-map,architecture}
   rm -f ~/.cursor/rules/dev-trust.mdc
   ```

   If `on` saved one of your own skills as `SKILL.md.before-dev-trust`, move it back to `SKILL.md` instead.
3. Remove the stack kits and the binary:

   ```bash
   rm -rf ~/.local/share/dev-trust
   rm -f "$(go env GOPATH)/bin/dev-trust"
   ```
