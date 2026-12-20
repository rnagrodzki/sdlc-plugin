## ADDED Requirements

### Requirement: Research file list
The snapshot SHALL give each repo `research`: the newest 100 `.md` files of `.sdlc-v2/research/`, newest first. Each entry SHALL hold `slug`, `topic`, `status`, `startedAt`, `caller` and `unread`, read from the first 4096 bytes of the file. The snapshot SHALL mask `topic`, `status`, `startedAt` and `caller`, then cut each value to 500 characters with `…` as the last character.

#### Scenario: Over the cap
- **WHEN** the research folder holds 120 `.md` files
- **THEN** `research` holds the newest 100

#### Scenario: Slug of a suffix file
- **WHEN** the research folder holds `2026-12-20-x.md`
- **AND** the research folder holds `2026-12-20-x.2.md`
- **THEN** `research` holds the slug `2026-12-20-x`
- **AND** `research` holds the slug `2026-12-20-x.2`

#### Scenario: Long topic
- **WHEN** the `# Research:` line of a file holds 600 characters
- **THEN** the row `topic` holds 500 characters
- **AND** the last character of the row `topic` is `…`

#### Scenario: Token in the topic
- **WHEN** the `# Research:` line holds `ghp_` and 36 letters
- **THEN** the row `topic` holds the token masked

#### Scenario: Head read fails
- **WHEN** the head read of one file fails
- **THEN** that row has `unread: true`
- **AND** the row keeps the topic from the file name
- **AND** the snapshot reads the other rows

#### Scenario: No Started line
- **WHEN** the first 4096 bytes of a file hold no Started line
- **THEN** the row has `unread: true`

#### Scenario: Status line in a code fence
- **WHEN** the only Status line in the first 4096 bytes is inside a code fence
- **THEN** the row has `unread: true`

#### Scenario: Status line at the head boundary
- **WHEN** the Status line of a file ends at byte 4096
- **THEN** the row has the status
- **AND** the row has `unread: false`
- **AND** a Status line that starts at byte 4097 gives `unread: true`

#### Scenario: Research folder absent
- **WHEN** `.sdlc-v2/research` does not exist
- **THEN** `research` is `[]`
- **AND** `warnings` holds no research entry

#### Scenario: Folder that cannot be listed
- **WHEN** `.sdlc-v2/research` cannot be listed
- **THEN** `research` is `[]`
- **AND** `warnings` has one entry that starts with `Research folder not read: `
- **AND** the cause in that entry is masked

#### Scenario: Link in the research folder
- **WHEN** a `.md` entry of the research folder is a link
- **THEN** `research` holds no row for the link

#### Scenario: Entry that is not a regular file
- **WHEN** a `.md` entry of the research folder is not a regular file
- **THEN** `research` holds no row for the entry

#### Scenario: Notes folder and other files
- **WHEN** the research folder holds `2026-12-20-x.notes/` and `readme.txt`
- **THEN** `research` holds no row for them

### Requirement: Research status route
The server SHALL serve `POST /api/research-status` `{repo, slug, status}` and SHALL accept only the status `in progress` or `paused`. It SHALL replace only the first Status line of the research file, through a temp file and a rename. A slug that is empty, `.` or `..`, that holds a path separator, or that ends in `.md` SHALL get 400 `BAD_REQUEST`.

#### Scenario: Pause a research file
- **WHEN** the page sends `POST /api/research-status` with `{"repo": "/path/a", "slug": "2026-12-20-x", "status": "paused"}`
- **THEN** the response is 200 `{"changed": true, "status": "paused", "message": "Set the research file 2026-12-20-x to paused."}`
- **AND** every head line of the file except Status is unchanged

#### Scenario: Body too large
- **WHEN** the request body is over 8 KiB
- **THEN** the response is 413 `BODY_TOO_LARGE`

#### Scenario: Repo not registered
- **WHEN** the `repo` field names a repo that is not registered
- **THEN** the response is 404 `REPO_NOT_FOUND`

#### Scenario: Slug with a separator
- **WHEN** the slug is `a/b`
- **THEN** the response is 400 `BAD_REQUEST`

#### Scenario: Slug at the length limit
- **WHEN** the slug is 240 bytes
- **THEN** the slug passes the length check

#### Scenario: Slug over the length limit
- **WHEN** the slug is 241 bytes
- **THEN** the response is 400 `BAD_REQUEST`
- **AND** the message is `The slug field is longer than 240 bytes`
- **AND** the suggestion is `Send the slug of a research file of the list.`

#### Scenario: No file for the slug
- **WHEN** no research file has the slug
- **THEN** the response is 400 `BAD_REQUEST`

#### Scenario: Slug of a folder
- **WHEN** the slug names a folder
- **THEN** the response is 400 `BAD_REQUEST`

#### Scenario: Slug of a link
- **WHEN** the slug names a link
- **THEN** the response is 400 `BAD_REQUEST`
- **AND** the link stays
- **AND** the target of the link stays

#### Scenario: Complete from the page
- **WHEN** the body has `status` `complete`
- **THEN** the response is 400 with code `BAD_REQUEST`
- **AND** the message is `Status complete is set only by the research check action`
- **AND** the suggestion is `Pick in progress or paused.`

#### Scenario: Unknown status
- **WHEN** the body has `status` `done`
- **THEN** the response is 400 `BAD_REQUEST`

#### Scenario: No Status line
- **WHEN** the first 4096 bytes of the file hold no Status line
- **THEN** the response is 500 `DELETE_FAILED`
- **AND** the message and the suggestion are the DataError text and the Suggestion of the `research` tool

#### Scenario: Read failure
- **WHEN** the read of the research file fails
- **THEN** the response is 500 `DELETE_FAILED`

#### Scenario: Write failure
- **WHEN** the write of the research file fails
- **THEN** the response is 500 `DELETE_FAILED`

### Requirement: Research delete route
The server SHALL serve `POST /api/research-delete` `{repo, slug}` with the slug and repo checks of the status route. It SHALL remove the notes folder `<slug>.notes` first and the research file second.

#### Scenario: Delete a research file
- **WHEN** the page sends `POST /api/research-delete` with `{"repo": "/path/a", "slug": "2026-12-20-x"}`
- **AND** the file and its notes folder exist
- **THEN** the response is 200 `{"deleted": true, "alreadyGone": false, "message": "Deleted the research file 2026-12-20-x and its notes folder."}`
- **AND** `2026-12-20-x.md` is gone
- **AND** `2026-12-20-x.notes` is gone

#### Scenario: File already gone
- **WHEN** no research file has the slug
- **THEN** the response is 200 `{"deleted": false, "alreadyGone": true, "message": "The research file <slug> is already gone."}`

#### Scenario: Notes folder with no file
- **WHEN** no research file has the slug
- **AND** the notes folder of the slug exists
- **THEN** the route removes the notes folder
- **AND** the response has `alreadyGone: true`

#### Scenario: No notes folder
- **WHEN** the notes folder of the slug is absent
- **THEN** the response is 200 with `deleted: true`
- **AND** the message names the research file only

#### Scenario: Notes folder is a link
- **WHEN** the notes folder of the slug is a link
- **THEN** the response is 200 with `deleted: true`
- **AND** the route removes only the link
- **AND** the target of the link stays

#### Scenario: Research file is a link
- **WHEN** the research file is a link
- **THEN** the response is 200 with `deleted: true`
- **AND** the route removes only the link
- **AND** the target of the link stays

#### Scenario: Notes folder outside the research folder
- **WHEN** `<slug>.notes` resolves outside `.sdlc-v2/research/`
- **THEN** the response is 400 `BAD_REQUEST`
- **AND** the message is `Notes folder <slug>.notes resolves outside .sdlc-v2/research/`
- **AND** the suggestion is `Remove the notes folder by hand.`
- **AND** the route removes nothing

#### Scenario: Notes folder delete fails
- **WHEN** the delete of the notes folder fails
- **THEN** the response is 500 `DELETE_FAILED`
- **AND** the message is `Notes folder <slug>.notes not removed: <cause>`
- **AND** the suggestion is `Check the permissions of .sdlc-v2/research/, then delete again.`
- **AND** the research file stays

#### Scenario: Research file delete fails
- **WHEN** the route removes the notes folder
- **AND** the delete of the research file fails
- **THEN** the response is 500 `DELETE_FAILED`
- **AND** the message is `Removed <slug>.notes. Research file <slug>.md not removed: <cause>`
- **AND** the suggestion is `Check the permissions of .sdlc-v2/research/, then delete again.`

#### Scenario: Second delete after a failure
- **WHEN** the file delete failed after the notes folder delete
- **AND** the page sends the delete again
- **THEN** the response is 200 with `deleted: true`
- **AND** the research file is gone

### Requirement: Research and stats endpoints
Besides the endpoints of the Endpoints requirement, the server SHALL serve `GET /api/stats`, `POST /api/research-status` and `POST /api/research-delete`. The two research routes SHALL accept POST only.

#### Scenario: Stats answer
- **WHEN** a GET request reaches `/api/stats`
- **THEN** the response is 200 with `{"generatedAt","totals","repos"}`

#### Scenario: Research status answer
- **WHEN** a valid POST request reaches `/api/research-status`
- **THEN** the response is 200 with `{"changed","status","message"}`

#### Scenario: Research delete answer
- **WHEN** a valid POST request reaches `/api/research-delete`
- **THEN** the response is 200 with `{"deleted","alreadyGone","message"}`

#### Scenario: Read method on a research route
- **WHEN** a GET request reaches `/api/research-delete`
- **THEN** the response status is 405

#### Scenario: Stats route with no stats source
- **WHEN** a GET request reaches `/api/stats`
- **AND** the server has no stats source
- **THEN** the response status is 500 with code `NOT_CONFIGURED`

### Requirement: Research tab
The Research tab SHALL list `research` of the repos in scope, newest first, with the topic, status, caller, start time and a bin icon. The tab count SHALL be the count of research files in scope. Only an `in progress` or `paused` row SHALL have a status menu, and the menu SHALL hold only `in progress` and `paused`. A `polishing`, `complete` or `partial` row SHALL show its status as text.

#### Scenario: Unreadable row
- **WHEN** a row has `unread: true`
- **THEN** the row shows the label `summary unreadable`

#### Scenario: Status of a complete row
- **WHEN** a row has the status `complete`
- **THEN** the row shows `complete` as text
- **AND** the row has no status menu

#### Scenario: Status change from the menu
- **WHEN** the user sets the menu of row `2026-12-20-x` to `paused`
- **THEN** the page sends `POST /api/research-status` with the repo, the slug and `paused`
- **AND** the page asks no confirm question

#### Scenario: Failed status write
- **WHEN** the status write fails
- **THEN** the page shows the error in a dialog
- **AND** the menu shows the status of the last snapshot

#### Scenario: Bin icon
- **WHEN** the user clicks the bin icon of a row
- **THEN** the page asks for a confirm

#### Scenario: Confirmed delete
- **WHEN** the user confirms the delete of a row
- **THEN** the page sends `POST /api/research-delete`

#### Scenario: No research files
- **WHEN** no repo in scope has research files
- **THEN** the Research tab shows one element with the text `No research`

### Requirement: Activity panel data
The data of the Activity panel SHALL include the `preplans` list and the `research` list of each repo in scope. A change to one of these lists SHALL count as a change to the Activity panel data.

#### Scenario: New research file
- **WHEN** a `snapshot` event adds a research file while the Activity tab is active
- **THEN** the Research box shows the new file with no reload

#### Scenario: New research file on another tab
- **WHEN** a `snapshot` event adds a research file while the Pipelines tab is active
- **THEN** the page does not draw the Activity panel

### Requirement: Research files stay after a cache clear
`POST /api/cache-clear` SHALL keep each research file and each notes folder.

#### Scenario: Clear with research files
- **WHEN** `.sdlc-v2/research/` holds a research file and its notes folder
- **AND** the user clears the cache
- **THEN** the research file stays
- **AND** the notes folder stays

### Requirement: Stats route
The server SHALL serve `GET /api/stats` with a total for all readable registered repos and one row for each repo. A repo that cannot be read SHALL carry its own `error` and SHALL not hide the other repos. Each copied cause in the repo `error`, `skills.error` and `warnings` SHALL be masked, then cut to 500 characters with `…`.

```json
{
  "generatedAt": "2026-12-14T08:12:28Z",
  "totals": {
    "items": { "historyAvailable": true, "recorded": 179, "closed": 15, "closedPercent": 8,
      "open": 164, "openOver30Days": 120, "medianAgeDays": 62,
      "weeks": [{ "weekStart": "2026-12-07", "opened": 10, "closed": 1 }],
      "oldestHigh": [{ "id": "…", "repo": "sdlc-plugin", "title": "…", "ageDays": 62 }] },
    "pipelines": { "ship": 78, "plan": 46 },
    "skills": { "recordedSince": "2026-12-20", "error": null, "rows": [{ "name": "jira", "about": "…", "byUser": 0, "bySkill": 0 }] },
    "phases": [{ "name": "execute", "runs": 70, "averageMs": 4200000, "medianMs": 3100000,
      "split": { "runs": 4, "averageWorkMs": 2400000, "medianWorkMs": 2100000, "averageWaitMs": 900000, "medianWaitMs": 300000 } }],
    "issues": { "runs": 9, "found": { "average": 52, "median": 51 }, "fixed": { "average": 44, "median": 47 }, "leftOpen": { "average": 8, "median": 4 } }
  },
  "repos": [
    { "root": "/path/a", "name": "a", "error": null, "warnings": [], "stats": { "…": "same blocks as totals" } },
    { "root": "/path/b", "name": "b", "error": "Folder not found.", "warnings": [], "stats": null }
  ]
}
```

#### Scenario: Repo that cannot be read
- **WHEN** one registered repo folder is gone
- **THEN** its row has `error`
- **AND** its row has `stats: null`
- **AND** the totals hold the other repos

#### Scenario: Total of two repos
- **WHEN** one readable repo has 10 open items and a second readable repo has 5 open items
- **THEN** `totals.items.open` is 15

#### Scenario: Scalar with no data
- **WHEN** no readable repo has items
- **THEN** `totals.items.medianAgeDays` is `null`
- **AND** `totals.items.medianAgeDays` is not `0`

#### Scenario: Repo with no data
- **WHEN** a repo has no items, no runs and no usage records
- **THEN** its `weeks`, `oldestHigh`, `phases`, `skills.rows` and `warnings` are `[]`
- **AND** none of these lists is `null`

#### Scenario: Linked worktree
- **WHEN** a linked worktree and its main repository are both registered
- **THEN** the stats count the repository one time

#### Scenario: Long cause
- **WHEN** the cause of a repo `error` holds 600 characters
- **THEN** the repo `error` holds 500 characters
- **AND** the last character of the repo `error` is `…`

#### Scenario: Token in a warning
- **WHEN** a cause in `warnings` holds `ghp_` and 36 letters
- **THEN** the `warnings` entry holds the token masked

### Requirement: Stats item counts
The items block SHALL count root items of kind `deferred` with their repeats, and SHALL read close dates from one git log call. It SHALL give `weeks` for the last 12 weeks, Monday first, and `oldestHigh` with the 5 oldest open items of severity high or critical. Each git failure SHALL set `historyAvailable` false, and the other blocks SHALL still show.

```text
git log --diff-filter=AD --no-renames --name-status --format=%x00%cI -- <item folder>
```

#### Scenario: Git not installed
- **WHEN** git is not installed
- **THEN** `warnings` holds `Item history not read: git not found.`

#### Scenario: Not a git repository
- **WHEN** the repo is not a git repository
- **THEN** `warnings` holds `Item history not read: <first stderr line>.`

#### Scenario: Other git error
- **WHEN** `git log` exits with a code that is not 0
- **THEN** `warnings` holds `Item history not read: <first stderr line>.`

#### Scenario: Git output over 4 MiB
- **WHEN** the `git log` output is over 4 MiB
- **THEN** `warnings` holds `Item history not read: git log output is over 4 MiB.`

#### Scenario: Git ignores the item folder
- **WHEN** git ignores `.sdlc-v2/items/` in a repo
- **THEN** its `historyAvailable` is false
- **AND** `warnings` holds `Item history not read: git ignores the item folder.`
- **AND** the pipelines, skills, phases and issues blocks still show

#### Scenario: Ignore check fails
- **WHEN** the git ignore check fails
- **THEN** `warnings` holds `Item history not read: the ignore check failed: <cause>.`

#### Scenario: Refused item file
- **WHEN** the item check refuses an item file
- **THEN** the items block skips the file
- **AND** `warnings` holds `Item file skipped: <cause>.`

#### Scenario: Item directory read error
- **WHEN** the read of the item directory fails
- **THEN** the repo row gets `error`

#### Scenario: Critical item in the oldest list
- **WHEN** the oldest open item has severity `critical`
- **THEN** `oldestHigh` holds it

### Requirement: Stats pipelines, skills, phases and issues
The stats route SHALL count one pipeline for each distinct `skill`, `branch` and `started_at` of the newest 10000 `runs.jsonl` rows. It SHALL list each skill of this plugin with its starts, and SHALL compute phases and issues only from rows that hold them. The usage `session` field SHALL not count in any value.

#### Scenario: Failed ship run with two rows
- **WHEN** a first-fail row and a done row of one ship run share `skill`, `branch` and `started_at`
- **THEN** `pipelines.ship` counts 1 for them

#### Scenario: Two branches with one start time
- **WHEN** two ship rows have the same `started_at` and two branches
- **THEN** `pipelines.ship` counts 2 for them

#### Scenario: Old rows with no start time
- **WHEN** two old ship rows have no `started_at`
- **THEN** `pipelines.ship` counts 2 for them

#### Scenario: Skill row
- **WHEN** the plugin skills folder holds `harden/SKILL.md`
- **THEN** `skills.rows` holds a row with `name` `harden`
- **AND** the `about` of the row is the first sentence of the `SKILL.md` description, cut to 120 characters

#### Scenario: Description after byte 8192
- **WHEN** the description of a `SKILL.md` starts after byte 8192
- **THEN** the `about` of the row is empty
- **AND** `warnings` holds `Skill description not read: <name>: <cause>.`

#### Scenario: Skill file read failure
- **WHEN** the read of a `SKILL.md` fails
- **THEN** the `about` of the row is empty
- **AND** `warnings` holds `Skill description not read: <name>: <cause>.`

#### Scenario: Plugin folder not found
- **WHEN** the plugin skills folder does not resolve
- **THEN** `skills.rows` is `[]`
- **AND** `skills.error` holds the cause
- **AND** the items, pipelines, phases and issues blocks still show

#### Scenario: Usage log read error
- **WHEN** the read of `usage.jsonl` fails
- **THEN** `skills.error` holds the cause

#### Scenario: Phase split
- **WHEN** 4 of 70 `execute` rows hold `wait_ms`
- **THEN** the `split.runs` of the `execute` phase is 4

#### Scenario: Issue runs
- **WHEN** 9 ship rows hold an `issues` field
- **THEN** `issues.runs` is 9

#### Scenario: Runs log read error
- **WHEN** the read of `runs.jsonl` fails
- **THEN** `pipelines` is `null`
- **AND** `issues` is `null`
- **AND** `phases` is `[]`
- **AND** the repo row gets `error`

### Requirement: Stats tab
The Stats tab SHALL read `GET /api/stats` each time the user selects it. It SHALL show the blocks items, pipelines, skills, phases and issues in this order, each with the total and one row for each repo. Every value SHALL enter the page as text or as a bar height, never as HTML.

#### Scenario: Items block
- **WHEN** the Stats tab shows
- **THEN** the Items block shows closed percent, open, open over 30 days and median age
- **AND** the Items block shows a 12-week bar chart of opened and closed items
- **AND** the Items block shows the oldest high items

#### Scenario: Pipelines block
- **WHEN** the Stats tab shows
- **THEN** the Pipelines block shows ship and plan

#### Scenario: Skills block
- **WHEN** the Stats tab shows
- **THEN** the Skills block shows the recorded since date
- **AND** each Skills row shows name, about, by user and by skill

#### Scenario: Skill not used
- **WHEN** a skill has 0 starts by user and 0 starts by skill
- **THEN** its row shows the skill as not used

#### Scenario: Phases block
- **WHEN** the Stats tab shows
- **THEN** the Phases block shows name, runs, average, median, and the work and wait split

#### Scenario: Issues block
- **WHEN** the Stats tab shows
- **THEN** the Issues block shows runs, found, fixed and left open, each as average and median

#### Scenario: Repo error
- **WHEN** a repo row has `error`
- **THEN** the block shows the cause in place of the repo row

#### Scenario: Null value
- **WHEN** `medianAgeDays` is `null`
- **THEN** its cell shows `No data`
- **AND** its cell does not show `0`

#### Scenario: Empty list
- **WHEN** `phases` is `[]`
- **THEN** the Phases block shows `No data` under its heading

#### Scenario: Fetch error
- **WHEN** the `GET /api/stats` request fails
- **THEN** the panel shows the error message

#### Scenario: Markup in a value
- **WHEN** the `about` of a skill holds `<b>x</b>`
- **THEN** the page shows the text `<b>x</b>`
- **AND** the page adds no `b` element

#### Scenario: Stored Stats tab
- **WHEN** the page loads with the stored tab `stats`
- **THEN** the page reads `GET /api/stats`
- **AND** the page draws the blocks

#### Scenario: Click on the selected Stats tab
- **WHEN** the Stats tab shows
- **AND** the user clicks the Stats tab again
- **THEN** the page reads `GET /api/stats` again
- **AND** the page replaces the panel

### Requirement: Tab row below 1240 px
Below a page width of 1240 px, the tabs SHALL take a row of their own under the header and SHALL wrap to more rows. The tab row SHALL have no horizontal scroll.

#### Scenario: Window of 1000 px
- **WHEN** the page is 1000 px wide
- **THEN** the tabs take a row of their own
- **AND** each of the seven tab buttons is inside the window

#### Scenario: Window of 600 px
- **WHEN** the page is 600 px wide
- **THEN** each of the seven tab buttons is inside the window
- **AND** the tab row has no horizontal scroll

#### Scenario: Window of 1250 px
- **WHEN** the page is 1250 px wide
- **THEN** the tabs stay in the header row

## MODIFIED Requirements

### Requirement: Page layout
The page SHALL have the title `sdlc signal room`, with a `(N) ` prefix when N pipelines in the repos in scope wait for a person, and a header with the tabs Pipelines, Activity, History, Preplans, Research, Stats, and Setup, each with a count except Stats. Under the header a sticky repo filter SHALL serve the first five tabs. The Stats and Setup tabs SHALL hide the repo filter, and the Setup tab SHALL show its own repo bar. The page SHALL have no left rail.

#### Scenario: Tabs by keyboard
- **WHEN** the Pipelines tab has focus and the user presses the right arrow key
- **THEN** the Activity tab opens

#### Scenario: End key
- **WHEN** a tab has focus and the user presses `End`
- **THEN** the Setup tab opens

#### Scenario: Narrow page
- **WHEN** the page is narrower than 1420 px
- **THEN** the header counts are hidden

#### Scenario: Waiting title
- **WHEN** 1 pipeline in scope has `attention`
- **THEN** the title is `(1) sdlc signal room`

#### Scenario: Repo filter on the Setup tab
- **WHEN** the user selects the Setup tab
- **THEN** the repo filter is hidden

#### Scenario: Repo filter on the Stats tab
- **WHEN** the user selects the Stats tab
- **THEN** the repo filter is hidden
- **AND** the Stats tab shows no count

#### Scenario: Repo filter on the Research tab
- **WHEN** the user selects the Research tab
- **THEN** the repo filter shows

### Requirement: Repo filter
The filter SHALL show `All` and one chip for each repo with its pipeline count. Many chips SHALL be able to be on. No chip on SHALL mean all repos. The filter SHALL hide the blocks, activity rows, history rows, and research rows of other repos. The counts of the Pipelines, Activity, History, Preplans, and Research tabs SHALL use the filter. Header counts SHALL not. The count of the Setup tab SHALL not use the filter.

#### Scenario: Two chips on
- **WHEN** the chips `sdlc-plugin` and `payments-service` are on
- **THEN** the Pipelines tab shows only the blocks of those two repos

#### Scenario: Failed run count
- **WHEN** the repo `identity-service` has a failed run
- **THEN** its chip shows the pipeline count in red

#### Scenario: Header counts
- **WHEN** a chip is on
- **THEN** the header counts running, stalled, and failed still count all repos

#### Scenario: Research count with a chip on
- **WHEN** the chip `sdlc-plugin` is on
- **AND** `sdlc-plugin` has 3 research files
- **THEN** the Research tab count is 3

### Requirement: Page links
The page SHALL read the URL hash on load and on each hash change. `#<pipeline id>` SHALL scroll to that block. `#<pipeline id>/<n>` SHALL also select station n. `#activity`, `#history`, `#preplans`, `#research` and `#stats` SHALL open that tab.

#### Scenario: Link to a station
- **WHEN** the page opens with `#ship-feat-x-20261007T072607Z/2`
- **THEN** the page scrolls to that ship block and selects station 2

#### Scenario: Link to a tab
- **WHEN** the page opens with `#history`
- **THEN** the History tab opens

#### Scenario: Unknown id
- **WHEN** the hash names no pipeline and no tab
- **THEN** the page ignores the hash

#### Scenario: Link to the Preplans tab
- **WHEN** the page opens with `#preplans`
- **THEN** the Preplans tab opens

#### Scenario: Link to the Stats tab
- **WHEN** the page opens with `#stats`
- **THEN** the Stats tab opens
- **AND** the page reads `GET /api/stats`

### Requirement: Activity and history tabs
The Activity tab SHALL show `Open deferred (n)`, then `Learnings (n)`, then a full-width `Preplans (n)` box, then a Research box with the newest 5 research files and a link to `#research`, each row with its repo. The History tab SHALL show one table with outcome, kind, branch, repo, finished time, plan time, ship time, and total time. Each list SHALL have its own empty text.

#### Scenario: No history
- **WHEN** no repo in scope has history rows
- **THEN** the History tab shows `No finished runs for the selected repos.`

#### Scenario: No deferred items
- **WHEN** no repo in scope has open deferred items
- **THEN** the Activity tab shows `No open deferred items.`

#### Scenario: Ship row columns
- **WHEN** a ship row has `planDurationMs` 4800000, `durationMs` 3600000 and `totalMs` 9600000
- **THEN** the plan, ship and total cells show `1h 20m`, `1h 00m` and `2h 40m`

#### Scenario: No preplans
- **WHEN** no repo in scope has preplan topic files
- **THEN** the Activity tab shows the box `Preplans (0)` with the text `No preplans.`

#### Scenario: Research box cap
- **WHEN** the repos in scope hold 6 research files
- **THEN** the Research box shows the newest 5, newest first

### Requirement: Page fits a narrow panel
The dashboard page SHALL show its header and History with no horizontal overflow at 600 px.

#### Scenario: Header at 600 px
- **WHEN** the page is 600 px wide
- **THEN** every header control is visible
- **AND** the tab bar wraps with no horizontal scroll
