# dev-trust — standalone trust layer for agent-built changes
Objective: a Go project, installed per user and switched ON/OFF per project, usable with any agent harness, that keeps an agent in a prove-it loop (guardrails, real-flow drivers, evidence, lessons, CI gate). Branch: feat/extract. Delivery: ask-on-risk; pushes to origin authorized by the user (L3). Runner: `go test ./...`.
Source: the previous local implementation of this trust layer, copied without its history. Its earlier specs and log stay private to that source.
Naming rule: no name of the previous host project appears anywhere in this repository (code, docs, odd tasks, commit messages); user quotes that contain it are redacted with `[…]`.

## Specs
- S1 — Standalone project named dev-trust. User, verbatim: "tal vez seja uma boa criar um projeto isolado, que se instala com go (ou alguma outra stack) a nível de usuário". Installs with `go install github.com/lutian/dev-trust/cmd/dev-trust@latest`. Every name is dev-trust: binary and commands `dev-trust <sub>`, config folder `.dev-trust/`, state under the git dir `dev-trust/`, report schemas `dev-trust.*`, env vars `DEV_TRUST_*`, kit store, CI workflow `.github/workflows/dev-trust.yml`, skills text.
- S2 — ON/OFF per project. User, verbatim: "dá para ativar em diferentes projetos com um comando ON/OFF". `dev-trust on --cwd <project>` enables the trust layer there (creating the config if missing) and installs its git hooks and the agent hooks and skills; `dev-trust off --cwd <project>` disables it and removes what `on` installed, keeping the config and the evidence.
- S3 — Any harness. User, verbatim: "desse jeito pode rodar com […] ou com outro arnês". No dependency on another installer; Claude Code, Codex and Cursor hooks and skills installed by dev-trust itself; the git hooks and CI gate work with no agent at all.
- S4 — Behavior preserved: every test of the source implementation, ported with the renames, passes.
- S5 — Protected CI gate (user: "sim"): the workflow runs on `pull_request_target`, so the gate's definition comes from the base branch; read-only token, no secrets, PRs from forks skipped; the docs give the command to make the check required (dev-trust never applies it).
- S6 — No trace of the previous host project. User, verbatim with the names redacted: "só confere que nada de "[…]" nem siquera […] suba ao repositório, incluso o readme e as tasks de odd". `git grep -niE 'g[e]ntle'` over every pushed commit, and the same pattern over every commit message, finds nothing.
- S7 — README. User, verbatim: "no final de todas as tasks vou querer que crie um readme.md bem completo explicando passo por passo como clonar o repo, instalar o dev-trust e como usar ele da forma adequada". Step by step: clone, install, switch on in a project, the loop an agent follows (check, run, evidence, lessons, gate), CI and protection, switch off.

## Tasks
- T1 [S1, S3, S4, S6] — Extract the trust core, CLI, agent hook installer and the four trust skills; rename everything; port all tests. Route: delegated (context backstop: the parent session is long). Status: done (commit below, L6).
- T2 [S2, S3] — `dev-trust on|off`. Route: inline. Status: pending.
- T3 [S5] — pull_request_target gate. Route: inline. Status: pending.
- T4 [S1-S3, S6, S7] — README: install, on/off, commands, CI. Route: inline, after T1-T3. Status: pending.

## Log
- L1 (2026-12-02) — User asked for an isolated project installed at user level with an ON/OFF command per project, usable with any harness (quotes in S1-S3; the rest of the message named the previous host project and is redacted).
- L2 (2026-12-02) — User, verbatim: "ok, mas o projeto deveria ser "dev-trust" (em lugar de […])". Coupling measured: the trust core imports nothing from its host; the CLI used only a stop hook installer (~230 lines), an embedded skills FS, an atomic file write and runtime identifiers. Fresh copy, no history.
- L3 (2026-12-02) — User created https://github.com/lutian/dev-trust.git and authorized pushing everything there. Module path `github.com/lutian/dev-trust`.
- L4 (2026-12-02) — S6 added. The first pushed doc named the host project; branch history rewritten into one clean commit, replacing the pushed feat/extract only after the user confirms the force push.
- L5 (2026-12-02) — User, verbatim: "pode" (force push). Pushed feat/extract replaced with the clean history; local backup deleted. S7 added for the final README.
- L6 (2026-12-02) — T1 writer done: cmd/dev-trust, internal/{trust,cli,agenthooks,runtime,filemerge}, skills/ embedded; 115 files. Adapted tests: Claude stop-hook coexistence prefilled by hand, unsupported runtime id, Codex workspace scope signature, shipped-skill test renamed; new TestMain gives tests a temporary HOME. Parent spot check: build, vet, `go test ./...` pass (agenthooks, cli, trust); naming grep and file-name search empty. Risk: none beyond the port (filemerge/runtime covered through agenthooks tests).
