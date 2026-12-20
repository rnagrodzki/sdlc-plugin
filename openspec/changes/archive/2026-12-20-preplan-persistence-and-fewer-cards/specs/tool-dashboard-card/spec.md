## ADDED Requirements

### Requirement: Topic card plan file and planned status
For a preplan topic, the `dashboard_card` tool SHALL treat `planned` as a known status. It SHALL return `planFile` from the `**Plan:**` line, masked. The text card SHALL show a `Plan:` line. `planFile` SHALL be absent when the file has no Plan line.

#### Scenario: Planned topic
- **WHEN** the topic file has `**Status:** planned` and a Plan line
- **THEN** the result has `status` `planned` and `planFile` with the masked path

#### Scenario: No Plan line
- **WHEN** the topic file has no Plan line
- **THEN** the result has no `planFile`

### Requirement: Topic card Working notes
For a preplan topic, the `dashboard_card` tool SHALL return `workingNotes` with at most 20 notes of the `## Working notes` section in file order, and `workingNotesLeft` with the count of the other notes. The tool SHALL mask each note text, then cut it to 500 bytes on a rune boundary with the marker `…`. A note line with no known tag SHALL show with the tag `note`. The text card SHALL show a `WORKING NOTES` block.

#### Scenario: Many notes
- **WHEN** the topic file has 25 Working notes
- **THEN** `workingNotes` has the first 20 notes and `workingNotesLeft` is 5

#### Scenario: Note with a secret
- **WHEN** a note text holds a token
- **THEN** the note text shows the token masked

#### Scenario: No notes
- **WHEN** the topic file has no Working notes section
- **THEN** the result has no `workingNotes` and no `workingNotesLeft`
