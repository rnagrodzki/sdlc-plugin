# tool-dashboard Specification

## Purpose
The `dashboard` MCP tool starts, checks, and stops the local dashboard server so that skills and sessions share one server on this computer.

## Requirements

### Requirement: Actions and inputs
The tool SHALL select its operation from `action`, one of `ensure`, `status`, `stop`, and SHALL read `open` and `tab` only for `ensure`.

| Input | Encoding | Example |
|---|---|---|
| `action` | plain text, `ensure`, `status`, or `stop` | `ensure` |
| `open` | JSON bool, `ensure` only | `true` |
| `tab` | plain text, `ensure` only, one of `pipelines`, `activity`, `history`, `preplans`, `research`, `stats`, `setup` | `setup` |

#### Scenario: Unknown action
- **WHEN** the call passes `action:"restart"`
- **THEN** the result is a `DomainError` that lists `ensure`, `status`, `stop`
- **AND** the error has a Suggestion

#### Scenario: Unknown tab
- **WHEN** the call passes `action:"ensure"` and `tab:"bogus"`
- **THEN** the result is a `DomainError` that lists `pipelines, activity, history, preplans, research, stats, setup`
- **AND** the error has a Suggestion
- **AND** no server starts

#### Scenario: Tab with status or stop
- **WHEN** the call passes `action:"status"` or `action:"stop"` with a `tab` that is not empty
- **THEN** the result is a `DomainError` with the message `dashboard: tab is for action ensure only, got action "<action>"`
- **AND** no server starts or stops

#### Scenario: Open the Stats tab
- **WHEN** the call passes `action:"ensure"`, `open:true` and `tab:"stats"`
- **THEN** the tool opens `http://127.0.0.1:<port>#stats`

### Requirement: Ensure
The `ensure` action SHALL register the main worktree root of the repo, SHALL use the `port` of the `[dashboard]` settings, SHALL reuse an active server of the same version and port, SHALL replace a server of another version or port, and SHALL wait up to 3 s for the health answer of a new server.

```mermaid
sequenceDiagram
  participant S as skill
  participant T as dashboard tool
  participant F as filesystem
  participant D as dashboard server
  S->>T: ensure
  T->>F: read dashboard settings
  T->>F: write root file of the main worktree
  T->>F: read server.json
  T->>D: GET /api/health
  alt same version and port
    D-->>T: health body
  else no answer, other version, or other port
    T->>D: start sdlc dashboard serve on the configured port
    T->>D: GET /api/health every 100 ms, up to 3 s
  end
  T-->>S: Markdown with URL
```

#### Scenario: Server already active
- **WHEN** the health answer has the same version and port
- **THEN** the result has `started:false`, `running:true`, and the URL

#### Scenario: Call from a linked worktree
- **WHEN** `ensure` runs in a linked worktree of the repo at `/r`
- **THEN** the registered root is `/r`

#### Scenario: Configured port
- **WHEN** `[dashboard]` has `port = 7400`
- **AND** no server is active
- **THEN** the new server listens on port 7400
- **AND** the result URL is `http://127.0.0.1:7400`

#### Scenario: Port change
- **WHEN** a server is active on port 7385
- **AND** `[dashboard]` has `port = 7400`
- **THEN** the tool stops the server on port 7385 and starts a server on port 7400

#### Scenario: Version change
- **WHEN** the active server reports another version
- **THEN** the tool stops it and starts a new server
- **AND** the result has `started:true`

#### Scenario: Settings error
- **WHEN** `[dashboard]` has `port = 80`
- **THEN** the result is a `DomainError` with the settings error text
- **AND** no server starts

#### Scenario: Open the browser
- **WHEN** the call passes `action:"ensure"` and `open:true`
- **THEN** the tool opens the URL with `open` on macOS or `xdg-open` on Linux

#### Scenario: Open a tab
- **WHEN** the call passes `action:"ensure"`, `open:true` and `tab:"setup"`
- **THEN** the tool opens `http://127.0.0.1:<port>#setup`
- **AND** the result URL stays `http://127.0.0.1:<port>`

#### Scenario: Name a tab without open
- **WHEN** the call passes `action:"ensure"` and `tab:"setup"` with no `open`
- **THEN** the tool opens no browser
- **AND** `next` names `<url>#setup`

### Requirement: Port conflict error
The `ensure` action SHALL return a `DomainError` with the suggestion of this table when the port answers, but not with an sdlc health body.

| Condition | Suggestion text |
|---|---|
| The port answers, but not with an sdlc health body | Port P is in use by another program. Set `port` in `[dashboard]` of `~/.sdlc/local.toml`, then run `/sdlc:dashboard` again. |

#### Scenario: Port held by another program
- **WHEN** port 7385 answers with a body that is not an sdlc health body
- **THEN** the error suggestion names `port` in `[dashboard]` of `~/.sdlc/local.toml`

### Requirement: Start failure errors
The `ensure` action SHALL return a `DomainError` or `InfraError` with the suggestion of this table when the server cannot start.

| Condition | Suggestion text |
|---|---|
| The process start fails | Read `~/.sdlc-cache/dashboard/server.log`, then try again. |
| No health answer after 3 s | Read `server.log` for the port error, then try again. |
| The OS is not macOS or Linux | The dashboard runs only on macOS and Linux. |

#### Scenario: Start timeout
- **WHEN** the new server gives no health answer within 3 s
- **THEN** the error suggestion names `server.log`

#### Scenario: Unsupported OS
- **WHEN** the OS is not macOS or Linux
- **THEN** the error suggestion is `The dashboard runs only on macOS and Linux.`

### Requirement: Status and stop
The `status` action SHALL report `running:false` when no server record or no health answer exists. The `stop` action SHALL send SIGTERM only to the pid that `/api/health` reports.

#### Scenario: No server
- **WHEN** `~/.sdlc-cache/dashboard/server.json` is absent
- **THEN** `status` returns `running:false`

#### Scenario: Stale record
- **WHEN** `server.json` names pid 42 and no server answers on its port
- **THEN** `stop` sends no signal to pid 42

### Requirement: Output
The tool SHALL return Markdown with `summary`, `url`, `running`, `started`, `pid`, `port`, `version`, `repos`, and a `**Next:**` line on each success path.

#### Scenario: No repos
- **WHEN** no repo root is registered
- **THEN** the repos line renders `(none)`

### Requirement: Annotations
The tool SHALL declare `ReadOnly:false`, `Destructive:false`, `Idempotent:true`, `OpenWorld:false`, and the title `Start, check, or stop the local dashboard`.

#### Scenario: Annotation table
- **WHEN** the annotation test reads the `dashboard` entry
- **THEN** the values match this requirement

### Requirement: Stopped plan run
The dashboard SHALL show a plan run that has `planIntegrity.stopped` and no `done` as status `failed`. The station of the saved step SHALL be `failed`, and the pipeline SHALL have one issue `Stopped by the user at <station>`.

#### Scenario: Stopped at the format gate
- **WHEN** a plan run has saved step `6.6` and `planIntegrity.stopped`
- **THEN** station `finalize` is `failed`
- **AND** the issue is `Stopped by the user at finalize`
- **AND** `completedAt` is the stopped time

#### Scenario: Done and stopped
- **WHEN** a plan run has both `done` and `stopped`
- **THEN** the run shows `completed`

### Requirement: Instruction rows in the snapshot
The snapshot SHALL put each ship record under the step of its key, the commit-fixes records under received-review, and the `ship` records and standalone execute records in `endInstructions` with `endLabel`. A run with no record SHALL have neither field.

| Field | Value |
|---|---|
| `steps[].instructions` | key, number, source, text, status, outcome |
| `endInstructions` | same shape |
| `endLabel` | `end of run (ship)` or `end of run (execute)` |

#### Scenario: Status change
- **WHEN** a record changes from `running` to `done` in the state file
- **THEN** the next snapshot shows `done`

#### Scenario: Damaged key
- **WHEN** the `instructions` key is not a list
- **THEN** the run has no instruction field

### Requirement: T3 preview address
In T3 Code, the `dashboard` tool `ensure` action SHALL return `previewUrl` and SHALL NOT open the system browser.

#### Scenario: Ensure in a T3 thread
- **WHEN** `T3CODE_THREAD_ID` is `t-1` and `ensure` runs with `open` true
- **THEN** the output has `previewUrl` `<url>#pipelines?thread=t-1`
- **AND** no system browser opens

#### Scenario: Ensure outside T3 Code
- **WHEN** `T3CODE_THREAD_ID` is not set
- **THEN** the output has no `previewUrl`
- **AND** `open` true opens the system browser as before

### Requirement: Run panel address
The `dashboard` tool `ensure` action SHALL take an optional `runId` and SHALL put it in `previewUrl`.

#### Scenario: Ensure with runId
- **WHEN** `ensure` runs in thread `t-1` with `runId` `ship-feat-x-20261116T175538Z`
- **THEN** `previewUrl` is `<url>#ship-feat-x-20261116T175538Z?thread=t-1`

#### Scenario: Bad runId
- **WHEN** `runId` does not match `^(ship|execute|plan)-[A-Za-z0-9._-]{1,200}$`
- **THEN** the tool returns a DomainError that names the value

#### Scenario: runId with tab
- **WHEN** `ensure` gets both `runId` and `tab`
- **THEN** the tool returns a DomainError
