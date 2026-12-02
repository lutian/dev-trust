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

The loop runs until the task has verified local evidence; publish a pull request only when separately authorized. Do not ask the user about anything the loop can resolve. Every block that `dev-trust` prints says what is wrong and gives the exact command to run next: do that, then check again.

Stop and report to the user only when:

- a message says `needs your decision` (a skill or a skill merge still failed after its last iteration), or
- `trust eval` says it was paused by the usage limit: say so, and rerun the same command once the limit resets.

The project `mode` in `.dev-trust/trust.yaml` decides how you build. `new`: follow the agent-optimized profile, every base rule applies. `legacy`: follow the architecture the project already has (its folders, layers and patterns), not the base style; base rules apply only when `guardrails.enable` lists them. Never change the mode to escape a rule.

Never put a secret in the code or commit a credential file: read secrets from the environment or a secret manager. A `secret` or `credential-file` block means remove it and tell the user to rotate it.

Never make a block go away by weakening the guard: do not disable a rule, raise the baseline, delete or loosen an E2E test, or remove a driver, a dependency, a feature root, or a `skill_evals` entry. `trust check` reports each of those as `guardrails-weakened` or `baseline-growth`, and that block is fixed by undoing the change.

## The Loop

1. Make the change for the task, with its tests.
2. Run `dev-trust check --cwd <project-root>`.
3. Fix every line it prints, then go back to step 2:

   | Rule | What you do |
   |------|-------------|
   | a guardrail (`no-code-comments`, `feature-isolation`, `custom-*`, ...) | fix the code that breaks it |
   | `baseline-growth`, `guardrails-weakened` | undo the change that grew the baseline or weakened the guard |
   | `feature-map-stale` | update the feature map with `trust-feature-map` |
   | `e2e-test-changed` | if the edit is required by a spec, add the entry to `.dev-trust/test-changes.yaml` naming that spec; otherwise restore the test |
   | `stub-contract-drift` | fix the recording so it matches the OpenAPI contract, or fix the contract when the service really changed |
   | `skill-unproven` | run the `dev-trust eval` command the message gives, then commit the skill and `.dev-trust/evals/<skill>.json` |

4. When `trust check` is clean, prove the feature with `trust-feedback-loop`: `dev-trust env up --cwd <project-root> --feature <name>`, `dev-trust run --cwd <project-root> --feature <name> --changed`, and fix the code until every driver it runs passes. `--changed` runs only the drivers the feature map links to what you touched. Every `S#` of the features you touched needs a passing test case named with it (`S3: ...`), or the stop hook sends you back. The proof opens the real application. A page drawn for the test is not the proof.
5. Run `dev-trust evidence --cwd <project-root> --feature <name> --spec <spec-file> --risk "<summary>"`. Each missing part it lists is another block: fix it and rerun. A playwright or android driver leaves a video and a screenshot of the real screen; a text log is not evidence. On Cursor, the stop hook sends you back until that recording exists for the current tree. Do not skip `trust-feedback-loop` or `trust-feature-map`. A missing feature map fails `trust check`.
6. Commit the feature branch when the task authorizes commits. Push and open a pull request only with separate authorization for publishing; then run `dev-trust pr --cwd <project-root> --feature <name> --spec <spec-file> --risk "<summary>"`. Never merge: merging is the user's step.

## When the Loop Was Wrong

A proof that was not the real screen, or a text log used as evidence, means this loop was wrong. Revise `trust-feedback-loop` with what the real flow required, add that skill and a task that reproduces the miss to `skill_evals`, and run `dev-trust eval`. Then run the real flow again. Do not keep the bad proof.

## When a Run Finds a Bug

A driver that fails on your branch found a bug, and the bug is a lesson for the next task. Evidence and delivery stay blocked until, after the failing commit, you commit a test that reproduces the bug and a skill so it does not happen again, and a later run passes. Only a failure the driver marks `environment` (no device, an emulator that did not boot) needs just a rerun; dev-trust decides that, not you. Write the lesson as a skill, and add its folder and the task that reproduces the bug to `skill_evals` in `.dev-trust/trust.yaml`. Then run `dev-trust eval`; inside Codex, select the Codex agent explicitly if the session does not auto-select it. Inside Cursor the exam runs cursor-agent; inside Codex it runs codex exec; inside Claude Code it runs claude headless. If the new skill does the same job as an existing one, the eval merges it into that skill and proves the merge on both tasks. You do not choose.

## Commands

```bash
dev-trust check --cwd <project-root>
dev-trust eval --cwd <project-root> --skill <skill-folder> --task <task-file>
dev-trust run --cwd <project-root> --feature <name> --changed
dev-trust evidence --cwd <project-root> --feature <name> --spec <spec-file> --risk "<summary>"
dev-trust pr --cwd <project-root> --feature <name> --spec <spec-file> --risk "<summary>"
```
