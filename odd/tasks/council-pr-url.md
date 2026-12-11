Objective: defensive Council verdict for a GitHub PR URL without a local clone, with optional posting to that same PR.
Branch: feat/council-pr-url · Delivery: local feature branch · Baseline: bce26ea · Tests: go test ./...

## Specs

- S1: “eu quero poder rodar o dev-trust para obter o veredito de qualquer PR, de u projeto que nem estiver no meu local, saca?”
- S2: “agora quero que aplique a funcionalidade que pedi, para o dev-trust analisar um PR a partir de uma url e deixar um comentário no mesmo PR com o veredito e as informações, sugestões, etc.”
- S3: “Publicar uma revisão parcial (recomendado)” · “Analisa o diff, inclui achados e sugestões, mas deixa explícito que negócio não foi validado e não emite aprovação completa.”

## Tasks

- T1 · S1/S2/S3 · two disjoint bounded workers · in progress · GitHub URL, authenticated read/post adapter and snapshot checks; separate partial-review engine capability, preserving the strict local engine entry point.
- T2 · S1/S2/S3 · bounded worker · pending · Remote Council CLI, report/comment orchestration and README with public CLI tests.

## Log

L1 — agora quero que aplique a funcionalidade que pedi, para o dev-trust analisar um PR a partir de uma url e deixar um comentário no mesmo PR com o veredito e as informações, sugestões, etc.

L2 — Earlier request: “ok, mas eu quero poder rodar o dev-trust para obter o veredito de qualquer PR, de u projeto que nem estiver no meu local, saca? o dev-trust analisaria o código do PR e dá um veredito, dá para fazer? além da sua sugestão?” The user chose “Publicar uma revisão parcial (recomendado)”. Previously proposed and still in scope: `--comment` makes posting explicit; otherwise terminal-only. No real PR was selected for a comment. First delivery is only on the local feature branch; a new remote publish is not inferred from the previous local Council delivery. Engram mirror pending: no callable memory tool.

L3 — GitHub's documented PR REST route uses `repos/{owner}/{repo}/pulls/{number}` for metadata/diff and `repos/{owner}/{repo}/issues/{number}/comments` for a general PR comment. The issue-comment endpoint may notify participants. Use explicit fixed-host `gh` auth, no checkout or execution of PR code, bounded transport, and re-read immutable identity/context before any POST. Forecast: two cohesive work units, about 400–500 lines each.