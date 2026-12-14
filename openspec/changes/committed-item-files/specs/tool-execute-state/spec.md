## MODIFIED Requirements

### Requirement: Action selection
The tool SHALL run exactly one operation per call, selected by the `action` field, and SHALL ignore every input field the selected action does not read.

Actions, their fields, and what they touch:

| Action | Required | Optional | Execute state file | Other side effects |
|---|---|---|---|---|
| `wave-compute` | `planPath` | `extraDepsJson` | none | reads plan file |
| `resolve-config` | — | `branch`, `auto`, `quality`, `commitWaves` | none | may move keys from `.sdlc-v2/config.toml` to `.sdlc-v2/local.toml` |
| `init` | `branch`, `quality` | `totalTasks`, `plannedTaskIds`, `planPath`, `planHash`, `commitWaves`, `sessionId`, `waveTimeoutSeconds`, `waveIntervalSeconds` | creates | config migration; OpenSpec materialize; OpenSpec `tasks.md` ref stamps |
| `wave-start` | `wave` | `branch`, `tasksJson`, `runId`, `detail` | writes | fact sheets; server dispatch state |
| `wave-done` | `wave` | `branch`, `decisions`, `status`, `timedOut`, `detail` | writes | `.sdlc-v2/timings.json` |
| `wave-fail` | `wave` | `branch`, `timedOut`, `error`, `detail` | writes | — |
| `wave-committed` | `wave` | `branch`, `sha` | writes | — |
| `wave-commit` | `wave`, `message` | `branch`, `detail` | writes | `git add`, `git commit` |
| `base-sync` | `wave` | `branch` | writes | `git fetch`, `git merge` |
| `base-sync-resolve` | `wave` | `branch`, `abort` | writes | `git commit` or `git merge --abort` |
| `task-done` | `wave`, `taskId` | `branch`, `taskName`, `complexity`, `risk`, `filesChanged`, `filesAdded`, `verifyToken`, `status`, `error` | writes | — |
| `task-fail` | `wave`, `taskId` | `branch`, `runId`, `taskName`, `complexity`, `risk`, `error`, `skippedDependency` | writes | reads worker progress |
| `task-redispatch` | `taskId` | `branch`, `runId`, `wave` | writes | server dispatch state reseeded |
| `task-context` | `taskId` | `branch`, `runId`, `wave` | reads | stamps `contextFetchedAt` |
| `context` | `data` | `branch` | writes | — |
| `read` | — | `branch` | reads | — |
| `cleanup` | — | `branch` | writes terminal stamp | removes run and ledger dirs |
| `gc` | — | `ttlDays`, `dryRun` | deletes stale files | removes stale run dirs |
| `summarize-prior-wave-context` | — | `branch`, `maxFiles`, `maxDecisions`, `maxInterfaces`, `maxTaskIds` | reads | — |
| `wave-split` | `dispatched` | `wave`, `missingIds`, `branch`, `splitDepth`, `maxSplitDepth`, `stateFile` | best-effort write | — |
| `verify-completeness` | — | `branch`, `stateFile` | reads | may write ship state |
| `wave-progress` | `runId` | `readProgress`, `taskId`, `phase`, `lastCompletedTask`, `acceptanceDone`, `filesTouched`, `blocker` | none | worker progress file |
| `wave-await` | `runId`, `wave` | `branch`, `stateFile` | reads | reclaim stamps; poll file |
| `resume-reset` | — | `branch`, `runId` | writes | server dispatch state reseeded |
| `ledger_checkin` | `runId`, `workerId` | `stepId` | none | ledger file |
| `ledger_checkout` | `runId`, `workerId` | `findings` | none | ledger file |
| `ledger_status` | `runId` | `timeoutSeconds`, `expectedWorkers` | none | — |
| `ledger_cleanup` | `runId` | — | none | removes ledger dir |
| `log-cli` | `cliCommand` | `cliExitCode`, `cliOutput`, `branch`, `wave` | none | CLI evidence log |
| `drift-log` | `driftSeverity`, `driftSummary` | `driftDetail`, `wave`, `taskId`, `branch` | writes | — |
| `issue-draft` | `issueDraftTitle`, `issueDraftBody` | `issueDraftLabels`, `taskId`, `branch` | writes | one item file in `.sdlc-v2/items/` |
| `decide` | `decideType`, `decideId` | `decideDecision`, `decideReason`, `branch` | writes | — |
| `report` | — | `branch`, `write`, `format`, `body` | reads | report file when `write` is true |

- `payload` is reserved and no action reads it.
- Tool annotations: `Title` `Read or update execute run state`, `ReadOnly` false, `Destructive` true, `Idempotent` false, `OpenWorld` true (`base-sync` fetches from the git remote).

#### Scenario: Unknown action
- **WHEN** `action` is not one of the 33 actions above
- **THEN** the tool fails with a DomainError whose message starts with `unknown action "<action>" (sdlc v<version>, commit <sha>)`
- **AND** the Suggestion says the action is not in the running binary and advises updating the sdlc plugin

#### Scenario: Unread fields are ignored
- **WHEN** a caller passes a field that the selected action does not list
- **THEN** the call behaves as if that field were absent

### Requirement: File locations
The tool SHALL anchor every `.sdlc-v2/` path at the main worktree root, and item files and git commands at the active worktree.

| Path | Written by | Content |
|---|---|---|
| `.sdlc-v2/runs/execute-<branch-slug>-<YYYYMMDDTHHmmssZ>.json` | `init` and every state-writing action | execution state |
| `.sdlc-v2/runs/<runId>/task-<id>.md` | `wave-start` | per-task fact sheet |
| `.sdlc-v2/runs/<runId>/progress/<taskId>.json` | `wave-progress` | worker-owned progress |
| `.sdlc-v2/runs/<runId>/progress/<taskId>.server.json` | `wave-start`, `task-context`, `task-redispatch`, `resume-reset`, `wave-await` | server-owned dispatch state |
| `.sdlc-v2/runs/ledger/<runId>/<workerId>.json` | `ledger_checkin`, `ledger_checkout` | worker ledger entry |
| `.sdlc-v2/evidence/cli-executions.jsonl` | `log-cli` | CLI evidence lines |
| `.sdlc-v2/items/<id>.md` | `issue-draft` | one deferred item |
| `.sdlc-v2/reports/<runId>-report.<json or md>` | `report` with `write` | end-of-run report |
| `.sdlc-v2/timings.json` | `wave-done` | wave duration history |
| `<OS temp dir>/wave-await-<12 hex>.json` | `wave-await` without `stateFile` | poll resume state |

- `runId`, when not passed, is derived from the state's `startedAt` by keeping only digits and `T` (e.g. `2026-09-30T10:00:00Z` → `20260930T100000`).
- With no `startedAt`, the derived `runId` is `wave-<n>`.
- A fact-sheet id drops a leading `T` or `t` that is followed by a digit (`T1` → `task-1.md`).

#### Scenario: Main root cannot be resolved
- **WHEN** the main worktree root cannot be resolved
- **THEN** the tool uses the process working directory as the root

#### Scenario: Run id derived from startedAt
- **WHEN** `wave-start` receives `tasksJson` without `runId` and the state has `startedAt` `2026-09-30T10:00:00Z`
- **THEN** fact sheets are written under `.sdlc-v2/runs/20260930T100000/`
- **AND** the response `runId` is `20260930T100000`

### Requirement: wave-commit action
The `wave-commit` action SHALL stage and commit a `completed` wave's changes with `message` verbatim, SHALL leave out item files under `.sdlc-v2/items/`, and SHALL record the new HEAD sha on the wave.

wave-commit interaction with git and the state file.

```mermaid
sequenceDiagram
    participant Skill
    participant execute_state
    participant git
    participant FS
    Skill->>execute_state: "wave-commit (wave, message)"
    execute_state->>FS: read state, check wave is completed
    execute_state->>git: "git status, then git add of each changed path by name"
    execute_state->>git: "git diff --cached --name-only"
    alt nothing staged
        execute_state-->>Skill: "committed false, reason nothing to commit"
    else files staged
        execute_state->>git: "git commit -m message"
        execute_state->>git: "git rev-parse HEAD"
        execute_state->>FS: write committedSha on the wave
        execute_state-->>Skill: "committed true, sha"
    end
```

| Output field | Meaning |
|---|---|
| `committed` | a commit now exists for the wave |
| `sha` | full commit sha (narration uses the first 7 chars) |
| `idempotent` | true when an already recorded sha was reported |
| `reason` | `nothing to commit` or `execute.commitWaves is false` |
| `next` | `Call wave-start for wave <n+1>.` |

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| `message` empty or blank | DomainError | `message is required for wave-commit` |
| wave not recorded | DomainError | `wave <n> not found in state` |
| wave not `completed` | DomainError | `wave <n> status is "<s>", expected "completed"` |
| recorded sha not an ancestor of HEAD | DomainError | `wave <n> already has committedSha "<sha>" which is not an ancestor of HEAD — refusing to commit again automatically` / restore the history (git reflog) or edit the wave's `committedSha` in the state file, then retry `wave-commit` |
| git merge-base / status / add / diff / commit / rev-parse fails | InfraError | `git add: <err>` etc. / inspect `git status` or commit hooks |

#### Scenario: Successful commit
- **WHEN** the working tree has changes for a completed wave
- **THEN** a commit with exactly `message` is created
- **AND** `summary` is `Wave <n> committed as <sha7> (<k> files).`

#### Scenario: Empty diff
- **WHEN** nothing is staged after the tool staged the changed paths
- **THEN** the response is `{committed: false, reason: "nothing to commit"}` and no commit is made

#### Scenario: Item file beside a code change
- **WHEN** a completed wave changed `a.go` and one new item file exists
- **THEN** the wave commit holds only `a.go`
- **AND** the item file stays untracked

#### Scenario: Commits disabled
- **WHEN** the effective commit switch is false
- **THEN** no git command runs and `reason` is `execute.commitWaves is false`
- **AND** `next` has id `wave-<n>-manual-commit` and tells the caller to commit manually and call `wave-committed`

#### Scenario: Resume after a finished commit
- **WHEN** the wave already has a `committedSha` that is an ancestor of HEAD
- **THEN** the response is `{committed: true, sha, idempotent: true}` and no new commit is made

#### Scenario: Diverged history
- **WHEN** the recorded `committedSha` is not an ancestor of HEAD
- **THEN** the tool fails with a DomainError
- **AND** the suggestion names the state file path and says to either restore the history so the recorded sha is an ancestor of HEAD again (via `git reflog`) or edit the wave's `committedSha` there, then retry `wave-commit`
- **AND** the suggestion does not point to `wave-committed`, which never overwrites a different recorded sha

#### Scenario: Commit switch
- **WHEN** `wave-commit` runs
- **THEN** the commit switch is the `commitWaves` string of the state when set, else config `execute.commitWaves`, else true

### Requirement: issue-draft action
The `issue-draft` action SHALL append a GitHub issue draft to the state's `pendingIssueDrafts` and SHALL also store the title as one item file in `.sdlc-v2/items/` of the active worktree.

- Draft: `{taskId?, title, body, labels?, timestamp}`; entries are only appended, never replaced.
- Deferred item: key `execute-drift-<timestamp>-<N>` (N = the smallest number that no open item uses), source `execute-drift`, priority medium, text = title.

| Output field | Meaning |
|---|---|
| `added` | true |
| `totalDrafts` | number of drafts now on the state |
| `deferredId` | the item id; omitted when the item write failed |
| `warnings` | omitted when there is none |
| `next` | nothing more needed, or the exact `ship_state action=deferred_add` recovery call |

| Condition | Class | Message |
|---|---|---|
| blank title | DomainError | `issueDraftTitle is required` |
| blank body | DomainError | `issueDraftBody is required` |

#### Scenario: Draft recorded
- **WHEN** `issue-draft` is called twice
- **THEN** `pendingIssueDrafts` has two entries and `totalDrafts` is 2
- **AND** two item files with source `execute-drift` and two different keys exist
- **AND** each result has the key of its item in `deferredKey` and the path of its item file in `itemFile`

#### Scenario: File that the write skips
- **WHEN** the item directory has a file that no reader accepts and `issue-draft` is called
- **THEN** the item file is written
- **AND** `warnings` names the skipped file

#### Scenario: Durable write fails
- **WHEN** the item file cannot be written
- **THEN** the call still succeeds with `warnings` and without `deferredId`, `deferredKey` and `itemFile`
- **AND** `next` names `ship_state action=deferred_add` and says not to retry `issue-draft`

### Requirement: report action
The `report` action SHALL assemble the end-of-run execution report without writing anything unless `write` is true, and SHALL return `{skipped: true, written: false}` when config `automation.report.enabled` is false.

| Output field | Meaning |
|---|---|
| `branch`, `runId`, `planPath`, `startedAt`, `duration` | run metadata; `runId` derived from `startedAt`; `duration` from start to the run end: `runCompletedAt` when set, else the latest wave `completedAt`, else now |
| `format` | `format` input, else config `automation.report.format`, else `md` |
| `waves[]` | `{number, status, startedAt, completedAt, duration, tasks[], committedSha}` |
| `waves[].tasks[]` | `{id, name, status, complexity, risk, filesChanged}`; `filesChanged` comma-joined |
| `totalTasks`, `completedTasks`, `failedTasks`, `skippedTasks` | `totalTasks` from state; counts from row statuses |
| `drifts`, `errors`, `warnings`, `concerns` | issues bucketed as below |
| `pendingIssueDrafts` | the state's drafts, when any |
| `deferredFindings` | ship state `deferredFindings`, when any |
| `decisions` | `context.decisionsFromPriorWaves` |
| `cliEvidence` | this branch's evidence lines since the ship start (else the run start), at most 200 |
| `stepTimings` | ship state steps `{name, status, startedAt, duration, humanWait}` |
| `guardrailHits` | ids from `guardrailDecisions` with `decideType` `guardrail` |
| `linkedLearnings` | count of failure log items with the run id of this run |
| `path`, `written`, `next` | write results; `next` is empty on a read-only call |

- Buckets: category `drift` → `drifts`; category `done-with-concerns` → `concerns`; other severity `error` → `errors`; other severity `warning` → `warnings`; anything else is dropped.
- A failed evidence or learnings read adds a `{severity: "warning", category: "cross-read"}` item to `warnings` instead of failing.
- `cliEvidence`, `stepTimings`, and `guardrailHits` are empty lists, never `null`, when there is no data.

#### Scenario: Reporting disabled
- **WHEN** `automation.report.enabled` is false
- **THEN** the result is `{skipped: true, written: false}` before any state lookup, even when `write` is true

#### Scenario: Default read-only report
- **WHEN** `report` is called without `write`
- **THEN** the full report is returned with `written: false`
- **AND** no file and no state is written

#### Scenario: No ship state
- **WHEN** the run was not dispatched by ship
- **THEN** `stepTimings` is empty and `deferredFindings` is omitted

#### Scenario: Learnings prefix collision
- **WHEN** an item has the run id `<runId>1`
- **THEN** that item is not counted for `<runId>`

#### Scenario: Duration ends at run completion
- **WHEN** the run started at 10:00, its last wave completed at 11:00, `runCompletedAt` is unset, and the report is built at 12:00
- **THEN** `duration` is `1h 00m`

#### Scenario: Failure log item with a repeat
- **WHEN** an item of this run in `.sdlc-v2/items/` of the active worktree has a repeat
- **THEN** `linkedLearnings` counts the two files as one

### Requirement: base-sync-resolve action
The `base-sync-resolve` action SHALL finish or abort the merge that `base-sync` left in progress, and SHALL update the wave's `baseSyncs[]` entry.

| Input | Check | `status` | Effect |
|---|---|---|---|
| `abort: true` | — | `aborted` | `git merge --abort`; warning `base-sync aborted: continuing on the previous base` |
| `abort` absent | unmerged files remain, or a previously conflicted file still has a `<<<<<<<` or `>>>>>>>` line | — | DomainError listing the files; merge stays in progress |
| `abort` absent | checks pass | `resolved` | `git add` of each changed path by name, `git commit --no-edit`; `sha` = new `HEAD` |

| Condition | Class | Message (short) |
|---|---|---|
| No merge in progress and `abort` absent | DomainError | `base-sync-resolve: no merge in progress` |

#### Scenario: Resolved
- **WHEN** the conflicted files have no conflict markers and no unmerged paths remain
- **THEN** `base-sync-resolve` commits the merge and returns `status: "resolved"`

#### Scenario: Local item file during a merge
- **WHEN** the conflicts are resolved, one new local item file exists, and the base branch added another item file
- **THEN** the merge commit holds the item file of the base branch
- **AND** the local item file stays untracked

#### Scenario: Markers left
- **WHEN** `internal/foo.go` still contains `<<<<<<<`
- **THEN** the call fails with a DomainError naming `internal/foo.go`

#### Scenario: Abort
- **WHEN** `base-sync-resolve` is called with `abort: true`
- **THEN** no merge is in progress afterwards and `HEAD` equals the `HEAD` before `base-sync`

#### Scenario: Abort with no merge in progress
- **WHEN** `base-sync-resolve` is called with `abort: true` and no merge is in progress
- **THEN** the action changes nothing and returns `status: "aborted"` with a warning

#### Scenario: Abort does nothing with no merge
- **WHEN** `abort` is `true` and no merge is in progress
- **THEN** the action does nothing and returns `status: "aborted"` with a warning

#### Scenario: Item files of both sides
- **WHEN** the base branch added, changed or deleted an item file, and the worktree has a new local item file
- **THEN** the merge commit holds the change of the base branch
- **AND** it does not hold the new local item file
