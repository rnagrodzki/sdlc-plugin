# hook-skill-usage Specification

## Purpose

The `record-skill-usage` hook writes one usage record for each start of a skill of this plugin, so the Stats tab can count skill use. A failed write never stops a skill or a session.

## Requirements

### Requirement: Skill usage hook registration
The plugin SHALL run the hook `record-skill-usage` on `PreToolUse` with the matcher `Skill` and on `UserPromptSubmit`. Each entry SHALL use the command `${CLAUDE_PLUGIN_ROOT}/bin/sdlc-launcher.sh` and a timeout of 10 seconds (the `timeout` value is in seconds).

#### Scenario: Hook entries
- **WHEN** the plugin loads `plugins/sdlc/hooks/hooks.json`
- **THEN** `PreToolUse` holds an entry with the matcher `Skill` and the args `["hook", "record-skill-usage"]`
- **AND** `UserPromptSubmit` holds a command with the args `["hook", "record-skill-usage"]` after the `record-user-input` command

### Requirement: Usage record
The hook SHALL append one JSON line to `<main-worktree>/.sdlc-v2/history/usage.jsonl` for each counted skill start. The line SHALL hold no prompt text, no file name and no branch name.

- An append makes the history folder with mode 0755 when it is absent.
- Git ignores the history folder, so the record stays local.

#### Scenario: First record
- **WHEN** the user types `/sdlc:plan`
- **AND** `.sdlc-v2/history/` does not exist
- **THEN** `.sdlc-v2/history/usage.jsonl` holds one line with `skill` `plan`
- **AND** that line has `started_by` `user`
- **AND** the history folder has mode 0755

#### Scenario: Record stays local
- **WHEN** the hook appends a usage record
- **THEN** `git status` shows no change in the history folder

### Requirement: Usage record fields
Each usage record SHALL hold `ts`, `skill`, `started_by`, `version` and `session`.

- `ts` is the skill start as a UTC RFC 3339 time, for example `2026-12-20T08:12:28Z`.
- `skill` is the short skill name as plain text, for example `plan`.
- `started_by` is `user` or `skill`.
- `version` is the plugin version as plain text, for example `0.42.0`.
- `session` is the session id as plain text. Only the 5-second rule reads it.

#### Scenario: Record fields
- **WHEN** the user types `/sdlc:plan` at `2026-12-20T08:12:28Z` in session `s1` with plugin version `0.42.0`
- **THEN** the record has `ts` `2026-12-20T08:12:28Z`
- **AND** the record has `skill` `plan`
- **AND** the record has `version` `0.42.0`
- **AND** the record has `session` `s1`

### Requirement: Who started the skill
The hook SHALL set `started_by` by the event of this table.

| Event | Source of the name | `started_by` |
|---|---|---|
| `UserPromptSubmit` | `<command-name>/sdlc:<name></command-name>` | `user` |
| `PreToolUse` `Skill`, a non-empty `agent_id` | `tool_input.skill` | `skill` |
| `PreToolUse` `Skill`, a ship run that advances | `tool_input.skill` | `skill` |
| `PreToolUse` `Skill`, other cases | `tool_input.skill` | `user` |

#### Scenario: Skill call in a sub-agent
- **WHEN** a `PreToolUse` event for `Skill` has `agent_id` `a1`
- **AND** the event has `tool_input.skill` `sdlc:commit`
- **THEN** the record has `skill` `commit`
- **AND** the record has `started_by` `skill`

#### Scenario: Skill call with no sub-agent and no ship run
- **WHEN** a `PreToolUse` event for `Skill` has no `agent_id`
- **AND** no ship run advances
- **THEN** the record has `started_by` `user`

### Requirement: Skill names of this plugin only
The hook SHALL count a name `sdlc:<name>`, and a short name only when the plugin skills folder holds `<name>/SKILL.md`. It SHALL write no record for another name.

#### Scenario: Short name of this plugin
- **WHEN** `tool_input.skill` is `harden`
- **AND** the plugin skills folder holds `harden/SKILL.md`
- **THEN** the record has `skill` `harden`

#### Scenario: Name of another plugin
- **WHEN** `tool_input.skill` is `other-plugin:x`
- **THEN** no record is written

#### Scenario: Plugin folder not found
- **WHEN** the plugin root does not resolve
- **AND** `tool_input.skill` is `harden`
- **THEN** no record is written
- **AND** a name `sdlc:harden` still gives a record

### Requirement: One record for a typed command
The hook SHALL write no `PreToolUse` record when the last usage record matches it within 5 seconds. A match has the same skill, the same session, `started_by` `user`, and a `ts` at most 5 seconds old.

#### Scenario: Typed command that also fires the Skill event
- **WHEN** the user types `/sdlc:plan`
- **AND** a `Skill` event for `sdlc:plan` of the same session follows 2 seconds later
- **THEN** `usage.jsonl` holds one record for the start

#### Scenario: Window boundary
- **WHEN** the last record that matches is exactly 5 seconds old
- **THEN** no record is written
- **AND** a record 5 seconds and 1 ms old gives a new record

#### Scenario: Last record not read
- **WHEN** the read of the last record fails, or its `ts` does not parse
- **THEN** the hook writes the record

### Requirement: Skill usage hook never blocks
The hook SHALL exit with code 0 and no stdout on every path. A failed read or write SHALL never stop a skill or a session.

#### Scenario: Append fails
- **WHEN** the append to `usage.jsonl` fails
- **THEN** the hook exits 0 with no stdout
- **AND** no record is written

#### Scenario: Empty input
- **WHEN** the hook gets empty or bad stdin
- **THEN** the hook exits 0 with no stdout
- **AND** the hook writes no record

#### Scenario: Main root not found
- **WHEN** the main worktree root does not resolve
- **THEN** the hook exits 0 with no stdout
- **AND** the hook writes no record

### Requirement: Usage log reads
A reader of `usage.jsonl` SHALL get an empty list for an absent file and SHALL skip a bad line with one warning. It SHALL read only the last 16 MiB of a larger file, with one warning.

#### Scenario: File over 16 MiB
- **WHEN** `usage.jsonl` has 16 MiB and 1 byte
- **THEN** the reader gets the records of the last 16 MiB, with the first part line dropped
- **AND** one warning
- **AND** a file of exactly 16 MiB is read whole with no warning

#### Scenario: Bad line
- **WHEN** one line of `usage.jsonl` does not parse
- **THEN** the reader skips it
- **AND** the reader returns one warning
