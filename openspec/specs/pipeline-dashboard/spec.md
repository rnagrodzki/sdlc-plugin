# pipeline-dashboard Specification

## Purpose
Gives the developer one local web page that updates itself and shows the sdlc pipelines of every registered repo, their progress, session activity, issues, and learnings.

## Requirements

### Requirement: Detached server command
The `sdlc dashboard serve` command SHALL run the dashboard server as its own process, separate from every MCP process, and SHALL validate `--port` (integer `1024-65535`, default `7385`) before it opens a port.

#### Scenario: Bad port value
- **WHEN** the command runs with `--port 80`
- **THEN** the exit code is 2
- **AND** stderr is `sdlc dashboard: --port must be 1024-65535`
- **AND** no port is opened

#### Scenario: Value that is not a number
- **WHEN** the command runs with `--port abc`
- **THEN** the exit code is 2
- **AND** stderr is `sdlc dashboard: --port must be 1024-65535`

### Requirement: Loopback access
The server SHALL listen on `127.0.0.1` only, SHALL reject a request whose `Host` header is not `127.0.0.1:<port>` or `localhost:<port>`, and SHALL accept GET only, except `POST /api/stop`, `POST /api/run-archive`, `POST /api/cache-clear`, `POST /api/preplan-delete`, `POST /api/item-save`, `POST /api/item-delete`, `POST /api/preplan-status`, `POST /api/history-delete`, `POST /api/wait-dismiss`, `POST /api/setup-save` and `POST /api/setup-create`.

#### Scenario: Foreign host header
- **WHEN** a request has `Host: evil.example:7385`
- **THEN** the response status is 403

#### Scenario: Write method on a read endpoint
- **WHEN** a POST request reaches `/api/snapshot`
- **THEN** the response status is 405

#### Scenario: Unknown path
- **WHEN** a GET request reaches `/nothing`
- **THEN** the response status is 404

#### Scenario: Read method on a delete route
- **WHEN** a GET request reaches `/api/item-delete`
- **THEN** the response status is 405

#### Scenario: Read method on the setup save route
- **WHEN** a GET request reaches `/api/setup-save`
- **THEN** the response status is 405

### Requirement: Endpoints
The server SHALL serve these endpoints and no others.

| Method | Path | Success |
|---|---|---|
| GET | `/` | 200, the page with the token of this server start in `<meta name="sdlc-token">` |
| GET | `/static/*` | 200, an embedded page file |
| GET | `/api/snapshot` | 200, the snapshot JSON |
| GET | `/api/events` | 200, a `text/event-stream` of snapshots |
| GET | `/api/health` | 200, `{"pid":<n>,"version":"<v>","startedAt":"<RFC3339>"}` |
| GET | `/api/item` | 200, `{"id","version","fields":{...},"body"}` |
| GET | `/api/run-detail` | 200, `{"found":<bool>,"id":"<id>","steps":[...],"issues":[...]}` |
| GET | `/api/session-detail` | 200, `{"found":<bool>,"id":"<id>","timeline":[...],"commandGroups":[...]}` |
| GET | `/api/setup-fields` | 200, `{"sections":[...]}` |
| GET | `/api/setup-state` | 200, `{"root","state","configError","files","values","delegated"}` |
| POST | `/api/stop` | 202, `{"stopping":true}` |
| POST | `/api/run-archive` | 200, `{"runId","dir","moved","deleted"}` |
| POST | `/api/cache-clear` | 200, `{"freedBytes","classes","skipped"}` |
| POST | `/api/preplan-delete` | 200, `{"deleted","alreadyGone","message"}` |
| POST | `/api/item-save` | 200, `{"saved","version","body","message"}` |
| POST | `/api/item-delete` | 200, `{"deleted":<n>,"alreadyGone":<n>,"failed":[{"id","error"}],"message"}` |
| POST | `/api/preplan-status` | 200, `{"changed","status","message"}` |
| POST | `/api/history-delete` | 200, `{"deleted","alreadyGone","message"}` |
| POST | `/api/wait-dismiss` | 200, `{"deleted","alreadyGone","message"}` |
| POST | `/api/setup-save` | 200, `{"ok","written","failed","warnings","ciFiles","next"}` |
| POST | `/api/setup-create` | 200, `{"ok","created","changed","errors"}` |

#### Scenario: Health answer
- **WHEN** a GET request reaches `/api/health`
- **THEN** the body has the server `pid`, `version`, and `startedAt`
- **AND** the body does not hold the token

#### Scenario: Detail route method
- **WHEN** a POST request reaches `/api/run-detail`
- **THEN** the response status is 405

#### Scenario: Removed item routes
- **WHEN** a GET request reaches `/api/learning`, `/api/deferred-delete` or `/api/learning-delete`
- **THEN** the response status is 404

#### Scenario: Setup fields with no token
- **WHEN** a GET request with no token reaches `/api/setup-fields`
- **THEN** the response status is 200

### Requirement: Guarded stop request
The server SHALL stop within 2 s after a `POST /api/stop` whose `Origin` is `http://127.0.0.1:<port>` or `http://localhost:<port>` and whose `X-Sdlc-Token` header equals the token of this server start. Every other stop request SHALL get 403 and the server SHALL keep running.

- The token is 32 random bytes, hex encoded, new at each server start.
- The token compare takes the same time for every wrong value.

```mermaid
sequenceDiagram
  participant B as browser page
  participant D as dashboard server
  participant F as filesystem
  B->>D: GET /
  D-->>B: page with sdlc-token meta tag
  B->>D: POST /api/stop, Origin and X-Sdlc-Token
  alt Host, Origin, and token match
    D-->>B: 202 stopping true
    D->>F: remove server.json
    D->>D: exit within 2 s
  else any check fails
    D-->>B: 403
  end
```

#### Scenario: Good stop request
- **WHEN** the page sends `POST /api/stop` with `Origin: http://127.0.0.1:7385` and the right `X-Sdlc-Token`
- **THEN** the response status is 202
- **AND** the server exits within 2 s
- **AND** `~/.sdlc-cache/dashboard/server.json` is removed

#### Scenario: Request from another website
- **WHEN** a `POST /api/stop` has `Origin: https://evil.example`
- **THEN** the response status is 403
- **AND** the server keeps running

#### Scenario: Missing token
- **WHEN** a `POST /api/stop` has a loopback `Origin` and no `X-Sdlc-Token`
- **THEN** the response status is 403
- **AND** the server keeps running

#### Scenario: Token of an old server start
- **WHEN** a `POST /api/stop` sends the token of an earlier server start
- **THEN** the response status is 403

### Requirement: Event stream
The `/api/events` endpoint SHALL send `retry: 3000` and one `snapshot` event at connect, SHALL check the state files every 2 s through one loop that all open streams share, SHALL run that loop only while at least one stream is open, SHALL send a new `snapshot` event only when the snapshot changed, and SHALL send a `: ping` comment every 15 s.

#### Scenario: New connection
- **WHEN** a browser connects to `/api/events`
- **THEN** the stream starts with `retry: 3000`
- **AND** the next event is `event: snapshot` with the current page snapshot

#### Scenario: No change
- **WHEN** no state or evidence file changes for 2 s
- **THEN** no new `snapshot` event is sent

#### Scenario: Step changes
- **WHEN** a ship run changes its step
- **THEN** a new `snapshot` event with the new step is sent within 2 s

#### Scenario: Two open streams
- **WHEN** two streams are open and no file changes
- **THEN** the server does one collect every 2 s, not two

#### Scenario: No open stream
- **WHEN** the last stream closes
- **THEN** the server does no collect until a new stream opens

#### Scenario: Late stream
- **WHEN** a second stream opens while the loop runs
- **THEN** the second stream gets the current snapshot at once

### Requirement: One server for each computer
The open port SHALL act as the lock: a second server that cannot open the port SHALL exit 0 when the port answers an sdlc `/api/health` body, and SHALL exit 3 otherwise.

#### Scenario: sdlc server already active
- **WHEN** a server is active on port 7385
- **AND** a second `sdlc dashboard serve --port 7385` starts
- **THEN** the second process exits 0

#### Scenario: Another program holds the port
- **WHEN** a program that is not sdlc holds port 7385
- **AND** `sdlc dashboard serve --port 7385` starts
- **THEN** the process exits 3

### Requirement: Server life
The server SHALL run until a guarded stop request, SIGTERM, or SIGINT, and SHALL NOT stop because no page, pipeline, or session is active. On stop it SHALL remove the server record only when the record `pid` is its own pid.

```mermaid
stateDiagram-v2
  [*] --> serving: port opened
  serving --> serving: no page, no pipeline, no session
  serving --> stopped: POST /api/stop accepted
  serving --> stopped: SIGTERM or SIGINT
  stopped --> [*]: server.json removed when pid matches
```

#### Scenario: Nothing active for a day
- **WHEN** no page is open, no pipeline runs, and no session is active for 24 h
- **THEN** the server still answers `GET /api/health`

#### Scenario: Terminate signal
- **WHEN** the server gets SIGTERM
- **THEN** the server exits within 2 s
- **AND** it removes `server.json`

#### Scenario: Record of a newer server
- **WHEN** the server stops and `server.json` names another pid
- **THEN** `server.json` stays

### Requirement: Registered repos
The dashboard SHALL show each repo whose main worktree root is registered under `~/.sdlc-cache/dashboard/roots/`, or under `$SDLC_CACHE_DIR/dashboard/roots/` when `SDLC_CACHE_DIR` is set, and SHALL drop a root that has no `.sdlc-v2` folder or was not seen for 7 days.

#### Scenario: Two sessions of one repo
- **WHEN** two sessions of the same repo start
- **THEN** the repo has one root file and one group on the page

#### Scenario: Session in a linked worktree
- **WHEN** a session starts in a linked worktree of the repo at `/r`
- **THEN** the root file names `/r`
- **AND** no root file names the linked worktree path

#### Scenario: Old root
- **WHEN** a root file has `lastSeen` older than 7 days
- **THEN** the repo does not show and its root file is deleted

#### Scenario: Cache folder override
- **WHEN** `SDLC_CACHE_DIR` is `/x`
- **THEN** root files are written under `/x/dashboard/roots/`

### Requirement: Worktree of a run
The snapshot SHALL read runs only from the `.sdlc-v2/runs/` folder of the main worktree, and SHALL give each ship and execute run the `worktree` path stored in its state file. A plan or review run SHALL get `worktree:""`.

#### Scenario: Run in a linked worktree
- **WHEN** a ship run starts in the linked worktree `/r-feat-x` of the repo at `/r`
- **THEN** the run shows once, in the group of `/r`
- **AND** the run has `worktree:"/r-feat-x"`
- **AND** the page shows `r-feat-x` next to the branch

#### Scenario: Run in the main worktree
- **WHEN** a ship run starts in `/r`
- **THEN** the page shows no worktree label for the run

### Requirement: Pipeline status
The snapshot SHALL give each ship, execute, plan, and review run one status of `running`, `stalled`, `completed`, or `failed`, and SHALL show a `completed` or `failed` run only when its last update is in the last 4 days. A `running` run with `attention` SHALL not turn `stalled`.

```mermaid
stateDiagram-v2
  [*] --> running
  running --> stalled: no update for 30 min and no attention
  stalled --> running: new update
  running --> completed
  running --> failed: ship step or execute wave failed
  completed --> [*]: 4 d after last update
  failed --> [*]: 4 d after last update
```

#### Scenario: Stalled run
- **WHEN** a ship run is in flight
- **AND** its last update is 31 min old
- **THEN** its status is `stalled`

#### Scenario: Old finished run
- **WHEN** an execute run has `runStatus:"completed"`
- **AND** its last update is 4 d 1 h old
- **THEN** the run is not in the snapshot

#### Scenario: Recent finished run
- **WHEN** an execute run has `runStatus:"completed"`
- **AND** its last update is 3 d 23 h old
- **THEN** the run is in the snapshot

#### Scenario: Waiting run
- **WHEN** a running pipeline has `attention`
- **AND** its last update is 31 min old
- **THEN** its status is `running`

### Requirement: Terminal status rules
The snapshot SHALL set the status `completed` or `failed` of a run by this table.

| Kind | `completed` when | `failed` when |
|---|---|---|
| ship | `pipelineStatus` is `completed` | a step is `failed` and the run is not in flight |
| execute | `runStatus` is `completed` | a wave is `failed` and no wave is `in_progress` |
| plan | `planIntegrity.done` is set | never |
| review | each dimension file has `checkoutAt` | never |

#### Scenario: Failed ship step
- **WHEN** the ship step `pr` is `failed` and the run is not in flight
- **THEN** the status is `failed`

### Requirement: Last update time
The last update of a run SHALL be the newest of the state file time, the task progress file times, and the evidence line times of the branch.

#### Scenario: Evidence newer than state
- **WHEN** the state file of a run is 40 min old
- **AND** an evidence line of the branch is 5 min old
- **THEN** the last update of the run is 5 min old

### Requirement: Step status
The snapshot SHALL give each step of a run one status from the `steps[].status` set of `ship-state.schema.json`: `pending`, `in_progress`, `completed`, `skipped`, or `failed`.

#### Scenario: Stored ship step status
- **WHEN** a ship step has the stored status `skipped`
- **THEN** the step status is `skipped`

### Requirement: Step status by run kind
The snapshot SHALL take the status of one step from the run kind by this table.

| Kind | One step is | Status rule |
|---|---|---|
| ship | a ship step | the stored value |
| execute | a wave | the stored value, with `partial` shown as `failed`. A planned wave that has not started is `pending` |
| plan | a station that groups checkpoint steps | before, at, after the station of the current step: `completed`, `in_progress`, `pending`. With the `done` marker: all `completed` |
| review | a dimension | `completed` when `checkoutAt` is set, `skipped` when `run.meta` has a stop reason, `pending` when planned with no worker file, else `in_progress` |

#### Scenario: Partial wave
- **WHEN** an execute wave has status `partial`
- **THEN** the step status is `failed`

#### Scenario: Plan checkpoint
- **WHEN** a plan run is at checkpoint step `5`
- **THEN** stations `setup`, `explore`, and `draft` are `completed`
- **AND** station `review` is `in_progress` and station `finalize` is `pending`

#### Scenario: Planned dimension not started
- **WHEN** `run.meta` plans dimension `docs-review` and no worker file exists for it
- **THEN** the step `docs-review` is `pending`

#### Scenario: Stopped dimension
- **WHEN** `run.meta` has `stopReason` `stalled` for dimension `perf-review`
- **THEN** the step `perf-review` is `skipped` with `reason` `stalled`

### Requirement: Pipeline issues
The snapshot SHALL list one issue for each failed ship step, each failed or partial execute wave, each finding of a review dimension file, each failed task row with an error, each state issue not matched by these, and each stalled run.

| Match | `source` | `severity` | `text` | `ref` |
|---|---|---|---|---|
| ship step `failed` | `step` | `high` | the step `error` or `reason` | step name |
| execute wave `failed` or `partial` | `wave` | `high` | wave status | `wave <n>` |
| review finding | `review` | the finding `severity` | the rationale | dimension name |
| failed task row with `error` | `task` | `high` | the error | task id |
| state `issues[]` entry with no matching issue above | `state` | the mapped severity | summary and detail | task id, else step, else `wave <n>` |
| stalled run | `pipeline` | `medium` | `no update for 30+ min` | empty |

Each issue also has `file` and `line`. They are empty except for a review finding. `line` is text, for example `42` or `12-14`.

#### Scenario: Failed ship step
- **WHEN** the ship step `pr` is `failed` with error `gh auth failed`
- **THEN** the pipeline has the issue `{source:"step", severity:"high", text:"gh auth failed", file:"", line:"", ref:"pr"}`

#### Scenario: Review finding
- **WHEN** a review dimension file `code` holds a finding with severity `medium`, file `a.go`, line `12`, rationale `nil map`
- **THEN** the pipeline has the issue `{source:"review", severity:"medium", text:"nil map", file:"a.go", line:"12", ref:"code"}`

#### Scenario: State issue of a failed step
- **WHEN** a ship state has a `ship-fail` state issue for step `pr`
- **AND** the pipeline has a `step` issue with `ref:"pr"`
- **THEN** the state issue is not listed

#### Scenario: Other state issue
- **WHEN** an execute state has a state issue with category `drift` for wave `2`
- **THEN** the pipeline has one issue with `source:"state"` and `ref:"wave 2"`

#### Scenario: Stalled run issue
- **WHEN** a run has the status `stalled`
- **THEN** the pipeline has one issue with `source:"pipeline"`, `severity:"medium"`, and `text:"no update for 30+ min"`

### Requirement: Session activity
The snapshot SHALL build one session entry for each non-empty `sessionId` in `cli-executions.jsonl`, `user-inputs.jsonl`, and `mcp-invocations.jsonl` of a repo, with prompt, command, and MCP call counts and a timeline of the newest 50 events. The page snapshot SHALL omit the timeline (Requirement: Page snapshot). `GET /api/session-detail` SHALL return it.

#### Scenario: Active session
- **WHEN** the newest evidence line of a session is 10 min old
- **THEN** the session has `active:true`

#### Scenario: Inactive session
- **WHEN** the newest evidence line of a session is 31 min old
- **THEN** the session has `active:false`

#### Scenario: Empty session id
- **WHEN** an evidence line has `sessionId:""` or no `sessionId`
- **THEN** the line belongs to no session

### Requirement: Prompt preview
The snapshot SHALL show at most 120 characters of a prompt, with `…` appended when cut, and SHALL run secret redaction on the preview again.

#### Scenario: Long prompt
- **WHEN** a recorded prompt has 300 characters
- **THEN** the timeline text is the first 120 characters plus `…`

#### Scenario: Secret in a preview
- **WHEN** a recorded prompt contains `Bearer abc.def`
- **THEN** the timeline text does not contain `abc.def`

### Requirement: Learnings and deferred items
The snapshot SHALL list each open failure log entry and each open deferred item of the main worktree of a repo from its item files. Failure log entries SHALL come newest first with no time limit. Deferred items SHALL come with `high` priority first, oldest first within one priority.

- Each row SHALL carry `id`, `repeats`, `repeatIds` (`[]` with no repeat) and `inGit`.
- `inGit` SHALL be `true` only when the last commit of the branch holds every file of the group.

#### Scenario: Learnings of today
- **WHEN** one entry is dated today and one is dated 3 days ago
- **THEN** the snapshot lists both, the entry of today first

#### Scenario: Deferred order
- **WHEN** one `low` and one `high` deferred item are open
- **THEN** the `high` item is listed first

#### Scenario: Item with no commit
- **WHEN** an item file is new and no commit holds it
- **THEN** its row has `inGit: false`
- **AND** after a commit of the file, the next snapshot has `inGit: true`

#### Scenario: Git cannot answer
- **WHEN** the git query for the committed files fails or takes longer than 5 seconds
- **THEN** each row of the repo has `inGit: false`
- **AND** the repo has one warning

#### Scenario: Long item text
- **WHEN** the text of an item has more than 2000 characters
- **THEN** the list shows the first 2000 characters
- **AND** the file keeps the full text

### Requirement: Empty lists
The snapshot SHALL write every list as `[]`, never `null`, and SHALL give a repo whose folder is absent an `error` text and empty lists. The session `timeline` and `commandGroups` are the exception: an empty list has no key, and the page snapshot omits both keys (Requirement: Page snapshot).

#### Scenario: Absent repo folder
- **WHEN** a registered root no longer exists
- **THEN** the repo entry has a non-empty `error` and `pipelines:[]`

#### Scenario: Session with no command
- **WHEN** a session has prompts only
- **THEN** its snapshot entry has no `commandGroups` key

### Requirement: Dashboard settings
The `[dashboard]` section of the merged personal config SHALL accept `autoStart` (boolean, default `false`) and `port` (integer 1024-65535, default `7385`), and SHALL reject an out-of-range port. The user changes `port` when another program uses the default port.

#### Scenario: No section
- **WHEN** neither `~/.sdlc/local.toml` nor `.sdlc-v2/local.toml` has `[dashboard]`
- **THEN** the settings are `autoStart:false` and `port:7385`

#### Scenario: Custom port
- **WHEN** `~/.sdlc/local.toml` has `[dashboard]` with `port = 7400`
- **THEN** the settings have `port:7400`

#### Scenario: Bad port
- **WHEN** `[dashboard]` has `port = 80`
- **THEN** a `DomainError` names `port` and the range `1024-65535`
- **AND** its `Suggestion` names `~/.sdlc/local.toml` and `.sdlc-v2/local.toml`

#### Scenario: Parse error
- **WHEN** a config file does not parse
- **THEN** the settings read returns an error and does not use the defaults

### Requirement: Session start registration
Each session start SHALL register the main worktree root of the repo, and SHALL start the server on the configured `port` with no wait when `autoStart` is `true`. The hook SHALL exit 0 on every path.

| autoStart | Result | Banner line |
|---|---|---|
| `false` | server not started | none |
| `true` | already active or started | `sdlc dashboard: http://127.0.0.1:<port>` |
| `true` | config or start error | `sdlc dashboard: not started — <reason>` |

#### Scenario: Auto-start on
- **WHEN** `autoStart = true` and `port = 7385`
- **AND** a session starts
- **THEN** the banner has the line `sdlc dashboard: http://127.0.0.1:7385`

#### Scenario: Auto-start on a custom port
- **WHEN** `autoStart = true` and `port = 7400`
- **AND** a session starts
- **THEN** the banner has the line `sdlc dashboard: http://127.0.0.1:7400`

#### Scenario: Registration failure
- **WHEN** the root file cannot be written
- **THEN** the session start prints nothing about the dashboard and exits 0

#### Scenario: Clear or compaction
- **WHEN** a session clears or compacts while a server is active
- **THEN** no second server starts

### Requirement: Command records carry the session id
The `pipeline-continue` hook SHALL write the hook `session_id` as the `sessionId` key of each line it appends to `.sdlc-v2/evidence/cli-executions.jsonl`, and the key SHALL be present when the id is empty.

#### Scenario: Command during a ship run
- **WHEN** a ship run is active and the hook payload has `session_id:"3f2c"`
- **THEN** the appended line has `"sessionId":"3f2c"`

#### Scenario: No session id
- **WHEN** the hook payload has no `session_id`
- **THEN** the appended line has `"sessionId":""`

### Requirement: Page behavior
The page SHALL show the pipelines of all repos as one feed of blocks, SHALL remember the chosen tab and the repo filter across reloads, SHALL show each block in its default state after a reload (unfinished blocks open, finished blocks collapsed), and SHALL insert all snapshot text as plain text, never as HTML.

| State | Text |
|---|---|
| no pipeline in any repo | `Nothing is running. Start /sdlc:ship in any repo and it shows here.` |
| no pipeline in the repos of the filter | `No pipelines for the selected repos.` |
| event stream lost | `Reconnecting…` |

#### Scenario: Filter after reload
- **WHEN** the user turns on the repo chip `sdlc-plugin` and reloads the page
- **THEN** the chip `sdlc-plugin` is still on

#### Scenario: Tab after reload
- **WHEN** the user opens the History tab and reloads the page
- **THEN** the History tab is open

#### Scenario: Group state after reload
- **WHEN** the user collapses an unfinished block and opens a finished block
- **AND** the user reloads the page
- **THEN** the unfinished block is open and the finished block is collapsed

#### Scenario: Markup in a prompt
- **WHEN** a prompt preview contains `<b>x</b>`
- **THEN** the page shows the text `<b>x</b>` and no bold text

#### Scenario: Reduced motion
- **WHEN** the browser has `prefers-reduced-motion: reduce`
- **THEN** the lamp of the active step does not pulse

### Requirement: Stop button
The page SHALL show a **Stop server** button that opens a confirm dialog, and SHALL send the guarded stop request only after the user confirms.

| State | Text |
|---|---|
| confirm dialog | `Stop the dashboard server? Every open dashboard page loses its connection. Run /sdlc:dashboard to start it again.` |
| stop accepted | `Server stopped. Run /sdlc:dashboard to start it again.` |
| stop refused or network error | `The server did not stop. Run /sdlc:dashboard --stop.` |

#### Scenario: Cancel
- **WHEN** the user clicks **Stop server** and then **Cancel**
- **THEN** no request is sent and the page stays connected

#### Scenario: Confirmed stop
- **WHEN** the user clicks **Stop server** and confirms
- **AND** the server answers 202
- **THEN** the page shows `Server stopped. Run /sdlc:dashboard to start it again.`
- **AND** the page does not try to connect again

#### Scenario: Refused stop
- **WHEN** the server answers 403
- **THEN** the page shows `The server did not stop. Run /sdlc:dashboard --stop.`

### Requirement: Issue severity values
The snapshot SHALL give each issue one severity of `critical`, `high`, `medium`, `low`, or `info`. It SHALL map `error` to `high`, `warning` to `medium`, and any other value to `info`.

#### Scenario: Error severity
- **WHEN** a state issue has severity `error`
- **THEN** the issue has `severity:"high"`

#### Scenario: Unknown severity
- **WHEN** a state issue has severity `notice`
- **THEN** the issue has `severity:"info"`

### Requirement: Step detail kind
Each step `detail` SHALL carry `kind`: `waves`, `dimensions`, `explorers`, `rounds`, `findings`, `guardrails`, `result`, `fixes`, or `harden`. A step with no detail SHALL have no `detail` key. An empty list SHALL be absent, and the `kind` SHALL stay, except in the `harden` object of kind `harden`, whose `edits`, `clusters`, `held` and `timeline` lists SHALL be `[]` when empty.

#### Scenario: Plan station with no explorers
- **WHEN** a ship state has `planExploreSummary: []`
- **THEN** the `plan` step has `detail` `{kind:"explorers"}` and no `explorers` key

#### Scenario: Harden step
- **WHEN** a ship run has the step `harden`
- **AND** the ship state has no `healing.hardened` key and no decision of step `harden`
- **THEN** the step has no `detail` key

#### Scenario: Clean commit step
- **WHEN** the ship step `commit` is `completed` with result `nothing to commit: execute committed 5 wave commit(s)`
- **THEN** the step has `detail` `{kind:"result", result:"nothing to commit: execute committed 5 wave commit(s)"}`

#### Scenario: Normal commit step
- **WHEN** the ship step `commit` is `completed` with result `committed 3f2a9c1`
- **THEN** the step has no `detail` key

#### Scenario: Received-review step with fixes
- **WHEN** a ship state holds 2 valid records in `healing.fixProgress`
- **THEN** the `received-review` step has `detail` with `kind:"fixes"` and 2 rows in `fixes`

#### Scenario: Harden step with a record
- **WHEN** a ship run has the step `harden` and `healing.hardened` holds one valid record
- **THEN** the step has `detail` with `kind:"harden"` and a `harden` object

### Requirement: Review findings detail
Each `completed` dimension step of a standalone review run SHALL have `detail.kind` `findings` and its findings with text, severity, file, and line. An `in_progress` dimension SHALL have no detail.

#### Scenario: Dimension with a finding
- **WHEN** the dimension file `correctness` holds one finding with rationale `off-by-one in batch cursor pagination`, severity `medium`, file `internal/payout/batch.go`, line `88`
- **THEN** the step `correctness` has `detail` `{kind:"findings", findings:[{text:"off-by-one in batch cursor pagination", severity:"medium", file:"internal/payout/batch.go", line:"88"}]}`

#### Scenario: Dimension with no finding
- **WHEN** the dimension `security` is checked out with no finding
- **THEN** the step `security` has `detail` `{kind:"findings"}`

#### Scenario: Dimension still running
- **WHEN** the dimension `performance` has no `checkoutAt`
- **THEN** the step `performance` has no `detail` key

### Requirement: Execute step detail
The snapshot SHALL give each execute wave step a `detail.waves` entry with the wave number, status, commit sha (`""` when not committed), and its tasks with id, name, and status. A planned wave from `plannedWaves` that has not started SHALL be a `pending` wave step with its tasks. Planned tasks in no wave and no planned wave SHALL go to a last step `queued` with status `pending`.

#### Scenario: Running task
- **WHEN** a started wave has a task with no task row
- **AND** the progress file of that task exists
- **THEN** the task status is `in_progress`

#### Scenario: Planned task not started
- **WHEN** the execute state has `plannedTasks` with task `7`
- **AND** no wave and no planned wave holds task `7`
- **THEN** the last step is `queued` with task `7` in `detail.queued`

#### Scenario: Old run without names
- **WHEN** an execute state has no `plannedTasks` key
- **THEN** each task without a name shows its id and `name:""`

#### Scenario: Commits off
- **WHEN** the execute state has `commitWaves:"false"`
- **THEN** the pipeline has `commitWaves:false`

#### Scenario: Planned waves before the first wave
- **WHEN** the execute state has `plannedWaves` `[{number:1, taskIds:["1","2"]}, {number:2, taskIds:["3"]}]` and no started wave
- **THEN** the steps are `wave 1` and `wave 2`, both `pending`
- **AND** no `queued` step exists

### Requirement: Plan stations
The snapshot SHALL show a plan run as 5 stations: `setup` (step 0), `explore` (1), `draft` (2), `review` (3 to 6), `finalize` (6.5 to 7). Progress SHALL count stations, with total 5. Station `setup` SHALL have `guardrails` detail when the plan state has `guardrailCounts`.

#### Scenario: Explore detail
- **WHEN** the plan evidence holds writer `explore-auth-flow` with 12 items
- **THEN** station `explore` lists explorer `auth-flow` with `total:12` and its first 5 findings

#### Scenario: Review rounds
- **WHEN** the plan state has 2 `reviewRounds` rows and the run is at step `5`
- **THEN** station `review` lists 2 rounds with `maxRounds:5`
- **AND** the progress label is `round 3 of 5`

#### Scenario: Unreadable evidence
- **WHEN** the plan evidence path cannot be read
- **THEN** station `explore` has no detail
- **AND** the snapshot does not fail

#### Scenario: Guardrail counts
- **WHEN** the plan state has `guardrailCounts` `{total:3, error:2, warning:1}`
- **THEN** station `setup` has `detail` `{kind:"guardrails", guardrails:{total:3, error:2, warning:1}}`

### Requirement: Ship run joins
The snapshot SHALL nest an execute run and a review run into the ship run of the same branch. A nested run SHALL not show as its own pipeline. A run that matches no ship run SHALL stay its own pipeline.

#### Scenario: Execute inside the ship window
- **WHEN** an execute run on branch `feat/x` starts after the ship run on `feat/x` starts
- **THEN** the ship step `execute` holds the waves of that execute run
- **AND** the execute run is not its own pipeline

#### Scenario: Review with a ship run id
- **WHEN** the `run.meta` file of a review ledger has the ship run id of a ship run
- **THEN** the ship step `review` lists the review dimensions

#### Scenario: Review without run meta
- **WHEN** a review ledger folder has no `run.meta`
- **THEN** the review run stays its own pipeline

#### Scenario: Two matching execute runs
- **WHEN** two execute runs match one ship run
- **THEN** the newest execute run nests and the other stays its own pipeline

### Requirement: Review station totals
The ship step `review` SHALL list each planned dimension with its name, wave, status, finding count, worst severity, and stop reason, and SHALL give the totals found, fixed, deferred, and unaccounted from the ship healing data when that data exists. With a review plan, it SHALL give `reviewPlan` totals: waves planned and run, dimensions planned and run, and never started.

#### Scenario: Dimension count
- **WHEN** a nested review dimension `security` has 3 findings, one of them `high`
- **THEN** the dimension has `findings:3` and `worst:"high"`

#### Scenario: Totals
- **WHEN** the ship healing data has 9 found, 6 fixed, 3 deferred, and 0 unaccounted
- **THEN** the review step has `reviewTotals` `{found:9, fixed:6, deferred:3, unaccounted:0}`

#### Scenario: Never-started dimensions
- **WHEN** `run.meta` plans 23 dimensions in 3 waves and 8 dimensions have worker files in wave 1
- **THEN** `reviewPlan` is `{wavesPlanned:3, wavesRun:1, dimensionsPlanned:23, dimensionsRun:8, neverStarted:15}`

### Requirement: Plan station on a ship run
A ship run whose state has `planExploreSummary` or `linkedPlan` SHALL get a first step `plan` with status `completed`. The step SHALL list the stored explorers and the stored `planReviewRounds` with `maxRounds` when those keys are not empty. The step SHALL take `startedAt` and `completedAt` from `linkedPlan`, else from the plan row of `runs.jsonl` that matches the execute state `planPath`. A ship run with none of these SHALL get no `plan` step.

#### Scenario: Stored summary
- **WHEN** a ship state has `planExploreSummary` with explorer `auth-flow`
- **THEN** the first ship step is `plan` and lists explorer `auth-flow`
- **AND** the progress total goes up by 1

#### Scenario: Stored review rounds
- **WHEN** a ship state also has `planReviewRounds` with 2 rounds
- **THEN** the `plan` step lists the 2 rounds and `maxRounds`

#### Scenario: Linked plan times
- **WHEN** a ship state has `planExploreSummary` and `linkedPlan` with `startedAt` and `completedAt`
- **THEN** the ship has exactly one `plan` step with the explorers and both times

#### Scenario: Old ship run
- **WHEN** a ship state has no `linkedPlan` and `runs.jsonl` holds a plan row for the execute state `planPath`
- **THEN** the `plan` step takes its times from that plan row

### Requirement: Pipeline session
Each pipeline SHALL carry `sessionId` from its state, or `""`. A nested execute run without an id SHALL use the ship id. The page SHALL show the session with that id, else the newest session on the same branch.

#### Scenario: No session id
- **WHEN** a pipeline has `sessionId:""`
- **AND** two sessions exist on its branch
- **THEN** the page shows the session with the newest last activity

### Requirement: Run history
Each repo SHALL carry `history`: the 50 newest rows of `runs.jsonl`, newest first, each with kind, branch, outcome, start time, end time, duration, and `totalMs`. A ship row with plan fields SHALL also carry `planStartedAt` and `planDurationMs`, and its `totalMs` SHALL count from the plan start to `ts`. Every other row SHALL have `totalMs` equal to its duration. A missing file SHALL give `history:[]`.

#### Scenario: Failure row
- **WHEN** `runs.jsonl` holds a ship row with `outcome:"failure"`
- **THEN** `history` lists it with `outcome:"failure"`

#### Scenario: Corrupt line
- **WHEN** one line of `runs.jsonl` does not parse
- **THEN** the other rows still show

#### Scenario: Ship row with plan fields
- **WHEN** a ship row has `plan_started_at` 08:20, `plan_duration_ms` 4800000 and `ts` 11:00
- **THEN** the history row has `planDurationMs` 4800000 and `totalMs` 9600000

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

### Requirement: Pipeline blocks
The Pipelines tab SHALL show one block for each pipeline in 5 groups: waiting on you, running, failed, stalled, completed. In each group the newest `startedAt` SHALL come first. A block head SHALL show the status lamp, kind, branch, repo name, an issue chip when issues exist, the status word, and a `details N` toggle.

#### Scenario: Default state
- **WHEN** the page loads with one running and one completed pipeline
- **THEN** the running block is open and the completed block is collapsed

#### Scenario: Collapsed block
- **WHEN** the user collapses a block
- **THEN** the block shows its head and track only

#### Scenario: Collapse all
- **WHEN** a visible block is open and the user clicks `Collapse all details`
- **THEN** every visible block collapses and the button text is `Expand all details`

#### Scenario: Waiting run first
- **WHEN** the snapshot has a completed run, a running run, and a running run with `attention`
- **THEN** the order is the run with `attention`, the running run, the completed run

#### Scenario: Newest first in a group
- **WHEN** two running runs started at 10:00 and 11:00
- **THEN** the 11:00 run comes first

### Requirement: Step tiles
A block SHALL show one open tile for each step with detail, in track order, with the step name and a summary. A step with no detail SHALL have no tile. Issues SHALL be a tile when issues exist, open by default. Session SHALL be a tile when a session is found, closed by default.

#### Scenario: Review tile summary
- **WHEN** a review step has 5 dimensions, 3 done, and totals with 5 found
- **THEN** its tile summary is `3/5 dimensions done · 5 findings`

#### Scenario: Station click
- **WHEN** the user clicks the station `review` of a collapsed block
- **THEN** the block opens, the `review` tile opens, and the page scrolls to it

#### Scenario: Station with no tile
- **WHEN** the user clicks the station `commit` that has no detail
- **THEN** nothing changes

#### Scenario: Commits off
- **WHEN** a pipeline has `commitWaves:false`
- **THEN** each wave shows `commits off`

#### Scenario: Explorer with more findings
- **WHEN** an explorer has `total:12`
- **THEN** the tile shows 2 findings and `10 more`

#### Scenario: Empty findings tile
- **WHEN** a findings tile has no findings
- **THEN** the tile shows `No findings.`

### Requirement: Page state across snapshots
A new snapshot SHALL keep, for each pipeline, the collapsed state, the tiles the user closed, and the selected station. It SHALL keep the scroll position and the keyboard focus.

#### Scenario: Closed tile
- **WHEN** the user closes the `execute` tile and a new snapshot arrives
- **THEN** the `execute` tile stays closed

#### Scenario: Scroll position
- **WHEN** the user scrolls down the feed and a new snapshot arrives
- **THEN** the scroll position does not change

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

### Requirement: Page text safety and contrast
The page SHALL insert every snapshot string as plain text, SHALL show a URL ref as text and not as a link, and SHALL give every text colour a contrast of 4.5:1 or more on the page background.

#### Scenario: Markup in a branch name
- **WHEN** a branch name is `<b>x</b>`
- **THEN** the page shows the text `<b>x</b>` and no bold text

#### Scenario: URL ref
- **WHEN** an explorer finding has ref `https://example.com`
- **THEN** the page shows the ref as text with no link

### Requirement: Pipeline attention
A pipeline SHALL carry `attention` `{kind, askedAt, header, text}` from the newest open wait record whose session and branch match the pipeline, when the pipeline is `running`. Otherwise `attention` SHALL be absent. A nested execute run SHALL show no second mark.

#### Scenario: Matching record
- **WHEN** a record has session `s1` and branch `feat/x`
- **AND** a running pipeline has `sessionId` `s1` on branch `feat/x`
- **THEN** the pipeline has `attention` with the record header and text

#### Scenario: Other branch
- **WHEN** a record has session `s1` and branch `main`
- **AND** the pipeline is on branch `feat/x`
- **THEN** the pipeline has no `attention` key

#### Scenario: Old record
- **WHEN** the record `askedAt` is 25 h old
- **THEN** the pipeline has no `attention` key

### Requirement: Waiting mark on the page
A block with `attention` SHALL show `◈ WAITING ON YOU · <elapsed>` and `<header>: "<text>"`, a `waiting` lamp ring, and a `◈` glyph on the current station. The header SHALL show a `waiting` count over all repos. The elapsed time SHALL update every second.

#### Scenario: Banner
- **WHEN** a pipeline has `attention` asked 252 s ago with header `Guardrail`
- **THEN** the block shows `◈ WAITING ON YOU · 4m 12s`

#### Scenario: Reduced motion
- **WHEN** the user prefers reduced motion
- **THEN** the lamp ring does not pulse

### Requirement: Station track
The station track SHALL use the full panel width. Every station SHALL be 112 px wide and SHALL start at the left edge of the track. Stations SHALL wrap to a new row when the track has no room for one more station. The track SHALL not scroll sideways.

#### Scenario: Wide panel
- **WHEN** a panel is 2560 px wide and a ship run has 10 stations
- **THEN** all stations are in one row

#### Scenario: Narrow panel
- **WHEN** a review run has 23 stations in a 1280 px panel
- **THEN** the stations wrap to more rows
- **AND** the track has no horizontal scroll

### Requirement: Plan review totals and outcomes
Station `review` SHALL carry `roundTotals` `{iterations, violations, fixes, distinct}`, `repairLimit`, and `outcomes`. With finding IDs on every round, totals SHALL count distinct IDs. Otherwise they SHALL sum the round counts with `distinct:false`. `repairLimit` SHALL be true when the last round is at the limit with Issues Found.

#### Scenario: Distinct totals
- **WHEN** round 1 found `a`, `b`, `g1` and fixed `a`, `g1`, and round 2 found and fixed `b`
- **THEN** `roundTotals` is `{iterations:2, violations:3, fixes:3, distinct:true}`

#### Scenario: Old rounds
- **WHEN** a round has no `findings` key
- **THEN** `roundTotals.distinct` is `false`

#### Scenario: Outcome list
- **WHEN** the plan state has `reviewOutcome` with finding `f-9d01aa42` and choice `accepted`
- **THEN** `outcomes` lists `f-9d01aa42` with choice `accepted`

#### Scenario: Review tile
- **WHEN** `roundTotals` is `{iterations:5, violations:7, fixes:6, distinct:true}` and `repairLimit` is true
- **THEN** the tile shows `5 iterations · 7 violations · 6 fixes` and `REPAIR LIMIT REACHED`

### Requirement: Guarded change requests
Every POST route SHALL check the `Origin` and the `X-Sdlc-Token` header before it reads the body, and SHALL answer every error with JSON `{"error":{"code","message","suggestion"}}`.

#### Scenario: Archive from another website
- **WHEN** a `POST /api/run-archive` has `Origin: https://evil.example`
- **THEN** the response status is 403 with code `FORBIDDEN_ORIGIN`
- **AND** no file changes

#### Scenario: Wrong token
- **WHEN** a `POST /api/cache-clear` has a loopback `Origin` and a wrong `X-Sdlc-Token`
- **THEN** the response status is 403 with code `FORBIDDEN_TOKEN`

#### Scenario: Body is not JSON
- **WHEN** a `POST /api/run-archive` has `Content-Type: text/plain`
- **THEN** the response status is 415 with code `BAD_CONTENT_TYPE`

#### Scenario: Body too large
- **WHEN** a `POST /api/run-archive` body is over 8 KiB
- **THEN** the response status is 413 with code `BODY_TOO_LARGE`

#### Scenario: Unknown repo
- **WHEN** `repo` is not a registered display root
- **THEN** the response status is 404 with code `REPO_NOT_FOUND`

### Requirement: Run archive
The server SHALL move a finished or stalled run, with its nested runs, reports and ledgers, into `<repo>/.sdlc-v2/run-archive/<runId>/`, SHALL delete its working dirs, and SHALL refuse a running run.

```mermaid
stateDiagram-v2
  [*] --> running
  running --> stalled: no update for 30 min
  running --> completed
  running --> failed
  stalled --> archived: archive with confirmStalled
  completed --> archived: archive
  failed --> archived: archive
```

#### Scenario: Archive a finished ship run
- **WHEN** the page archives a `completed` ship run with a nested execute run
- **THEN** both state files, the ledger and the reports are under `run-archive/<runId>/`
- **AND** the next snapshot does not list the run

#### Scenario: Running run
- **WHEN** the row status is `running`
- **THEN** the response status is 409 with code `RUN_ACTIVE`

#### Scenario: Stalled run without confirm
- **WHEN** the row status is `stalled` and `confirmStalled` is `false`
- **THEN** the response status is 409 with code `CONFIRM_STALLED`

#### Scenario: Bad run id
- **WHEN** `runId` is `../x`
- **THEN** the response status is 400 with code `BAD_RUN_ID`
- **AND** no file changes

### Requirement: Cache clear
The server SHALL delete rotated evidence files older than 30 minutes, `sdlc-*` temp dirs older than 24 hours except `sdlc-explore-*`, and reports that no ship or execute state owns, and SHALL truncate the server log.

- History, learnings, timings, live runs, archived runs and live evidence stay.
- A delete error adds one `skipped` row with the reason, and the clear continues.

#### Scenario: Recent rotated evidence
- **WHEN** a `.jsonl.1` evidence file changed 5 minutes ago
- **THEN** the file stays and `skipped` has the reason `changed less than 30 minutes ago`

### Requirement: Same step detail in ship and standalone runs
A ship review step SHALL list the findings of each dimension with text, severity, file and line, the same rows as a standalone review step.

#### Scenario: Ship review findings
- **WHEN** a ship run has a joined review with 2 findings in dimension `security-review`
- **THEN** the ship review step lists the 2 finding rows under `security-review`

### Requirement: Deferred item metadata
Each open deferred item SHALL carry `created`, `source`, `severity`, `file`, `line` and `reason`, with `""` or `0` for an absent value. The values come from the header of the root item.

#### Scenario: Absent file
- **WHEN** a deferred item has no file
- **THEN** `file` is `""`

### Requirement: Session command groups
Each session SHALL carry `commandGroups` over all commands of the session, with `label`, `count`, `share` and one `majority` group. The page snapshot SHALL omit `commandGroups` (Requirement: Page snapshot). `GET /api/session-detail` SHALL return them, with `[]` for a session with no command.

| Programs in the command | Label |
|---|---|
| 1 or 2 | the first program |
| 3 or more | `a + b + c` |
| none | `(other)` |

#### Scenario: Pipe of three programs
- **WHEN** a session runs `cat a | grep x | wc -l`
- **THEN** `commandGroups` has a group with label `cat + grep + wc`

### Requirement: Detail viewer
The page SHALL open a right-side modal panel with the full text and metadata of a deferred item, issue, learning or finding, and SHALL return focus to the same row when the panel closes.

#### Scenario: Open a learning
- **WHEN** the user clicks a learning row or a deferred row
- **THEN** the panel fills the full text from `GET /api/item`

#### Scenario: Item gone
- **WHEN** the next snapshot no longer has the open item
- **THEN** the panel shows `no longer open`

### Requirement: Uniform station width
Every pipeline station SHALL use the same fixed width, and every execute step SHALL use the wide layout for 0, 1 or more waves.

#### Scenario: One-wave execute
- **WHEN** an execute step has 1 wave
- **THEN** the step uses the wide layout

### Requirement: Step times
The snapshot SHALL copy `startedAt` and `completedAt` of each ship step and each execute wave when the value parses as RFC 3339, and SHALL omit the key when the value is absent or does not parse.

#### Scenario: Running ship step
- **WHEN** a ship step has `startedAt` `2026-10-10T10:00:00Z` and no `completedAt`
- **THEN** the snapshot step has `startedAt` `2026-10-10T10:00:00Z`
- **AND** the snapshot step has no `completedAt` key

#### Scenario: Bad time text
- **WHEN** a ship step has `startedAt` `yesterday`
- **THEN** the snapshot step has no `startedAt` key

#### Scenario: Pending execute wave
- **WHEN** a planned execute wave has not started
- **THEN** its snapshot step has no `startedAt` key and no `completedAt` key

#### Scenario: Plan step
- **WHEN** a plan pipeline has the step `explore`
- **THEN** the step has no `startedAt` key and no `completedAt` key

### Requirement: Received-review step
The snapshot SHALL show a `received-review` step right after the first `review` step of a ship pipeline when the ship state stores a `received-review` step or when `healing.fixProgress` holds at least one valid record, and SHALL show no such step otherwise. A stored step SHALL keep its own status and times.

The status of the step built from fix records:

```mermaid
stateDiagram-v2
  [*] --> absent
  absent --> in_progress: queued or fixing record, live run
  in_progress --> completed: all records final
  in_progress --> completed: run completes
```

#### Scenario: No fix records
- **WHEN** a ship state has no `healing.fixProgress` key and no stored `received-review` step
- **THEN** the ship pipeline has no `received-review` step

#### Scenario: Damaged fix records
- **WHEN** `healing.fixProgress` is not a list, or is a list with records and no valid record
- **AND** the ship state has no stored `received-review` step
- **THEN** the ship pipeline has no `received-review` step
- **AND** the pipeline has one `state` issue with severity `medium` that names `healing.fixProgress`

#### Scenario: Fix in progress
- **WHEN** a live ship run has one record with status `fixing`
- **THEN** the `received-review` step has status `in_progress` and no `completedAt` key

#### Scenario: All fixes final
- **WHEN** every record has status `fixed`, `failed` or `deferred`
- **THEN** the `received-review` step has status `completed`
- **AND** its `startedAt` is the earliest `firstAt` and its `completedAt` is the latest `updatedAt`

#### Scenario: Stopped fix pass
- **WHEN** a ship run has `pipelineCompletedAt` set and one record still has status `queued`
- **THEN** the `received-review` step has status `completed`
- **AND** the row keeps status `queued`

#### Scenario: Inserted completed step
- **WHEN** the step is inserted with status `completed` into a pipeline with progress 4 of 6
- **THEN** the progress is 5 of 7

#### Scenario: Stored received-review step
- **WHEN** the ship pipeline already has a step named `received-review` with status `skipped`
- **THEN** that step gets the `fixes` detail and keeps status `skipped`

#### Scenario: Seeded step with 0 fixes
- **WHEN** the ship state stores a `received-review` step with status `completed` and has no `healing.fixProgress` key
- **THEN** the ship pipeline has one `received-review` step right after `review` with status `completed` and the stored times

### Requirement: Fix rows
Each `fixes` row SHALL carry `title` (redacted, at most 120 characters), `severity`, `file`, `status`, and `origin`, and SHALL carry `line` only when it is not 0. The snapshot SHALL skip a record with an unknown status, severity or origin, or with no title. A record with no origin SHALL get origin `local-review`.

| Field | Values |
|---|---|
| `status` | `queued`, `fixing`, `fixed`, `failed`, `deferred` |
| `severity` | `critical`, `high`, `medium`, `low`, `info` |
| `origin` | `local-review`, `pr-comment` |

#### Scenario: Unknown status
- **WHEN** a record has status `paused`
- **THEN** the `fixes` list has no row for that record

#### Scenario: No line
- **WHEN** a record has no `line`
- **THEN** its row has no `line` key

#### Scenario: No origin
- **WHEN** a record has no `origin`
- **THEN** its row has `origin` `local-review`

#### Scenario: Unknown origin
- **WHEN** a record has origin `email`
- **THEN** the `fixes` list has no row for that record

### Requirement: Durations on the page
The page SHALL show the run duration in a chip right after the branch name, and the duration of each step that has a valid `startedAt` under the step name. A running time SHALL increase each second. The `plan` step of a ship run SHALL show a duration when it has both `startedAt` and `completedAt`.

#### Scenario: Running pipeline chip
- **WHEN** a pipeline has status `running` and a valid `startedAt`
- **THEN** the chip has the class `live` and a lamp

#### Scenario: Completed pipeline chip
- **WHEN** a pipeline has status `completed`
- **THEN** the chip shows the time from start to end and has no lamp

#### Scenario: Pending step
- **WHEN** a step has status `pending`
- **THEN** the station shows no duration

#### Scenario: Plan step time
- **WHEN** the `plan` step of a ship run has `startedAt` 08:20 and `completedAt` 09:40
- **THEN** the station shows `1h 20m`

### Requirement: Received-review tile
When the `review` step of the same pipeline has no `reviewQueue`, the page SHALL show the received-review tile with a progress line, a progress bar, and one row for each fix with severity, title, file and status. The tile SHALL show `No fixes yet.` when the list is empty. When the `review` step has a `reviewQueue`, the received-review station SHALL have no tile and no section button.

#### Scenario: Three fixes
- **WHEN** the step has 3 fixes with status `fixed`, `fixing` and `queued`
- **AND** the `review` step has no `reviewQueue`
- **THEN** the progress line is `1 of 3 fixed · 1 fixing · 1 queued`
- **AND** the progress bar has `max=3` and `value=1`

#### Scenario: No fixes
- **WHEN** the step has `detail` `{kind:"fixes"}` and no `fixes` key
- **AND** the `review` step has no `reviewQueue`
- **THEN** the tile shows `No fixes yet.`

#### Scenario: Review queue present
- **WHEN** the `review` step has a `reviewQueue`
- **THEN** the received-review station has no tile

### Requirement: Issue and finding rows
The issues tile SHALL list issues from `critical` to `info`, with equal severities in source order. Issue rows and finding rows SHALL show at most 2 lines of text, and a click SHALL open the full text in the detail viewer.

#### Scenario: Unsorted issues
- **WHEN** a pipeline has issues with severity `low`, `critical`, `low`
- **THEN** the tile lists the `critical` issue first, then the two `low` issues in source order

#### Scenario: Click a clamped row
- **WHEN** the user clicks the second issue row
- **THEN** the detail viewer shows the full text of that issue

### Requirement: Review cards
The review tile SHALL span the full row and SHALL show one card for each dimension. The page SHALL pack the cards into columns of at least 360 px, the tallest card first and each card in the shortest column, and SHALL pack again when the grid size changes.

#### Scenario: Three cards in two columns
- **WHEN** the cards have heights 100, 300 and 200 and the grid has room for 2 columns
- **THEN** column 1 holds card 2, and column 2 holds cards 1 and 3 in source order

#### Scenario: Wave heading
- **WHEN** the review has dimensions in wave 1 and wave 2
- **THEN** the heading of wave 2 starts a new set of columns

### Requirement: Archive icon
A `completed`, `failed`, or `stalled` pipeline SHALL show an archive icon as the first control of its options, with the accessible name `Archive` and the tooltip `Archive this run`.

#### Scenario: Options order
- **WHEN** a pipeline has status `failed`
- **THEN** the options are the archive icon, the repo name, the issue chip, the status, and the details toggle, in this order

### Requirement: Glass dialogs and close icon
The confirm dialogs and the detail viewer SHALL use the fill `rgba(0,0,0,0.38)` with a 5 px blur and no blur on the layer behind the dialog. The detail viewer SHALL have a close icon as its first element, with the accessible name `Close` and no text.

#### Scenario: Close the detail viewer
- **WHEN** the user clicks the close icon
- **THEN** the detail viewer closes and the focus goes back to the row that opened it

### Requirement: Preplan topic list
The snapshot SHALL give each repo `preplans`: the newest 100 `.md` files of `.sdlc-v2/preplan/`, newest first, ties by file name, each with `slug`, `topic`, `status`, `path`, `updatedAt`, and `durationMs`. A missing folder SHALL give `preplans:[]`. `durationMs` SHALL be the file change time minus the UTC RFC 3339 time on the `**Started:**` line in the first 4 KiB of the file, and SHALL be `0` when that value is unknown or not above 0.

#### Scenario: Topic and status
- **WHEN** `.sdlc-v2/preplan/auth-flow.md` starts with `# Preplan: auth flow` and holds `**Status:** in progress`
- **THEN** `preplans` has `{"slug":"auth-flow","topic":"auth flow","status":"in progress","path":".sdlc-v2/preplan/auth-flow.md"}`

#### Scenario: No heading
- **WHEN** a topic file has no `# Preplan:` line
- **THEN** its `topic` is the file name without `.md`

#### Scenario: Over the cap
- **WHEN** the folder holds 101 `.md` files
- **THEN** `preplans` holds the newest 100
- **AND** `warnings` holds `1 older preplan topic files not shown`

#### Scenario: Duration from the Started line
- **WHEN** a topic file holds `**Started:** 2026-10-10T07:40:00Z` and its change time is `2026-10-10T09:00:00Z`
- **THEN** its `durationMs` is `4800000`

#### Scenario: No Started line
- **WHEN** a topic file has no `**Started:**` line
- **THEN** its `durationMs` is `0`
- **AND** `warnings` gets no entry for it

#### Scenario: Bad Started line
- **WHEN** a topic file `auth-flow.md` holds `**Started:** yesterday`
- **THEN** its `durationMs` is `0`
- **AND** `warnings` holds `Preplan auth-flow start time not read: "yesterday"`

#### Scenario: Start at or after the change
- **WHEN** the Started time is equal to or later than the file change time
- **THEN** its `durationMs` is `0`
- **AND** `warnings` gets no entry for it

### Requirement: Repo read warnings
The snapshot SHALL give each repo `warnings`: the read errors that do not block an archive. A read error of the preplan folder, a topic file, `runs.jsonl` or an execute state for plan times SHALL add one warning and SHALL leave `error` empty. A read error of an evidence file, an item file, the item directory or `runs.jsonl` for the activity tabs SHALL add one warning that names the source and the file, and SHALL leave `error` empty.

| Source | Warning starts with |
|---|---|
| evidence file, for the sessions | `Session evidence unread:` |
| CLI or user-input evidence file, for the stalled rule | `Branch activity times unread:` |
| item directory | names `.sdlc-v2/items` and the cause |
| `runs.jsonl`, for the History tab | `Run history unread:` |

#### Scenario: Unreadable preplan folder
- **WHEN** `.sdlc-v2/preplan` cannot be read
- **THEN** `warnings` has one entry that starts with `preplan folder not read:`
- **AND** `error` is `""`
- **AND** a run of the same repo can still be archived

#### Scenario: Deferred file over the size limit
- **WHEN** one item file is larger than 64 KiB and two other item files are good
- **THEN** both good items are in the snapshot
- **AND** `warnings` has one entry that names the bad file

#### Scenario: Unreadable learnings log
- **WHEN** `.sdlc-v2/items` exists but cannot be read
- **THEN** `deferred` and `learnings` are `[]`
- **AND** `warnings` names `.sdlc-v2/items`

#### Scenario: No warnings
- **WHEN** every read succeeds
- **THEN** the repo has `"warnings":[]`

#### Scenario: Item file that no reader accepts
- **WHEN** one item file has a bad header or is over the size limit
- **THEN** one warning names the file and the cause
- **AND** the lists show the other items

#### Scenario: Git query for `inGit` fails
- **WHEN** git cannot answer which item files the last commit holds
- **THEN** one warning names the cause

### Requirement: Total time of a ship run
A ship pipeline with a linked plan SHALL have `planStartedAt`. The page SHALL count its run duration from `planStartedAt`. A ship pipeline with no linked plan SHALL count from `startedAt`, and the duration tooltip SHALL say `(no linked plan)`.

#### Scenario: Linked plan
- **WHEN** a completed ship pipeline has `planStartedAt` 08:20 and ends 11:00
- **THEN** the duration chip shows `2h 40m`
- **AND** its tooltip is `Time from the plan start to the ship end`

#### Scenario: No linked plan
- **WHEN** a completed ship pipeline has no `planStartedAt`
- **THEN** its tooltip is `Total time of the ship run (no linked plan)`

### Requirement: History filter and sort
The History tab SHALL show outcome chips with counts (all and each outcome) and four sort buttons: finished, plan, ship and total. At page load no sort button SHALL be active and rows SHALL show newest first. A first click SHALL sort newest or longest first, and the next click SHALL turn the order. A row with no value SHALL sort last.

#### Scenario: Outcome chip
- **WHEN** the user clicks the `failure` chip
- **THEN** the table shows only rows with outcome `failure`

#### Scenario: Total sort
- **WHEN** the user clicks `total` once
- **THEN** the longest row is first and rows with `totalMs` 0 are last

#### Scenario: Plan sort
- **WHEN** the user clicks `plan` twice
- **THEN** the shortest plan time is first and rows with no plan time are last

#### Scenario: Data refresh
- **WHEN** a new snapshot arrives after a chip click
- **THEN** the same chip stays active

#### Scenario: Reload
- **WHEN** the user reloads the page
- **THEN** the chip is `all` and no sort button is active

### Requirement: Deferred priority filter
The Activity tab SHALL show priority chips (all, high, medium, low) with counts above `Open deferred (n)`. A chip SHALL show only the deferred items with that priority. With no deferred items, the chips SHALL be hidden.

#### Scenario: High chip
- **WHEN** the user clicks the `high` chip
- **THEN** only deferred items with priority `high` show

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

### Requirement: Delete routes
The server SHALL serve `POST /api/preplan-delete` `{repo, slug}` and `POST /api/item-delete` `{repo, ids}`. Each route SHALL pass the `Origin` and `X-Sdlc-Token` checks before it reads the body. The item route SHALL delete every file of the group of each id and SHALL go on after an item that it cannot delete.

```mermaid
sequenceDiagram
  participant U as user
  participant P as page
  participant S as dashboard server
  participant F as item files
  U->>P: select items, Delete selected, then Delete
  P->>S: POST /api/item-delete with X-Sdlc-Token and ids
  S->>F: delete the repeats, then the root item, for each id
  S-->>P: 200 with deleted, alreadyGone and failed
  P-->>U: dialog closes, rows leave with the next snapshot
```

- A repeated id counts one time. The route accepts ids of both item kinds.
- The preplan route answers 200 `{deleted, alreadyGone, message}` on success.

#### Scenario: Deferred item deleted
- **WHEN** a valid request names a deferred root item that has one repeat
- **THEN** the response is 200 with `deleted` 1
- **AND** both files are gone

#### Scenario: Learning deleted
- **WHEN** two failure log entries have the same first line and a request names the id of one of them
- **THEN** only the files of the named entry are gone

#### Scenario: Write failure
- **WHEN** a repeat of the named item cannot be deleted
- **THEN** the response is 200 with one entry in `failed`
- **AND** the root item stays, so the item is still in the list

#### Scenario: One failure in a list
- **WHEN** a request names two items and one of the files has a bad header
- **THEN** the response is 200 with `deleted` 1 and one entry in `failed`
- **AND** the file with the bad header stays

#### Scenario: Already gone
- **WHEN** the named item has no file
- **THEN** the response is 200 with `alreadyGone` 1

#### Scenario: Too many ids
- **WHEN** a request has 501 ids
- **THEN** the response is 400 and no file is deleted

#### Scenario: Bad slug
- **WHEN** a preplan delete has `slug` `../x`
- **THEN** the response is 400 with code `BAD_REQUEST`
- **AND** no file is removed

#### Scenario: Bad token
- **WHEN** the `X-Sdlc-Token` header is wrong
- **THEN** the response is 403 and no file changes

#### Scenario: Results of the item route
- **WHEN** the item route gets a request of this table
- **THEN** the answer is the one of the second column

| Item request | Result |
|---|---|
| 1 to 500 good ids | 200. `deleted` counts the items, not the files |
| Id with no file | 200. It counts in `alreadyGone` |
| File that cannot be deleted or read, symlink or directory | 200. One entry in `failed`. The others stay deleted |
| Absent or empty list, bad id, over 500 ids | 400 with code `ITEM_INVALID`, nothing is deleted |
| Request over 64 KiB | 413 with code `BODY_TOO_LARGE` |

### Requirement: Delete confirm
Each preplan, deferred and learning row SHALL have a bin icon. A click SHALL open a confirm dialog. For a preplan, the dialog names the topic and says the delete cannot be undone. For an item, the dialog uses the text of "Item selection and bulk delete". A preplan with status `in progress` SHALL add the line `A preplan session can still use this topic file.` A failed delete SHALL keep the row and SHALL show the message and the suggestion.

#### Scenario: In-progress preplan
- **WHEN** the user clicks the bin icon of a topic file with status `in progress`
- **THEN** the dialog shows `A preplan session can still use this topic file.`

#### Scenario: Failed delete
- **WHEN** the delete answers 500
- **THEN** the dialog shows the message and the suggestion with a Close button
- **AND** the row stays

### Requirement: Plan run session ID
After each `plan_prepare` tool call with a non-empty session ID, the `record-mcp-invocation` hook SHALL write that ID as `sessionId` of the plan run that the `plan_prepare` result names in its `runId`, not of the newest active plan run of the branch. The hook SHALL make no write when the stored ID is the same, when the result names no run, or when the named run has no state file or is not active. A state read or write error SHALL leave the hook silent with exit code 0.

- The hook finds the run ID in the Markdown form `runId: plan-...` and in the JSON form `"runId":"plan-..."` of the result. A branch slug with upper-case letters matches.
- Active means `planIntegrity.skillInvoked` set and `planIntegrity.done` absent.
- The hook replaces a different stored `sessionId` and keeps every other field of the run.

#### Scenario: First call
- **WHEN** `plan_prepare` runs in session `s-1`
- **AND** its result names an active run with no `sessionId`
- **THEN** that plan state has `sessionId` `s-1`

#### Scenario: Resume in a new session
- **WHEN** `plan_prepare` runs in session `s-2`
- **AND** its result names a run with `sessionId` `s-1`
- **THEN** that plan state has `sessionId` `s-2`

#### Scenario: No active plan run
- **WHEN** `plan_prepare` runs and its result names a run that has `planIntegrity.done`
- **THEN** no state file changes

#### Scenario: Write error
- **WHEN** the state folder is read-only
- **AND** the `plan_prepare` result names an active run with another `sessionId`
- **THEN** the hook exits 0 and writes one stderr line that starts with `[sdlc/hook record-mcp-invocation] plan session stamp:`

#### Scenario: Only the named run
- **WHEN** branch `main` has active runs A and a newer B
- **AND** `plan_prepare` runs in session `s-1` and its result names A
- **THEN** A has `sessionId` `s-1`
- **AND** the state file of B is byte-identical

#### Scenario: No runId in the result
- **WHEN** the `plan_prepare` result holds no `runId`
- **THEN** no state file changes

#### Scenario: Named run has no file
- **WHEN** the `plan_prepare` result names a run with no state file
- **THEN** no state file changes
- **AND** the hook prints nothing on stderr

### Requirement: Lone waits
Each repo of the snapshot SHALL carry `loneWaits`: every open wait record of the 24-hour window that no shown running pipeline took, newest `askedAt` first, at most 50. A cut list SHALL add one repo warning that names the count of waits not shown. The list SHALL be `[]` when it is empty. An unreadable attention folder SHALL give `loneWaits: []` and one repo warning, and SHALL NOT set the repo error.

#### Scenario: Wait with no run
- **WHEN** a question record of session `s9` matches no shown running pipeline
- **THEN** `loneWaits` has one entry with `kind` `question`, `sessionId` `s9` and the record `toolUseId`, `branch`, `header`, `text` and `askedAt`

#### Scenario: Matched wait
- **WHEN** a record matches a shown running plan pipeline by session and branch
- **THEN** the pipeline has `attention` and `loneWaits` has no entry for the record

#### Scenario: Older record of a matched session
- **WHEN** two records of session `s1` on branch `feat/x` match one running pipeline
- **THEN** `loneWaits` has no entry for either record

#### Scenario: Unreadable folder
- **WHEN** the attention folder cannot be read
- **THEN** `loneWaits` is `[]` and `warnings` has one entry that starts with `Attention folder unread:`

### Requirement: Lone-wait card
The Pipelines feed SHALL show one card at the top for each lone wait of a repo in scope, with the kind, header, text, branch, wait age and a Dismiss button. With lone waits and no runs, the feed SHALL show the cards and no empty-feed text. The Dismiss button SHALL be in the banner bar right after the wait age. The card head SHALL show the repo name right after the branch. The head of a pipeline with a wait SHALL keep the repo name in its right group.

#### Scenario: Cards first
- **WHEN** a repo in scope has one lone wait and two runs
- **THEN** the feed shows the card first, then the runs

#### Scenario: Dismiss
- **WHEN** the user clicks Dismiss on a card
- **THEN** the page sends `POST /api/wait-dismiss` with no confirm question

#### Scenario: Failed dismiss
- **WHEN** the dismiss answers 500
- **THEN** a dialog shows the message and the suggestion
- **AND** the card stays

#### Scenario: Dismiss in the banner bar
- **WHEN** the feed shows a lone-wait card
- **THEN** the Dismiss button is the last element of the banner bar, after the wait age
- **AND** the card head has no Dismiss button

#### Scenario: Repo name after the branch
- **WHEN** the feed shows a lone-wait card
- **THEN** the repo name starts less than 40 px after the branch in the card head

#### Scenario: Pipeline with a wait
- **WHEN** a pipeline has a wait banner
- **THEN** its head keeps the repo name in the right group
- **AND** its banner bar has no Dismiss button

### Requirement: Waiting counts with lone waits
The header waiting count SHALL add the lone waits of all repos. The tab title count SHALL add the lone waits of the repos in the repo filter.

#### Scenario: Repo outside the filter
- **WHEN** a repo outside the repo filter has one lone wait and no other wait exists
- **THEN** the header shows `1 waiting`
- **AND** the tab title has no `(1)` prefix

### Requirement: Wait dismiss route
The server SHALL serve `POST /api/wait-dismiss` `{repo, kind, sessionId, toolUseId}` and SHALL delete only the record file of that wait. It SHALL answer 200 `{deleted, alreadyGone, message}`. A question wait SHALL need a non-empty `toolUseId`, and a permission wait SHALL need an empty one.

#### Scenario: Question dismissed
- **WHEN** a valid request names `kind` `question`, `sessionId` `s1` and `toolUseId` `t1`
- **THEN** the file `s1-t1.json` is gone and the other record files of `s1` stay

#### Scenario: Already gone
- **WHEN** the named record file does not exist
- **THEN** the response is 200 with `alreadyGone:true`

#### Scenario: Question with no toolUseId
- **WHEN** a request has `kind` `question` and an empty `toolUseId`
- **THEN** the response is 400 with code `BAD_REQUEST` and message `A question wait needs its toolUseId`
- **AND** no file is removed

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

### Requirement: History delete route
The server SHALL serve `POST /api/history-delete` `{repo, rows}`, where each row is `{kind, branch, endedAt}`. Each key SHALL remove every `runs.jsonl` line with the same `skill`, `branch` and raw `ts`, and no other line. One key that matches no line, an empty list, a duplicate key, or more than 50 keys SHALL reject the whole request with no change.

#### Scenario: One row deleted
- **WHEN** a valid request names a plan row of `feat/x` that ended at `2026-10-01T10:00:00Z`
- **THEN** the line is gone, every other line keeps its bytes, and the message is `Deleted 1 History row.`

#### Scenario: Unknown key
- **WHEN** one of two keys matches no line
- **THEN** the response is 400 with code `BAD_REQUEST` and the file is unchanged

#### Scenario: File changed during the delete
- **WHEN** another process appends a line to `runs.jsonl` during each of two tries
- **THEN** the response is 500 with code `DELETE_FAILED` and the file keeps the appended lines

### Requirement: History plan time pairing
A ship History row with no stored plan fields SHALL get `planDurationMs`, `planStartedAt`, `planPaired:true` and `planEndedAt` from the newest plan row of the same branch that ended before the ship ended and after the previous ship row of that branch ended. Its `totalMs` SHALL be ship end minus plan start. The pairing SHALL read every row before the 50-row cut.

#### Scenario: Unlinked ship row
- **WHEN** a plan row of `feat/x` runs 10:00 to 10:20 and a ship row of `feat/x` with no plan fields runs 11:00 to 11:30
- **THEN** the ship row has `planDurationMs` 1200000, `totalMs` 5400000 and `planPaired:true`

#### Scenario: Retry ship
- **WHEN** a plan row of `feat/x` ends at 10:20, a ship row of `feat/x` ends at 11:30, and a second ship row of `feat/x` ends at 12:10
- **THEN** the 11:30 ship row has `planPaired:true`
- **AND** the 12:10 ship row has no `planPaired` key

#### Scenario: Stored plan fields
- **WHEN** a ship row already has plan fields
- **THEN** the row keeps them and has no `planPaired` key

#### Scenario: No branch
- **WHEN** a ship row has no branch
- **THEN** the row stays unchanged

### Requirement: History row delete
Each History row SHALL have a checkbox, with a select-all-shown box and an `N selected` count. Delete selected SHALL ask one confirm question, then send one `POST /api/history-delete` for each repo of the selection, one after another, and SHALL stop at the first failed repo. A selected plan row with paired ship rows SHALL add a plan-time warning line that does not block the delete.

#### Scenario: Question with no paired row
- **WHEN** the user selects 1 row and no ship row is paired to it
- **THEN** the question is `Delete 1 run from the history?` followed by the line `This removes the rows from .sdlc-v2/history/runs.jsonl for good. The History tab and the run times lose them.`

#### Scenario: Plan-time warning
- **WHEN** the user selects 3 rows and 1 unselected ship row is paired to a selected plan row
- **THEN** the question starts with `Delete 3 runs from the history?` and ends with the line `1 ship row loses its plan time.`

#### Scenario: Failure in the second repo
- **WHEN** the delete succeeds in repo 1 and fails in repo 2
- **THEN** the dialog shows `Deleted the selected rows of <repo 1>.` followed by the repo 2 message and suggestion
- **AND** no request is sent for repo 3

### Requirement: Review queue data
The `review` step of a ship pipeline with a review ledger SHALL carry `detail.reviewQueue` `{threshold, rows, unrouted, reason}`. `threshold` SHALL be `flags.reviewThreshold`, or `info` when it is absent or not a severity. `rows` SHALL hold at most 200 rows and SHALL be `[]` when empty. `unrouted` SHALL be the review findings with no fix record and no deferred entry (at least 0), with or without fix records, and 0 when the rows are the `open` review findings.

#### Scenario: No findings
- **WHEN** the review total is 0 and the queue has no rows
- **THEN** `reason` is `no-findings`

#### Scenario: All below threshold
- **WHEN** every row has status `below` and `unrouted` is 0
- **THEN** `reason` is `all-below-threshold`

#### Scenario: Open findings before the first fix record
- **WHEN** review found 5 findings, 2 are deferred below the threshold, and there is no fix record
- **THEN** `unrouted` is 3 and `reason` is `""`

#### Scenario: Default threshold
- **WHEN** the ship state has no `flags.reviewThreshold`
- **THEN** `threshold` is `info`

#### Scenario: No review ledger
- **WHEN** the ship state has no review total
- **THEN** the `review` step has no `reviewQueue` key

### Requirement: Review queue row status
Queue rows SHALL come from the fix records, then from `deferredFindings`, with the fix status as the row status. A deferred finding with reason `below-threshold` or no reason SHALL get status `below`, and any other reason SHALL get `deferred`. With no fix record and no deferred finding, the rows SHALL be the review findings with status `open`. A deferred finding SHALL get no row of its own when a fix record pairs with it: the same `deferredId`, else the same file, line and title, else (only for a deferred finding with no `deferredId`) the only fix record of any status on that file and line.

#### Scenario: Deferred twin of a fix
- **WHEN** a deferred finding has the same file, line and title as a fix record
- **THEN** the queue has one row for the fix record only

#### Scenario: Below threshold
- **WHEN** a deferred finding has reason `below-threshold`
- **THEN** its row has status `below`

#### Scenario: Disagree
- **WHEN** a deferred finding has reason `disagree`
- **THEN** its row has status `deferred`

#### Scenario: Before the first fix record
- **WHEN** the ship state has no fix record and no deferred finding, and review reported 2 findings
- **THEN** the queue has 2 rows with status `open`

#### Scenario: Same deferred id
- **WHEN** a deferred finding and a fix record have the same `deferredId` and other titles
- **THEN** the queue has one row for the fix record only

#### Scenario: Changed title, one fix record on the line
- **WHEN** a deferred finding with no `deferredId` has another title than the only fix record on the same file and line
- **THEN** the queue has one row for the fix record only

#### Scenario: Deferred id that no fix record has, one fix record on the line
- **WHEN** a deferred finding has a `deferredId` that no fix record has, and another title than the only fix record on the same file and line
- **THEN** the queue has a row for the fix record and a row for the deferred finding

#### Scenario: Two fix records on the line
- **WHEN** a deferred finding has another title than each of two fix records on the same file and line
- **THEN** the queue has a row for each fix record and a row for the deferred finding

#### Scenario: Empty deferred id
- **WHEN** a deferred finding has no `deferredId` and a fix record has no `deferredId`
- **THEN** the empty values do not pair them

### Requirement: Review queue tile
When the `review` step has `reviewQueue`, the page SHALL show one review queue tile with the threshold, `F of Q fixed` (Q counts the rows that are not `below`), a progress bar and one row for each queue row. Rows SHALL sort fixing, queued, failed, open, deferred, fixed, below. `below` rows SHALL be dimmed. A click on a row SHALL open the `queue-row` right panel.

#### Scenario: Source chips
- **WHEN** the queue has 2 rows with origin `pr-comment` and 3 with `local-review`
- **THEN** the chips show `PR comments 2` and `local review 3`
- **AND** a click on `PR comments` shows only the 2 rows

#### Scenario: No findings
- **WHEN** `reason` is `no-findings`
- **THEN** the tile shows `No findings.` exactly one time

#### Scenario: Reason line
- **WHEN** `reason` is `all-below-threshold` and `reviewTotals.found` is 4
- **THEN** the tile shows `All 4 findings below threshold`

#### Scenario: Unrouted findings
- **WHEN** `unrouted` is 2
- **THEN** the tile shows `2 findings not routed yet`

#### Scenario: Row detail
- **WHEN** the user clicks a queue row
- **THEN** the right panel shows the title, status, origin, file, line and text of the row

### Requirement: Post-compact plan line picks the run of the session
After a compaction, the session-start hook SHALL print the `Active plan (post-compact):` line for the newest active plan run of the branch whose `sessionId` is the hook session ID, else for the newest active run with no `sessionId`, and SHALL print no plan line when neither exists.

- Active means `skillInvoked` set, `done` absent, and a state write less than 24 hours ago.
- With an empty session ID, the hook uses the newest active run.
- A failure to list the runs prints no plan line.

#### Scenario: Two active runs
- **WHEN** branch `main` has active run A with `sessionId` `s-1` and a newer active run B with `sessionId` `s-2`
- **AND** session `s-1` compacts
- **THEN** the `Active plan (post-compact):` line names run A
- **AND** the `Resume with:` line holds `runId:"<runId of A>"` twice

#### Scenario: Resume line text
- **WHEN** the hook prints the plan line for run `plan-main-20261026T084445Z`
- **THEN** the output holds `  Resume with: plan_prepare({resume:true, resolveTemplate:true, skipConfigCheck:true, runId:"plan-main-20261026T084445Z"}) then plan_support({action:"evidence_digest", runId:"plan-main-20261026T084445Z"})`

#### Scenario: No run of this session
- **WHEN** every active run of the branch has another `sessionId`
- **AND** the session compacts
- **THEN** the hook prints no `Active plan (post-compact):` line

#### Scenario: Stale run
- **WHEN** the only run of this session was last written more than 24 hours ago
- **THEN** the hook prints no `Active plan (post-compact):` line

#### Scenario: Runs path is a file
- **WHEN** `<main-worktree>/.sdlc-v2/runs` is a regular file
- **AND** the session compacts
- **THEN** the hook prints no `Active plan (post-compact):` line

### Requirement: Stop hook checks the plan run of the session
The Stop hook SHALL check the plan integrity gates on the newest plan run of the branch whose `sessionId` is the hook session ID, else on the newest plan run with no `sessionId`, and SHALL use the newest plan run of the branch when neither exists.

- The run may be done; the check does not require an active run.
- With an empty session ID, the hook uses the newest plan run of the branch.
- A failure to list the runs gives no plan run, and the hook uses its transcript check.

#### Scenario: Own run wins over a newer run
- **WHEN** branch `main` has run A with `sessionId` `s-1` and a newer run B with `sessionId` `s-2`
- **AND** the Stop hook runs in session `s-1`
- **THEN** the hook checks the gates of run A

#### Scenario: No run of this session
- **WHEN** every run of the branch has another `sessionId`
- **THEN** the hook checks the gates of the newest plan run of the branch

#### Scenario: Runs path is a file
- **WHEN** `<main-worktree>/.sdlc-v2/runs` is a regular file
- **THEN** the hook finds no plan run
- **AND** uses its transcript check

### Requirement: Harden step detail
The snapshot SHALL attach a `detail` of kind `harden` to the `harden` step of a ship run when the ship state holds `healing.hardened` or a decision of step `harden`. The `harden` object SHALL hold `edits`, `clusters`, `held`, `timeline` and `malformed`, plus `funnel` and `fixPass` when they apply. A run with no `harden` step SHALL get no harden detail and no harden issue.

#### Scenario: Old-form record
- **WHEN** `healing.hardened` holds a valid record whose `applied` entries have only `surface`, `action` and `targetFile`
- **AND** the record has no `held` key
- **THEN** each row of `edits` has no `rationale`, `patch` or `patchCut` key
- **AND** `held` is `[]`

#### Scenario: New-form record
- **WHEN** a valid record has an `applied` entry with `rationale` `Two reviews found the same gap.`
- **THEN** the matching row of `edits` has `rationale` `Two reviews found the same gap.`

#### Scenario: Run record row
- **WHEN** a valid `done` record has `trigger` `cluster:src/auth.ts`, `classification` `user-code`, 1 `applied` entry and `skipped` 0
- **THEN** `clusters` holds `{trigger:"cluster:src/auth.ts", phase:"done", interrupted:false, classification:"user-code", applied:1, skipped:0}`

#### Scenario: Harden decision only
- **WHEN** the ship state has no `healing.hardened` key and one decision of step `harden`
- **THEN** the `harden` step has `detail` with `kind:"harden"`
- **AND** `edits`, `clusters` and `held` are `[]`

### Requirement: Harden held labels
The snapshot SHALL keep the stored held `reason` and SHALL set the row `label` only from this fixed table.

| `reason` | `label` |
|---|---|
| `pending-stored` | `stored as a deferred item` |
| `pending-not-stored` | `not stored — copy it by hand` |
| `not-processed` | `not processed — harden stopped` |

#### Scenario: Stored pending row
- **WHEN** a held entry has reason `pending-stored` and `deferredId` `harden-pending-dimensions`
- **THEN** the row has `label` `stored as a deferred item`
- **AND** the row has `deferredId` `harden-pending-dimensions`

#### Scenario: Not stored row
- **WHEN** a held entry has reason `pending-not-stored`
- **THEN** the row has `label` `not stored — copy it by hand` and no `deferredId` key

#### Scenario: Halted row
- **WHEN** a held entry has reason `not-processed`
- **THEN** the row has `label` `not processed — harden stopped`

### Requirement: Harden run interruption
The snapshot SHALL set `interrupted` on each run record: `false` on a `done` record, `false` on a `started` record while the harden step is `in_progress` and the run has no `pipelineCompletedAt`, and `true` on every other `started` record.

```mermaid
stateDiagram-v2
  [*] --> started: harden step 5-pre
  started --> done: harden step 5e
  started --> interrupted: harden step ends or run completes
```

#### Scenario: Live harden step
- **WHEN** a `started` record exists, the harden step is `in_progress`, and `pipelineCompletedAt` is empty
- **THEN** the run record has `interrupted: false`

#### Scenario: Harden step ended with a started record
- **WHEN** a `started` record exists and the harden step is `completed`
- **THEN** the run record has `interrupted: true`

#### Scenario: Run completed with a started record
- **WHEN** a `started` record exists and `pipelineCompletedAt` is set
- **THEN** the run record has `interrupted: true`

### Requirement: Harden text limits
The snapshot SHALL redact tokens, cookies and email addresses in each `rationale` and `patch`, then cut `rationale` to 600 characters and `patch` to 1536 bytes on a UTF-8 boundary, with `patchCut: true` on a cut patch. It SHALL cut each `trigger` and each timeline `decision` to 120 characters.

#### Scenario: Rationale at the limit
- **WHEN** a `rationale` has 600 characters
- **THEN** the edit row has the whole `rationale`

#### Scenario: Rationale over the limit
- **WHEN** a `rationale` has 601 characters
- **THEN** the edit row has a cut `rationale`

#### Scenario: Long patch in an edited record
- **WHEN** a hand-edited record has a `patch` of 1537 bytes
- **THEN** the edit row has a `patch` of 1536 bytes and `patchCut: true`

#### Scenario: Token in a rationale
- **WHEN** a `rationale` holds an API token
- **THEN** the edit row does not hold the token text

### Requirement: Harden list limits
The snapshot SHALL read at most 50 run records of one run and SHALL keep at most 100 rows in each of `edits`, `held` and `timeline`. Each cut list SHALL add one `info` issue `<N> harden <list> rows not shown: the harden step shows the first <limit> of <total>`. A list at its limit SHALL add no issue.

#### Scenario: Edits at the limit
- **WHEN** the valid records hold 100 applied entries
- **THEN** `edits` has 100 rows and the pipeline has no harden `info` issue

#### Scenario: Edits over the limit
- **WHEN** the valid records hold 101 applied entries
- **THEN** `edits` has 100 rows
- **AND** the pipeline has one `info` issue that names the first 100 of 101

#### Scenario: Run records over the limit
- **WHEN** `healing.hardened` holds 51 valid records
- **THEN** `clusters` has 50 rows
- **AND** the pipeline has one `info` issue for the cut run records

### Requirement: Malformed harden records
The snapshot SHALL skip each run record that cannot be read, count it in `malformed`, and add one medium `state` issue `healing.hardened of the ship state holds <N> record(s) that cannot be read — they are not shown in the harden step` to that pipeline. A `healing.hardened` value that is not a list SHALL count as 1. Other pipelines and repos SHALL not change.

#### Scenario: Entry that is not an object
- **WHEN** `healing.hardened` holds one valid record and the string `not an object`
- **THEN** `malformed` is 1 and `clusters` has 1 row
- **AND** the pipeline has exactly one medium `state` issue for the harden records

#### Scenario: Record with a bad field
- **WHEN** a record has `phase` `paused`, or an empty `trigger`, or a held `reason` that is not one of `pending-stored`, `pending-not-stored`, `not-processed`
- **THEN** the record is skipped and counted in `malformed`

#### Scenario: Wrong field type
- **WHEN** a record has an `applied` entry whose `patch` is the number 5
- **THEN** the record is skipped and counted in `malformed`

#### Scenario: Hardened value that is not a list
- **WHEN** `healing.hardened` is the string `oops`
- **THEN** `malformed` is 1 and `clusters` is `[]`

#### Scenario: Other pipelines unchanged
- **WHEN** one ship pipeline has a malformed harden record
- **THEN** a second pipeline and a second repo in the same snapshot have no harden issue

### Requirement: Bad harden source lists
When `healing.fixed` or `deferredFindings` is present and not a list, the snapshot SHALL omit `funnel` and `fixPass` and add one medium `state` issue for the first bad field. When `decisions` is not a list, `timeline` SHALL be `[]`, `fixPass` SHALL be absent, and one medium `state` issue SHALL name `decisions`. The text is `<field> of the ship state is not a list — the harden <part> is not shown`.

#### Scenario: Bad fixed list
- **WHEN** `healing.fixed` is a string
- **THEN** `funnel` and `fixPass` are absent
- **AND** one medium `state` issue starts with `healing.fixed of the ship state is not a list`

#### Scenario: Two bad lists
- **WHEN** `healing.fixed` and `deferredFindings` are both strings
- **THEN** exactly one medium `state` issue names `healing.fixed`

#### Scenario: Bad decisions list
- **WHEN** `decisions` is a string
- **THEN** `timeline` is `[]` and `fixPass` is absent
- **AND** one medium `state` issue starts with `decisions of the ship state is not a list`

### Requirement: Harden finding funnel
The snapshot SHALL build `funnel` `{fixNow, staysDeferred, evidenceOnly, suppressed, loneDisagree}` with the harden cluster rules from `healing.fixed` and `deferredFindings`, as harden saw them before the fix pass. The first three count findings and the last two count files. It SHALL read at most 500 findings and add one `info` issue when the input holds more.

#### Scenario: Fixed in the run
- **WHEN** a `deferredFindings` entry has `fixedInRun: true`
- **THEN** the funnel counts it as a finding that was not fixed in the run

#### Scenario: Fixed record with a deferred id
- **WHEN** a `healing.fixed` record has a `deferredId`
- **THEN** the record adds no finding to the funnel

#### Scenario: Empty deferral reason
- **WHEN** a `deferredFindings` entry has an empty reason
- **THEN** the funnel counts it as a `below-threshold` finding

#### Scenario: Findings over the limit
- **WHEN** the two lists hold 501 findings
- **THEN** the funnel counts the first 500 findings
- **AND** the pipeline has one `info` issue

### Requirement: Harden fix pass
The snapshot SHALL set `fixPass` `{fixed, total}` only when a decision of step `harden` starts with `fix pass started`. `fixed` is the count of `deferredFindings` entries with `fixedInRun: true`. `total` is `fixed` plus the below-threshold entries with a `deferredId` and no `fixedInRun: true`; an empty reason counts as below-threshold.

#### Scenario: Fix pass ran
- **WHEN** a harden decision is `fix pass started: 2 finding(s)` and 2 `deferredFindings` entries have `fixedInRun: true`
- **THEN** `fixPass` is `{fixed: 2, total: 2}`

#### Scenario: No fix pass
- **WHEN** no harden decision starts with `fix pass started`
- **THEN** the `harden` object has no `fixPass` key

### Requirement: Harden timeline
The snapshot SHALL list each decision of step `harden` in stored order as a `timeline` row `{at, decision}`. The row SHALL keep `at` only when it parses as RFC 3339, else `at` SHALL be the empty string.

#### Scenario: Valid time
- **WHEN** a harden decision has `at` `2026-10-27T07:31:00Z`
- **THEN** its timeline row has `at` `2026-10-27T07:31:00Z`

#### Scenario: Bad time
- **WHEN** a harden decision has `at` `yesterday`
- **THEN** its timeline row has `at` `""`

### Requirement: Harden tile
The page SHALL show a wide tile for a step with `detail.kind` `harden`, with the edits grouped by surface and then by `targetFile`, the run rows, the funnel, the fix pass, the held rows and the timeline. The tile summary SHALL be the edit count, plus ` · <m> held back` when `held` is not empty.

#### Scenario: One edit
- **WHEN** the detail has 1 edit and an empty `held`
- **THEN** the tile summary is `1 edit`

#### Scenario: Edits and held rows
- **WHEN** the detail has 2 edits and 1 held row
- **THEN** the tile summary is `2 edits · 1 held back`

#### Scenario: No harden object
- **WHEN** the detail has kind `harden` and no `harden` key
- **THEN** the tile summary is `0 edits`

#### Scenario: Old-form edit
- **WHEN** an edit has no `rationale`
- **THEN** the edit shows `No rationale recorded.`

#### Scenario: Cut patch
- **WHEN** an edit has `patchCut: true`
- **THEN** the edit shows a patch toggle and the flag `cut at 1536 bytes`

#### Scenario: Interrupted run row
- **WHEN** a run record has `phase` `started` and `interrupted: false`
- **THEN** the run row shows no `interrupted` flag
- **AND** a run record with `interrupted: true` shows `interrupted`

#### Scenario: Fix pass text
- **WHEN** `fixPass` is `{fixed: 2, total: 2}`
- **THEN** the tile shows `2 of 2 fixed` and no failed count
- **AND** with no `fixPass` the tile shows `No fix pass.`

#### Scenario: Held rows
- **WHEN** `held` has a row with `label` `stored as a deferred item`
- **THEN** the held row shows `stored as a deferred item`
- **AND** an empty `held` shows `Nothing held back.`

#### Scenario: Malformed marker
- **WHEN** `malformed` is 2
- **THEN** the tile shows `2 harden records could not be read. The other records show below.`

### Requirement: Preplan topic summary
The snapshot SHALL give each `preplans` row `goal`, `live`, `kept`, `dropped`, `lastCheckAt`, `openQuestions`, `gaps`, `smallestCut` and `unread`, read from the whole file up to 256 KiB and checked with the topic-file format rules. A field that fails the check SHALL be named in `unread`.

#### Scenario: Valid topic file
- **WHEN** a topic file has 3 live rows (1 kept), 1 dropped row, `Smallest cut: #1.`, a check line at `2026-10-29T07:58:25Z`, 2 open questions and an empty `## Flows`
- **THEN** the row has `live` 3, `kept` 1, `dropped` 1, `smallestCut` `set`, `lastCheckAt` `2026-10-29T07:58:25Z`, `openQuestions` 2, `gaps` `["Flows"]` and `unread` `[]`

#### Scenario: File over the summary limit
- **WHEN** a topic file is 262145 bytes
- **THEN** `unread` holds `goal`, `proposals`, `lastCheck`, `openQuestions`, `gaps` and `smallestCut`
- **AND** `warnings` holds `Preplan <slug> summary not read: the file is 262145 bytes, the limit is 262144 bytes`

#### Scenario: Never checked
- **WHEN** a topic file has no `**Guardrail check:**` line in its first 4 KiB and no legacy `## Guardrail check` section
- **THEN** `lastCheckAt` is `""` and `unread` does not hold `lastCheck`

#### Scenario: Check line with a bad time
- **WHEN** the `**Guardrail check:**` line has no valid `Last check:` time
- **THEN** `unread` holds `lastCheck`

#### Scenario: File gone during the snapshot
- **WHEN** a topic file goes away after its head read
- **THEN** the snapshot has no row for it and no warning for it

#### Scenario: Broken Decisions table
- **WHEN** the `## Decisions` body breaks a table rule
- **THEN** `unread` holds `proposals` and `smallestCut`

#### Scenario: Code fence left open
- **WHEN** a code fence is open in `## Problem and benefit`, so `## Decisions` and `## Open questions` are hidden
- **THEN** `unread` holds `proposals`, `smallestCut`, `openQuestions` and `gaps`

#### Scenario: Empty lists
- **WHEN** a topic file has no gaps and no unread field
- **THEN** the row encodes `gaps` and `unread` as `[]`, never `null`

### Requirement: Activity Preplans box rows
The Preplans box SHALL show one read-only row for each `preplans` row of the repos in scope with topic, status, date, repo name, goal, proposal counts, check date, open question count, gaps and cut state. A field named in `unread` SHALL show its `<part> unreadable` label, never `0` or an empty cell. A row with an empty `lastCheckAt` and no `lastCheck` in `unread` SHALL show `not checked`.

#### Scenario: Never checked row
- **WHEN** a row has `lastCheckAt` `""` and `unread` `[]`
- **THEN** the row shows `not checked` in place of the check date

#### Scenario: Unread proposals
- **WHEN** a row has `unread` `["proposals"]`
- **THEN** the row shows `proposals unreadable` in place of the counts

#### Scenario: Full row
- **WHEN** a row has `live` 3, `kept` 1, `dropped` 1 and `unread` `[]`
- **THEN** the row shows `live 3 · kept 1 · dropped 1`

### Requirement: Page snapshot
The snapshot that `/api/snapshot` and `/api/events` send SHALL omit the step `detail` and the `issues` items of each `completed` or `failed` run, and SHALL omit the `timeline` and `commandGroups` of each session. Each step with detail SHALL keep `detailKind`. Each run SHALL carry `issueCount` when it has issues. A run without its detail SHALL carry `detailDeferred:true`.

#### Scenario: Finished run
- **WHEN** a `completed` ship run has 12 issues and a review step with detail kind `dimensions`
- **THEN** the run has `"issues":[]`, `"issueCount":12` and `"detailDeferred":true`
- **AND** the review step has `"detailKind":"dimensions"` and no `detail`

#### Scenario: Running run
- **WHEN** a `running` ship run has 2 issues
- **THEN** the run keeps its step `detail` and its 2 `issues`
- **AND** the run has `"issueCount":2`

#### Scenario: Session
- **WHEN** a session has timeline events and command groups
- **THEN** its snapshot entry has no `timeline` key and no `commandGroups` key

### Requirement: Run detail route
The server SHALL answer `GET /api/run-detail?repo=<root>&id=<runId>` with the full steps and issues of one run that the page shows, with no token and no Origin check.

| Condition | Status | Code |
|---|---|---|
| `id` empty or longer than 256 bytes | 400 | `BAD_REQUEST` |
| `repo` empty or longer than 4096 bytes | 400 | `BAD_REQUEST` |
| `repo` not shown | 404 | `REPO_NOT_FOUND` |
| read failure | 500 | `DETAIL_READ_FAILED` |

#### Scenario: Shown run
- **WHEN** the page requests `/api/run-detail?repo=%2Fr&id=ship-main-1` for a shown run
- **THEN** the response is 200 with `"found":true`, the steps with `detail`, and the issues

#### Scenario: Unknown run
- **WHEN** `id` names no shown run
- **THEN** the response is 200 with `"found":false`, `"steps":[]` and `"issues":[]`

#### Scenario: Run past the window
- **WHEN** `id` names a `completed` run whose last update is 4 d 1 h old
- **THEN** the response is 200 with `"found":false`

#### Scenario: Empty id
- **WHEN** the request has `id=`
- **THEN** the response is 400 with code `BAD_REQUEST` and message `The id field is required`

#### Scenario: Long id
- **WHEN** `id` is 257 bytes long
- **THEN** the response is 400 with message `The id field is longer than 256 bytes`

### Requirement: Session detail route
The server SHALL answer `GET /api/session-detail?repo=<root>&id=<sessionId>` with the newest 50 timeline events and all command groups of one session, with the same field checks and error codes as the run detail route.

#### Scenario: Known session
- **WHEN** the page requests the detail of a session with 8 timeline events
- **THEN** the response is 200 with `"found":true` and 8 `timeline` items

#### Scenario: Session with no command
- **WHEN** a session has prompts only
- **THEN** the response has `"commandGroups":[]`

#### Scenario: Unknown session
- **WHEN** `id` names no session
- **THEN** the response is 200 with `"found":false`, `"timeline":[]` and `"commandGroups":[]`

#### Scenario: Unreadable evidence file
- **WHEN** an evidence file of the repo cannot be read
- **THEN** the response is 500 with code `DETAIL_READ_FAILED` and a message that names the file
- **AND** the response is not `"found":false`

### Requirement: Fresh wait records
Each collect SHALL read the state files, wait records, review ledgers and preplans again. Each collect SHALL parse an evidence or history file again only when its size or modification time changed, and the item files only when a name, a size or a modification time in the directory changed.

#### Scenario: New wait record
- **WHEN** a run writes a wait record and no evidence file changes
- **THEN** the next snapshot shows the wait

#### Scenario: New evidence line
- **WHEN** a session appends one line to `cli-executions.jsonl`
- **THEN** the next snapshot counts the new command

### Requirement: Detail on open
The page SHALL load the detail of a finished run when the user opens its block or selects one of its steps, and SHALL load the detail of a session when the user opens its Session tile. The page SHALL send one request for each open part and SHALL show the step names, times and states before the load.

```mermaid
stateDiagram-v2
  [*] --> none
  none --> loading: user opens the run or the tile
  loading --> ok: 200 with found true
  loading --> missing: 200 with found false
  loading --> error: other status or network failure
  error --> none: user closes the part
  ok --> loading: updatedAt or lastSeen changed
```

#### Scenario: Load in progress
- **WHEN** the user opens a finished run and the request is not done
- **THEN** each step tile with detail shows `Loading…`

#### Scenario: Run gone
- **WHEN** the response has `"found":false`
- **THEN** the tile shows `This run is no longer on disk.`

#### Scenario: Server error
- **WHEN** the response is 500 with no `message`
- **THEN** the tile shows `The detail cannot be loaded (HTTP 500).`

#### Scenario: Issue count before the load
- **WHEN** a finished run has `"issueCount":3`
- **THEN** the run head shows `3 issues` before any request

#### Scenario: Failed run
- **WHEN** the page shows a `failed` run, which starts expanded
- **THEN** the page loads its detail with no click

### Requirement: Paused stream on a hidden page
The page SHALL close the event stream while the page is hidden, and SHALL open a new stream when the page is visible again, except after a server stop.

| State | Light text |
|---|---|
| hidden | `Paused while the page is hidden.` |
| visible, before the first snapshot | `Connecting…` |

#### Scenario: Page hidden
- **WHEN** the page becomes hidden
- **THEN** the page closes the stream and shows `Paused while the page is hidden.`

#### Scenario: Page visible again
- **WHEN** a paused page becomes visible
- **THEN** the page opens a new stream and shows `Connecting…` until the first snapshot

#### Scenario: After a server stop
- **WHEN** the user stopped the server from the page and the page becomes visible
- **THEN** the page opens no stream

#### Scenario: Page opens hidden
- **WHEN** the page loads in a hidden tab
- **THEN** the page opens no stream and shows `Paused while the page is hidden.`

### Requirement: Panel draw on change
On a `snapshot` event, the page SHALL draw only the active panel tab, and only when the data of that panel changed. A user click or a tab select SHALL always draw the active panel. The header totals, chips, tab counts and title SHALL update at each `snapshot` event. A `snapshot` event SHALL not build the Setup form again while the list of repos stays the same. It SHALL update only the pipeline notice of the Setup tab.

#### Scenario: Unchanged panel
- **WHEN** a `snapshot` event changes only the `history` of a repo and the Pipelines tab is active
- **THEN** the page does not draw the Pipelines panel again

#### Scenario: Tab select
- **WHEN** a new History row arrived while the Pipelines tab was active and the user selects History
- **THEN** the History panel shows the new row

#### Scenario: Typed value stays
- **WHEN** the user typed a value in the Setup form and a `snapshot` event arrives
- **THEN** the typed value and the focus stay

### Requirement: Server CPU priority
On macOS and Linux, the dashboard server SHALL set the nice value 10 on its process group at start when it leads that group. A failure SHALL write one line `sdlc dashboard: lower priority: <error>` and SHALL not stop the start.

#### Scenario: Detached start
- **WHEN** `/sdlc:dashboard` starts the server
- **THEN** `ps -o ni= -p <pid>` shows 10

#### Scenario: Not a group leader
- **WHEN** the serve process does not lead its process group
- **THEN** its nice value stays the same

#### Scenario: Priority call fails
- **WHEN** the priority call returns an error
- **THEN** the server writes `sdlc dashboard: lower priority: <error>` and starts

### Requirement: Instruction rows on the page
The page SHALL show one row for each instruction under its step tile, and an end group after the last tile. Each row SHALL show a status lamp, the label, the text cut to 60 characters, and the outcome, as text only.

#### Scenario: Markup in text
- **WHEN** the text is `<img src=x onerror=alert(1)>`
- **THEN** the page shows the text as is and runs no script

#### Scenario: Long text
- **WHEN** the text has 61 characters
- **THEN** the row shows 60 characters plus `…` and the full text is in the `title` attribute

### Requirement: Setup tab
The page SHALL have a Setup tab that shows one form for the config of one selected repo. The form SHALL be built from the field list of `GET /api/setup-fields`, with one card for each form section, 2 guardrail section cards, an index of the sections, a filter, the views All, Changed and Not set, the FILE chips, and a save bar. The tab SHALL have its own repo bar that selects exactly one repo. The tab count SHALL be the number of unsaved changes of the selected repo.

Form states of the selected repo:

```mermaid
stateDiagram-v2
  [*] --> loading: repo selected
  loading --> ready: state ready
  loading --> noConfig: state no-config
  loading --> legacy: state legacy-config
  loading --> error: failed answer
  ready --> loading: save answered
  noConfig --> loading: Create config answered 200
```

#### Scenario: Repo with a config
- **WHEN** the user opens the Setup tab and the selected repo has `.sdlc-v2/config.toml`
- **THEN** the tab shows 11 form section cards, the `plan-guardrails` and `execution-guardrails` cards, 2 instruction cards, and 7 read-only cards for the other delegated sections
- **AND** the 11 form section cards hold 49 fields in all
- **AND** the `pr-release` card shows the choices `ask` and `off` for `releaseIntent`

#### Scenario: Effect of each option
- **WHEN** a field has a list of options
- **THEN** the field shows one row for each option with its effect on the plugin

#### Scenario: Hidden step fields
- **WHEN** a pipeline step is off in the `ship.steps` field of the form
- **THEN** the fields of that step are hidden
- **AND** the section shows how many fields are hidden and for which steps

#### Scenario: Save to switch
- **WHEN** a local section has the Save to switch on `All my projects` and the user changes one field
- **THEN** the save writes only that field to the user file

#### Scenario: Review before a save
- **WHEN** the user selects `Review and save`
- **THEN** a dialog lists each change as the old value and the new value, grouped by file
- **AND** the dialog lists each guardrail change as NEW, CHANGED or REMOVED

#### Scenario: Saved note
- **WHEN** the server answers a save of 2 changes with `ok` true
- **THEN** the save bar note reads `Saved 2 changes.`
- **AND** the form loads the state of the repo again

#### Scenario: Refused value
- **WHEN** the server answers `400 SETUP_INVALID` with one field
- **THEN** the field shows the message of the server
- **AND** the save bar note reads `Not saved. The config check refused 1 field. No file changed.`

#### Scenario: Body too large
- **WHEN** the server answers a save with `413 BODY_TOO_LARGE`
- **THEN** the save bar note reads `Not saved. The save is larger than the server accepts. Save fewer fields or guardrails at one time.`

#### Scenario: Pipeline runs
- **WHEN** a pipeline of the selected repo has the status `running`
- **THEN** the notice `PIPELINE RUNS` shows above the form and in the review dialog
- **AND** the save stays possible

#### Scenario: Repo with no config
- **WHEN** the selected repo has the state `no-config`
- **THEN** the tab shows the Create config button and the command `/sdlc:setup`

#### Scenario: Old JSON config
- **WHEN** the selected repo has the state `legacy-config`
- **THEN** the tab shows the command `/sdlc:setup --migrate` and no Create config button

#### Scenario: Warning of a save
- **WHEN** the server answers a save with one text in `warnings`
- **THEN** the save bar note shows what was saved and then that text

### Requirement: Setup fields route
The server SHALL serve `GET /api/setup-fields` with no Origin check and no token. It SHALL answer 200 `{"sections":[...]}` with the 20 setup sections in the order of the field list. Each form field SHALL hold `details`, and each choice field SHALL hold `effects`, a list of `{option, text, before, after}`.

#### Scenario: Effects of a choice field
- **WHEN** a GET request reaches `/api/setup-fields`
- **THEN** the `bump` field of the `ship` section has one `effects` entry for each option

#### Scenario: Effects of the release intent field
- **WHEN** a GET request reaches `/api/setup-fields`
- **THEN** the `releaseIntent` field of the `pr-release` section has one `effects` entry for `ask` and one for `off`

### Requirement: Setup state route
The server SHALL serve `GET /api/setup-state?repo=<root>` with no Origin check and no token. It SHALL answer 200 `{root, state, configError, files, values, delegated, layers, guardrails, instructions}`. `state` SHALL be `ready`, `no-config`, or `legacy-config`. Each value SHALL name its source: `config`, `project`, or `user`. `layers` SHALL map `<section id>.<field>` to the value in each file. `guardrails` SHALL map `plan.guardrails` and `execute.guardrails` to lists of `{id, severity, description}` sorted by id. A repo that the page does not show SHALL get `404 REPO_NOT_FOUND`.

#### Scenario: Value source
- **WHEN** both `.sdlc-v2/local.toml` and the user file hold `ship.bump`
- **THEN** the value of `ship.bump` has the source `project`

#### Scenario: Value of each file
- **WHEN** `.sdlc-v2/local.toml` holds `ship.bump = "minor"` and the user file holds `ship.bump = "patch"`
- **THEN** `layers["ship.bump"]` is `{"project": "minor", "user": "patch"}`

#### Scenario: Guardrail lists
- **WHEN** `config.toml` has `[plan.guardrails.dry]` with `severity = "warning"` and no `execute.guardrails`
- **THEN** `guardrails["plan.guardrails"]` has one entry with `id` `dry` and `severity` `warning`
- **AND** `guardrails["execute.guardrails"]` is `[]`

#### Scenario: Guardrail with no severity
- **WHEN** a guardrail table has no `severity` key and no `description` key
- **THEN** its entry has `severity` `error` and `description` `""`

#### Scenario: Config problem
- **WHEN** the config check of the whole config fails
- **THEN** the state stays `ready`
- **AND** `configError` holds the error text

### Requirement: Setup save route
The server SHALL serve `POST /api/setup-save` `{repo, changes, targets, guardrails, instructions}` behind the Origin and token checks, with a body of at most 1 MiB. Each change SHALL be `{section, field, op, value}` with `op` `set` or `reset`. Each guardrail change SHALL be `{id, op, severity, description}` with `op` `add`, `change` or `remove`. The server SHALL check every change before any write, keep every other key, and write through the setup write code. A refused change SHALL write no file.

#### Scenario: Version save creates missing CI files
- **WHEN** a save writes the `version` section with releases on
- **THEN** each missing CI script file is created
- **AND** an existing CI script file does not change
- **AND** `ciFiles` lists the created files

#### Scenario: Refused value writes nothing
- **WHEN** a save sets `ship.verifyPipelineMaxIterations` to `0`
- **THEN** the answer is `400 SETUP_INVALID` with a `fields` list
- **AND** no file changes

#### Scenario: Comments stay
- **WHEN** a save changes one key of a file that holds comment lines
- **THEN** every comment line and the key order stay

#### Scenario: Too many changes
- **WHEN** a save holds more than 64 changes
- **THEN** the answer is `400 BAD_REQUEST` and no file changes

#### Scenario: Wrong repo state
- **WHEN** a save names a repo with the state `no-config`
- **THEN** the answer is `409 SETUP_NOT_READY`

#### Scenario: Guardrail changes
- **WHEN** a save adds `new-rule`, changes `dry` to `warning` and removes `old-rule` in `plan-guardrails`
- **THEN** `config.toml` has `[plan.guardrails.new-rule]`, `dry` has `severity = "warning"`, and `[plan.guardrails.old-rule]` is gone
- **AND** every comment line outside the removed table stays

#### Scenario: Lower severity accepted
- **WHEN** a save changes a guardrail from `error` to `warning`
- **THEN** the save writes the change

#### Scenario: Stale guardrail change
- **WHEN** a save removes a guardrail id that `config.toml` no longer holds
- **THEN** the answer is `400 SETUP_INVALID` with a field entry for the id
- **AND** no file changes

#### Scenario: Guardrail request rules
- **WHEN** a save has an empty `changes` list, an empty `guardrails` field and no `instructions`
- **THEN** the answer is `400 BAD_REQUEST` with the message `changes, guardrails and instructions are empty`

#### Scenario: Array form refused
- **WHEN** `config.toml` holds `[[plan.guardrails]]` and a save changes `plan-guardrails`
- **THEN** the answer is `400 BAD_REQUEST`
- **AND** the suggestion is `Change the list in config.toml to [plan.guardrails.<id>] tables manually, then reload the page.`

#### Scenario: Mixed save with one refused side
- **WHEN** a save has a valid field change and a guardrail change that breaks a rule
- **THEN** the answer is `400 SETUP_INVALID`
- **AND** no file changes

#### Scenario: Body limit
- **WHEN** a `POST /api/setup-save` body has 1 MiB plus 1 byte
- **THEN** the answer is `413 BODY_TOO_LARGE`
- **AND** a `POST /api/setup-create` body over 8 KiB still gets `413 BODY_TOO_LARGE`

#### Scenario: Version save with releases off
- **WHEN** a save sets `tag.enabled` and `versionFile.enabled` of the `version` section to `false`
- **THEN** the answer has `ok` `true` and an empty `ciFiles`
- **AND** the state route then reports no `configError`

### Requirement: Setup create route
The server SHALL serve `POST /api/setup-create` `{repo}` behind the Origin and token checks. For a repo with the state `no-config`, it SHALL create `.sdlc-v2/config.toml` and `.sdlc-v2/local.toml` from the templates, each one only when it is absent, and answer 200 `{ok, created, changed, errors}`. Any other state SHALL get `409 SETUP_NOT_READY` with no change.

#### Scenario: First config
- **WHEN** a create names a repo with no `.sdlc-v2` folder
- **THEN** `.sdlc-v2/config.toml` exists
- **AND** the next state answer has the state `ready`

#### Scenario: Old backup kept
- **WHEN** a create names a repo with `.sdlc-v2/local.json` and `.sdlc-v2/local.json.bak`
- **THEN** both files stay as they are

### Requirement: Review queue keeps one row per finding
When the review queue has rows, it SHALL add one `open` row for each review finding whose `file:line` has no row. When it adds 1 or more rows, `unrouted` SHALL be 0 and `reason` SHALL be `""`.

#### Scenario: First fix row
- **WHEN** review found 5 findings at 5 different lines and 1 `queued` fix row exists for one of them
- **THEN** the queue has 1 `queued` row and 4 `open` rows

#### Scenario: Finding with no line
- **WHEN** a finding has no `file` or no `line`
- **THEN** the queue adds no row for it

### Requirement: Thread filter
The dashboard page SHALL show only the pipelines of one T3 thread when the address has `?thread=<id>`.

#### Scenario: Filter by thread
- **WHEN** the address is `#pipelines?thread=t-1`
- **THEN** the Pipelines tab shows only pipelines with `t3ThreadId` `t-1`

#### Scenario: Thread chip
- **WHEN** a pipeline has `t3ThreadId`
- **THEN** its block shows a chip with the first 8 characters and the full id as the title

### Requirement: Pending run hash
A run hash whose block is not drawn yet SHALL stay pending until the run shows in a snapshot.

#### Scenario: Run panel opens before the run is listed
- **WHEN** the address is `#<runId>?thread=t-1` and the snapshot has no block for `runId`
- **THEN** the page keeps the hash
- **AND** it scrolls to the block once, after the snapshot that holds the run

#### Scenario: User leaves the pending hash
- **WHEN** the user picks a tab while a hash is pending
- **THEN** the page clears the pending hash

### Requirement: Page fits a narrow panel
The dashboard page SHALL show its header and History with no horizontal overflow at 600 px.

#### Scenario: Header at 600 px
- **WHEN** the page is 600 px wide
- **THEN** every header control is visible
- **AND** the tab bar wraps with no horizontal scroll

### Requirement: Vertical layout
At 640 px or less, the dashboard page SHALL stack fixed-column rows in one column and SHALL show History rows as cards.

#### Scenario: Page at 400 px
- **WHEN** the page is 400 px wide
- **THEN** no visible element of the active tab ends right of the window
- **AND** each History cell is on its own line after its label

#### Scenario: Page at 641 px
- **WHEN** the page is 641 px wide or more
- **THEN** the layout is the same as before the change

### Requirement: Setup file filter
The Setup tab SHALL show FILE chips with a value count: `Any file`, `config.toml`, `local.toml`, `~/.sdlc/local.toml`, `Default`, and `Other files` for the sections that the assistant handles. A file chip SHALL show only the fields and instruction lists that its file sets. A key with no list counts in `Default`. The counts of `config.toml`, `local.toml`, `~/.sdlc/local.toml` and `Default` SHALL add up to the `Any file` count. The FILE label and its chips SHALL wrap as one unit.

#### Scenario: Pick a file
- **WHEN** the user picks the `local.toml` chip
- **THEN** the form shows only the fields that `.sdlc-v2/local.toml` sets

#### Scenario: Counts add up
- **WHEN** the form shows the FILE chips
- **THEN** the counts of `config.toml`, `local.toml`, `~/.sdlc/local.toml` and `Default` add up to the count of `Any file`

#### Scenario: Instruction list of a file
- **WHEN** only `.sdlc-v2/config.toml` holds a `pr` instruction list and the user picks the `config.toml` chip
- **THEN** the form shows the `/pr` row

### Requirement: Setup override lines
Each field card SHALL list the value of each file that another file overrides, with the file name, the value struck through and the name of the file that overrides it. A `ship.steps` value SHALL show the table of each file with the label `merged with <file>`, not struck through. The `local.toml` and `~/.sdlc/local.toml` chips SHALL count the overridden values of their file.

#### Scenario: User value overridden
- **WHEN** `.sdlc-v2/local.toml` and the user file both set `ship.bump`
- **THEN** the `ship.bump` card shows the user value struck through, with `overridden by local.toml`

#### Scenario: Merged flag set
- **WHEN** both files set `ship.steps`
- **THEN** the card shows each table with `merged with <file>` and no strike-through

### Requirement: Setup guardrail lists
The Setup tab SHALL show the plan and execute guardrails as 2 lists that start closed. Each row SHALL show a severity badge, the id and 2 lines of the description. The user SHALL add, edit and remove guardrails in the form. An id SHALL be kebab-case and unique in its list, and a description SHALL have 1 to 1024 bytes. A row error SHALL block the save. Each list SHALL show the panels `IN THIS FORM` and `WITH THE ASSISTANT` with the command `/sdlc:setup --only <section>`.

#### Scenario: List opens
- **WHEN** the user selects the guardrail section in the section index
- **THEN** the page scrolls to the section
- **AND** the list stays closed

#### Scenario: Bad id
- **WHEN** the user types the id `Bad Id`
- **THEN** the row shows an error
- **AND** the save stays blocked

#### Scenario: Server error on a row
- **WHEN** the server refuses a guardrail change of the id `dry`
- **THEN** the `dry` row shows the server message after the form draws again

#### Scenario: Undo changes
- **WHEN** the user selects `Undo changes` on a changed row
- **THEN** the row has its loaded values again
- **AND** the editor closes

### Requirement: Setup section index follows page order
The highlight of the Setup section index SHALL follow the order of the sections on the page.

#### Scenario: Scroll past a section
- **WHEN** the user scrolls the form from the `ship` card to the next card on the page
- **THEN** the index highlights the next card of the page, not the next section of the field list

### Requirement: Release intent card of the Setup tab
The Setup tab SHALL show the form section `pr-release` as its own card with one choice field `releaseIntent`: `ask` (default) or `off`. A save of the field SHALL write `[pr] releaseIntent` in `.sdlc-v2/config.toml` and keep every other `[pr]` key, the `[pr.labels]` table and the comment lines. A reset SHALL remove the key.

#### Scenario: Set off
- **WHEN** `[pr]` holds `titlePattern = "^(feat|fix): .+"` and `[pr.labels]` holds `mode = "off"`
- **AND** a `POST /api/setup-save` holds the change `{"section":"pr-release","field":"releaseIntent","op":"set","value":"off"}`
- **THEN** `[pr]` holds `titlePattern` and `releaseIntent = "off"`
- **AND** `[pr.labels]` and every comment line stay

#### Scenario: Reset
- **WHEN** `[pr]` holds `titlePattern` and `releaseIntent = "off"`
- **AND** a save holds `{"section":"pr-release","field":"releaseIntent","op":"reset"}`
- **THEN** `[pr]` holds `titlePattern` only
- **AND** the state route reports `ask`, the default

#### Scenario: Reset with no key
- **WHEN** `[pr]` holds `titlePattern` and no `releaseIntent`
- **AND** a save resets `pr-release` `releaseIntent`
- **THEN** the file does not change
- **AND** the state route reports `ask`, the default

#### Scenario: Set with no pr table
- **WHEN** the config has no `[pr]` table
- **AND** a save sets `pr-release` `releaseIntent` to `off`
- **THEN** the config has a `[pr]` table with only `releaseIntent = "off"`
- **AND** the state route reports `off`

#### Scenario: Refused value
- **WHEN** a save sets `pr-release` `releaseIntent` to `huge`
- **THEN** the answer is `400 SETUP_INVALID` with one `fields` entry for section `pr-release`, field `releaseIntent` and path `pr.releaseIntent`
- **AND** no file changes

### Requirement: pr card count skips release intent
The read-only card of the delegated `pr` section SHALL count the keys of `[pr]` other than `labels` and `releaseIntent`. The `pr-release` card shows `releaseIntent`.

#### Scenario: Title pattern and release intent set
- **WHEN** `[pr]` holds `titlePattern` and `releaseIntent = "off"`
- **THEN** the `pr` card counts 1 rule

### Requirement: Item read route
`GET /api/item?repo=<root>&id=<item id>` SHALL return the header fields, the full text and the `version` of one item file, and SHALL need no token. The `version` SHALL be a hash of the file bytes.

| Condition | Status | Code |
|---|---|---|
| Good item | 200 | — |
| Bad id, file over 64 KiB, bad header, symlink or directory | 400 | `ITEM_INVALID` |
| The item has no file | 404 | `ITEM_GONE` |
| The file cannot be read | 500 | `ITEM_WRITE_FAILED` |

#### Scenario: Item read
- **WHEN** a request names an open deferred item
- **THEN** the response has its `kind`, `key`, `priority`, full `body` and `version`

#### Scenario: Item closed
- **WHEN** the item has no file
- **THEN** the response is 404 with code `ITEM_GONE`

### Requirement: Item save route
`POST /api/item-save` `{repo, id, version, body, priority?}` SHALL replace the text, and for a deferred item the priority, of one item file. It SHALL change no other header field, SHALL mask private data before the write, and SHALL make no commit.

```mermaid
sequenceDiagram
  participant U as user
  participant P as page
  participant S as dashboard server
  participant F as item file
  U->>P: edit the text, then Save
  P->>S: POST /api/item-save with the version of the read
  S->>F: read the current version
  alt version is equal
    S->>F: write the masked text
    S-->>P: 200 with the new version and the stored text
  else version differs
    S-->>P: 409 ITEM_CHANGED
    P->>S: GET /api/item
    S-->>P: new text and version
    P-->>U: new text, and the text of the user to copy
  end
```

- An absent `priority` keeps the stored value.
- `message` says that the edit is not committed. It also says when the mask changed the text.

#### Scenario: Edit saved
- **WHEN** a save has the current `version`, a new `body` and `priority` `high`
- **THEN** the response is 200 with `saved: true` and a new `version`
- **AND** the file keeps its name, `key` and `created`

#### Scenario: Stale edit
- **WHEN** the file changed after the page read it
- **THEN** the response is 409 with code `ITEM_CHANGED`
- **AND** the bytes of the file do not change

#### Scenario: Private data in the edit
- **WHEN** the new `body` holds an email address
- **THEN** the file and the `body` of the response hold `[email:REDACTED]`

#### Scenario: Refused saves
- **WHEN** a save request matches a condition of this table
- **THEN** the route answers with the status and the code of the row
- **AND** the file keeps its bytes

| Condition | Status | Code |
|---|---|---|
| Absent or empty `body`, over 32 KiB after the mask, absent `version`, unknown priority, `priority` for a `learning` item | 400 | `ITEM_INVALID` |
| The item has no file | 404 | `ITEM_GONE` |
| `version` differs from the file | 409 | `ITEM_CHANGED` |
| Request over 256 KiB | 413 | `BODY_TOO_LARGE` |
| The write fails | 500 | `ITEM_WRITE_FAILED` |

### Requirement: Item edit in the detail viewer
The detail viewer SHALL let the user edit the text of an item, and the priority of a deferred item, with `Save` and `Cancel`. It SHALL save only after a click on `Save`.

```mermaid
stateDiagram-v2
  [*] --> loading: click on a row
  loading --> clean: text read
  loading --> gone: 404
  clean --> dirty: user changes text or priority
  dirty --> saving: Save
  saving --> clean: 200
  saving --> dirty: 400 or 500 with the error text
  saving --> conflict: 409
  saving --> gone: 404
  conflict --> dirty: user types
  dirty --> clean: Cancel
```

- A new snapshot SHALL NOT change the text in the field or the position of the cursor.
- The viewer lists each repeat of the group. A click opens that repeat.
- Item text goes into the page as plain text, never as HTML.

#### Scenario: Conflict
- **WHEN** a save answers 409
- **THEN** the viewer shows the new text of the file
- **AND** the text of the user stays visible to copy

#### Scenario: Close with an unsaved edit
- **WHEN** the user presses Esc with an unsaved edit
- **THEN** the viewer shows one warning and stays open
- **AND** a second Esc closes it

#### Scenario: Failure log entry
- **WHEN** the user opens a failure log entry
- **THEN** the viewer shows no priority menu

### Requirement: Item selection and bulk delete
The boxes `Open deferred` and `Learnings` SHALL each have a select box for each row, `select all shown`, `N selected` and `Delete selected`. A change of a filter or of the repo scope SHALL clear the selection.

- `select all shown` selects only the rows that the filter shows.
- The page sends one delete request for each repo, each with at most 500 ids, and stops at the first request that fails.
- An item that a new snapshot no longer holds leaves the selection.

#### Scenario: Select all with a filter
- **WHEN** the priority filter `high` shows 4 of 20 items and the user clicks `select all shown`
- **THEN** the page shows `4 selected`

#### Scenario: Filter change
- **WHEN** 4 items are selected and the user clicks another filter chip
- **THEN** no item is selected

#### Scenario: Two repos
- **WHEN** the selection holds items of two repos and the first request fails
- **THEN** the page sends no second request
- **AND** it shows the error

#### Scenario: Text of the delete dialog
- **WHEN** the user clicks `Delete selected`
- **THEN** the dialog shows the text for the selection

| Selection | Dialog text |
|---|---|
| 1 item in git | `Delete 1 item?` |
| 1 item not in git | `Delete 1 item? It is not in git yet, so you cannot restore it.` |
| 64 items, 5 not in git | `Delete 64 items? 5 are not in git yet, so you cannot restore them.` |

#### Scenario: Failed items of a delete
- **WHEN** the answer of a delete request has entries in `failed`
- **THEN** the page shows the error text of each entry

### Requirement: Deferred severity filter
The Activity tab SHALL show a second row of chips for the severity of the deferred items: all, high, medium, low, info, none. With a priority chip and a severity chip set, the list and the counts SHALL hold only items that match both.

- Severity `critical` counts under `high`. An absent or unknown severity counts under `none`.

#### Scenario: Both filters
- **WHEN** the user clicks the priority chip `high` and the severity chip `low`
- **THEN** only items with priority `high` and severity `low` show

### Requirement: Release status of the version card
The `version` card SHALL show one status line for the release state of the form values, and one button that changes that state. The line SHALL change on each switch click, before a save.

The states of the card:

```mermaid
stateDiagram-v2
  [*] --> notset: no version value
  notset --> off: Turn releases off
  on --> off: Turn releases off
  off --> on: Turn releases on
  invalid --> off: Turn releases off
  invalid --> on: a release path set to yes
  on --> invalid: last path set to no, changelog on
```

#### Scenario: Text of each state
- **WHEN** the form values are in one state of this table
- **THEN** the card shows the status text and the button of the row

| State | Status text | Button |
|---|---|---|
| on | `Releases are on: <the switches that are on>.` | `Turn releases off` |
| off | `The repo makes no releases. /pr and /ship ask no release question, and PRs get no release label.` | `Turn releases on` |
| notset | `No release setting is saved. /pr asks for a release level on each PR.` | `Turn releases off` |
| invalid | `This combination is not valid. Turn on the git tag or the version file, or turn releases off.` | `Turn releases off` |

#### Scenario: Turn releases off
- **WHEN** the user clicks `Turn releases off`
- **THEN** the form values of `tag.enabled`, `versionFile.enabled` and `changelog.enabled` are `false`
- **AND** no file changes before a save

#### Scenario: Turn releases on
- **WHEN** the user clicks `Turn releases on`
- **THEN** the form value of `tag.enabled` is `true`
- **AND** the form value of `versionFile.enabled` stays `false`

#### Scenario: Save with releases off
- **WHEN** the user saves the form with releases off
- **THEN** the review dialog shows `After this save, the repo makes no releases.`
- **AND** the page shows no `CONFIG PROBLEM` after the save

#### Scenario: Keyboard and screen reader
- **WHEN** the status changes
- **THEN** the status line has `role="status"`
- **AND** the button works from the keyboard

### Requirement: Release intent note with releases off
The `pr-release` card SHALL show a note with a link to the `version` card when the form values turn releases off and the intent is `ask` or not set.

| Intent in the form | Note |
|---|---|
| not set | `Releases are off in the version card, so this counts as "off".` |
| `ask` | `Releases are off in the version card. /pr still asks for a release level, but CI makes no release.` |

#### Scenario: Intent not set
- **WHEN** releases are off in the form and `releaseIntent` is not set
- **THEN** the card shows `Releases are off in the version card, so this counts as "off".`

#### Scenario: Releases on
- **WHEN** releases are on in the form
- **THEN** the card shows no note

### Requirement: Setup instruction lists
`GET /api/setup-state` SHALL return `instructions` with the 13 keys of the `[instructions]` section, the lists of each file, and one error text for each file that has an error.

- The `hash` changes when a text, a setting or the order changes.
- An error text has at most 500 characters, and each secret-shaped part of it is masked. When the text is cut, the fix at its end stays.

#### Scenario: Content of the answer
- **WHEN** the page reads the state of a repo with a config
- **THEN** `instructions` has the fields of this table

| Field | Content |
|---|---|
| `keys` | `{key, label, group, when}` for each key, with `group` `skill` or `ship-step` |
| `files` | `team`, `project` and `user`, each with a map from a key to `{hash, entries}`; an absent key has no entry |
| `entries` | `{text, normalQuestions, criticalQuestions, onQuestionNotAllowed}` in file order |
| `errors` | map from a file to its error text; a file with an error has no lists |

#### Scenario: Lists of two files
- **WHEN** `.sdlc-v2/config.toml` and the user file each hold a `pr` list
- **THEN** `files.team.pr` and `files.user.pr` each hold the list of that file

#### Scenario: Empty project list
- **WHEN** `.sdlc-v2/local.toml` holds `pr = []` under `[instructions]`
- **THEN** `files.project.pr.entries` is `[]`

#### Scenario: Bad entry in one file
- **WHEN** the user file holds a `pr` entry with a blank text
- **THEN** `errors.user` is `instructions.pr[1].text: the text is blank. set a non-blank string or a non-empty array of strings.`
- **AND** `files.user` is `{}`
- **AND** `files.team` still holds its lists

#### Scenario: No user config path
- **WHEN** the machine has no user config path
- **THEN** `errors.user` is `No user config path on this machine.`

### Requirement: Setup instruction save
A save SHALL accept at most 39 instruction changes `{file, key, op, hash, entries}`, with `file` `team`, `project` or `user` and `op` `set` or `remove`. The server SHALL check each change before any write with the same rules that a skill run uses. It SHALL replace only the named list and keep every other list, section and comment. A user-file save SHALL NOT remove the project list of the same key.

#### Scenario: Answer for each input
- **WHEN** a save holds one input of this table
- **THEN** the answer is the one of the row

| Input | Answer |
|---|---|
| unknown file, key or op; the same file and key two times; more than 39 changes | `400 BAD_REQUEST` |
| `set` with no `entries`, or `remove` with `entries` | `400 BAD_REQUEST` |
| `hash` differs from the list on disk | `400 SETUP_INVALID` with `The list changed on disk. Reload the page.` |
| a blank text, a text over 4000 characters, more than 50 entries | `400 SETUP_INVALID` with the text of the check |
| `set` with `[]` for `team` or `user` | `400 SETUP_INVALID` with `Only the project file can hold an empty list. To delete this list, use remove.` |
| `set` with `[]` for `project` | writes an empty list |

#### Scenario: Change one list
- **WHEN** `config.toml` holds `[[instructions.pr]]` and `[[instructions.ship]]`, and a save sets the team list of `pr`
- **THEN** the `pr` list holds the sent entries
- **AND** the `ship` tables stay byte for byte

#### Scenario: Hand edit after the page read
- **WHEN** a person changes the project list of `pr` on disk after the page read it, and the user saves that list
- **THEN** the answer is `400 SETUP_INVALID` with the field `project/pr`
- **AND** no file changes

#### Scenario: Hide the user list
- **WHEN** a save sets the project list of `pr` to `[]`
- **THEN** `.sdlc-v2/local.toml` holds `pr = []` under `[instructions]`
- **AND** a run in this repo does not use the user list of `pr`

#### Scenario: One file fails at the write
- **WHEN** a save changes the user list and the team list, and the write of the team file fails
- **THEN** the answer has `ok` `false` and `failed` names `team/pr`
- **AND** `written` names `user/pr`

### Requirement: Instruction editor of the Setup tab
The Setup tab SHALL show two instruction cards, one for skills and one for ship steps, with one row for each of the 13 keys and a link row to the plan instructions field. An open row SHALL show the team, project and user lists and their order of work. The user SHALL be able to add, change, move and remove an entry in each file and to undo each list change before a save.

#### Scenario: Change for each action
- **WHEN** the user does one action of this table and saves
- **THEN** the save holds the change of the row

| Action | Change in the save |
|---|---|
| add, change, move, or remove an entry with others left | `set` with all entries |
| remove the last entry | `remove` |
| `Hide my user list here` | `set` with `[]` in the project file |
| `Show my user list here` | `remove` in the project file |

#### Scenario: Add a project entry
- **WHEN** the user adds one entry to the project list of `/pr` and saves
- **THEN** `.sdlc-v2/local.toml` holds one `[[instructions.pr]]` table

#### Scenario: Order of work
- **WHEN** the team list and the user list of a key each hold one entry and the project file has no list
- **THEN** the row shows the team entry first and the user entry second

#### Scenario: Hidden user list
- **WHEN** the project list of a key is empty but set
- **THEN** the row shows the user entries as hidden

#### Scenario: Text with markup
- **WHEN** an instruction text holds `<b>`
- **THEN** the page shows the characters `<b>`

#### Scenario: Refused list
- **WHEN** the server answers `400 SETUP_INVALID` with the field `project/pr`
- **THEN** the `/pr` row opens and shows the message at the project list
- **AND** the edits stay in the form

#### Scenario: File with an error
- **WHEN** `instructions.errors` names the user file
- **THEN** each row shows that error in place of the user list
- **AND** the user list has no edit control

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
