---
name: trust-loop
description: "Deliver a task in dev-trust's loop until it is proven, without asking the user. Trigger: a project with .dev-trust/trust.yaml and a task to deliver."
license: Apache-2.0
metadata:
  author: lutian
  version: "1.0"
---

## When to Use

Load this skill when a project has `.dev-trust/trust.yaml` and you build, fix, or change anything in it. It is the outer loop: `trust-feedback-loop` proves the feature, `trust-feature-map` keeps the map current, and this skill drives both until the task is delivered.

## The Rule

The loop runs until the task has verified local evidence; publish a pull request only when separately authorized. Do not ask the user about anything the loop can resolve. Every block that `dev-trust` prints says what is wrong and gives the exact command to run next: do that, then check again. With `--json`, each violation and delivery reason carries that command in `next` and says in `actionable` whether you can fix it; the stop hook says each rule once as `[rule] message` with the root-relative paths it applies to.

Stop and report to the user only on a condition in [Stop Conditions](#stop-conditions). That list is the only one: `trust-feedback-loop` and every other trust skill use it too.

The project `mode` in `.dev-trust/trust.yaml` decides how you build. `new`: follow the agent-optimized profile, every base rule applies. `legacy`: follow the architecture the project already has (its folders, layers and patterns), not the base style; base rules apply only when `guardrails.enable` lists them. Never change the mode to escape a rule.

Never put a secret in the code or commit a credential file: read secrets from the environment or a secret manager. A `secret` or `credential-file` block means remove it and tell the user to rotate it.

Never make a block go away by weakening the guard: do not disable a rule, raise the baseline, delete or loosen an E2E test, or remove a driver, a dependency, a feature root, or a `skill_evals` entry. `trust check` reports each of those as `guardrails-weakened` or `baseline-growth`, and that block is fixed by undoing the change. Only a person accepts one: in CI, an approving review by an owner, member or collaborator other than the pull request's author makes the workflow pass `--approved-by <login>`, and the check reports it as `accepted`. An approval accepts only a disabled or loosened code rule, a removed or changed custom rule, a loosened architecture, baseline growth and a new `unproven-specs.yaml` entry. It never accepts a `secret_allow` addition, a driver, environment, dependency, feature map (moved, removed, or edited so it drops coverage), feature root, mode, `e2e_tests` or `skill_evals` change, `enabled: false` or a removed configuration: restore those from the base. Never pass `--approved-by` yourself.

## The Loop

1. Make the change for the task, with its tests.
2. Run `dev-trust check --cwd <project-root>`.
3. Fix every line it prints, then go back to step 2:

   | Rule | What you do |
   |------|-------------|
   | a guardrail (`no-code-comments`, `feature-isolation`, `custom-*`, ...) | fix the code that breaks it; `no-code-comments` holds in every language: name the code instead of commenting it. `feature-isolation` holds in every stack: import another feature only from its top folder, never from a folder nested inside it. A doc comment (`///`, `/** */`) counts only right above a declaration, never inside a function body; in Go the comment's first word must be the declared name |
   | `comment-syntax-unknown` | declare the file's real comment markers under `guardrails.comment_syntax` in `.dev-trust/trust.yaml`, as the message shows, then rerun the check |
   | `import-syntax-unknown` | `feature-isolation` and the architecture check read imports in any stack; this language has no reader. Declare its real import form under `guardrails.import_syntax` in `.dev-trust/trust.yaml`, as the message shows (`patterns` capture the imported name, `separator` splits it into folders, `roots` are the folders it is relative to), then rerun the check |
   | `baseline-growth`, `guardrails-weakened` | undo the change that grew the baseline or weakened the guard |
   | `feature-map-stale` | update the feature map with `trust-feature-map` |
   | `e2e-test-changed` | if the edit is required by a spec, add the entry to `.dev-trust/test-changes.yaml` naming that spec; otherwise restore the test |
   | `stub-contract-drift` | fix the recording so it matches the OpenAPI contract, or fix the contract when the service really changed |
   | `skill-unproven` | run the `dev-trust eval` command the message gives; with `eval.mode` off (the default) it only records the skill as `unevaluated` and `check` then passes with a `skill-unevaluated` notice (it runs the models of the agent that runs it: `eval.models` of `.dev-trust/trust.yaml` lists 3 of them, or is empty for the agent's default trio; a paused eval resumes with `dev-trust eval --cwd <root> --resume`), then commit the skill, `.dev-trust/evals/<skill>.json` and the evidence in `.dev-trust/evals/<skill>/` |
   | `secret`, `credential-file` | remove the secret or the file, read it from the environment, and tell the user to rotate it |
   | `architecture-missing`, `architecture-violation` | follow `trust-architecture` |
   | `project-mode`, `feature-roots-required`, `file-too-long`, `generic-folder`, `feature-without-test`, `feature-without-driver` | fix the code or the map as the message says; `feature-without-driver` is fixed with `trust-feedback-loop` |

4. When `trust check` is clean, prove the feature with `trust-feedback-loop`: `dev-trust env up --cwd <project-root> --feature <name>` when `trust.yaml` has an `environment`, then `dev-trust run --cwd <project-root> --feature <name> --changed`, and fix the code until every driver it runs passes. `--changed` runs only the drivers the feature map links to what you touched. Every `S#` of the features you touched needs a passing test case named with it (`S3: ...`), or the stop hook sends you back. The proof opens the real application. A page drawn for the test is not the proof.
5. Run `dev-trust evidence --cwd <project-root> --feature <name> --spec <spec-file> --risk "<summary>"` on a clean, committed tree (see [Choosing the Arguments](#choosing-the-arguments)). Each missing part it lists is another block: fix it and rerun. A driver with screens (`playwright`, `android`, or `command` with `ui: true`) must leave both a video and a screenshot of the real screen; a text log is not evidence. Videos must decode with `ffprobe` (FFmpeg on `PATH`) and screenshots must decode as images; a missing `ffprobe` blocks the proof, and installing it needs the user's approval. Do not skip `trust-feedback-loop` or `trust-feature-map`. A missing feature map fails `trust check`.

   The stop hook checks the same bar on every runtime: after `trust check` passes, it requires a passing run and evidence for the current clean commit, with both video and screenshot for screen drivers, and a run whose artifacts still match its manifest (an artifact edited or deleted after the run blocks as `proof-changed`: rerun the `dev-trust run ... --changed` command it gives, then `dev-trust evidence`; never touch a run's artifacts), and records the verdict (`passed`, `blocked` or `paused`) in `delivery.json` under the git directory's `dev-trust/` folder. Claude Code and Codex block the stop. On Cursor the hook cannot block: when your turn completes, it sends the gap back as the next message (the `stop` entry in Cursor's `hooks.json`), and the always-on rule `dev-trust.mdc` plus a `sessionStart` hook state the same bar. Treat that message as a block and keep going.

   Headless `cursor-agent -p` never runs the stop hook. There the user runs you inside `dev-trust agent -- cursor-agent -p "<task>"`: when you exit, it decides the same verdict and resumes your chat with a message that starts with `dev-trust: delivery is still blocked` and lists each reason with its `next` command. Treat it exactly like a stop-hook block: run each `next` command, fix what it reports, and finish only when `dev-trust verify --cwd <project-root>` passes. Inside Cursor a shell guard denies `git push`, `gh pr create` and `gh pr merge` while delivery is not passed; the denial lists the same reasons. It also denies `--no-verify` on a commit or push, even after delivery passes. Do not route around it (another shell, an alias, a wrapper, a script, `--no-verify`, deleting `.cursor/hooks.json`, which `dev-trust check` reports as `cursor-guard-missing`): prove the change, then push.
6. Commit the feature branch when the task authorizes commits. Push and open a pull request only with separate authorization for publishing; then run `dev-trust pr --cwd <project-root> --feature <name> --spec <spec-file> --risk "<summary>"`. Never merge: merging is the user's step.

## When the Loop Was Wrong

A proof that was not the real screen, or a text log used as evidence, means this loop was wrong. Revise `trust-feedback-loop` with what the real flow required, add that skill and a task that reproduces the miss to `skill_evals`, and run `dev-trust eval`. Then run the real flow again. Do not keep the bad proof.

## When a Run Finds a Bug

A driver that fails on your branch found a bug, and the bug is a lesson for the next task. Evidence and delivery stay blocked until, after the failing commit, you commit a test that reproduces the bug and a skill so it does not happen again, and a later run passes. Only a failure the driver marks `environment` (no device, an emulator that did not boot or whose package service is not ready), or a failure that a later run of that driver passes on the same commit or with only Markdown or dev-trust records changed in between, needs just a rerun; dev-trust decides that, not you. Write the lesson as a skill, and add its folder and the task that reproduces the bug to `skill_evals` in `.dev-trust/trust.yaml`. Then run `dev-trust eval`. With `eval.mode` off (the default) it runs no agent and records the skill as `unevaluated`; `check` lets it through with a `skill-unevaluated` notice. Never pass `--full`, turn `eval.mode` on, or raise `eval.budget_tokens` yourself: the user decides when a proof is worth its tokens. With `eval.mode: on` it runs the proof loop; inside Codex, pass `--agent codex` if the session does not auto-select it. Inside Cursor the exam runs cursor-agent; inside Codex it runs codex exec; inside Claude Code it runs claude headless. If the new skill does the same job as an existing one, the eval merges it into that skill and proves the merge on both tasks. You do not choose.

## Stop Conditions

This is the one list of reasons to stop and ask the user (S0). Anything else is a block you fix and recheck.

1. A line says `needs your decision`: a skill, or a merge of two skills, still failed after its last `trust eval` iteration.
2. `trust eval` says it was paused by the usage limit: say so, and rerun the same command once the limit resets. Paused because the token budget is spent: say so with the spend it printed; only the user raises `eval.budget_tokens`.
3. The spec itself is wrong, or two specs contradict each other. Never change the expectation to make a test pass.
4. You need to install something (an SDK, emulator, browser, package manager, `ffprobe`): say what and why, and wait for approval.
5. A spec no driver can prove (for example a docs-only `S#`). Only an entry already in `.dev-trust/unproven-specs.yaml` on the base revision justifies it; one you add is `guardrails-weakened`, so the user decides.
6. A driver failure marked `environment` (no device, an emulator that did not boot) comes back after a rerun and you cannot fix the environment.
7. The stop hook let you stop after sending back the same unchanged failure 3 times: report that failure and what you tried. Its silence never means delivered.
8. The task is delivered locally and publishing (push, pull request) is not authorized: report the evidence path and stop. Never merge.

## Choosing the Arguments

- `--feature <name>`: the name of the run and its Docker environment, lowercase letters, digits and dashes. Use the feature-map feature the task changes, and the same name for `env up`, `run`, `evidence`, `pr` and `env down`. A `--changed` run already covers every driver the change affects, so one name per task is enough. Every name with a passing run on the current commit also needs its evidence.
- `--spec <spec-file>`: the project-relative ODD document of the task. Every line that starts with `-`, `*` or `#` followed by `S<n>` is a spec, and every one of them must be proven by a passing case in a driver the feature map links to `<spec-file>#S<n>`, or justified in `.dev-trust/unproven-specs.yaml`.
- `--risk "<summary>"`: required. `Risk: none`, or the high-risk items this change touches (data, security, contracts others consume, concurrency, delivery or environment, no test would catch a regression).

`.dev-trust/unproven-specs.yaml` (unknown fields are rejected; an entry needs both fields):

```yaml
version: 1
specs:
  - spec: odd/tasks/guests.md#S7   # <file>#S<n>
    reason: docs-only; no screen or route to drive
```

## Machine-Readable Output

| Command | JSON |
|---------|------|
| `dev-trust check --cwd <project-root> --json` | `dev-trust.check/v1`: `violations[]` with `path`, `line`, `rule`, `message` |
| `dev-trust run --cwd <project-root> --feature <name> --json` | `dev-trust.run/v1`: the run report |
| `dev-trust kit list --cwd <project-root> --json` | `dev-trust.kits/v1`: the kits and which fit |

When one of these stops before its report (not a git work tree, a malformed config), it still prints one object with `schema`, `outcome` and `error`. Other commands print text; read the lines they print.

## Commands

```bash
dev-trust check --cwd <project-root> [--json]
dev-trust eval --cwd <project-root> --skill <skill-folder> --task <task-file> [--agent claude-code|codex|cursor]
dev-trust env up|down --cwd <project-root> --feature <name>
dev-trust run --cwd <project-root> --feature <name> --changed [--json]
dev-trust evidence --cwd <project-root> --feature <name> --spec <spec-file> --risk "<summary>"
dev-trust pr --cwd <project-root> --feature <name> --spec <spec-file> --risk "<summary>"
dev-trust verify --cwd <project-root> [--json]
```
