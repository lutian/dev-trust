# QA flow runs and scoped evidence

Objective: let a QA (or the user) run a chosen flow on demand as a regression run, reusing the drivers and the feature map, and let PR evidence show only the flows a change touched. Branch: `feat/qa-flow-runs`. Delivery strategy: ask-on-risk. Test runner: `go test ./...`.

## Specs

- S1 (user, 2026-12-05, verbatim): "a proposta para dev-trust, seria reaproveitar toda a parte dos drivers para rodar testes de regressão para QAs, ou seja, um QA precissa rodar um fluxo completo, então executa um comando com o fluxo (pode ser a tarefa, exemplo: testar o fluxo de compra com cartão de crádito)". A command runs the drivers of the flow a QA asks for, named by feature or by a task description, and only those.
- S2 (user, 2026-12-05, verbatim): "seria bom eu poder decidir quando fazer evidência geral e quando só o fluxo que mudo (ou novo) porque senão tenho evidência do mesmo fluxo por cada commit, isso gera uma bola de neve". The user chooses between evidence of only the changed or new flows and a general (full) evidence.
- S3 (proposal shown to the user on 2026-12-05, not yet approved in detail; assumption): `dev-trust qa --cwd <root> "<task text>"` matches the request against each feature's name, summary, where, usage and specs; prints the features and drivers it will run; runs them fresh (no reuse) in the `env up` environment; writes a QA report (request, drivers, video and screenshot, specs covered) apart from PR evidence. `dev-trust qa --list` lists the flows; `--feature <name>` names one directly; `--all` runs the full regression.
- S4 (proposal, assumption): PR evidence lists in full only the flows the change affects and mentions the reused ones in one line.

- S5 (user, verbatim): "execute a tarefa qa-flow-runs uma vez entregue adicione ao readme.md as informações necessárias para os QAs rodar os testes nos projetos"

## Tasks

| ID | Specs | Route | Status | Commit |
|----|-------|-------|--------|--------|
| T1 | S1, S3 | worker + parent | locally verified; native review pending | `d53c83c` |
| T2 | S2, S4 | worker + parent | locally verified; not committed | |
| T3 | S5 | inline | QA guide committed; scoped evidence paragraph not committed | `d53c83c` (QA guide) |

## Log

- L1 (2026-12-05, user, verbatim, in the viviplay_v3 session during the T20 follow-ups PR): "mas tem que puxar evidência de tudo? a ideia é ter a evidência do fluxo que mudou. É uma boa para testes regressivos que faça tudo, não está mal, mas seria bom eu poder decidir quando fazer evidência geral e quando só o fluxo que mudo (ou novo) porque senão tenho evidência do mesmo fluxo por cada commit, isso gera uma bola de neve"
- L2 (2026-12-05, user, verbatim): "a proposta para dev-trust, seria reaproveitar toda a parte dos drivers para rodar testes de regressão para QAs, ou seja, um QA precissa rodar um fluxo completo, então executa um comando com o fluxo (pode ser a tarefa, exemplo: testar o fluxo de compra com cartão de crádito)"
- L3 (2026-12-05, user, verbatim): "Não, só crie a tarefa odd na pasta do projeto dev-trust e depois mando fazer". Context found then: `run` has only `--changed`, `--fresh`, `--base-ref`; `evidence` requires a proof for every S# of the spec file (unaffected ones through reused results, dev-trust 5af4144), so a broad change lists every flow. Next step at the time: wait for the user to ask for the implementation.
- L4 (user, verbatim): "execute a tarefa qa-flow-runs uma vez entregue adicione ao readme.md as informações necessárias para os QAs rodar os testes nos projetos"
- L5 (implementation decision): Scoped evidence changes PR Markdown presentation, not proof requirements. Full evidence remains the default. QA artifacts are isolated from delivery.
- L6 (user, verbatim): "continue com a tarefa qa-flow-runs"
- L7 (resume): Branch `feat/qa-flow-runs` at `6222590` contains the task document but no QA implementation. T1 and T2 are independent: QA execution/CLI dispatch and evidence/PR rendering have disjoint edit surfaces; the parent owns the README and integration. Codex refused the required `odd-worker` model `gpt-6.1-luna` before any worker wrote code. Both units await a supported worker assignment; T3 still depends on them. Engram mirror pending: the host did not expose a registered session for writes.
- L8 (user, verbatim): "aprovo mas com esforço mediu". Resumed T1 and T2 concurrently with `gpt-6.2-sol` at medium effort: T1 owns QA execution and dispatch; T2 owns evidence/PR rendering. The parent owns README, integration, and local commits. Forecast: roughly 400–650 authored lines across the two units, including tests and documentation.
- L9 (user, verbatim): "continuar com a tarefa qa-flow-runs"
- L10 (user, verbatim): "ok, pode testar então"
- L11 (verification): Focused CLI tests passed. The suite passed in two parts: local-port HTTP and environment tests outside the sandbox, the rest inside, except `TestRunTrustEvalWithTheLoopOffRecordsTheSkillUnevaluated`. The same eval test failed on baseline `6222590` with the same rerun-command mismatch. A scratch-project CLI probe ran QA by task and with `--all`, created two QA reports and no delivery runs, and found identical stdout, stderr and exit codes for representative existing `run`, `evidence`, and `pr` calls. README and help are updated. No real Docker or GitHub operation ran. Risk item 3: the QA command shares driver execution with `run`, and scoped evidence extends the option parser shared by `evidence` and `pr`. Independent verification is pending.
- L12 (verification): The independent verifier found no blockers across S1–S5. Six local probes and a build passed; the parent repeated the build. Real Docker, GitHub and ffprobe were not exercised. Committed T1 and its QA guide as `d53c83c`; T2 and its docs remain in the working tree. The native assessment was high risk; STATUS requires an explicit selection for the unrelated `.codegraph/.gitignore` before it offers START. No candidate consent or native review took place. Engram rejected the save because the Codex host session is not registered.
