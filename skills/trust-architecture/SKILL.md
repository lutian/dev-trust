---
name: trust-architecture
description: "Keep a legacy project's architecture. Trigger: mode: legacy in .dev-trust/trust.yaml, architecture-missing or architecture-violation from trust check."
license: Apache-2.0
metadata:
  author: lutian
  version: "1.0"
---

## Activation Contract

Load this skill when `.dev-trust/trust.yaml` has `mode: legacy`, when `dev-trust check` reports `architecture-missing` or `architecture-violation`, or before you add code to a legacy project. A legacy project keeps the architecture it already has; you build inside it, you never impose a new one.

## Hard Rules

| Rule | Requirement |
|------|-------------|
| Describe what IS there | The map records the current folders, layers, and import directions read from the code. Never write an ideal or target architecture. |
| Build inside the map | Put new code in the layer that already owns that kind of code. Import only from your own layer or a layer in its `may_import`. |
| Fix the code, not the map | Never widen the map to make a block go away: no new `top_level` folder, `root_files` entry or changed alias, no new `may_import` entry, no wider `paths`, no added, removed or reordered layer. `trust check` reports each of these as `guardrails-weakened`. |
| Real changes only | Edit the map only when the project owner changes the architecture on purpose, in its own change. |
| Verify before done | Run `dev-trust check --cwd <project-root>` until no architecture rule remains. |

## Decision Gates

| Block | Fix |
|-------|-----|
| `architecture-missing` | Extract the map (Execution Steps). |
| `top-level folder X is not in the architecture map` | Move the code into the folder of the layer it belongs to. |
| `this file is in no layer` | Move the file into the layer that owns that kind of code. |
| `layer "A" may not import layer "B"` | Move the code to the right layer, or reach B through a layer A may import. |
| `source file at the project root is not in root_files` | Move the code into its layer; the root holds only the files listed today. |
| `import ... does not resolve to a project file` | Fix the import path; an import the check cannot resolve could cross any layer. |
| `import-syntax-unknown` | The file's language has no import reader. Declare its real import form under `guardrails.import_syntax` in `.dev-trust/trust.yaml`, as the message shows, and rerun the check. Never move the file out of its layer to silence it. |

## Execution Steps

1. Read the code: top-level folders, packages, which modules import which, and naming conventions (for example `*Repository`, `*ViewModel`).
2. Write `.dev-trust/architecture.yaml` with what exists. Unknown fields are rejected; a file belongs to the first layer whose `paths` match. List every source file at the project root today in `root_files`, and every import alias the build uses (`tsconfig.json` `paths`/`baseUrl`, bundler aliases) in `aliases`. Go imports resolve through `go.mod` and Dart `package:<name>/` imports through `pubspec.yaml`, with no map entry. The check reads imports in any stack, with no map entry: Java, Groovy, Scala and Kotlin packages map to folders under any source root (`src/main/java`, the module root); C#, VB and F# namespaces to folders under the `.csproj` folder; PHP names through `composer.json` PSR-4; Rust `crate::`, `self::`, `super::` and `mod`; Swift modules to `Sources/<Module>`; Elixir modules to their snake_case file under `lib/`; relative paths (C and C++ `#include "..."`, Ruby `require_relative`, Dart, PHP `require`, and others) to the importing folder. A language with no reader blocks as `import-syntax-unknown` until `guardrails.import_syntax` declares it.

```yaml
version: 1
top_level: [app, scripts]              # folders that hold code today
root_files: [build.gradle.kts]         # source files at the root today
aliases:                               # import prefix -> project folder
  "@/": web/src/
layers:
  - name: ui                           # unique
    paths: ["app/src/main/kotlin/com/shop/ui"]   # files or folders; ** allowed
    may_import: [domain]               # layers this one imports today
  - name: domain
    paths: ["app/src/main/kotlin/com/shop/domain"]
  - name: data
    paths: ["app/src/main/kotlin/com/shop/data"]
    may_import: [domain]
  - name: tooling
    paths: [scripts]
```

3. Set `architecture: .dev-trust/architecture.yaml` in `.dev-trust/trust.yaml`.
4. Run `dev-trust check --cwd <project-root>`. A violation in untouched code means the map is wrong: correct it to match the code. A violation in your change means your code is wrong: move it.
5. Build every change inside that architecture.

## Output Contract

The map is committed with the change that adds it, and `trust check` reports no `architecture-missing` or `architecture-violation`.
