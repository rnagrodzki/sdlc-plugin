# tool-setup-prepare Specification

## Purpose
`setup_prepare` returns the static setup section manifest, a config-migration flag, runtime-detected defaults, and CI script drift. The `setup` skill calls it at pre-flight and again after writes. Output follows docs/internal/mcp-output-contract.md.

## Requirements

### Requirement: Input fields
The tool SHALL accept the input fields below.

| Field | Type | Required | Encoding | Meaning |
|---|---|---|---|---|
| `skipConfigCheck` | bool | optional at call time; missing = `false` | boolean, e.g. `false` | Skip the config-migration check. `needsMigration` is then always `false`. |
| `explain` | string | optional | plain text `<sectionId>.<fieldName>`, e.g. `ship.rebase` | Return only the explanation of that option. Split at the first `.`: the left part is the section id, the rest is the field name. |

| `explain` input | Error | Suggestion |
|---|---|---|
| no `.`, or an empty part | `DomainError` `setup_prepare: explain "<v>" is not <sectionId>.<fieldName>` | `Pass a value such as "ship.rebase".` |
| unknown section | `DomainError` `setup_prepare: unknown section "<s>"; valid: <ids>` | `Use a section id from sections[].id.` |
| section has no fields | `DomainError` `setup_prepare: section "<s>" has no fields; it runs the <delegatedTo> sub-flow` | `Explain from that sub-flow file instead.` |
| unknown field | `DomainError` `setup_prepare: section "<s>" has no field "<f>"; valid: <names>` | `Use a name from sections[].fields[].name.` |

#### Scenario: Empty input
- **WHEN** the caller passes `{}`
- **THEN** the tool runs the config-migration check
- **AND** returns `ok: true`

#### Scenario: Explain without a dot
- **WHEN** the caller passes `{"explain":"ship"}`
- **THEN** the tool returns a `DomainError` with message `setup_prepare: explain "ship" is not <sectionId>.<fieldName>`

#### Scenario: Explain a delegated section
- **WHEN** the caller passes `{"explain":"commit.style"}` and the `commit` section has no fields
- **THEN** the tool returns a `DomainError` that names the `inline-commit-builder` sub-flow

### Requirement: Output fields
The tool SHALL return the fields below and SHALL always return `ok: true` when it returns a result.

| Field | Meaning |
|---|---|
| `ok` | Always `true` on a returned result. |
| `needsMigration` | `true` when the config-migration check fails. See "Config-migration flag". |
| `sections` | 20 section descriptors in canonical order. See "Section manifest". |
| `defaultBranch` | Detected default branch. Omitted when not detected. |
| `remoteOwner` | Owner parsed from the `origin` remote URL. Omitted when not detected. |
| `ciScriptDrift` | One entry per CI script managed by `scaffold_ci`. Always present; may be empty. |
| `ciScriptDriftError` | The drift comparison error and its Suggestion. Omitted when the comparison works. See "CI script drift". |
| `userConfigPath` | Absolute path of the user file (`$SDLC_USER_CONFIG`, else `~/.sdlc/local.toml`); `""` when no home directory is available. See "Personal settings values". |
| `localValues` | Merged personal settings per local setup section, with the source file of each key. See "Personal settings values". |
| `explanation` | Only with `explain`: `option`, `label`, `type`, `options`, `default`, `description`, `details`, `examples`, `configFile`, `configPath`, `consumedBy`. |
| `next` | Only with `explain`: tells the skill to show the explanation and ask the open question again. |

- With `explain`, the result holds only `ok`, `explanation` and `next`.
- An empty `options` list renders as `(none)`, never as a blank line.

#### Scenario: Fresh temp directory
- **WHEN** the tool runs in an empty directory that is not a git repository
- **THEN** `ok` is `true`
- **AND** `sections` is non-empty
- **AND** the first section has a non-empty `id`
- **AND** the first section has a non-empty `label`

#### Scenario: Explain one option
- **WHEN** the caller passes `{"explain":"ship.rebase"}`
- **THEN** `explanation.option` is `ship.rebase`
- **AND** `explanation.details` is non-empty
- **AND** `explanation.examples` has 1 to 3 entries
- **AND** `sections` is omitted

#### Scenario: Explain output has no personal settings
- **WHEN** the caller passes `{"explain":"ship.rebase"}`
- **THEN** `userConfigPath` and `localValues` are omitted

### Requirement: Section manifest
The tool SHALL return exactly 20 section descriptors, in this order: `version`, `ship`, `jira`, `review`, `received-review`, `commit`, `pr`, `pr-release`, `github`, `pr-labels`, `review-dimensions`, `pr-template`, `plan-template`, `communication-style`, `plan-style`, `plan-tasks`, `plan-guardrails`, `execution-guardrails`, `openspec-block`, `automation`.

Each `sections[]` row:

| Field | Meaning |
|---|---|
| `id` | Canonical section id (list above). |
| `label` | Human label for menus and headers. |
| `purpose` | What the section configures. |
| `configFile` | `.sdlc-v2/config.toml`, `.sdlc-v2/local.toml`, `openspec/config.yaml`, or `<delegated>`. |
| `configPath` | Dotted config path, e.g. `plan.guardrails`, `receivedReview`; `""` for delegated content; `<managed-block>` for `openspec-block`. |
| `consumedBy` | Skills that read this section. |
| `filesModified` | Files the section writes. |
| `optional` | `false` only for `version` and `ship`. |
| `delegatedTo` | Sub-flow name; omitted when the generic field loop applies. |
| `confirmDetected` | `true` only for `version`. |
| `defaultTarget` | Default save target of a local section: `user` or `project` (table below); omitted for every other section. |
| `fields` | Per-field descriptors (table below). |

Each `fields[]` entry:

| Field | Meaning |
|---|---|
| `name` | Field name; may be dotted, e.g. `tag.enabled`. |
| `label` | Question prompt. |
| `type` | One of `boolean`, `enum`, `multi-enum`, `multi-select`, `flag-set`, `string`, `number`, `list`. |
| `options` | Allowed choices; omitted when empty. |
| `default` | Default value; omitted when unset. |
| `description` | Helper text. |
| `examples` | 1 to 3 entries, each `<TOML value> — <meaning>`. For `enum` and `multi-enum` fields, each value is one of `options`. |
| `min` / `max` | Numeric bounds; omitted when unset. |
| `whenStepInActiveSteps` | Ask the field only when this step is one of the selected names of the `ship.steps` answer; omitted when unset. |

The `fields[]` entries SHALL hold no `details` key and no `effects` key. The dashboard route `GET /api/setup-fields` returns these two keys.

- The `ship` fields `steps` and `quick` have type `flag-set`. Their `options` are the ship step list in the fixed pipeline order: `execute`, `commit`, `review`, `verify-openspec`, `archive-openspec`, `harden`, `learnings-commit`, `pr`, `verify-pipeline`, `await-remote-review`.
- Every other `multi-select` field stays `multi-select`.
- The `steps` field `description` names the steps in the same fixed order.
- The `review` section has the field `maxParallelDimensions` and no field `maxDimensions`.

`delegatedTo` per section:

| `delegatedTo` | Section ids |
|---|---|
| (omitted) | every section not listed in the rows below (11 sections, `pr-release` included) |
| `inline-commit-builder` | `commit` |
| `inline-pr-builder` | `pr` |
| `setup-pr-labels` | `pr-labels` |
| `setup-dimensions` | `review-dimensions` |
| `setup-pr-template` | `pr-template` |
| `setup-plan-template` | `plan-template` |
| `setup-guardrails` | `plan-guardrails` |
| `setup-execution-guardrails` | `execution-guardrails` |
| `setup-openspec` | `openspec-block` |

`defaultTarget` per section:

| `defaultTarget` | Section ids |
|---|---|
| `user` | `communication-style`, `plan-style`, `review`, `received-review`, `automation`, `github` |
| `project` | `ship` |
| (omitted) | every section of `.sdlc-v2/config.toml` and every delegated section |

#### Scenario: Version section fields
- **WHEN** the caller reads the `version` row of `sections`
- **THEN** `fields` is non-empty
- **AND** the first field has `name: "tag.enabled"`
- **AND** that field has `type: "boolean"`

#### Scenario: Review scope field matches review_prepare
- **WHEN** the caller reads the `scope` field of the `review` row
- **THEN** its `default` is `all`, the scope `review_prepare` uses when the key is missing
- **AND** its `description` names no `/review` flag, because `/review` has no scope flag

#### Scenario: openspec-block purpose names this plugin
- **WHEN** the caller reads the `purpose` of the `openspec-block` row
- **THEN** it names `sdlc-v2`
- **AND** it does not name `sdlc-utilities`

#### Scenario: camelCase keys
- **WHEN** the output is serialized
- **THEN** keys use camelCase, e.g. `configFile` and `needsMigration`
- **AND** no PascalCase key such as `ConfigFile` appears

#### Scenario: Every field has examples
- **WHEN** the caller reads any entry of any `fields[]` list
- **THEN** `examples` has 1 to 3 entries

#### Scenario: Default save targets
- **WHEN** the caller reads `sections`
- **THEN** the `communication-style` row has `defaultTarget: "user"`
- **AND** the `ship` row has `defaultTarget: "project"`
- **AND** the `jira` row has no `defaultTarget`

#### Scenario: Ship step fields are flag sets
- **WHEN** the caller reads the `steps` and `quick` fields of the `ship` row
- **THEN** each field has `type: "flag-set"`
- **AND** each `options` list is `["execute","commit","review","verify-openspec","archive-openspec","harden","learnings-commit","pr","verify-pipeline","await-remote-review"]`

#### Scenario: Review parallel limit field
- **WHEN** the caller reads the `review` row
- **THEN** it has a field `maxParallelDimensions` with `type: "number"`, `min` `1` and `default` `8`
- **AND** it has no field `maxDimensions`

#### Scenario: No dashboard keys in the rows
- **WHEN** the output is serialized
- **THEN** no `fields[]` entry holds the key `details` or the key `effects`

#### Scenario: Release intent section
- **WHEN** the caller reads the `pr-release` row of `sections`
- **THEN** it comes right after the `pr` row
- **AND** `configFile` is `.sdlc-v2/config.toml` and `configPath` is `pr`
- **AND** `consumedBy` is `["pr","ship"]` and it has no `delegatedTo`
- **AND** it has one field `releaseIntent` with `type: "enum"`, `options` `["ask","off"]` and `default` `ask`

#### Scenario: Explain the release intent option
- **WHEN** the caller passes `{"explain":"pr-release.releaseIntent"}`
- **THEN** `explanation.option` is `pr-release.releaseIntent`
- **AND** `explanation.details` is non-empty

### Requirement: Config-migration flag
The tool SHALL set `needsMigration: true` when `skipConfigCheck` is `false` and a JSON-era `.sdlc-v2/config.json` exists in the project root without `.sdlc-v2/config.toml`. In every other case it SHALL set `needsMigration: false`.

| Project state | `skipConfigCheck` | `needsMigration` |
|---|---|---|
| No `.sdlc-v2/` directory | `false` | `false` |
| `.sdlc-v2/` holds only tool data (no `config.toml`, no `config.json`) | `false` | `false` |
| `.sdlc-v2/config.toml` exists | `false` | `false` |
| `.sdlc-v2/config.json` exists, no `config.toml` | `false` | `true` |
| Any | `true` | `false` |

- The check never produces a tool error.

#### Scenario: JSON-era project
- **WHEN** `.sdlc-v2/config.json` exists without `.sdlc-v2/config.toml`
- **AND** `skipConfigCheck` is `false`
- **THEN** `needsMigration` is `true`

#### Scenario: Check skipped
- **WHEN** `.sdlc-v2/config.json` exists without `.sdlc-v2/config.toml`
- **AND** `skipConfigCheck` is `true`
- **THEN** `needsMigration` is `false`

### Requirement: Runtime defaults
The tool SHALL detect `defaultBranch` and `remoteOwner` on a best-effort basis and SHALL omit each field when detection fails.

- `defaultBranch`: the branch named by `git symbolic-ref refs/remotes/origin/HEAD`; else `main` if `git rev-parse --verify main` succeeds; else `master` if that succeeds.
- `remoteOwner`: the owner parsed from `git remote get-url origin`.
- A detection failure never produces a tool error.

#### Scenario: No git remote
- **WHEN** the project has no `origin` remote
- **THEN** `remoteOwner` is omitted
- **AND** `ok` is `true`

### Requirement: CI script drift
The tool SHALL report one `ciScriptDrift` entry per CI script or workflow that `scaffold_ci` manages, except a file that is not installed when releases are off. It SHALL compare the version installed in the active worktree root with the embedded version. It SHALL NOT write any file.

| Field | Meaning |
|---|---|
| `script` | Destination path of the script or workflow. |
| `installedVersion` | Version found in the installed file; `0` when not installed. |
| `currentVersion` | Version embedded in the binary. |
| `action` | `current`, `outdated`, or `missing`. |

- `outdated`: installed version is lower than current, or only the legacy file exists.
- `missing`: neither file exists, and releases are on.
- When the active worktree root cannot be resolved, the comparison uses the project root.
- If the comparison fails, `ciScriptDrift` is `[]`, `ciScriptDriftError` holds the error message and its Suggestion, and the tool still returns `ok: true`. The text is the message, a period when the message has none, a space and the Suggestion; with no Suggestion it is the message alone.
- An installed file above 1048576 bytes makes the comparison fail with the size error of the `tool-scaffold-ci` spec.
- Remediation is `scaffold_ci({updateOutdated:true})`.

#### Scenario: Nothing scaffolded
- **WHEN** no CI script is installed in the project
- **THEN** every `ciScriptDrift` entry has `action: "missing"`
- **AND** `installedVersion: 0`

#### Scenario: Scaffolded in a linked worktree
- **WHEN** `scaffold_ci` ran in a linked worktree and `setup_prepare` runs from the same linked worktree
- **THEN** every `ciScriptDrift` entry has `action: "current"`

#### Scenario: Installed file above the limit
- **WHEN** one installed CI file is 1048577 bytes
- **THEN** `ok` is `true`
- **AND** `ciScriptDrift` is `[]`
- **AND** `ciScriptDriftError` contains `Restore the file with git or delete it.`

#### Scenario: Version section not readable
- **WHEN** a CI file is not installed and `[version]` cannot be read
- **THEN** `ciScriptDrift` is `[]`
- **AND** `ciScriptDriftError` holds the read error of `[version]`

#### Scenario: Drift after an update
- **WHEN** `.github/workflows/release-on-main.yml` holds `# release-on-main-version: 1`
- **AND** `scaffold_ci` runs with `updateOutdated: true` between two `setup_prepare` calls
- **THEN** the first call reports that script with `action: "outdated"`
- **AND** the second call reports it with `action: "current"`

#### Scenario: Releases off and nothing scaffolded
- **WHEN** `[version]` turns releases off and no CI script is installed
- **THEN** `ciScriptDrift` is `[]`

### Requirement: Project root and side effects
The tool SHALL resolve the project root to the main worktree root, fall back to the current working directory when that fails, and SHALL be read-only. CI script drift alone reads the active worktree root (see "CI script drift").

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| Main worktree root and current directory both unresolvable | `InfraError` | `resolve project root: <cause>` / restart the sdlc MCP server from an existing directory, then retry `setup_prepare` |

- Annotations: `Title: "Prepare SDLC setup context"`, `ReadOnly: true`, `Idempotent: true`, `OpenWorld: false`.

#### Scenario: Called outside a git repository
- **WHEN** the current directory is not inside a git worktree
- **THEN** the tool uses the current directory as the project root
- **AND** returns `ok: true`

### Requirement: Personal settings values
Without `explain`, the tool SHALL return `localValues` with one entry per local setup section, keyed by section id, holding the merged values of the user file and `.sdlc-v2/local.toml` and the source file of each key.

- Entry: `{values, sources}`. `values` merges by key; the project file wins. `sources` maps each dotted key to `user` or `project`.
- A section with no keys in either file is `{values: {}, sources: {}}`.
#### Scenario: Key in both files
- **WHEN** the user file has `[style] audience = "functional"` and `tone = "direct"`
- **AND** `.sdlc-v2/local.toml` has `[style] audience = "technical"`
- **THEN** `localValues["communication-style"].values` is `{audience: "technical", tone: "direct"}`
- **AND** `localValues["communication-style"].sources` is `{audience: "project", tone: "user"}`

#### Scenario: Empty section
- **WHEN** neither file has a `[github]` section
- **THEN** `localValues.github` is `{values: {}, sources: {}}`

#### Scenario: Seven entries
- **WHEN** the tool runs in an empty directory
- **THEN** `localValues` has exactly 7 keys: `communication-style`, `plan-style`, `review`, `received-review`, `automation`, `github`, `ship`

#### Scenario: User file path
- **WHEN** `SDLC_USER_CONFIG` is `/tmp/u/local.toml`
- **THEN** `userConfigPath` is `/tmp/u/local.toml`

### Requirement: Personal settings read error
The tool SHALL return an `InfraError` with message `read personal settings: <err>` when the user file or `.sdlc-v2/local.toml` has bad TOML or is a directory; `<err>` names the file path.

- Suggestion: `Fix the TOML syntax in the file the error names, then retry setup_prepare. If the path comes from SDLC_USER_CONFIG, point it to a valid file or unset it.`

#### Scenario: Malformed user file
- **WHEN** the user file holds invalid TOML
- **THEN** the tool returns an `InfraError` whose message starts with `read personal settings:`
- **AND** the message names the user file path

#### Scenario: Malformed project file
- **WHEN** `.sdlc-v2/local.toml` holds invalid TOML
- **THEN** the tool returns an `InfraError` whose message starts with `read personal settings:`
- **AND** the message names `.sdlc-v2/local.toml`
