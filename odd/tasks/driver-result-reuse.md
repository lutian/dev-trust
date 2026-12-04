# driver-result-reuse — reuse a driver's passing result while nothing it depends on changed
Objective: stop `dev-trust run` from rerunning the whole suite after commits that do not touch what a driver tests, so the harness does not stall development. Branch: feat/driver-result-reuse. Delivery: ask-on-risk. Runner: `go test ./...`.

## Specs

- S1 — Reuse (L1, L2): "temos que encontrar uma solução que seja fluida para o desenvolvimento não parar por causa do arnês". `dev-trust run` (with or without `--changed`) does not rerun a selected driver when an earlier run of the same feature already passed it at a commit C and the driver is not affected by the change from C to the current tree. "Affected" uses the same rule as `--changed` (feature map paths, flow file, driver definition), with C as the base. The run prints `REUSED <driver> (<kind>) from <short C>` for that driver and its report records the earlier run and commit on the result. Every other selected driver runs as before.
- S2 — Newest result wins: for each driver, only the newest earlier run that has a result for it counts. If that result failed, the driver runs again; an older passing result never hides a newer failure.
- S3 — Never reuse from an unreliable run: no reuse from a run without a commit, a run of uncommitted changes, a run with no manifest or whose artifacts changed after it, a run whose commit is not an ancestor of HEAD, or when the change since C cannot be measured (no feature map at C, unknown commit).
- S4 — One run of HEAD: a reused result's artifacts are copied into the new run's directory, so the new run's manifest, `dev-trust evidence`, the stop hook and `dev-trust verify` see one complete run of the current commit, exactly as if the driver ran. The evidence results table marks the reused driver as `PASS (reused from <short C>)`.
- S5 — Opt out: `dev-trust run --fresh` runs every selected driver and reuses nothing.
- S6 — Docs: the run help text and README describe reuse and `--fresh`.

Assumption (L2): reuse is the default, so the agent loop needs no new flag; CI starts from a fresh checkout without earlier runs, so it still runs every selected driver.

## Tasks

- T1 — S1-S6, route inline (one behavior: run loop, report field, evidence cell, help, docs). Status: in progress.

## Log

- L1 (2026-12-04): user request, verbatim: "querop que analise a sessão de viviplay_v3 6989bb1c-fd2d-4a85-a668-b0c4a482efde, porque o dev-trust não serve como está hoje, ele em lugar de melhorar o desenvolvimento é só pau na roda, parou o desenvolvimento porque as suites de testes para gerar as evidências falharam, então o agente resolvia e tinha que gerar uma nova suite completa que leva 1 hora, rodou 3 ou 4 vezes, ficou 4 horas parado, assim não pode funcionar, temos que encontrar uma solução que seja fluida para o desenvolvimento não parar por causa do arnês"
- L2 (2026-12-04): analysis: five full 17-driver runs (~1h each); only one found a real flow bug. Causes: evidence needs a run of the exact HEAD, so skill or doc commits (including those the lesson rule requires) force a full rerun; no way to rerun only failed drivers. The proposal was a per-driver cache plus `--stale`; the user answered "sim" to opening the feature starting with the cache and `--stale`. Design: reuse lives in `run` itself (stale and failed drivers run, the rest are reused), so evidence, stop hook and verify keep reading one run of HEAD unchanged; `--fresh` is the escape hatch instead of a `--stale` flag.
- Risk: item 2 (weakens the delivery proof guard if reuse is wrong) → independent verifier after the focused tests and suite.
