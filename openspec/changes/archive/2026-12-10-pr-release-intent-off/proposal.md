# Proposal

## Why

- Problem: the plugin has no setting for "this repo does not release from labels". Every PR must decide a release level, also in repos where no workflow reads the `release:<level>` labels.
- Evidence: issue #124. `/sdlc:pr --auto` stops with "cannot decide release intent". A skill-only fix that sends `skipReleaseCheck: true` still fails in `--auto` mode when a `feat`/`fix` commit exists since the last tag (`internal/tools/pr.go:1079-1120`, `:546-560`).
- Why now: issue #124 reports the extra question, the unclear skip text and the `--auto` stop.

## What Changes

| Area | Before | After |
|---|---|---|
| Config | no setting | `[pr] releaseIntent` in `.sdlc-v2/config.toml`: `"ask"` (default) or `"off"` |
| `pr_prepare` output | no mode | `releaseIntentMode: "ask" \| "off"`. A read error or a bad value adds one `errors` entry |
| `pr_apply` | release checks always run | reads `[pr] releaseIntent` itself. With `"off"`: no release checks, no release label, no release markers. Sent release fields are ignored with one warning |
| `pr_apply` errors | none for config | parse error: `DataError`. Other read error: `InfraError`. Bad value: `DataError`. Each comes before any push or `gh` call |
| `ship_prepare` output | no mode. `flags.bump` always set | `releaseIntentMode`. With `"off"`: no `flags.bump`, state key `releaseIntentMode` |
| `ship_prepare` bump inputs | CLI `--bump` and local `ship.bump` always used | with `"off"`: CLI `--bump` with the pr step is an `errors` entry. Local `ship.bump` gives one warning |
| `/sdlc:pr` | asks for a release level on each PR. `--auto` stops | with `"off"`: no release question, no release fields, no stop |
| `/sdlc:ship` | step 6b confirms a level. pr step sends release fields | with `"off"`: step 6b skips. pr step sends no release fields. End report and run card show no bump |
| `/sdlc:ship --resume` | reads flags from state | also reads `releaseIntentMode`. A state with no key counts as `"ask"` |
| `/sdlc:openspec-save` | says that the pr skill always asks for release intent | says that it asks unless `[pr] releaseIntent` is `"off"` |
| `/sdlc:setup` | 19 sections. `[pr]` write keeps only `labels` | 20 sections. New section `pr-release`. The `[pr]` write keeps every key that the run did not set. A failed pre-write Read stops with no write |
| Dashboard Setup tab | 10 form cards, 48 fields | 11 form cards, 49 fields. The `pr` card count does not count `releaseIntent` |

No row is breaking. With `"ask"` or no setting, every flow stays as today.

Flow of `/sdlc:pr` with `[pr] releaseIntent = "off"`:

```mermaid
flowchart LR
  A["/sdlc:pr"] --> P["pr_prepare: releaseIntentMode off"]
  P --> B["Step 1b skipped: no release question"]
  B --> D["Draft and approval"]
  D --> C["pr_apply reads [pr]: release checks skipped"]
  C --> N["PR with no release label"]
  S["ship_prepare: releaseIntentMode off, no flags.bump"] --> Q["ship step 6b skipped"]
  Q --> R["pr step dispatch with no release fields"]
  R --> A
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
  classDef changed fill:#8a6d00,stroke:#4a3a00,color:#ffffff,stroke-width:2px
  class P,N new
  class B,C,S,Q,R changed
```

## Capabilities

### New Capabilities

None.

### Modified Capabilities
- `tool-pr-prepare`: reads `[pr] releaseIntent`, returns `releaseIntentMode`, adds an `errors` entry on a bad setting, and gives a new `next` text for `"off"`.
- `tool-pr-apply`: reads `[pr] releaseIntent`. With `"off"` it skips the release checks and ignores sent release fields with a warning. A bad setting is an error.
- `tool-ship-prepare`: reads `[pr] releaseIntent`, returns and stores `releaseIntentMode`, drops `flags.bump` with `"off"`, refuses CLI `--bump` with the pr step, and warns on local `ship.bump`.
- `skill-pr`: with `"off"` skips the release intent gate and sends no release fields.
- `skill-ship`: with `"off"` skips step 6b, sends no release fields to the pr step, and reads the mode from state on `--resume`.
- `skill-openspec-save`: the printed release line states both modes.
- `skill-setup`: new section `pr-release` (20 sections), keeps every unset `[pr]` key on write, and stops on a failed pre-write Read.
- `tool-setup-prepare`: the section manifest has 20 sections with `pr-release` after `pr`.
- `pipeline-dashboard`: the Setup tab has 11 form cards and 49 fields. The `pr` card count skips `releaseIntent`.

## Impact

| Path | Kind | Change |
|---|---|---|
| `internal/config/prrelease.go` | MCP tool | new: mode values and the parse of `[pr] releaseIntent` |
| `plugins/sdlc/schemas/sdlc-config.schema.json` | schema | `releaseIntent` in `$defs/prSection`: enum `ask`, `off`, default `ask` |
| `plugins/sdlc/templates/config.toml` | template | commented `releaseIntent` line under `[pr]` |
| `internal/tools/pr.go` | MCP tool | `pr_prepare` field and `next`. `pr_apply` read, skip and warning. Both tool descriptions |
| `internal/tools/ship.go` | MCP tool | `ship_prepare` read, bump rules, state key, `next`, description |
| `internal/tools/release_intent_parity_test.go` | MCP tool | new parity test for the three readers |
| `plugins/sdlc/skills/pr/SKILL.md` | skill | Step 1, 1b, 5 and 6 texts, `PR_CONTEXT` table row |
| `plugins/sdlc/skills/ship/SKILL.md`, `entry-modes.md`, `reference.md`, `config-format.md` | skill | step 6b lead, pr dispatch, `--resume`, DO NOT list, `bump` row |
| `plugins/sdlc/skills/openspec-save/SKILL.md` | skill | release lines state both modes |
| `plugins/sdlc/skills/setup/SKILL.md` | skill | counts 19 to 20, row state, summary row, `[pr]` merge and Read failure rows |
| `internal/setupmeta/sections.go`, `effects.go` | MCP tool | section `pr-release` and its effects |
| `internal/tools/dashboard_setup.go` | MCP tool | `pr` card count skips `releaseIntent` |
| `docs/skills/pr.md`, `docs/skills/pr/flags-and-release.md` | doc | Step 1b row, "Asks the user" row, release table row |
| `docs/skills/ship/pipeline-steps.md`, `flags.md`, `state-and-trace.md` | doc | pr step, `--bump` row, state key |
| `docs/skills/openspec-save.md`, `docs/skills/openspec-save/flags-and-prerequisites.md` | doc | release question text |
| `docs/versioning.md` | doc | new subsection "Repos with no release pipeline" |
| `docs/skills/setup.md`, `docs/skills/setup/flags-and-sections.md`, `docs/getting-started.md` | doc | counts, section list, owner table row |
| `docs/dashboard.md` | doc | 11 cards, 49 fields, `pr-release` card |
