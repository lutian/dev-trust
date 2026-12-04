---
name: trust-feedback-loop
description: "Prove a feature by driving the running app like a user, on any stack. Trigger: a project with .dev-trust/trust.yaml and a feature to build, fix, or verify."
license: Apache-2.0
metadata:
  author: lutian
  version: "1.0"
---

## When to Use

Load this skill when a project has `.dev-trust/trust.yaml` and you build, fix, or verify a feature.

This skill runs inside `trust-loop`. Its [Stop Conditions](../trust-loop/SKILL.md#stop-conditions) are the only reasons to stop and ask the user here too, and its [Choosing the Arguments](../trust-loop/SKILL.md#choosing-the-arguments) says which `--feature`, `--spec` and `--risk` to pass. Everything else is a block you fix and rerun.

Run the app and use it the way a person would. Open it, navigate, click, fill forms, and check that the result is what the spec expects. Then leave that walk-through behind as a committed E2E test, with evidence. Expected behavior comes from the ODD `S#` specs, never from what the app currently does.

## Critical Rules

| Rule | Requirement |
|------|-------------|
| Spec first | Write down which `S#` you are proving before you touch the app. Assert what the spec says, not what the code does. |
| Name the case with its `S#` | Every test case names the `S#` it proves, such as `S3: guest confirms RSVP` or `[S3] guest confirms RSVP`, and asserts exactly what that spec states. Write one case per acceptance criterion. A spec is proven only by a passing case that names it, in a driver the feature map links to it; a driver that passed without such a case proves nothing, and a skipped case proves nothing. |
| See it fail | When a test proves a fix, watch it fail on the unfixed code first. A test that never failed proves nothing. |
| Never weaken a test to pass | Never edit or delete an existing E2E test just to get green. A change that a spec requires needs an entry in `.dev-trust/test-changes.yaml` (`path`, `spec: file#S<n>`, `reason`). `trust check` blocks the change without one. |
| Ask before installing | Never install an SDK, emulator, browser, package manager, or `ffprobe` without the user's approval (stop condition 4 in `trust-loop`). Say what you need and why. |
| Reuse before building | Look for a stack kit before you scaffold a test base. Save the base as a kit once it works. |
| Evidence or it did not happen | Every driver leaves a log. Screen-based features also leave both a video and screenshots, and `trust run` stores them. `trust evidence` decodes every video with `ffprobe` (FFmpeg on `PATH`) and every screenshot as an image; an undecodable file or a missing `ffprobe` blocks the proof. |
| Real screen | The flow opens the real application and uses its real screens. A web app uses the `playwright` driver. An Android app uses the `android` driver, or the project's Kotlin or Maestro runner through `command` when that is how the real app is driven. A page, HTML file, or component drawn for the test is not the flow. Stub only the other systems the screen calls, in Docker, so the real screen opens with the right data. |
| Read the map | Before clicking, read the feature map. `where` and `usage` name the real control. If `feature_map` is missing, create the map from the code with `trust-feature-map` before writing the flow. `trust check` fails until that map exists. |

## The Loop

1. **Know the stack.** Find what the project is from its marker files, such as `package.json`, `angular.json`, `pubspec.yaml`, `build.gradle.kts`, `pyproject.toml`, `go.mod`, or `compose.yaml`. Check the toolchain the test needs with `command -v <tool>`. If a tool is missing, stop and ask the user before installing it.
2. **Reuse a kit.** Run `dev-trust kit list --cwd <project-root>`.
   - If a kit fits, run `dev-trust kit apply <stack> --cwd <project-root>`, run the `setup:` commands it prints (they install things, so ask first), and add the driver entry it prints under `drivers:`, with its paths adapted to the project.
   - If none fits, scaffold the smallest test base that drives the real application (next section). The base never replaces the application's screens with a page drawn for the test.
3. **Write the flow for the spec.** Write one test case per acceptance criterion. Name each case with the `S#` it proves and the behavior (`S3: guest confirms RSVP`; an `http` step's `name` is its case), and assert exactly the values the `S#` states. Test names such as `S3: ...`, `[S3] ...`, `S3 S4 ...` or `test_S3_guest_confirms` all name `S3`. A driver whose report ran no case fails. Never add a spec to `.dev-trust/unproven-specs.yaml` to skip its proof: `trust check` reports a new entry as `guardrails-weakened`. That file (`version: 1`, then `specs:` entries with `spec: <file>#S<n>` and `reason:`) holds only specs no driver can prove, and only the user adds one (stop condition 5 in `trust-loop`).
4. **Bring the environment up.** If the app runs with Docker Compose and `trust.yaml` has no `environment`, add one: `environment: {compose: <compose file>, ports: [<VAR>...]}`. The compose file must publish each host port from its variable, as in `"${TRUST_API_PORT:-8000}:8000"`. Each variable gets a free port, and drivers see it too (`${TRUST_API_PORT}` in an `http` flow). If the app needs other services, declare them under `environment.dependencies`. Run data stores (Postgres, Redis, queues) real, from a pinned `image` with seed data in `mounts`. Stub HTTP services owned elsewhere from their `openapi` contract, or from `recordings` (WireMock mappings) when a fixed answer matters; set `openapi` next to `recordings` so `trust check` blocks any recording the contract does not allow. Anything the change touches runs real. Then run `dev-trust env up --cwd <project-root> --feature <name>`.
5. **Run it:** `dev-trust run --cwd <project-root> --feature <name> --changed` runs the drivers of the features you touched (without `--changed`, every driver). Add `--json` for the `dev-trust.run/v1` report. Read the failing driver's log and evidence under the printed artifacts folder before changing anything.
6. **Iterate.** Fix the product code, never the expectation, and rerun until every driver passes. A rerun with the same `--feature` repeats only the drivers that failed or that your commits since their last pass affect; the rest print `REUSED` and keep their proof, so commit a skill, doc or test fix and rerun instead of waiting for a whole suite. Do not pass `--fresh` unless the user asks for it. When the app runs in the environment, rebuild it after each fix with `trust env down` then `trust env up`. That also drops state the app keeps in memory between runs. If the spec itself is wrong, that is stop condition 3 in `trust-loop`.
7. **Save the base** the first time a stack works in a project that had no kit: `dev-trust kit save <stack> --cwd <project-root> --driver <name> --detect <marker>... --file <glob>... [--requires <tool>]... [--setup <command>]...`. Include what makes the base reusable in another project: runner configs, helpers, and one test to copy from. Never include product code or secrets.
8. **Finish.** Run `dev-trust env down --cwd <project-root> --feature <name>` and `dev-trust check --cwd <project-root>`. Commit the test together with its `trust.yaml` changes. When the test proves a fix, commit the test before the fix, so the history shows it failing first.

## Choosing a Driver

| The feature is | Driver | Notes |
|----------------|--------|-------|
| An HTTP API | `http` | `flow`: YAML steps with `method`, `path`, `json`, and `expect.status` plus a `json` subset. |
| A web page, in a project that has `@playwright/test` | `playwright` | `app`: the folder with the real app's `package.json`; `flow`: the spec. The spec opens a route of that app. Video, screenshots, and a trace are forced on. |
| A native Android app | `android` | `app`: the Gradle project of the real app; `flow`: a Maestro flow of that app; `avd` to boot an emulator. |
| Anything else (Flutter, iOS, desktop, CLI, a game) | `command` | `run`: the stack's own E2E runner; `junit`: globs of the JUnit XML reports it writes, so its `S#`-named cases count as proof; `ui: true` when it drives screens; `artifacts`: globs of both screenshots and videos. Non-UI commands omit `ui`. |

Every driver accepts a `timeout`, which defaults to 30 minutes.

`drivers:` in `.dev-trust/trust.yaml` is a list. Run `trust check` after editing it: unknown or misplaced fields are rejected.

```yaml
version: 1
enabled: true
environment:              # only when the app runs with Docker Compose
  compose: compose.yaml
  ports: [TRUST_API_PORT]
drivers:
  - name: items           # also the prefix of its artifacts
    kind: http
    flow: e2e/items.yaml
  - name: checkout
    kind: command
    run: [flutter, test, integration_test/checkout_test.dart]
    ui: true
    artifacts: ["build/screenshots/**/*.png", "build/videos/**/*.mp4"]
    timeout: 15m
```

An `http` flow file holds the URL and the steps. The driver does not.

```yaml
base_url: http://127.0.0.1:${TRUST_API_PORT}
steps:
  - name: create a
    method: POST
    path: /items
    json: {name: a}
    expect: {status: 201}          # status is required
  - name: get item 1
    method: GET
    path: /items/1
    expect:
      status: 200
      json: {id: 1, name: a}       # a subset: extra fields are fine
```

A dependency entry, next to `compose` and `ports` under `environment`:

```yaml
  dependencies:
    - name: postgres              # also its host name inside compose
      port: TRUST_PG_PORT         # the app reads the host port from it
      image: postgres:16.4        # pinned; latest is refused
      container_port: 5432
      env: {POSTGRES_PASSWORD: trust}
      mounts: [{from: db/seed, to: /docker-entrypoint-initdb.d}]
      healthcheck: [pg_isready, -U, postgres]
    - name: bff
      port: TRUST_BFF_PORT
      openapi: contracts/bff.yaml # served from its examples
```

To prove an error path, give the driver a scenario: put WireMock mappings in `<recordings>/scenarios/<name>/mappings/` (a `402`, a `fixedDelayMilliseconds` for a timeout, a `fault` for a dropped connection) and add `scenarios: {<dependency>: <name>}` to the driver. Each driver starts from the default mappings. For an `openapi` stub, send `Prefer: code=404` in the flow's `headers` instead.

`trust check` validates `trust.yaml` but not the flow files. A mistake in a flow shows up at `trust run`.

## Scaffolding a Stack Without a Kit

Use the stack's own E2E tooling. Never invent a framework. Examples:

- **Flutter:** `integration_test` with `flutter test integration_test/<flow>_test.dart -d <device>`, saving screenshots with `binding.takeScreenshot`. The driver is `command`, with `ui: true` and artifact globs for both screenshots and a video captured by the device runner. Screenshot capture alone is insufficient.
- **React Native or Expo:** Maestro flows run through `command` with `ui: true` and screenshot/video artifact globs (`run: [maestro, test, .maestro/<flow>.yaml, --format, junit]`).
- **Angular, Vue, or plain web:** add `@playwright/test` (ask first) and use the `playwright` driver.
- **A CLI:** a shell or language test that runs the binary and checks its output and exit code, run through `command`.

Keep the base minimal: one config, one helper if needed, and one test. Once it passes, save it as a kit (step 7).

## Converting Exploration Into a Test

Anything you checked by hand while exploring becomes a committed E2E test in the same change. Add it next to the existing E2E tests. Then make sure `trust.yaml` runs it, through a driver `flow` or an `e2e_tests` glob for `command` suites. From then on, `trust check` protects it from silent edits.

## Commands

```bash
dev-trust kit list --cwd <project-root> [--json]
dev-trust kit apply <stack> --cwd <project-root>
dev-trust env up|down --cwd <project-root> --feature <name>
dev-trust run --cwd <project-root> --feature <name> [--changed] [--fresh] [--json]
dev-trust kit save <stack> --cwd <project-root> --driver <name> --detect <file>... --file <glob>...
dev-trust check --cwd <project-root> [--json]
```
