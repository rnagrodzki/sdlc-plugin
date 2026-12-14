## MODIFIED Requirements

### Requirement: harden surface loading
In `harden` mode the tool SHALL load each surface from the source below and SHALL record a load failure in `errors[]` instead of failing the call.

| Surface id | Source | Notes |
|---|---|---|
| `plan-guardrails` | `plan` guardrails in the active worktree `.sdlc-v2/config.toml` | Empty when the section is missing |
| `execute-guardrails` | `execute` guardrails in the same file | Empty when the section is missing |
| `review-dimensions` | `<active>/.sdlc-v2/review-dimensions/*.md` | Metadata only: `name`, `severity`, `description`, `triggers`, `model`, `path` |
| `copilot-instructions` | `<active>/.github/instructions/*.instructions.md` | `applyTo`, `name`, `path`; a file without front matter is still listed |
| `error-report-skill` | The shipped `skills/error-report/SKILL.md` under the plugin root: `CLAUDE_PLUGIN_ROOT` first, then the nearest ancestor of the executable that has `.claude-plugin/plugin.json` | Empty path plus one load error when the file is absent |
| `skill-recommendation` | Failure log patterns seen 3 or more times | `priority`: `high` at 6+, `medium` at 4-5, `low` at 3 |

#### Scenario: Installed plugin resolves the error-report skill
- **WHEN** `CLAUDE_PLUGIN_ROOT` points at the installed plugin
- **THEN** `surfaces.errorReportSkillPath` is the absolute path of `<CLAUDE_PLUGIN_ROOT>/skills/error-report/SKILL.md`
- **AND** `errors[]` has no entry with `surface: error-report-skill`

#### Scenario: Plugin root not found
- **WHEN** neither `CLAUDE_PLUGIN_ROOT` nor an ancestor of the executable holds `skills/error-report/SKILL.md`
- **THEN** `surfaces.errorReportSkillPath` is empty
- **AND** `errors[]` has one entry with `surface: error-report-skill`

#### Scenario: Copilot instruction without front matter
- **WHEN** `.github/instructions/go.instructions.md` has no front matter
- **THEN** it appears in `surfaces.copilotInstructions` with `name: go` and empty `applyTo`

#### Scenario: Failure log items of the active worktree
- **WHEN** the tool counts failure log patterns in a linked worktree
- **THEN** it reads the item files of that worktree

### Requirement: harden history context
In `harden` mode the tool SHALL add a `history` section with the last 10 run records (`recentRuns`) from `historyPath`, or from `<main>/.sdlc-v2/history` when `historyPath` is empty, and with the open deferred items (`openDeferred`) from `.sdlc-v2/items/` of the active worktree.

- Each entry of `openDeferred` is one group and has `key` and `repeats`. With no open item, `openDeferred` is `[]`, never `null`.

#### Scenario: Open deferred items present
- **WHEN** `.sdlc-v2/items/` of the active worktree holds one deferred item with one repeat
- **THEN** `history.openDeferred` holds one entry with `repeats` 1

#### Scenario: Items with no history folder
- **WHEN** the history folder does not exist and one deferred item is open
- **THEN** the manifest has a `history` section with that item

#### Scenario: One bad item file
- **WHEN** one item file has a bad header and another one is good
- **THEN** `history.openDeferred` holds the good item
- **AND** `readErrors` has one text with the name of the bad file

#### Scenario: Nothing to show
- **WHEN** no run record, no open item and no read error exists
- **THEN** the section is omitted

#### Scenario: History or manifest failure
- **WHEN** the read of the history or the change of the manifest fails
- **THEN** the call still succeeds
