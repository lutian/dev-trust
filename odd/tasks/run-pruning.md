# Local run pruning after a PR

Objective: stop local trust runs from filling the disk; once `dev-trust pr` publishes a feature's evidence, delete the run
artifacts nothing reads any more. Branch: `feat/prune-runs`. Delivery: `ask-on-risk`. Runner: `go test ./...`.

## Specs

- S1 (user, 2026-12-09, verbatim): "tenho um problema com a geração de evidências, com cada PR gera centenas de MB de
  evidência, com varios PRs estoura o disco WSL, preciso resolover isso, tem que apagar a evidência após o PR ser subido
  ou algo assim"
  - Decision (user, 2026-12-09): "No dev-trust (Recomendado)": dev-trust deletes a feature's runs by itself after it
    publishes the evidence (`dev-trust pr`), keeping only the last run that passed, which reusing drivers needs.
  - Acceptance: after `dev-trust pr`, the feature's newest run is whole (evidence, verify and gate still pass on it);
    every older run that `run --changed` could still reuse a driver from keeps its artifacts; every other run keeps
    only its `report.json` (lessons read the reports of failed runs); older evidence folders of the feature are
    removed.
- S2 (assumption derived from S1's "com varios PRs"): the same `pr` also removes the runs and evidence folders of
  features already delivered, whose newest run tested a commit the base branch contains. Features not yet merged are
  untouched.
- S3 (assumption): `dev-trust prune --cwd <root> --feature <name> [--base <branch>]` does the same on demand, and both
  report how much was freed. A pruning error never fails `pr`: it prints the error and the command to rerun.

## Tasks

- T1 [S1-S3] Prune after pr and on demand, with tests and README. Route: inline (one unit, no writer reason). Risk:
  item 1 (deletes stored files), item 3 (`pr` gains a side effect). RED: 6 new tests failed against an
  empty prune; GREEN: they pass, `go test ./...` passes; mutation (no reuse keep rule) fails the S1 test. Status: verify.

## Log

- L1 (2026-12-09) The user's request is S1, verbatim.
- L2 Mapping (explorer): nothing prunes runs; the path `.git/gentle-ai/trust/runs` is read nowhere (2 GB removed by hand
  in viviplay_v3). Reuse reads every run of the feature newest first and stops per driver at the newest result that
  counts; reused results are copied into the new run, so a source run can go once a newer run settles that driver.
  Verify, hooks and gate re-hash the newest run of every feature; lessons read `report.json` of every run.
- L3 Implemented `internal/cli/trust_prune.go`, the call at the end of `openTrustPR` and the `prune` command; README
  section under "Open the pull request".
