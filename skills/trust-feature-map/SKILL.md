---
name: trust-feature-map
description: "Keep a project's trust feature map current. Trigger: feature_map in .dev-trust/trust.yaml, a feature-map-stale violation, or features added or moved."
license: Apache-2.0
metadata:
  author: lutian
  version: "1.0"
---

## When to Use

Load this skill when:

- Trust is enabled and `.dev-trust/trust.yaml` has no `feature_map`. Create the map from the code before any flow.
- `.dev-trust/trust.yaml` sets `feature_map` and you change what the project does or where code lives.
- `dev-trust check` reports `feature-map-stale`.
- A project turns the feature map on for the first time.

The feature map tells an agent where each feature is, what it is for, and how it is used. It is a map, not a spec: expected behavior comes from the ODD `S#` specs a feature links, never from the map.

## Critical Rules

| Rule | Requirement |
|------|-------------|
| You maintain it | Update the map in the same change that adds, moves, renames, or removes a feature. Never leave it for later. |
| Describe, never prescribe | `summary`, `where`, and `usage` describe what exists. Behavior that must hold belongs in a spec. Link that spec with `specs`. |
| Fix the map, not the check | A stale map means the map is wrong. Never remove `feature_map`, point it at another file, or widen `ignore` to silence the check. Removing or moving `feature_map` counts as `guardrails-weakened`, and so does an edit that drops coverage: a feature losing a driver or `specs:` link, a new `ignore` glob, a feature removed while its files remain, `paths` or `roots` narrowed so a file stops being covered, or a covered file moved (git rename detection against the base) to a path no feature covers, with or without its feature. An approval never accepts it; restore the map with `git checkout <base> -- <map>`. Adding features or drivers, moving a feature with its files into a path the map covers, and removing a feature whose files are deleted are ordinary maintenance. |
| No catch-all features | Never add a feature whose `paths` is a whole root just to cover files. Each feature names the code that implements it. |
| Ignore only what is not a feature | `ignore` is for generated, vendored, or build files, set when the map is created. It is never for code you have not mapped yet. Adding a glob to an existing map is `guardrails-weakened`: map the files instead, or stop and ask the user. |
| Verify before done | Run `dev-trust check --cwd <project-root>` until it reports no `feature-map-stale`. |

## File Format

The file is `.dev-trust/feature-map.yaml`, or wherever `feature_map` points. Unknown fields are rejected.

```yaml
version: 1
roots: [src]                     # folders whose files must belong to a feature
ignore: ["src/generated/**"]     # optional; generated or vendored files only
features:
  - name: add-name               # unique
    summary: Adds a name to the guest list          # what it is for
    where: Home page -> Guests panel -> Name field  # where a user finds it
    usage: Type a name and press Add; the name appears at the end of the list  # how it is used
    paths: [src/guests/add-name.ts, src/guests/ui]  # files or folders; ** allowed
    specs: ["odd/tasks/guests.md#S2"]               # optional; file#S<n>
    drivers: [add-name]                             # optional; names in trust.yaml drivers
```

`where` follows the user's path on the real screen and names the control by its label, for example `Login -> Suporte`. For an API, write the route, such as `POST /items`. For a CLI, write the command. `usage` says what that control does. Read both before choosing what to click.

## What Makes the Map Stale

`dev-trust check` blocks when any of these hold. The baseline never absorbs them.

| Message | Fix |
|---------|-----|
| `feature X: path P matches no file` | Point `paths` at the code's new location, or remove the feature if the code is gone. |
| `feature X: spec F#Sn not found` | Link the spec that exists, or restore it in the feature document. |
| `feature X: driver D is not in .dev-trust/trust.yaml` | Link an existing driver, or add the driver to the trust config. |
| `spec F#Sn is linked by no feature in <map>` | Link it in the feature map under the feature that implements it, then rerun `dev-trust check`. Only spec files the map already links are read; a spec justified in `.dev-trust/unproven-specs.yaml` needs no feature. |
| `<file>: no feature in <map> covers this file` | Add the file to the feature it implements, add a new feature, or `ignore` it if it is generated. |
| `the feature map is missing` | Generate the map (next section). |

## Generating the Map

1. Read `.dev-trust/trust.yaml`. Note its `drivers` and the feature roots in `guardrails.feature_roots`, if any.
2. List the project's tracked files under the folders that hold product code. Those folders become `roots`.
3. Group the files by the user-facing feature they implement. Use the feature folders when the project has them.
4. For each feature, write `summary`, `where`, and `usage` from the code and the UI or routes. Never write them from guesses. Run the app, or a driver, when the code does not make it clear.
5. Link the ODD specs (`file#S<n>`) and the drivers that exercise each feature.
6. Set `feature_map` in `.dev-trust/trust.yaml`, and run `dev-trust check --cwd <project-root>` until it is clean.

## Commands

```bash
dev-trust check --cwd <project-root>          # includes feature-map-stale
dev-trust check --cwd <project-root> --json   # machine-readable violations
```
