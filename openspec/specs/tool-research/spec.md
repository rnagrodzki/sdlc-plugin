# tool-research Specification

## Purpose

The `research` MCP tool owns each research file and its notes folder under `<main-worktree>/.sdlc-v2/research/`. The `sdlc:research` skill changes a research file only through this tool.

## Requirements

### Requirement: Research tool registration
The server SHALL register the tool `research` with the read-only decision of the `plan_support` tool, because it writes only git-ignored plugin state. The server SHALL then list 36 tools.

#### Scenario: Tool list
- **WHEN** an MCP client lists the tools of the server
- **THEN** the list holds 36 names
- **AND** `research` is one of them

#### Scenario: Description start
- **WHEN** a client reads the description of the `research` tool
- **THEN** the first line is `INTERNAL — called by the sdlc research skill only. Owns research files in`

### Requirement: Research actions and field pairs
The `research` tool SHALL take `action` `context`, `write`, `note`, `merge` or `check`. It SHALL refuse with a DomainError a field that the action does not take, and change no file.

| Field | Taken by |
|---|---|
| `caller`, `fresh` | `context` |
| `section`, `content`, `researchStatus` | `write` |
| `workerId`, `items` | `note` |
| `final` | `check` |
| `topic` | every action |

#### Scenario: Unknown action
- **WHEN** a call sends `action` `restart`
- **THEN** the tool returns DomainError `research: action restart is not context, write, note, merge or check`
- **AND** the Suggestion is `Send one of context, write, note, merge or check.`

#### Scenario: Caller sent to write
- **WHEN** a `write` call sends `caller` `user`
- **THEN** the tool returns DomainError `write: caller is taken only by context`
- **AND** the Suggestion is `Remove caller, then call write again.`
- **AND** the research file is unchanged

#### Scenario: Final sent to merge
- **WHEN** a `merge` call sends `final` true
- **THEN** the tool returns DomainError `merge: final is taken only by check`
- **AND** the Suggestion is `Send final with the check action.`

### Requirement: Research file name
The `context` action SHALL name a first research file `YYYY-MM-DD-<slug>.md` with the UTC date of today, by the slug rule of the preplan topic files. It SHALL name a fresh file of the same date `YYYY-MM-DD-<slug>.<n>.md`, with n from 2 up. A slug never holds a dot. A topic SHALL have 1 to 50 characters, with at least one ASCII letter or digit.

#### Scenario: First file
- **WHEN** `context` runs on 2026-12-20 for topic `oauth scopes`
- **AND** no file of the topic exists
- **THEN** `.sdlc-v2/research/2026-12-20-oauth-scopes.md` exists
- **AND** `researchCreated` is true

#### Scenario: Name clash of a topic with a number
- **WHEN** topic `foo 2` and the second file of topic `foo` start on 2026-12-20
- **THEN** the two files are `2026-12-20-foo-2.md` and `2026-12-20-foo.2.md`

#### Scenario: Topic too long
- **WHEN** `topic` has 51 characters
- **THEN** the tool returns a DomainError
- **AND** the Suggestion is `Send a topic of 1 to 50 characters with a letter or digit.`

#### Scenario: Topic with no letter or digit
- **WHEN** `topic` is `---`
- **THEN** the tool returns a DomainError
- **AND** the Suggestion is `Send a topic of 1 to 50 characters with a letter or digit.`

### Requirement: Research file lookup
The tool SHALL find the file of a topic by the newest date first, then the highest n. A name with no n SHALL count as 1. With `fresh` false, the `context` action SHALL continue the newest file. With `fresh` true, it SHALL create the next suffix file and never replace a file.

#### Scenario: Newest file continues
- **WHEN** `2026-12-19-x.md` and `2026-12-20-x.2.md` exist
- **AND** `fresh` is false
- **THEN** `researchFile` names `2026-12-20-x.2.md`

#### Scenario: Name with no number
- **WHEN** `2026-12-20-x.md` and `2026-12-20-x.2.md` exist
- **AND** `fresh` is false
- **THEN** `researchFile` names `2026-12-20-x.2.md`

#### Scenario: Fresh file of the same date
- **WHEN** `context` runs with `fresh` true
- **AND** `2026-12-20-oauth-scopes.md` exists
- **THEN** the tool creates `2026-12-20-oauth-scopes.2.md`
- **AND** `2026-12-20-oauth-scopes.md` is unchanged

### Requirement: Research file skeleton
A new research file SHALL hold 5 head lines and the 7 sections `Question`, `Sub-questions`, `Findings`, `Sources`, `Search log`, `Answer` and `Open questions` in this order.

```markdown
# Research: <topic>

**Status:** in progress

**Started:** <UTC RFC 3339>

**Caller:** <user | preplan:<topic> | plan:<run id>>

**Validation:** not checked

## Question

## Sub-questions

| # | Sub-question | Lane | Status |
|---|---|---|---|

## Findings

## Sources

| S# | Title | Location | Kind | Date | Used by |
|---|---|---|---|---|---|

## Search log

| Worker | Q# | Query or tool | Result |
|---|---|---|---|

## Answer

## Open questions
```

#### Scenario: New file
- **WHEN** `context` creates a file for topic `oauth scopes` with `caller` `user`
- **THEN** the file starts with `# Research: oauth scopes`
- **AND** it holds `**Caller:** user` and `**Validation:** not checked`
- **AND** its 7 `##` headings follow in the order of the skeleton

### Requirement: Research file status
A research file SHALL have one of the statuses `in progress`, `polishing`, `complete`, `partial` and `paused`. Only the `check` action with `final` true SHALL set `complete` or `partial`. The `write` action SHALL set `in progress`, `polishing` or `paused` from any status. The dashboard status menu SHALL set `in progress` or `paused` from any status.

```mermaid
stateDiagram-v2
  [*] --> inprogress: context creates the file
  inprogress --> polishing: write researchStatus polishing
  inprogress --> paused: write researchStatus paused, or dashboard menu
  paused --> inprogress: write researchStatus in progress, or dashboard menu
  polishing --> complete: check final true, every tool check passes
  polishing --> partial: check final true, a tool check fails
  polishing --> paused: write researchStatus paused, or dashboard menu
  inprogress --> complete: check final true, every tool check passes
  inprogress --> partial: check final true, a tool check fails
  complete --> inprogress: write researchStatus in progress (reopen)
  partial --> inprogress: write researchStatus in progress (reopen)
```

#### Scenario: Complete through write
- **WHEN** a `write` call sends `researchStatus` `complete`
- **THEN** the tool returns DomainError `write: status complete is set only by the check action`
- **AND** the Suggestion is `Run the check action with final true.`

#### Scenario: Reopen of a complete file
- **WHEN** a `write` call sends `researchStatus` `in progress` for a file with status `complete`
- **THEN** the file status is `in progress`
- **AND** each section body is unchanged
- **AND** `summary` says `reopened`
- **AND** `next` is `File reopened. Write the Question section with the Added question line.`

### Requirement: Research status line
The Status line SHALL be the first line outside a code fence that starts with `**Status:** `, in the first 4096 bytes of the file. A status change SHALL replace only that line, through a temp file and a rename, and SHALL keep every other byte. A status change to the status that the file holds SHALL write nothing.

#### Scenario: Same status
- **WHEN** a `write` call sends `researchStatus` `paused` for a file with status `paused`
- **THEN** the tool writes nothing to the file

#### Scenario: Status line at byte 4097
- **WHEN** the only Status line of the file starts at byte 4097
- **THEN** a status change returns DataError `research file <path> has no **Status:** line in its first 4096 bytes`
- **AND** the Suggestion is `Add a **Status:** line near the top of the research file by hand, then try again.`
- **AND** nothing is written

#### Scenario: Status line inside a code fence
- **WHEN** the only `**Status:**` line of the file is inside a code fence
- **THEN** a status change returns the same DataError

#### Scenario: File over 8 MiB
- **WHEN** the research file has 8388609 bytes
- **THEN** a status change returns DataError `research file <path> is 8388609 bytes, limit 8388608`
- **AND** a file of 8388608 bytes is accepted

### Requirement: Research context action
The `context` action SHALL find or create the research file of the topic and SHALL return its resume fields. Its `next` SHALL be `Write the Question section, or follow the resume rules.` The other output fields are `researchFile`, `researchCreated`, `existingFiles`, `notesDir`, `today`, `maxParallelWorkers` and `summary`. An empty list in the output shows as `(none)`. `today` is the UTC date as `YYYY-MM-DD`.

#### Scenario: Two rows with one Q id
- **WHEN** two Sub-questions rows hold the `#` cell `Q2`
- **THEN** the tool returns DataError `Sub-questions rows <a> and <b> hold the same # cell`
- **AND** the Suggestion is `Give each Sub-questions row its own Q id by hand, then try again.`

#### Scenario: Unknown caller
- **WHEN** `caller` is `admin`
- **THEN** the tool returns DomainError `context: caller admin is not user, preplan:<topic> or plan:<run id>`
- **AND** the Suggestion is `Send caller user, or the form that the calling skill uses.`

#### Scenario: Caller length limit
- **WHEN** `caller` has 211 runes
- **THEN** the tool returns DomainError `context: caller has 211 runes, limit 210`
- **AND** a caller of 210 runes is accepted

#### Scenario: Empty list
- **WHEN** the file holds no `**Question:**` line
- **THEN** the output shows `question` as `(none)`

### Requirement: Research resume fields
The resume fields SHALL be `researchStatus`, `question`, `depth`, `format`, `rows`, `findings`, `gaps`, `checkRuns` and `unmergedNotes`. A row state SHALL be `answered` with 1 or more claim lines, `gap` with Gap lines only, else `open`. `depth` and `format` SHALL come from the `**Depth:**` and `**Format:**` lines.

#### Scenario: Resume fields of a new file
- **WHEN** `context` creates a new file
- **THEN** `researchStatus` is `in progress`
- **AND** `question` and `rows` are empty lists
- **AND** `depth` and `format` are empty
- **AND** `findings`, `gaps`, `checkRuns` and `unmergedNotes` are 0

#### Scenario: Question lines
- **WHEN** the file holds one `**Question:**` line and one `**Added question:**` line
- **THEN** `question` holds the two lines

#### Scenario: Token in the Question line
- **WHEN** the `**Question:**` line holds a `ghp_` token
- **THEN** `question` holds the line with the token masked

#### Scenario: Long Question line
- **WHEN** the `**Question:**` line has 501 characters
- **THEN** `question` holds the line cut to 500 characters

#### Scenario: Depth and format lines
- **WHEN** the file holds `**Depth:** deep` and `**Format:** report`
- **THEN** `depth` is `deep`
- **AND** `format` is `report`

#### Scenario: Row states and counts
- **WHEN** row `Q1` has no claim line and no Gap line
- **AND** row `Q2` has one claim line
- **AND** row `Q3` has Gap lines only
- **THEN** `rows` is `[{"q": "Q1", "state": "open"}, {"q": "Q2", "state": "answered"}, {"q": "Q3", "state": "gap"}]`
- **AND** `findings` is 1
- **AND** `gaps` is 1

#### Scenario: Check runs
- **WHEN** `check.jsonl` holds two `check-run` lines
- **THEN** `checkRuns` is 2

#### Scenario: Notes not merged
- **WHEN** the notes files hold 5 lines
- **AND** `merge.json` lists 3 of the lines
- **THEN** `unmergedNotes` is 2

### Requirement: Research worker limit
The `context` action SHALL return `maxParallelWorkers` from the key `[research] maxParallelWorkers` of the local config files, with the default 4 and the range 1 to 8. The project file SHALL win over the user file. A read or parse error of a local file SHALL give an InfraError, never the default.

#### Scenario: No local file
- **WHEN** no local config file exists
- **THEN** `maxParallelWorkers` is 4

#### Scenario: No key
- **WHEN** no local config file holds `[research]`
- **THEN** `maxParallelWorkers` is 4

#### Scenario: Value in range
- **WHEN** `.sdlc-v2/local.toml` holds `[research] maxParallelWorkers = 6`
- **THEN** `maxParallelWorkers` is 6

#### Scenario: Project file wins
- **WHEN** the user local file holds `[research] maxParallelWorkers = 2`
- **AND** `.sdlc-v2/local.toml` holds `[research] maxParallelWorkers = 6`
- **THEN** `maxParallelWorkers` is 6

#### Scenario: Value out of range
- **WHEN** `.sdlc-v2/local.toml` holds `[research] maxParallelWorkers = 9`
- **THEN** the tool returns DomainError `research.maxParallelWorkers must be 1 to 8 (got 9)`
- **AND** the Suggestion names `[research] maxParallelWorkers` and the range 1 to 8

#### Scenario: Long refused value
- **WHEN** the refused value is a text of 41 characters with a `ghp_` token
- **THEN** the DomainError shows the value masked
- **AND** the shown value has at most 40 characters

#### Scenario: Config parse error
- **WHEN** `.sdlc-v2/local.toml` does not parse
- **THEN** the tool returns an InfraError
- **AND** the output has no `maxParallelWorkers`
- **AND** the cause in the error is masked and cut to 500 characters
- **AND** the Suggestion ends with `then run the research skill again.`

### Requirement: Research write action
The `write` action SHALL replace the whole body of one of the sections `Question`, `Sub-questions`, `Answer` and `Open questions`, or the Status line, or both. It SHALL apply the section first, then the status, and SHALL keep every other part of the file.

#### Scenario: Section and status in one call
- **WHEN** a `write` call sends `section` `Answer` and `researchStatus` `polishing`
- **THEN** the Answer body is the new content
- **AND** the status is `polishing`
- **AND** every other part of the file is unchanged

#### Scenario: Status only
- **WHEN** a `write` call sends only `researchStatus` `paused`
- **THEN** every section body is unchanged
- **AND** `summary` says `sections unchanged`

### Requirement: Research write refusals
The `write` action SHALL refuse with a DomainError each bad input of the scenarios of this requirement, and SHALL change no file.

#### Scenario: Merge section refused
- **WHEN** a `write` call sends `section` `Findings`
- **THEN** the tool returns DomainError `write: section Findings is written only by the merge action`
- **AND** the Suggestion is `Send the items with the note action, then run the merge action.`

#### Scenario: Other merge sections refused
- **WHEN** a `write` call sends `section` `Sources` or `Search log`
- **THEN** the tool returns DomainError `write: section <name> is written only by the merge action`

#### Scenario: Blank content
- **WHEN** `content` is empty or blank
- **THEN** the tool returns DomainError `write: content of <section> is blank. Send the full new body`

#### Scenario: Heading line in the content
- **WHEN** line 3 of `content` starts with `#` or `##` outside a code fence
- **THEN** the tool returns DomainError `write: line 3 starts a heading`

#### Scenario: Open fence at the end of the content
- **WHEN** a code fence opens at line 5 of `content`
- **AND** the fence does not close
- **THEN** the tool returns DomainError `write: a code fence opens at line 5 and does not close`

#### Scenario: Content size boundary
- **WHEN** `content` has 65537 bytes
- **THEN** the tool returns DomainError `write: content is 65537 bytes, limit 65536`
- **AND** a content of 65536 bytes is written

#### Scenario: Too many sub-questions
- **WHEN** `content` of `Sub-questions` holds 13 rows
- **THEN** the tool returns DomainError `write: Sub-questions has 13 rows, limit 12`

#### Scenario: Section with no content
- **WHEN** a `write` call sends `section` with no `content`
- **THEN** the tool returns DomainError `write: content is required with section`

#### Scenario: Content with no section
- **WHEN** a `write` call sends `content` with no `section`
- **THEN** the tool returns DomainError `write: section is required with content`

#### Scenario: No section and no status
- **WHEN** a `write` call sends neither `section` nor `researchStatus`
- **THEN** the tool returns DomainError `write: send section with content, or researchStatus`
- **AND** the file is unchanged

### Requirement: Research write next text
The `write` action SHALL return the `next` text of its outcome, as the scenarios of this requirement state.

#### Scenario: Question written
- **WHEN** a `write` call writes the `Question` section
- **THEN** `next` is `Question saved. Write the Sub-questions section.`

#### Scenario: Sub-questions written
- **WHEN** a `write` call writes the `Sub-questions` section
- **THEN** `next` is `Sub-questions saved. Continue with the approval step, or start the workers when the plan is approved.`

#### Scenario: Open questions written
- **WHEN** a `write` call writes the `Open questions` section
- **THEN** `next` is `Open questions saved. Continue the current step.`

#### Scenario: Answer written
- **WHEN** a `write` call writes the `Answer` section
- **THEN** `next` is `Answer saved. Run the check action with final true.`

#### Scenario: Same body
- **WHEN** a `write` call sends the body that the `Answer` section holds
- **THEN** `written` is false
- **AND** `next` is `Section unchanged. Continue the current step.`

#### Scenario: Pause or polish only
- **WHEN** a `write` call sends only `researchStatus` `paused` or `polishing`
- **THEN** `next` is `Status set to <status>. Continue the current step.`

#### Scenario: In progress on a file that is not complete or partial
- **WHEN** a `write` call sends only `researchStatus` `in progress` for a file with status `paused`
- **THEN** `next` is `Status set to in progress. Continue the current step.`

### Requirement: Research write parity with preplan_write
The `write` action SHALL give the error class of `plan_support` `preplan_write` for each shared input state. It SHALL use the newest file when two files of the topic exist.

#### Scenario: Bad topic
- **WHEN** a `write` call sends a blank topic
- **THEN** the tool returns a DomainError
- **AND** the Suggestion is `Send a topic of 1 to 50 characters with a letter or digit.`

#### Scenario: No file for the topic
- **WHEN** a `write`, `note`, `merge` or `check` call names a topic with no research file
- **THEN** the tool returns a DomainError
- **AND** the Suggestion is `Run the context action for the topic first.`

#### Scenario: Path that is not a regular file
- **WHEN** the research file path is a folder, a link or not a regular file
- **THEN** the tool returns a DomainError
- **AND** the Suggestion is `Remove <path>, then run the context action again.`

#### Scenario: File over 8 MiB on write
- **WHEN** a `write` call names a research file of 8388609 bytes
- **THEN** the tool returns a DataError
- **AND** the Suggestion is `Start a fresh file with context and fresh true.`

#### Scenario: Read or write failure
- **WHEN** the read or the write of the research file fails
- **THEN** the tool returns an InfraError
- **AND** the file is unchanged
- **AND** the Suggestion is `Check the permissions of <path>, then call the action again.`

#### Scenario: Heading absent
- **WHEN** the file has no `## Answer` heading outside a code fence
- **AND** a `write` call sends `section` `Answer`
- **THEN** the tool returns DataError `write: section Answer has no ## heading outside a code fence`
- **AND** the Suggestion is `Add the ## Answer heading by hand outside any code fence, then send the write again.`

#### Scenario: Heading hidden by an open fence
- **WHEN** the `## Answer` heading is after a code fence that does not close
- **AND** a `write` call sends `section` `Answer`
- **THEN** the tool returns the same DataError

#### Scenario: Open fence after the section
- **WHEN** a code fence that does not close is after the `## Answer` section
- **AND** a `write` call sends `section` `Answer`
- **THEN** the tool writes the section
- **AND** `summary` names the open fence

#### Scenario: Two files of the topic
- **WHEN** `2026-12-20-x.md` and `2026-12-20-x.2.md` exist
- **AND** a `write` call names topic `x`
- **THEN** the tool writes `2026-12-20-x.2.md` with no error

### Requirement: Research note action
The `note` action SHALL check every item first, then append each item as one masked and cut JSON line to `<file stem>.notes/<workerId>.jsonl` in one write. Its `next` SHALL be `Return to the skill. The merge runs after the wave.` The other output fields are `appended`, `notesFile` and `summary`. An invalid item SHALL refuse the whole call, and nothing is written.

#### Scenario: Valid note
- **WHEN** worker `w1` sends a `claim`, a `source` and a `search` item
- **THEN** `.sdlc-v2/research/<file stem>.notes/w1.jsonl` gets 3 lines
- **AND** `appended` is 3

#### Scenario: One invalid item
- **WHEN** a `note` call sends 3 items
- **AND** item 3 is invalid
- **THEN** the tool returns a DomainError
- **AND** the notes file gets no line

#### Scenario: Note on a complete file
- **WHEN** the research file has status `complete`
- **THEN** the tool returns DomainError `note: the research file is complete. Notes are not accepted`

#### Scenario: Notes file limit
- **WHEN** the new lines make `w1.jsonl` pass 1048576 bytes
- **THEN** the tool returns DataError `note: notes file w1.jsonl is <n> bytes, limit 1048576`
- **AND** the Suggestion is `Start the next worker with a new worker id.`

### Requirement: Research note item kinds
Each note item SHALL have one kind of `claim`, `inference`, `gap`, `conflict`, `source`, `search` and `quote-check`, with the required fields of that kind. The `q` field SHALL name a row of the Sub-questions table. A source id SHALL have the form `<workerId>-s<n>`.

#### Scenario: Claim item
- **WHEN** a `claim` item holds `q`, `text`, `sources` with 1 or more ids, and `quote`
- **THEN** the item is accepted

#### Scenario: Claim with an unknown source
- **WHEN** a `claim` item cites a source id that no `source` item of this worker holds
- **THEN** the tool returns a DomainError

#### Scenario: Inference and gap items
- **WHEN** an `inference` item or a `gap` item holds `q` and `text`
- **THEN** the item is accepted

#### Scenario: Conflict with one source
- **WHEN** a `conflict` item holds `q`, `text` and `sources` with 1 id
- **THEN** the tool returns a DomainError
- **AND** a `conflict` item with 2 sources is accepted

#### Scenario: Source item
- **WHEN** a `source` item of worker `w1` holds `id` `w1-s1`, `title`, `location`, `sourceKind` and `date`
- **THEN** the item is accepted

#### Scenario: Source id used again
- **WHEN** worker `w1` sends a second `source` item with `id` `w1-s1`
- **THEN** the tool returns a DomainError

#### Scenario: Source kind
- **WHEN** a `source` item has `sourceKind` `blog`
- **THEN** the tool returns a DomainError
- **AND** `primary`, `secondary`, `code`, `doc` and `internal` are accepted

#### Scenario: Invalid date
- **WHEN** a `source` item has `date` `2026-02-30`
- **THEN** the tool returns DomainError `note: item <i> (source): date 2026-02-30 is not YYYY-MM-DD or undated`
- **AND** `2026-02-28` is accepted
- **AND** `undated` is accepted

#### Scenario: Search result value
- **WHEN** a `search` item holds `q`, `query` and `result` `good`
- **THEN** the tool returns a DomainError
- **AND** the results `useful`, `empty` and `weak` are accepted

#### Scenario: Quote-check item
- **WHEN** a `quote-check` item holds `q`, `source` `S2`, `quote` and `result` `missed`
- **THEN** the tool returns a DomainError
- **AND** the results `found`, `not-found` and `unverified` are accepted

#### Scenario: Field that the kind does not take
- **WHEN** item 2 is a `gap` item with a `quote`
- **THEN** the tool returns DomainError `note: item 2 (gap): field quote is not taken by gap`
- **AND** the Suggestion is `Remove quote from item 2, then send all items again.`

#### Scenario: Unknown row
- **WHEN** an item has `q` `Q9`
- **AND** the Sub-questions table has no row `Q9`
- **THEN** the tool returns a DomainError

### Requirement: Research note text caps
The `note` action SHALL mask each text field, then cut it to its cap and add the marker ` [cut]`. The caps SHALL be 1000 characters for `text`, 300 for `quote`, 200 for `title`, 500 for `location` and 300 for `query`.

#### Scenario: Quote over the cap
- **WHEN** a `quote` has 301 characters
- **AND** the quote holds a `ghp_` token
- **THEN** the stored quote holds the token masked, 300 characters and the marker ` [cut]`

#### Scenario: Text over the cap
- **WHEN** a `text` has 1001 characters
- **THEN** the stored text holds 1000 characters and the marker ` [cut]`

### Requirement: Research note call limits
A `note` call SHALL hold 1 to 200 items. A claim item or a conflict item SHALL list at most 20 unique sources. The `workerId` SHALL be `w1` to `w99` or `verifier`, and the id `check` SHALL be refused.

#### Scenario: Item count limit
- **WHEN** a `note` call sends 201 items
- **THEN** the tool returns DomainError `note: items holds 201 items, limit 1 to 200`

#### Scenario: Too many sources
- **WHEN** a `claim` item lists 21 unique sources
- **THEN** the tool returns a DomainError
- **AND** a claim with 20 unique sources is accepted

#### Scenario: Worker id check
- **WHEN** `workerId` is `check`
- **THEN** the tool returns DomainError `note: worker id check is not w1 to w99 or verifier`

### Requirement: Research merge action
The `merge` action SHALL build the `Findings`, `Sources` and `Search log` sections again from every notes line, with the research file as the base. Its `next` SHALL be `Run the next wave, or the check action after the last wave.` The other output fields are `merged`, `sourcesDeduped`, `claimsToGap` and `rows`. The merge SHALL write the research file first, then `merge.json`, each through a temp file and a rename.

#### Scenario: Repeated merge
- **WHEN** two merges run in a row with no new notes
- **THEN** the research file bytes are the same after each merge

#### Scenario: merge.json write fails
- **WHEN** the `merge.json` write fails after the research file write
- **THEN** `unmergedNotes` stays above 0
- **AND** the next merge runs again for the same notes

#### Scenario: Last line not complete
- **WHEN** the last line of `w1.jsonl` has no line end
- **AND** that line does not parse
- **THEN** the merge skips the line
- **AND** the warnings hold `w1.jsonl: last line is not complete`

#### Scenario: Bad line in the middle
- **WHEN** line 3 of `w1.jsonl` does not parse
- **AND** a line follows line 3
- **THEN** the tool returns DataError `merge: w1.jsonl line 3 does not parse`
- **AND** the Suggestion is `Delete line 3 of <path>, then run the merge again.`

### Requirement: Research merge section rules
The merge SHALL build again each `### Q<n>` block and each Search log row of a Q id with notes lines. It SHALL keep the other blocks and rows as the file holds them.

#### Scenario: Continued complete file
- **WHEN** a merge runs on a reopened file that held blocks `Q1` and `Q2`
- **AND** new notes exist only for `Q3`
- **THEN** the blocks `Q1` and `Q2` and their `S<n>` ids are unchanged

#### Scenario: Hand edit in a block with notes
- **WHEN** a user edits the `### Q1` block by hand
- **AND** notes lines exist for `Q1`
- **THEN** the merge builds the `### Q1` block again without the hand edit
- **AND** the other blocks stay

#### Scenario: Search log rows
- **WHEN** `Q1` has notes lines
- **AND** `Q2` has no notes lines
- **THEN** the merge builds the Search log rows of `Q1` again
- **AND** the Search log rows of `Q2` stay

#### Scenario: Sources numbers
- **WHEN** the Sources table holds `S1` to `S4`
- **AND** `w1` and `w2` each cite one new location
- **THEN** each known location keeps its `S<n>`
- **AND** the location of `w1` gets `S5`
- **AND** the location of `w2` gets `S6`
- **AND** the `Used by` cells show the new citations

#### Scenario: Sub-questions status cells
- **WHEN** a merge runs
- **THEN** each Status cell of the Sub-questions table is `answered`, `gap` or `open`
- **AND** the `#`, Sub-question and Lane cells and the row order are unchanged

### Requirement: Research location match
The merge SHALL drop the fragment, the final slash and the `:line` suffix of a file path before it compares two source locations. It SHALL also drop the `utm_*`, `fbclid` and `gclid` query keys. It SHALL compare the scheme and the host in lower case.

#### Scenario: One location from two workers
- **WHEN** `w1` cites `HTTPS://A.dev/x/?utm_source=mail#top` for `Q1`
- **AND** `w2` cites `https://a.dev/x` for `Q3`
- **THEN** the Sources table has one row for the location
- **AND** its `Used by` cell is `w1:Q1, w2:Q3`
- **AND** `sourcesDeduped` is 1

#### Scenario: Line suffix of a file path
- **WHEN** `w1` cites `internal/x.go:4`
- **AND** `w2` cites `internal/x.go:9`
- **THEN** the Sources table has one row for `internal/x.go`

#### Scenario: Two Sources rows with one location
- **WHEN** the file holds rows `S2` and `S7` with one location
- **AND** a new claim cites that location
- **THEN** the claim line cites `[S2]`
- **AND** the warnings hold `Sources rows S2 and S7 hold the same location`

### Requirement: Research quote result in merge
The merge SHALL change each claim line by the `quote-check` result of its quote in `check.jsonl`.

#### Scenario: Quote found
- **WHEN** the `quote-check` result of a claim is `found`
- **THEN** the claim line is unchanged

#### Scenario: Quote not found
- **WHEN** `check.jsonl` holds a `quote-check` line with `result` `not-found` for a claim of `Q2` that cites `S3`
- **THEN** the claim line becomes `Gap: quote not found in S3: <claim>`

#### Scenario: Quote unverified
- **WHEN** the `quote-check` result of a claim is `unverified`
- **THEN** the claim line gets ` [unverified]` after the quote

### Requirement: Research check action
The `check` action SHALL run the tool checks, check each file quote and write the Validation line. With `final` true it SHALL set `complete` when no check fails, or `partial` when a check fails. Each call SHALL append one `check-run` line to `check.jsonl`. `checkRuns` SHALL count these lines, this call included.

```mermaid
sequenceDiagram
  participant K as research skill
  participant T as research tool
  participant F as filesystem
  K->>T: check, final
  T->>F: read the research file, the notes and check.jsonl
  T->>F: read each file quote inside the active worktree
  T->>F: append quote-check lines and one check-run line to check.jsonl
  T->>F: merge: write the research file, then merge.json
  T->>F: write the Validation line, and with final true the status
  opt final true and complete
    T->>F: delete the notes folder
  end
  T-->>K: status, checkRuns, failedChecks, next
```

#### Scenario: First round passes
- **WHEN** `check` runs with `final` false
- **AND** no check fails
- **THEN** the status is unchanged
- **AND** `next` is `All tool checks pass. Run the J checks, then polish the Answer.`

#### Scenario: First round fails
- **WHEN** `check` runs with `final` false
- **AND** a check fails
- **AND** `check.jsonl` holds no earlier `check-run` line
- **THEN** `checkRuns` is 1
- **AND** the status is unchanged
- **AND** `next` is `Run one extra round for the rows of the failed checks, then call check again. A quick run polishes the Answer instead.`

#### Scenario: Second round
- **WHEN** `check` runs with `final` false
- **AND** a check fails
- **AND** `check.jsonl` holds one earlier `check-run` line
- **THEN** `checkRuns` is 2
- **AND** the status is unchanged
- **AND** `next` is `No extra round is left. Write each open item as a Gap line or an Open questions bullet, then polish the Answer.`

#### Scenario: Final check passes
- **WHEN** `check` runs with `final` true
- **AND** no tool check fails
- **THEN** the file status is `complete`
- **AND** the notes folder of the file is gone
- **AND** `next` is `Research complete. Print the return lines.`

#### Scenario: Notes delete fails
- **WHEN** `check` runs with `final` true
- **AND** no tool check fails
- **AND** the notes folder delete fails
- **THEN** the file status is `complete`
- **AND** one warning names the notes folder
- **AND** `next` is `Research complete. Delete the notes folder <path>, then print the return lines.`

#### Scenario: Final check fails
- **WHEN** `check` runs with `final` true
- **AND** the rule `primary-source` fails for `Q2`
- **THEN** the file status is `partial`
- **AND** the notes folder stays
- **AND** `failedChecks` holds `{"rule": "primary-source", "section": "Sources", "q": "Q2"}` with a `detail`
- **AND** `next` is `Research partial. Print the return lines with the gap count.`

#### Scenario: check.jsonl over the bound
- **WHEN** `check.jsonl` has 1048577 bytes
- **THEN** the tool returns DataError `check: check.jsonl is 1048577 bytes, limit 1048576`
- **AND** nothing is written

### Requirement: Research check output
The `check` output SHALL hold `validationLine`, `complete`, `status`, `claimsToGap`, `quotesUnverified`, `gaps`, `checkRuns`, `failedChecks` and `next`. Each failed check SHALL name `rule`, `section`, `q` and `detail`. A `detail` SHALL be masked, then cut to 300 characters with the marker ` [cut]`.

#### Scenario: Long detail
- **WHEN** the `detail` of a failed check has 301 characters
- **THEN** the `detail` holds 300 characters and the marker ` [cut]`

#### Scenario: Output fields
- **WHEN** `check` runs
- **THEN** the output holds each of the 9 fields of this requirement

### Requirement: Research Validation line
The `check` action SHALL write a Validation line with 8 counts and the UTC time. The counts SHALL be questions, answered, gaps, claims, unsourced, no quote, quotes not found and quotes unverified.

#### Scenario: Validation line after a check
- **WHEN** `check` runs at 2026-12-20T10:00:00Z
- **THEN** the `**Validation:**` line holds the 8 counts
- **AND** the line holds the time `2026-12-20T10:00:00Z`

### Requirement: Research checks of Question and Sub-questions
The rule `question-fields` SHALL pass when the Question, Scope in, Scope out and Done when lines are present. The rule `subq-rows` SHALL pass with 1 to 12 Sub-questions rows. The rule `subq-open` SHALL pass when no row is open.

#### Scenario: Scope out line absent
- **WHEN** the Question section has no Scope out line
- **THEN** `failedChecks` holds the rule `question-fields` with the section `Question`

#### Scenario: Open row
- **WHEN** one Sub-questions row is `open`
- **THEN** `failedChecks` holds the rule `subq-open` with the section `Sub-questions`

### Requirement: Research checks of Findings
In the Findings section, the rule `findings-block` SHALL pass with one `### Q<n>` block for each row, each with a claim or a Gap line. `claim-source` SHALL pass when each claim has a source id, and `findings-quote` when each claim has a quote. `conflict-sources` SHALL pass when each Conflict line names 2 sources. `quote-not-found` SHALL pass when each file or code quote is in its file.

#### Scenario: Claim with no source id
- **WHEN** one claim line of `Q1` has no source id
- **THEN** `failedChecks` holds the rule `claim-source` with the section `Findings`

#### Scenario: Block absent
- **WHEN** row `Q3` has no `### Q3` block
- **THEN** `failedChecks` holds the rule `findings-block` for `Q3`

### Requirement: Research checks of Sources
In the Sources section, the rule `sources-cited` SHALL pass when each cited id has a row, and `sources-used` when each row is cited. `sources-fields` SHALL pass when Location and Kind are filled. `primary-source` SHALL pass when each answered row has a primary, code or doc source.

#### Scenario: Row that no claim cites
- **WHEN** the Sources row `S4` is not cited
- **THEN** `failedChecks` holds the rule `sources-used` with the section `Sources`

#### Scenario: Secondary sources only
- **WHEN** the answered row `Q2` cites only `secondary` sources
- **THEN** `failedChecks` holds the rule `primary-source` for `Q2`

### Requirement: Research checks of Search log, Answer and Open questions
The rule `searchlog-row` SHALL pass with a Search log row for each sub-question. `gap-queries` SHALL pass when a gap-only row has 2 or more different queries. `answer-coverage` SHALL pass when each sub-question and its confidence appear in the Answer, in the form brief, comparison or report. `openq-bullets` SHALL pass when Open questions holds only `- ` bullets.

#### Scenario: Gap row with one query
- **WHEN** the gap-only row `Q4` has one query in the Search log
- **THEN** `failedChecks` holds the rule `gap-queries` for `Q4`

#### Scenario: Open questions with a numbered line
- **WHEN** the Open questions section holds the line `1. who owns the scope list`
- **THEN** `failedChecks` holds the rule `openq-bullets` with the section `Open questions`

### Requirement: Research file quote check
The `check` action SHALL compare each file or code quote with its file inside the active worktree. It SHALL collapse whitespace and keep the letter case. An unverified quote SHALL not stop `complete`.

#### Scenario: Quote found in the file
- **WHEN** the quote is in the file after a whitespace collapse, with the same letter case
- **THEN** the quote result is `found`

#### Scenario: Quote not in the file
- **WHEN** the quote is not in the file
- **THEN** the quote result is `not-found`
- **AND** the claim becomes a Gap line in the same call

#### Scenario: Quote with a marker
- **WHEN** the quote holds the mask marker or the cut marker
- **THEN** the quote result is `unverified`
- **AND** the tool does not compare the quote

#### Scenario: File absent
- **WHEN** the quote file is absent or cannot be read
- **THEN** the quote result is `unverified`

#### Scenario: Quote file outside the repository
- **WHEN** a claim cites a code source with the location `../other/x.go:4`
- **THEN** the quote result is `unverified` with the detail `path outside the repository`
- **AND** an absolute path, a `..` path or a link that leaves the active worktree gives the same result

#### Scenario: Quote file size boundary
- **WHEN** the quote file has 1048577 bytes
- **THEN** the quote result is `unverified` with the detail `file over 1 MiB`
- **AND** a file of 1048576 bytes is read

#### Scenario: Worktree not found
- **WHEN** the active worktree is not found
- **THEN** each file quote result is `unverified` with the detail `active worktree not found`

#### Scenario: Unverified quote with final true
- **WHEN** `check` runs with `final` true
- **AND** one quote is `unverified`
- **AND** no tool check fails
- **THEN** the file status is `complete`

### Requirement: Research error text mask
Each error text of the `research` tool that copies a value of the caller SHALL mask the value and cut it to 40 characters. Each InfraError cause SHALL be masked and cut to 500 characters.

#### Scenario: Token as the caller
- **WHEN** a `context` call sends a bearer token as `caller`
- **THEN** the error text holds `[REDACTED]` and no token
- **AND** the copied value has at most 40 characters
