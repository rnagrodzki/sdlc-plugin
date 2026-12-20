## ADDED Requirements

### Requirement: Research offer in the dialogue
In Step 3, when an answer needs outside facts, preplan SHALL offer a research run before it writes the section. On yes it SHALL call `Skill(sdlc:research, "--caller preplan:<topic> --topic \"<t>\" --question \"<q>\" --context \"<preplanFile>\"")` in the same session.

```mermaid
sequenceDiagram
  participant U as user
  participant P as preplan skill
  participant R as research skill
  participant T as plan_support tool
  U->>P: answer that needs outside facts
  P->>U: offer a research run
  U-->>P: yes
  P->>R: Skill(sdlc:research, --caller preplan:TOPIC ...)
  R-->>P: return lines
  P->>T: preplan_write, in the write order of the reply
  P->>U: Summary text, then the next question
```

#### Scenario: Context of the call
- **WHEN** preplan starts a research run for the topic file `.sdlc-v2/preplan/2026-12-20-auth.md`
- **THEN** the call holds `--context ".sdlc-v2/preplan/2026-12-20-auth.md"`
- **AND** the call holds `--caller preplan:<topic>`

#### Scenario: Offer after a compaction
- **WHEN** a compaction stops preplan after the research run and before the write
- **AND** the user gives the same answer again
- **THEN** the new call sends the same `--topic`
- **AND** the research folder holds one file of the topic

### Requirement: Research topic reuse in preplan
A later research offer for the same answer SHALL send the same `--topic`. The research skill continues the newest file of the topic and starts no second file.

#### Scenario: Second offer for one answer
- **WHEN** preplan offers research again for the same answer
- **AND** the user says yes
- **THEN** the call sends the same `--topic` as the first call
- **AND** the research skill continues the newest file of the topic

#### Scenario: Paused bullet with no research file
- **WHEN** a `Research paused:` bullet names a research file that is gone
- **AND** the user answers the bullet with a research run
- **THEN** preplan starts a new research run with the same topic

### Requirement: Research reply routes in preplan
Preplan SHALL route each research return line to one preplan action. The scenarios of this requirement give the action for each return line.

#### Scenario: Research file line
- **WHEN** the reply has the line `Research file: <path>`
- **THEN** preplan keeps the path

#### Scenario: Topic line
- **WHEN** the reply has the line `Topic: <topic>`
- **THEN** preplan keeps the topic

#### Scenario: Complete with no gaps
- **WHEN** the research reply has `Status: complete`
- **AND** the reply has `Gaps: 0`
- **THEN** the Reason cell of the supported row ends with `Research: <path>.` before any check note

#### Scenario: Partial reply
- **WHEN** the research reply has `Status: partial`
- **THEN** preplan writes `Research: <path>.` at the end of the Reason cell of the supported row
- **AND** the note comes before any `Kept with warning:` or `Dropped by:` note

#### Scenario: Paused reply
- **WHEN** the research reply has `Status: paused`
- **THEN** preplan prints `Research <topic>: paused.`
- **AND** `## Open questions` holds `Research paused: <path>, topic "<topic>".`
- **AND** preplan writes the section with no `Research:` note

#### Scenario: Reply with gaps
- **WHEN** the research reply has `Gaps: 2`
- **THEN** preplan prints `Research <topic>: 2 gaps.`
- **AND** `## Open questions` holds `Research gaps: 2 in <path>.` in place of an earlier bullet with the same path

#### Scenario: Reply with no gaps
- **WHEN** the research reply has `Gaps: 0`
- **THEN** preplan removes the `Research gaps:` bullet with the same path

#### Scenario: Summary line
- **WHEN** the reply has the line `Summary: <text>`
- **THEN** preplan prints the text before the next question

#### Scenario: Resume line
- **WHEN** the reply has the line `Resume: <command>`
- **THEN** preplan prints the command

#### Scenario: Worker lines
- **WHEN** the reply has a `Workers failed: <ids>` line or a `Workers not stopped: <ids>` line
- **THEN** preplan prints `Research <topic>: ` and the line as it is

#### Scenario: Research error
- **WHEN** the research reply is one `Research error:` line
- **THEN** preplan prints the line
- **AND** preplan writes the section with no `Research:` note

#### Scenario: No return lines
- **WHEN** the research run returns no lines
- **THEN** preplan prints `Research returned no result.`
- **AND** preplan writes the section with no `Research:` note

### Requirement: Research write order in preplan
Preplan SHALL write the result of one research reply in a fixed call order, each call one `preplan_write` call. The same order SHALL apply to a retry and to a run after a resume of preplan.

#### Scenario: Paused write order
- **WHEN** the research reply has `Status: paused`
- **THEN** call 1 writes `section: "Open questions"` with the `Research paused:` bullet
- **AND** call 2 writes the section of the answer with no note

#### Scenario: Write order with gaps
- **WHEN** the research reply is `complete` or `partial` with gaps above 0
- **THEN** call 1 writes `section: "Open questions"` with the `Research gaps:` bullet
- **AND** call 2 writes the `## Decisions` body with the `Research:` note
- **AND** a `## Contracts` change is call 3

#### Scenario: Write order with no gaps
- **WHEN** the research reply is `complete` or `partial` with no gaps
- **THEN** call 1 writes the `## Decisions` body with the `Research:` note
- **AND** call 2 writes the other changed section, if one exists

#### Scenario: Second call fails
- **WHEN** call 2 fails
- **THEN** the bullet of call 1 stays
- **AND** the Step 3 gap order asks the bullet
- **AND** the answer to the bullet writes the row again

#### Scenario: Write order after a resume
- **WHEN** preplan resumes and writes a research reply again
- **THEN** preplan uses the same call order

### Requirement: Research bullets in the topic file
Preplan SHALL keep at most one `Research gaps:` bullet for each research file path. It SHALL add, replace or remove the `Research paused:` and `Research gaps:` bullets by the event that the scenarios name. `preplan_write` SHALL accept the note and both bullets with no rule change.

#### Scenario: Paused reply adds a bullet
- **WHEN** a reply has `Status: paused`
- **THEN** preplan adds the `Research paused:` bullet
- **AND** the `Research gaps:` bullet stays

#### Scenario: New gap count
- **WHEN** `## Open questions` holds `Research gaps: 2 in <path>.`
- **AND** a new reply for the same path has `Gaps: 1`
- **THEN** `## Open questions` holds `Research gaps: 1 in <path>.`
- **AND** `## Open questions` holds no other `Research gaps:` bullet for the path
- **AND** the `Research paused:` bullet for the path is removed

#### Scenario: Reply with no gaps removes both bullets
- **WHEN** a reply for the same path has `Gaps: 0`
- **THEN** preplan removes the `Research paused:` bullet
- **AND** preplan removes the `Research gaps:` bullet

#### Scenario: User answers a bullet
- **WHEN** the user answers a research bullet in Step 3
- **THEN** preplan removes the `Research paused:` bullet
- **AND** preplan removes the `Research gaps:` bullet

#### Scenario: New run on the same topic
- **WHEN** a new research run on the same topic returns
- **THEN** preplan removes the `Research paused:` bullet
- **AND** the reply of that run replaces the `Research gaps:` bullet

#### Scenario: Research run outside preplan
- **WHEN** a later `/sdlc:research` run outside preplan ends
- **THEN** the `Research paused:` bullet stays
- **AND** the `Research gaps:` bullet stays

### Requirement: Research bullets in the gap order and checks
The Step 3 gap order SHALL ask a `Research paused:` or `Research gaps:` bullet after the earlier gaps. Step 4 SHALL keep the `Research:` note and add its check notes after it.

#### Scenario: Gap order
- **WHEN** `## Open questions` holds an earlier gap and a `Research gaps:` bullet
- **THEN** Step 3 asks the earlier gap first

#### Scenario: Check notes after the research note
- **WHEN** Step 4 adds a check note to a row with a `Research:` note
- **THEN** the `Research:` note stays
- **AND** the check note comes after the `Research:` note

### Requirement: Sub-agent exception for research workers
Preplan SHALL start no sub-agents, with one exception: the workers of the research skill, which run in the foreground inside the research run.

#### Scenario: Research run inside preplan
- **WHEN** preplan starts a research run
- **THEN** the research workers run as foreground Agent calls
- **AND** preplan itself starts no other sub-agent
