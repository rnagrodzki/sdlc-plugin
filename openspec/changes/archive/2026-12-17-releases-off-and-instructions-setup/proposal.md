# Proposal

## Why

- Problem: a user cannot turn releases off with the two release switches, and the Setup page shows custom instructions for the plan skill only.
- Evidence: the config check refuses both switches off with `config: version section requires at least one of tag.enabled or versionFile.enabled to be true` (`internal/config/config.go:428`). `release-on-main.cjs` ends with code 1 on the same config. Only the `plan-style` card has an instructions field (`internal/setupmeta/sections.go:507`).
- Why now: a colleague set both switches to off and got the error. No text names the setting that works.

## What Changes

| Area | Before | After |
|---|---|---|
| Config check | Both release switches off is an error | Both switches off is valid and means "no releases" |
| `/pr`, `/ship` | Ask for a release level in such a repo | Ask nothing and add no label. An explicit `releaseIntent` still wins |
| `release-on-main.cjs` | Ends with code 1 | Ends with code 0 and one line |
| `promote-release.cjs` | Makes a release | Ends with code 1 and names the two switches |
| CI files | A save of `[version]` always creates 8 files | A save with releases off creates no file |
| `/setup` | Writes an old version shape that the config check refuses | Asks first if the repo makes releases, and writes the correct shape |
| Setup page, `version` card | Two switches and then an error | A status line and one button for the release state |
| Setup page, custom instructions | Only the plan field | An editor for the 13 instruction lists in the team, project and user file |
| Setup save route | Body limit of 64 KiB | Body limit of 1 MiB |

The flow of a repo that turns releases off, after the change:

```mermaid
flowchart LR
  A["Setup page or /sdlc:setup"] --> B["Choose no releases"]:::new --> C["[version] with both switches off"]:::changed
  C --> D["No new CI file"]:::changed
  C --> E["/pr and /ship: no release question, no label"]:::changed
  C --> F["release-on-main.cjs ends with code 0"]:::changed
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
  classDef changed fill:#8a6d00,stroke:#4a3a00,color:#ffffff,stroke-width:2px
```

The flow of a custom instruction change on the Setup page, after the change:

```mermaid
flowchart LR
  G["Open the row of a skill"]:::new --> H["Edit a team, project or user list"]:::new --> I["Review and save"]:::changed --> J["Check before the write"]:::new --> K["config.toml, local.toml or the user file"]
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
  classDef changed fill:#8a6d00,stroke:#4a3a00,color:#ffffff,stroke-width:2px
```

## Capabilities

### New Capabilities

- `releases-off`: the rule for "releases off", its test cases and the default of the release intent.

### Modified Capabilities

- `pipeline-dashboard`: release status, instruction lists in the state and save routes, instruction editor.
- `release-ci-payloads`: both release scripts follow the rule.
- `skill-openspec-save`: the text about the release intent names no single cause.
- `skill-pr`: the release intent can be off because of `[version]`.
- `skill-setup`: release question, row texts, pointer to the instruction lists.
- `tool-pr-apply`, `tool-pr-prepare`, `tool-ship-prepare`: read `[version]` when `releaseIntent` is absent, and new message texts.
- `tool-scaffold-ci`, `tool-setup-prepare`, `tool-setup-write-sections`, `tool-validate`: a missing CI file is correct when releases are off.

## Impact

| Path | Kind | Change |
|---|---|---|
| `internal/config/config.go`, `internal/config/instructions.go` | MCP tool | the rule, and one parser for instruction lists |
| `internal/tools/pr.go`, `internal/tools/ship.go` | MCP tool | second read of the release intent, texts |
| `internal/tools/scaffold.go`, `internal/tools/setup.go` | MCP tool | no new CI file and no `missing` entry |
| `.github/scripts/release-on-main.cjs`, `.github/scripts/promote-release.cjs` and their copies in `internal/tools/payloads/` | CI | the rule, script number 12 |
| `internal/tools/dashboard_setup*.go`, `internal/dashboard/web/server.go` | MCP tool | instruction lists in the state and the save |
| `internal/dashboard/web/static/setup.js`, `setup-view.js`, `setup.css` | dashboard page | release status, instruction editor |
| `internal/setupmeta/effects.go`, `internal/setupmeta/sections.go` | schema | texts of the release choices |
| `plugins/sdlc/skills/setup/SKILL.md` | skill | release question |
| `plugins/sdlc/skills/pr/SKILL.md`, `plugins/sdlc/skills/openspec-save/SKILL.md`, `plugins/sdlc/skills/ship/reference.md` | skill | texts only |
| `plugins/sdlc/schemas/sdlc-config.schema.json`, `plugins/sdlc/templates/*.toml` | schema, template | descriptions and comments |
| `docs/`, `site/src/data/features.mjs` | doc | both features |
