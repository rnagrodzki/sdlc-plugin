# Spec Delta

## ADDED Requirements

### Requirement: Failed pre-write Read stops the pr write
When `pr` or `pr-release` was configured in the run, the skill SHALL Read `.sdlc-v2/config.toml` right before the write. When the Read fails for a reason other than a missing file, or the text is not valid TOML, or `pr` is not a table, the skill SHALL stop with no write and no file change. It SHALL NOT merge onto an empty table after a failed Read, because that write erases each stored `[pr]` key. A missing file, or a file with no `[pr]` table, is not a failure.

#### Scenario: Read error
- **WHEN** `pr-release` was configured and the Read of `.sdlc-v2/config.toml` returns an error other than "file does not exist"
- **THEN** the skill prints the label `Tool error text (Read):` and the error in a `text` fence, then `Nothing was written. Fix the file access, then run /sdlc:setup again.`
- **AND** `setup_write_sections` is not called

#### Scenario: Config that does not parse
- **WHEN** `pr-release` was configured and `.sdlc-v2/config.toml` is not valid TOML
- **THEN** the skill prints `[pr] of the project config cannot be parsed. Nothing was written. Fix the file, then run /sdlc:setup again.`
- **AND** no file changes

#### Scenario: pr is not a table
- **WHEN** `pr-release` was configured and `pr` in `.sdlc-v2/config.toml` is a string
- **THEN** the skill prints `[pr] of the project config cannot be parsed. Nothing was written. Fix the file, then run /sdlc:setup again.`
- **AND** `setup_write_sections` is not called

#### Scenario: No pr table yet
- **WHEN** `pr-release` was configured with the answer `off` and the config has no `[pr]` table
- **THEN** the `pr` object sent to `setup_write_sections` is `{ releaseIntent: "off" }`

#### Scenario: Confirmation declined
- **WHEN** the user answers no at the diff preview of a run that selected `pr-release`
- **THEN** no file changes

### Requirement: Row state of pr and pr-release
The `pr` and `pr-release` sections share `configPath` `pr`. For them the skill SHALL use these rules in place of the `configPath` rule: `pr-release` is `set` when `pr.releaseIntent` exists; `pr` is `set` when `[pr]` has a key other than `labels` and `releaseIntent`. The row summary of `pr-release` is `release intent: <pr.releaseIntent>`, or empty when the key is absent.

#### Scenario: Only release intent set
- **WHEN** `[pr]` holds only `releaseIntent = "off"`
- **THEN** the `pr-release` row is `set` with the summary `release intent: off`
- **AND** the `pr` row is `not-set`

### Requirement: pr-release merges into the pr write
The skill SHALL write `pr-release` only as `releaseIntent` inside the one `pr` write, never as a write of its own. When `pr` or `pr-release` ran, the `pr` value SHALL start from the existing `[pr]` table, then add the `pr` builder answers and `releaseIntent` of this run. Every `[pr]` key that the run did not set (`labels`, `titlePattern`, `releaseIntent` and the others) stays.

#### Scenario: Release intent keeps the other pr keys
- **WHEN** `[pr]` holds `titlePattern` and `[pr.labels]`
- **AND** only `pr-release` is configured with the answer `off`
- **THEN** the `pr` object sent to `setup_write_sections` holds the existing `titlePattern` and `labels` and `releaseIntent: "off"`

#### Scenario: Rebuilt pr keeps release intent
- **WHEN** `[pr]` holds `releaseIntent = "off"`
- **AND** only `pr` is rebuilt
- **THEN** the `pr` object sent to `setup_write_sections` contains `releaseIntent: "off"`

## MODIFIED Requirements

### Requirement: Flags
The skill SHALL accept the flags below. A direct-entry flag SHALL be translated to `--only <id>` unless `--only` is also passed, and `--only` SHALL skip the menu. `--force` alone SHALL skip the menu and select all 20 ids; with `--only` or a direct-entry flag it SHALL be ignored.

| Flag | Effect |
|---|---|
| `--migrate` | Run the migration step even when `needsMigration` is `false`. |
| `--force` | Menu skipped; all 20 ids selected, including `set` sections. Ignored with `--only` or a direct-entry flag. |
| `--only <ids>` | Comma-separated section ids to configure; menu skipped. Accepts any of the 20 canonical ids. |
| `--dimensions` | Same as `--only review-dimensions`. |
| `--pr-template` | Same as `--only pr-template`. |
| `--guardrails` | Same as `--only plan-guardrails`. |
| `--execution-guardrails` | Same as `--only execution-guardrails`. |
| `--openspec-enrich` | Same as `--only openspec-block`. |
| `--plan-template` | Same as `--only plan-template`. |
| `--remove-openspec` | Passed to the OpenSpec sub-flow as `--remove`. |
| `--add` | Passed to `setup-dimensions`, `setup-guardrails`, `setup-execution-guardrails`. Not passed to `setup-pr-template`, which takes no arguments. |
| `--no-copilot` | Passed to `setup-dimensions`; skips GitHub Copilot instruction files. |

- Canonical ids: the 20 ids of the `setup_prepare` `sections` list, in manifest order, with `pr-release` right after `pr`.
- `workspace` and `hooks` are not valid ids.
- There is no `--skip` flag.

#### Scenario: Direct entry
- **WHEN** the user runs `/setup --guardrails`
- **THEN** the skill prints no menu
- **AND** configures only `plan-guardrails`

#### Scenario: Explicit id list
- **WHEN** the user runs `/setup --only jira,commit`
- **THEN** the skill prints no menu
- **AND** configures `jira` then `commit`

#### Scenario: Force reconfigures everything
- **WHEN** the user runs `/setup --force`
- **THEN** the skill prints no menu
- **AND** configures all 20 sections in canonical order, including sections already `set`

#### Scenario: Force with an id list
- **WHEN** the user runs `/setup --force --only jira`
- **THEN** the skill configures only `jira`

#### Scenario: Release intent section only
- **WHEN** the user runs `/setup --only pr-release`
- **THEN** the skill prints no menu
- **AND** asks one enum question for `releaseIntent` with the options `ask` and `off`

### Requirement: Menu is plain chat
Without `--only`, `--force`, or a direct-entry flag, the skill SHALL print a status block and a numbered menu as plain chat, then end its turn. It SHALL NOT use AskUserQuestion for the menu.

- Status rows: `[set]` or `[not set]`, the section id, and the row summary (or `—`).
- Menu line: `<N>. [<state>] <label> — <first sentence of purpose>`, `<state>` is `set` or `not-set`.
- 20 lines in canonical order, numbered from 1. After a `Setup tab` answer whose `dashboard` call returned, only the 9 rows of the sections that need the assistant, numbered from 1.
- Labels and purposes come from `setup_prepare`'s `sections`, never hard-coded.
- When `needsMigration` is `true`, one line is printed above the status block: `⚠ Legacy or outdated config detected — see Step 2 (migration) before configuring sections below.`
- The reply prompt lists `all`, `not-set`, `none`, `cancel` and says `Default: all`.

#### Scenario: Menu turn ends
- **WHEN** the skill prints the menu
- **THEN** its turn ends
- **AND** the user's next message is parsed as the reply

#### Scenario: Menu after a tab answer
- **WHEN** the user answered `Setup tab` and the `dashboard` call returned
- **THEN** the status block and the menu list only the rows whose section has a `delegatedTo` value
- **AND** the rows are numbered from 1

#### Scenario: Release intent row
- **WHEN** the skill prints the full menu
- **THEN** the line of `pr-release` comes right after the line of `pr`

### Requirement: Setup tab question before the section menu
The skill SHALL ask once, after `setup_init({})` and before the config snapshot and the menu, whether to change the form sections in the dialogue or in the dashboard Setup tab, only when all 3 conditions hold: no `--only`, `--force` or direct-entry flag, the main worktree is active, and no migration runs.

```mermaid
sequenceDiagram
  participant U as user
  participant K as setup skill
  participant T as dashboard tool
  K->>U: dialogue or Setup tab
  U-->>K: Setup tab
  K->>T: ensure, open true, tab setup
  T-->>K: URL
  K-->>U: Setup tab address
  K->>U: menu of the sections that need the assistant
```

#### Scenario: Tab answer
- **WHEN** the user answers `Setup tab`
- **THEN** the skill calls `dashboard` with `action:"ensure"`, `open:true` and `tab:"setup"`
- **AND** the menu lists only the sections that need the assistant

#### Scenario: Existing config
- **WHEN** both config files already exist before the run
- **THEN** the skill asks the question

#### Scenario: Dialogue answer
- **WHEN** the user answers `Dialogue`, answers with free text, or dismisses the question
- **THEN** the menu lists all 20 sections

#### Scenario: Dashboard error
- **WHEN** the `dashboard` call returns an error
- **THEN** the skill prints the error in a `text` fence
- **AND** the menu lists all 20 sections

#### Scenario: Legacy config
- **WHEN** a JSON-era config needs migration, or `--migrate` is passed
- **THEN** the skill does not ask the question

#### Scenario: Direct-entry flag
- **WHEN** `--only`, `--force` or a direct-entry flag is passed
- **THEN** the skill does not ask the question

#### Scenario: Linked worktree
- **WHEN** the run is in a linked worktree
- **THEN** the skill does not ask the question
