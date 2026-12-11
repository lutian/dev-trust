Objective: defensive Council verdict for a GitHub PR URL without a local clone, with optional posting to that same PR.
Branch: feat/council-pr-url · Delivery: local feature branch · Baseline: bce26ea · Tests: go test ./...

## Specs

- S1: “eu quero poder rodar o dev-trust para obter o veredito de qualquer PR, de u projeto que nem estiver no meu local, saca?”
- S2: “agora quero que aplique a funcionalidade que pedi, para o dev-trust analisar um PR a partir de uma url e deixar um comentário no mesmo PR com o veredito e as informações, sugestões, etc.”
- S3: “Publicar uma revisão parcial (recomendado)” · “Analisa o diff, inclui achados e sugestões, mas deixa explícito que negócio não foi validado e não emite aprovação completa.”

## Tasks

- T1 · S1/S2/S3 · two disjoint bounded workers · done · Engine `e720b55`, disclosure `f8c3b21`, adapter `910f1c9`; focused, differential and independent rechecks passed.
- T2 · S1/S2/S3 · bounded worker · in progress · Remote Council CLI, report/comment orchestration and README with public CLI tests.

## Log

L1 — agora quero que aplique a funcionalidade que pedi, para o dev-trust analisar um PR a partir de uma url e deixar um comentário no mesmo PR com o veredito e as informações, sugestões, etc.

L2 — Earlier request: “ok, mas eu quero poder rodar o dev-trust para obter o veredito de qualquer PR, de u projeto que nem estiver no meu local, saca? o dev-trust analisaria o código do PR e dá um veredito, dá para fazer? além da sua sugestão?” The user chose “Publicar uma revisão parcial (recomendado)”. Previously proposed and still in scope: `--comment` makes posting explicit; otherwise terminal-only. No real PR was selected for a comment. First delivery is only on the local feature branch; a new remote publish is not inferred from the previous local Council delivery. Engram mirror pending: no callable memory tool.

L3 — GitHub's documented PR REST route uses `repos/{owner}/{repo}/pulls/{number}` for metadata/diff and `repos/{owner}/{repo}/issues/{number}/comments` for a general PR comment. The issue-comment endpoint may notify participants. Use explicit fixed-host `gh` auth, no checkout or execution of PR code, bounded transport, and re-read immutable identity/context before any POST. Forecast: two cohesive work units, about 400–500 lines each. The standalone transport slice naturally reached 820 lines because its fake-process tests, diff checks and documented limitations are shipped with it; that advisory overage does not change the local delivery boundary.

L4 — Partial engine `e720b55` focused tests passed, and strict public CLI stdout/stderr/exit differential matched baseline (manual approval, manual block, and blocked PR JSON). Native engine review closed (`review-788d5b9892531c89`); independent verifier found missing explicit disclosure in returned report. Correction `f8c3b21` reproduced RED for three judge verdicts and passed existing 28 cases with mandatory disclosure; native assessment medium/not due, independent recheck in flight.

L5 — Adapter `910f1c9` passed `go test ./internal/githubpr`, and native acknowledgement `review-89173f548f26dc65` closed. Adapter uses real-transport subprocess behavior against a fake executable and fixed GH routes in tests; no real remote comments. Independent transport verification passed its 25 subprocess subcases. Isolated disclosure recheck passed 5/5 (baseline RED: 3 disclosure failures; strict output unchanged). Start T2.

L6 — CLI worker observed RED before dispatch existed and GREEN for `go test ./internal/cli -run 'TestCouncil|TestRunTrustPR' -count=1` with remote and local fixture coverage. Parent reproduced a missing confirmed comment link after post-publication drift (focused exit 1); after correction the full publication-boundary subtest group passed (exit 0). README explicitly notes the example model adapter is not bundled. Final full and independent checks are next.