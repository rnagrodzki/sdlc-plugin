## MODIFIED Requirements

### Requirement: Preplans tab
The Preplans tab SHALL list `preplans` of the repos in scope, newest first, with status chips (all, in progress, ready for plan, paused, planned, unknown) with counts. A status that is not in that list SHALL show as `unknown`. Each row SHALL have a status menu with `in progress`, `ready for plan`, `paused` and `planned`. A change in the menu SHALL send `POST /api/preplan-status` with no confirm question. The columns and the sort headers SHALL follow the scenarios below.

#### Scenario: Status chip
- **WHEN** the user clicks the `paused` chip
- **THEN** only topic files with status `paused` show

#### Scenario: Planned chip
- **WHEN** the user clicks the `planned` chip
- **THEN** only topic files with status `planned` show

#### Scenario: Chip with no rows
- **WHEN** the chosen status has no rows after a refresh
- **THEN** the chip stays active with count `0` and the tab shows `No preplans match this filter`

#### Scenario: Status menu change
- **WHEN** the user picks `paused` in the menu of a topic file
- **THEN** the page sends `POST /api/preplan-status` with the slug, the repo and `paused`

#### Scenario: Failed status write
- **WHEN** the status write answers 500
- **THEN** a dialog shows the message and the suggestion
- **AND** the menu shows the old status

#### Scenario: Columns
- **WHEN** the tab shows rows
- **THEN** the columns are status, topic, repo, updated, duration and the bin column
- **AND** the repo, updated and duration headers are sort buttons

#### Scenario: Updated sort
- **WHEN** the user clicks the `updated` header one time
- **THEN** the newest row is first
- **AND** a second click flips the order

#### Scenario: Repo sort
- **WHEN** the user clicks the `repo` header one time
- **THEN** the rows sort by repo name A to Z
- **AND** the header has `aria-sort` `ascending`
- **AND** the focus stays on the `repo` header after the redraw

#### Scenario: Duration sort
- **WHEN** the user clicks the `duration` header one time
- **THEN** the row with the longest duration is first
- **AND** a row with no duration is last

#### Scenario: Duration cell
- **WHEN** a row has `durationMs` `4800000`
- **THEN** its duration cell shows `1h 20m`

#### Scenario: Unknown duration cell
- **WHEN** a row has `durationMs` `0`
- **THEN** its duration cell shows `—`
- **AND** the row is last in both duration orders

### Requirement: Preplan status route
The server SHALL serve `POST /api/preplan-status` `{repo, slug, status}`. It SHALL replace only the first `**Status:**` line of the topic file through a temp file and a rename, and SHALL answer 200 `{changed, status, message}`. The status SHALL be one of `in progress`, `ready for plan`, `paused` and `planned`. The newest write SHALL win, with no version check. A `**Plan:**` line SHALL stay.

#### Scenario: Status changed
- **WHEN** a valid request sets `paused` on a topic file with status `ready for plan`
- **THEN** the file has `**Status:** paused` and every other byte is the same

#### Scenario: Same status
- **WHEN** the request status equals the file status
- **THEN** the response has `changed:false` and the file is not written

#### Scenario: Unknown status
- **WHEN** the request status is `done`
- **THEN** the response is 400 with the suggestion `Pick one of: in progress, ready for plan, paused, planned.`

#### Scenario: Symlinked topic file
- **WHEN** the topic file is a symlink
- **THEN** the response is 400 and the link stays
