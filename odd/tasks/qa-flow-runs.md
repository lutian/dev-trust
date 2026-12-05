# QA flow runs and scoped evidence

Objective: let a QA (or the user) run a chosen flow on demand as a regression run, reusing the drivers and the feature map, and let PR evidence show only the flows a change touched. Branch: to create from main when the user asks to build it. Delivery strategy: ask-on-risk. Test runner: `go test ./...`.

## Specs

- S1 (user, 2026-12-05, verbatim): "a proposta para dev-trust, seria reaproveitar toda a parte dos drivers para rodar testes de regressão para QAs, ou seja, um QA precissa rodar um fluxo completo, então executa um comando com o fluxo (pode ser a tarefa, exemplo: testar o fluxo de compra com cartão de crádito)". A command runs the drivers of the flow a QA asks for, named by feature or by a task description, and only those.
- S2 (user, 2026-12-05, verbatim): "seria bom eu poder decidir quando fazer evidência geral e quando só o fluxo que mudo (ou novo) porque senão tenho evidência do mesmo fluxo por cada commit, isso gera uma bola de neve". The user chooses between evidence of only the changed or new flows and a general (full) evidence.
- S3 (proposal shown to the user on 2026-12-05, not yet approved in detail; assumption): `dev-trust qa --cwd <root> "<task text>"` matches the request against each feature's name, summary, where, usage and specs; prints the features and drivers it will run; runs them fresh (no reuse) in the `env up` environment; writes a QA report (request, drivers, video and screenshot, specs covered) apart from PR evidence. `dev-trust qa --list` lists the flows; `--feature <name>` names one directly; `--all` runs the full regression.
- S4 (proposal, assumption): PR evidence lists in full only the flows the change affects and mentions the reused ones in one line.

## Tasks

| ID | Specs | Route | Status | Commit |
|----|-------|-------|--------|--------|
| T1 | S1, S3 | inline | pending: waits for the user's go-ahead | |
| T2 | S2, S4 | inline | pending: waits for the user's go-ahead | |

## Log

- L1 (2026-12-05, user, verbatim, in the viviplay_v3 session during the T20 follow-ups PR): "mas tem que puxar evidência de tudo? a ideia é ter a evidência do fluxo que mudou. É uma boa para testes regressivos que faça tudo, não está mal, mas seria bom eu poder decidir quando fazer evidência geral e quando só o fluxo que mudo (ou novo) porque senão tenho evidência do mesmo fluxo por cada commit, isso gera uma bola de neve"
- L2 (2026-12-05, user, verbatim): "a proposta para dev-trust, seria reaproveitar toda a parte dos drivers para rodar testes de regressão para QAs, ou seja, um QA precissa rodar um fluxo completo, então executa um comando com o fluxo (pode ser a tarefa, exemplo: testar o fluxo de compra com cartão de crádito)"
- L3 (2026-12-05, user, verbatim): "Não, só crie a tarefa odd na pasta do projeto dev-trust e depois mando fazer". Context found then: `run` has only `--changed`, `--fresh`, `--base-ref`; `evidence` requires a proof for every S# of the spec file (unaffected ones through reused results, dev-trust 5af4144), so a broad change lists every flow. Next step: wait for the user to ask for the implementation.
