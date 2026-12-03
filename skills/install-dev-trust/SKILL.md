---
name: install-dev-trust
description: "Install dev-trust for the user and turn it on in a project, end to end. Trigger: the user asks an agent to install, set up or enable dev-trust."
---

# Install dev-trust

You install dev-trust on the user's machine and turn it on in the project they name. Work through the steps in order. Run each command yourself and check its result before going on. Ask the user only at the points marked **Ask**.

## 1. Find the project

- The project is the git work tree the user named, or the current directory when they named none.
- Confirm it with `git -C <project> rev-parse --show-toplevel`. Use the printed path as `<root>` from here on.
- If it is not a git work tree, **Ask** which project to use. Never run `git init` on your own.

## 2. Check the requirements

- `go version` must print Go 1.25.10 or newer.
  - If Go is missing or older, **Ask** before installing or upgrading it, because that changes the machine. Point the user to https://go.dev/dl/.
- `git --version` must work.
- Optional tools (`gh`, Node.js and Playwright, Android SDK and Maestro, Docker, `ffprobe`) are needed only by the drivers that use them. Do not install them now.

## 3. Install the binary

```bash
go install github.com/lutian/dev-trust/cmd/dev-trust@latest
```

If you are inside a clone of the dev-trust repository, `go install ./cmd/dev-trust` from its root does the same.

## 4. Put it on PATH

- The hooks call `dev-trust` by name, so it must be on `PATH`. Check with `command -v dev-trust`.
- If that prints nothing, the binary is in `$(go env GOBIN)`, or in `$(go env GOPATH)/bin` when GOBIN is empty.
  - Add `export PATH="$(go env GOPATH)/bin:$PATH"` (or the GOBIN folder) to the user's shell profile: `~/.bashrc`, `~/.zshrc` or `~/.profile`.
  - Add it only if the line is not already there, and tell the user which file you changed.
- Then check `dev-trust help` exits 0.

## 5. Turn it on

```bash
dev-trust on --cwd <root>
```

Read everything `on` prints and act on it:

- **"not on PATH"**: go back to step 4.
- **Codex hook approval**: you cannot approve hooks for the user.
  - Tell them: open `codex`, type `/hooks`, and trust the `dev-trust session-hook` and `dev-trust stop-hook` entries. This is needed once per machine.
  - Until they do, Codex skips the hooks.
  - For headless runs, tell them to use `dev-trust agent -- codex exec "<task>"`: it checks delivery after Codex stops and resumes the session while it is blocked, with or without the hooks.
- **Codex sandbox**: the line `sandbox_workspace_write.writable_roots = ["<git dir>"]` must go at the top of `~/.codex/config.toml`, before any `[table]`.
  - **Ask** before editing that file. Show the exact line.
- **Cursor**: tell the user that headless runs should go through `dev-trust agent -- cursor-agent -p "<task>"`. In headless mode Cursor never calls the stop hook, and the project's shell guard blocks `git push` until delivery is proven.
- **"kept your edited … as SKILL.md.before-dev-trust"**: tell the user which skill was replaced and where their copy is.

## 6. Verify

- `dev-trust status --cwd <root>` reports enabled, and shows the mode.
- `dev-trust check --cwd <root>` runs.
  - A fresh project usually reports what is still missing, such as `feature-roots-required`, `feature-map-stale` or `feature-without-test`. That is expected. Do not fix it as part of the install.
  - The stop hook lets you stop while nothing outside `.dev-trust/` changed since the install. It starts asking for these findings at the first change, which is the user's first real task.
  - If an earlier install failed, running these steps again repairs it: `on` is safe to rerun on a project that is already on.
  - List the findings for the user with the `next` command of each.
- Do not edit `.dev-trust/trust.yaml` to make anything pass. Never add entries to `unproven-specs.yaml`, `guardrails-baseline.txt` or `secret_allow`. Those are the user's decisions.

## 7. Report

Tell the user, in their language:

- where the binary is, and which shell profile you changed;
- the project root, its mode (`new` or `legacy`) and the runtimes `on` set up;
- what they must still do themselves (Codex `/hooks`, the Codex sandbox line if they declined it, Go if you could not install it);
- what `dev-trust check` reports;
- how to turn it off: `dev-trust off --cwd <root>`.

## Stop conditions

Stop and ask the user before you:

- install or upgrade Go or any other system package;
- edit any agent config (`~/.codex/config.toml`, `~/.claude/settings.json`, `~/.cursor/*`) by hand. `dev-trust on` itself may write them; you may not.
- run `git init`, commit, push, or create a CI workflow (`dev-trust ci init`);
- use a different project than the one the user named.
