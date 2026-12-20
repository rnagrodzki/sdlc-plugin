## ADDED Requirements

### Requirement: Working notes section of preplan_write
The `preplan_write` action SHALL accept the section `Working notes`. It SHALL add an absent section after `## Decisions`, and after `## Open questions` when that section is there. An empty `content` SHALL delete the section. Each line of the body SHALL be a bullet `- <tag>: <text>` with the tag `idea:`, `finding:`, `draft:` or `check in progress:`. A body that breaks this rule, or a body of only spaces, SHALL be refused with rule P13 and a Suggestion.

#### Scenario: Add the section
- **WHEN** a call sets `section` `Working notes` on a file with no such section
- **THEN** the file has the section after `## Decisions` with the body

#### Scenario: Delete the section
- **WHEN** a call sets `section` `Working notes` with an empty `content`
- **THEN** the section is gone

#### Scenario: Bad note line
- **WHEN** a body line has no known tag
- **THEN** the call returns DomainError with rule P13 and writes nothing

### Requirement: Planned status and the Plan line
The `preplan_write` action SHALL accept `topicStatus` `planned` with the `planFile` input. It SHALL write `**Plan:** <planFile>` right after the Status line, and SHALL replace the first Plan line in the first 4096 bytes. A later write that omits `planFile` SHALL keep the Plan line. The `ready for plan` result SHALL NOT list a `planned` file in `readyTopicFiles`. `preplan_check` SHALL treat the Plan line as a head line.

#### Scenario: Planned write
- **WHEN** a call sets `topicStatus` `planned` and `planFile` `/Users/me/.claude/plans/2026-12-20-login.md`
- **THEN** the file has `**Status:** planned` and the next line `**Plan:** /Users/me/.claude/plans/2026-12-20-login.md`

#### Scenario: Later status write
- **WHEN** a file has a Plan line and a call sets `topicStatus` `in progress`
- **THEN** the Plan line stays

#### Scenario: Ready list skips a planned file
- **WHEN** a call sets `topicStatus` `ready for plan` and another topic file has the status `planned`
- **THEN** `readyTopicFiles` does not list the planned file

### Requirement: planFile input checks
With `topicStatus` `planned`, the `planFile` input SHALL be required: an absolute path of at most 4096 bytes with no control character and no U+2028 or U+2029, after the white space around it is trimmed. `planFile` with another status, with `section` or with another action SHALL return DomainError and write nothing. An error SHALL give a byte count or a position, never the value. The action SHALL store the path as text and SHALL NOT open it.

#### Scenario: Planned with no planFile
- **WHEN** a call sets `topicStatus` `planned` and no `planFile`
- **THEN** the call returns DomainError and writes nothing

#### Scenario: Path too long
- **WHEN** `planFile` has 4097 bytes
- **THEN** the error says `planFile has 4097 bytes. The limit is 4096 bytes.` and holds no part of the path

#### Scenario: planFile with another action
- **WHEN** a `preplan_check` call sets `planFile`
- **THEN** the call returns DomainError and writes nothing

#### Scenario: White space around the path
- **WHEN** `planFile` is `/Users/me/.claude/plans/2026-12-20-login.md` with spaces before it and a tab after it
- **THEN** the file has the Plan line `**Plan:** /Users/me/.claude/plans/2026-12-20-login.md`

#### Scenario: Line separator in the path
- **WHEN** `planFile` holds U+2028 or U+2029
- **THEN** the call returns DomainError with the byte position and writes nothing

#### Scenario: Path not opened
- **WHEN** `planFile` names a path in a folder that does not exist
- **THEN** the write passes and no file or folder appears at that path

## MODIFIED Requirements

### Requirement: Preplan context
The `preplan_context` action SHALL return the plan guardrails and the topic file path, SHALL create the topic file with the skeleton only when no topic file of the slug exists, and SHALL NOT start a plan run.

- Skeleton: the title, `**Status:**` and `**Started:**` lines, then `## Goal`, `## Problem and benefit`, `## Users and effect`, `## Risk if wrong`, `## Non-goals`, `## Flows`, `## Contracts`, `## Decisions` (table header only).

#### Scenario: New topic
- **WHEN** `topic` is `auth flow`, the UTC date is `2026-10-12`, and `<main-worktree>/.sdlc-v2/preplan/` holds no topic file of the slug `auth-flow`
- **THEN** `<main-worktree>/.sdlc-v2/preplan/2026-10-12-auth-flow.md` exists with the skeleton text
- **AND** the file starts with the line `# Preplan: auth flow`, then the line `**Status:** in progress`
- **AND** the file holds a `**Started:**` line with the UTC time of the call (RFC 3339), after the `**Status:**` line
- **AND** the file holds the 8 sections in skeleton order, and `## Contracts` comes right after `## Flows` and right before `## Decisions`
- **AND** the file has no `## Open questions` section and no `## Guardrail check` section
- **AND** the file ends after the `## Decisions` table header
- **AND** `preplanCreated` is `true`
- **AND** the summary says `Created topic file 2026-10-12-auth-flow.md.`
- **AND** `next` is `Read preplanFile, then do Step 2 of the preplan skill: write the topic argument as an idea: note, then show the start card. Then ask the first question.`

#### Scenario: Existing topic
- **WHEN** the folder holds `auth-flow.md` or `2026-10-01-auth-flow.md` with all 8 skeleton headings
- **THEN** the tool returns that file
- **AND** the file content does not change
- **AND** `preplanCreated` is `false`
- **AND** `next` is `Read preplanFile, then do Step 2 of the preplan skill: write the status in progress, list the open questions and the earlier Working notes as not checked, then show the start card. Then continue with its first gap: the first empty section, then the open questions, if any.`

#### Scenario: Name that does not match
- **WHEN** the folder holds only `other-auth-flow.md`, `2026-1-12-auth-flow.md` and `auth-flow.md.bak`
- **THEN** the tool creates a new dated topic file

#### Scenario: Two matching files
- **WHEN** the folder holds `auth-flow.md` and `2026-10-01-auth-flow.md`
- **THEN** the tool returns a `DataError` that names both files
- **AND** the Suggestion is `Rename or delete one of: 2026-10-01-auth-flow.md, auth-flow.md. Then run /sdlc:preplan again.`
- **AND** no file is written

#### Scenario: Folder that cannot be listed
- **WHEN** a regular file is at the `.sdlc-v2/preplan` path
- **THEN** the tool returns an `InfraError` whose message starts with `preplan_context: list: `
- **AND** the Suggestion starts with `Make <dir> a folder that you can read`
- **AND** no file is written

#### Scenario: Folder over the bound
- **WHEN** `.sdlc-v2/preplan` holds more than 10000 names
- **THEN** the tool returns an `InfraError` with the Suggestion `Move old topic files out of <dir>. Then run /sdlc:preplan again.`
- **AND** no file is written

#### Scenario: Missing folder
- **WHEN** `.sdlc-v2/preplan` does not exist
- **THEN** the tool creates the folder and a dated topic file

#### Scenario: Bad topic
- **WHEN** `topic` is `!!!`
- **THEN** the tool returns a `DomainError` with a Suggestion
- **AND** no file is written

#### Scenario: No guardrails configured
- **WHEN** the config has no plan guardrails
- **THEN** the summary says `0 guardrail(s) loaded — none configured.`
- **AND** `next` is not empty

#### Scenario: Guardrails unavailable
- **WHEN** the plan config cannot be read
- **THEN** `next` ends with `preplan_check writes the warning into the Guardrail check line at Step 4.`

#### Scenario: Dangling preplan folder link
- **WHEN** `.sdlc-v2/preplan` is a symlink to `<target>`, which does not exist
- **THEN** the tool returns an `InfraError` whose message names `.sdlc-v2/preplan` and `<target>`
- **AND** the Suggestion is `Start a new session so the session-start hook repairs the link, or run: mkdir -p <target>`
- **AND** `<target>` is not created
- **AND** nothing is written

#### Scenario: Dangling topic file link
- **WHEN** the topic file path is a symlink whose target does not exist
- **THEN** the tool returns an `InfraError` that names the link and its target, with the Suggestion `Remove the link, then try again: rm <link>`
- **AND** the result is not `preplanCreated: false`
- **AND** nothing is written
