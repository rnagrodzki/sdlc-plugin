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
With `topicStatus` `planned`, the `planFile` input SHALL be required: an absolute path of at most 4096 bytes with no control character. `planFile` with another status, with `section` or with another action SHALL return DomainError and write nothing. An error SHALL give a byte count or a position, never the value. The action SHALL store the path as text and SHALL NOT open it.

#### Scenario: Planned with no planFile
- **WHEN** a call sets `topicStatus` `planned` and no `planFile`
- **THEN** the call returns DomainError and writes nothing

#### Scenario: Path too long
- **WHEN** `planFile` has 4097 bytes
- **THEN** the error says `planFile has 4097 bytes. The limit is 4096 bytes.` and holds no part of the path

#### Scenario: planFile with another action
- **WHEN** a `preplan_check` call sets `planFile`
- **THEN** the call returns DomainError and writes nothing

#### Scenario: Path not opened
- **WHEN** `planFile` names a path in a folder that does not exist
- **THEN** the write passes and no file or folder appears at that path
