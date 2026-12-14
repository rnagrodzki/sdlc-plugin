## MODIFIED Requirements

### Requirement: Wave loop order
The skill SHALL bootstrap run state once with `init` and `context`, then run each wave in this fixed order: wave-start, dispatch, record on return, await, act on `next`, gates, base sync.

Main wave loop (new step marked):

```mermaid
sequenceDiagram
    participant Skill as Skill execute
    participant ES as execute_state
    participant W as Subagent worker
    participant git
    Skill->>ES: init, then context planSummary
    loop each wave
        Skill->>ES: wave-start wave N with tasksJson
        ES-->>Skill: runId, factSheets
        Skill->>W: Agent dispatch, every task in one message
        W->>ES: task-context taskId
        W-->>Skill: completion checklist
        Skill->>ES: task-done or task-fail
        loop until status done or error
            Skill->>ES: wave-await runId, wave N
            ES-->>Skill: next instruction
        end
        Skill->>ES: wave-done, or wave-fail
        Skill->>ES: wave-commit wave N with message
        ES->>git: git add of each changed path by name, item files left out, git commit
        Skill->>ES: summarize-prior-wave-context
        Note over Skill,ES: NEW base sync, only when another wave follows
        Skill->>ES: base-sync wave N
        ES->>git: git fetch, git merge origin base
    end
    Skill->>ES: verify-completeness
```

- `init` fields: `branch`, `quality`, `totalTasks`, `plannedTaskIds`, `planPath`, `planHash`, `waveTimeoutSeconds`, `waveIntervalSeconds`, `commitWaves`.
- The skill computes `planHash` itself: `shasum -a 256 "$PLAN_FILE" | cut -d' ' -f1`.
- `context` call: `data` = `{"planSummary": "<2-3 sentence goal>"}`.
- Batching and worker names are fixed before `wave-start` and sent in `tasksJson` as `workerName`, `batchId`, `batchIndex`.
- Pre-wave: 1 trivial task runs inline; 2+ trivial tasks go to one haiku batch agent.
- Gates run in this order: spec-compliance review, post-wave guardrail check, OpenSpec task flip, `wave-done` (or `wave-fail` with `timedOut: true`), `wave-commit`, progress report, `summarize-prior-wave-context`, then `base-sync` when another wave follows.
- Follow-up findings go to `execute_state` `action: "issue-draft"` with `branch`, `taskId`, `issueDraftTitle`, `issueDraftBody`.

#### Scenario: Plan changed since init
- **WHEN** `wave-start` returns `halt: true` with `reason` "plan hash mismatch"
- **THEN** the skill renders `reason` and `next`
- **AND** the skill dispatches nothing

#### Scenario: Task returns
- **WHEN** a dispatched Agent returns
- **THEN** the skill runs phantom-success checks (`git diff --stat`, `verifyToken` canary, batch `filesChanged` distinctness)
- **AND** the skill calls `task-done` or `task-fail` for that task right away, not at the end of the wave

#### Scenario: Wave still pending after a re-dispatch
- **WHEN** `wave-await` returns `status` `"pending"`
- **THEN** the skill does not start the gates

#### Scenario: Last wave
- **WHEN** wave N is the last wave of the plan
- **THEN** the skill does not call `base-sync` after it

#### Scenario: Item file beside a wave commit
- **WHEN** a wave commit runs while an item file under `.sdlc-v2/items/` is new or changed
- **THEN** the wave commit does not hold the item file
- **AND** the next item commit includes it

### Requirement: Learning capture
The skill SHALL record run lessons with `learnings_log` `action: "append"` before its final report, and SHALL NOT write an item file in `.sdlc-v2/items/` directly.

- Inputs: `entry` (heading `## YYYY-MM-DD — execute: <brief summary>`), `runId` from `wave-start`, `branch`.
- Topics: misclassified tasks, wave conflicts, recovery outcomes, mid-run plan changes, wave-sizing misses, missing-context failures, model-assignment misses.

#### Scenario: Lesson recorded during a ship run
- **WHEN** execute runs inside `/ship`
- **THEN** the append happens before execute returns, so the next item commit of ship includes the entry
