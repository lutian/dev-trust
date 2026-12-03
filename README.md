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
5. [Configuration: `.dev-trust/trust.yaml`](#configuration-dev-trusttrustyaml)
6. [Daily workflow for one task](#daily-workflow-for-one-task)
7. [Skill evals](#skill-evals)
8. [CI gate](#ci-gate)
9. [Exit codes and JSON output](#exit-codes-and-json-output)
10. [Limits and security notes](#limits-and-security-notes)
11. [Troubleshooting](#troubleshooting)
12. [Uninstall](#uninstall)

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
| On demand | `dev-trust verify` | The same verdict for runtimes without a stop hook. |
| Git hooks | pre-commit, pre-push | `dev-trust check` runs before each commit and push. |
| CI | `dev-trust gate` | The required check on the pull request. This is the authority. |

The agent never merges. A pull request is opened only with your authorization, and you merge.

## Requirements

| Need | When |
|------|------|
| Go 1.25.10 or newer (from `go.mod`) | Always, to install dev-trust. |
| git | Always. dev-trust works on git work trees. |
| `gh` (GitHub CLI), logged in | Only for `dev-trust pr`. |
| Node.js and Playwright | Only for `kind: playwright` drivers. |
| Android SDK, an emulator (AVD) and Maestro | Only for `kind: android` drivers. |
| Docker with Compose | Only when `trust.yaml` has an `environment` (`dev-trust env up`). |
| FFmpeg (`ffprobe` on `PATH`) | Only for drivers with screens: videos must decode. |
| Claude Code, Codex or Cursor CLI | Only for the agent hooks, and for `dev-trust eval`. |

## Install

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
| Installs the stop hook and the four skills (`trust-loop`, `trust-feedback-loop`, `trust-feature-map`, `trust-architecture`) for each runtime you have | your home folder, see below |

A runtime counts as present when its config folder exists, or when its command (`claude`, `codex`, `cursor-agent`) is on `PATH`. In that case `on` creates the folder.

| Runtime | Files `on` writes in your home folder |
|---------|---------------------------------------|
| Claude Code | `~/.claude/settings.json` (Stop hook), `~/.claude/skills/trust-*/` |
| Codex | `~/.codex/hooks.json` (SessionStart and Stop hooks), `~/.codex/skills/trust-*/` (`$CODEX_HOME` when set) |
| Cursor | `~/.cursor/hooks.json` (sessionStart and stop hooks), `~/.cursor/skills/trust-*/`, `~/.cursor/rules/dev-trust.mdc` |

These hooks and skills are **user-level**: one install serves every project. In a project where dev-trust is off, they do nothing. `on` is idempotent. If you edited a shipped skill, `on` keeps your copy as `SKILL.md.before-dev-trust` and tells you so. `on` warns when `dev-trust` is not on `PATH`, because the hooks would fail.

#### Notes per runtime (printed by `on`)

- **Codex hook trust.** Codex runs only hooks you trust, and `on` never writes that trust. Open `codex` once in the project and approve the dev-trust hooks when it asks. Use `--dangerously-bypass-hook-trust` only in a disposable sandbox.
- **Codex sandbox.** The workspace-write sandbox keeps `.git` read-only, so the agent cannot commit or record runs. Add this line at the top of `~/.codex/config.toml`, before any `[table]`, or pass it to codex with `-c`:

  ```toml
  sandbox_workspace_write.writable_roots = ["/path/to/your/project/.git"]
  ```

- **Headless Cursor.** `cursor-agent -p` runs the session hook but not the stop hook. In headless Cursor, delivery rests on the always-on rule `dev-trust.mdc`, `dev-trust verify`, the git hooks and the CI gate. In the Cursor editor, the stop hook cannot block: it sends the gap back as the next message.

### Off

```bash
dev-trust off --cwd /path/to/your/project
```

`off` sets `enabled: false` and removes the project's git hooks. It keeps the config, the evidence and the user-level hooks and skills. Run `on` again to switch it back.

On a branch, turning the layer off counts as a weakened guardrail against the default branch, so `dev-trust check` and the CI gate still report it. An approval cannot accept it.

### Other per-project commands

```bash
dev-trust status --cwd .                      # enabled or disabled, and the mode
dev-trust init --cwd .                        # create the config only; never replaces one
dev-trust hooks install --cwd .               # (re)install only the git hooks
dev-trust hooks uninstall --cwd .             # remove only the git hooks
```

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
```

- `no-code-comments` reads every source file in about 50 languages. A doc comment counts only right above a declaration, outside a function body. In Go, its first word must be the declared name.
- A source file whose extension has no known comment syntax fails as `comment-syntax-unknown` until `comment_syntax` declares it.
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
  agent: [claude, -p, --model, "{model}"]   # optional; must contain {model}
  models: [haiku, sonnet, opus]             # exactly 3 distinct models
  coordinator: sonnet                       # writes exams, judges; default: last model
  limit_patterns: ["usage limit reached"]   # output that means "usage ran out"
```

A changed `SKILL.md` listed in `skill_evals` blocks `check` as `skill-unproven` until its current content passes an eval. See [Skill evals](#skill-evals).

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

Only a failure the driver itself marks `environment` (no device, an emulator that did not boot) needs just a rerun. dev-trust decides that, not the agent.

### 7. The stop hook

In Claude Code and Codex, while delivery is blocked the stop hook answers `{"decision":"block","reason":...}` and the agent keeps working. It stays silent when the project is off, the proof exists, a person must decide, a usage limit was hit, or the same failure came back 3 times. Silence never means delivered. Each verdict is saved as `.git/dev-trust/delivery.json`.

### 8. Open the pull request (only when you authorize publishing)

```bash
git push -u origin feat/trim
dev-trust pr --cwd . --feature greet --spec odd/tasks/greet.md --risk "Risk: none"
```

`pr` refuses unless the branch is pushed with no unpushed commits and the evidence is complete. It runs `gh pr create` with the evidence package as the body (`--base` defaults to `main`, `--title` to the last commit subject). It never pushes and never merges.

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

## Skill evals

When a run finds a bug, the lesson becomes a skill, and a skill must prove it works before the agent relies on it.

```bash
dev-trust eval --cwd . --skill skills/trim-input --task evals/trim-input.md
```

How it works:

1. A coordinator writes a fresh exam for the task, with executable checks.
2. Three candidates, one per model in `eval.models`, do the task with the skill, each in its own clone with an empty home folder.
3. A criterion passes only when its check exits 0. A judge scores each candidate 0-10, capped at `10 × passed checks ÷ total`.
4. The eval passes only when all 3 candidates score 10/10. Otherwise the coordinator revises the skill and tries again, up to 3 iterations (`--iterations 1-3`).

| Result | Exit | What to do |
|--------|------|------------|
| passed | 0 | Commit the skill, `.dev-trust/evals/<skill>.json` and `.dev-trust/evals/<skill>/`. |
| paused | 3 | The usage limit was hit. Rerun `dev-trust eval --cwd . --resume` after it resets; the same exam continues. |
| needs_decision | 4 | It still failed after the last iteration. A person decides. |

Scores, checks and transcripts with their SHA-256 go to `.dev-trust/evals/<skill>/report.json` and `EVIDENCE.md`. It runs `claude` headless by default; `--agent codex` uses `codex exec`, and `--agent cursor` uses `cursor-agent`. A new skill that does the same job as an existing one is merged into it. Candidates run shell commands as your user: evaluate only skills you trust.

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
| `eval` | `dev-trust.eval-result/v1` |
| `env up` | `dev-trust.env/v1` (`ports`) |
| `pr` | `dev-trust.pr/v1` (`url`) |
| `kit list` | `dev-trust.kits/v1` |

Each violation and delivery reason has `actionable` (an agent can fix it) and `next` (the exact command that fixes or rechecks it). When a command fails before its report (not a git work tree, a malformed config), it still prints one object with `schema`, `outcome` and `error`.

## Limits and security notes

- **Local evidence is not tamper-proof.** The run manifest catches artifacts changed after a run, but someone with write access to `.git/dev-trust/` can forge a run or `evidence.json`. CI's own run is the authority; make the `trust` check required.
- **PR code shares the CI runner.** The guardrail check runs before any PR code, but after that the PR's code (package scripts, command drivers, `env up`) runs on the same runner and could tamper with later steps. `pull_request_target` also shares the default branch's cache scope. Review what a pull request changes.
- **Headless Cursor** (`cursor-agent -p`) does not run the stop hook. Rely on `dev-trust verify`, the git hooks and CI.
- **Codex** runs only hooks you approved, and its sandbox needs `.git` as a writable root. See [Notes per runtime](#notes-per-runtime-printed-by-on).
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
| `guardrails-weakened`, `baseline-growth` | Undo the change that weakened the guard, or get an approving review in CI if it is approvable. |
| `e2e-test-changed` | Restore the test, or add an entry to `.dev-trust/test-changes.yaml` naming the spec. |
| `skill-unproven` | Run the `dev-trust eval` command the message gives. |
| `the eval needs 3 candidates on 3 distinct models` | Set `eval.models` to 3 distinct models. |
| `secret`, `credential-file` | Remove it, read it from the environment, and rotate it. |
| `proof-missing` | Follow its `next`: usually `run --changed`, then `evidence`. |
| `proof-changed` | Rerun the driver; never edit run artifacts. |
| `trust pr: <branch> is not pushed` | `git push -u origin <branch>`, then rerun `pr`. |
| Videos rejected / `ffprobe` missing | Install FFmpeg so `ffprobe` is on `PATH`. |
| Codex agent cannot commit | Add the `writable_roots` line shown by `on` to `~/.codex/config.toml`. |
| Codex stop hook never runs | Open `codex` in the project and approve the dev-trust hooks. |

## Uninstall

### From one project

```bash
dev-trust off --cwd .                 # enabled: false, git hooks removed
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
