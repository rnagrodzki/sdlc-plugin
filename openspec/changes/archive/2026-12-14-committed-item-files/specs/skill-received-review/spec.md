## MODIFIED Requirements

### Requirement: Main flow order
The skill SHALL run in this order: gather feedback, handle unclear items, verify, evaluate, present and get consent, implement, record findings, harden, verify links, reply, verify replies, log learnings.

- Last step, when the run changed files: `learnings_log({action: "append", entry: "## YYYY-MM-DD — received-review: <brief summary>\n<details>"})`. The commit of the fixes includes the entry.

Main flow with a PR number in manual mode.

```mermaid
sequenceDiagram
    actor User
    participant Skill
    participant RRP as received_review_prepare
    participant gh
    participant RRV as received_review_verify
    participant SS as ship_state
    participant LV as links_validate
    Skill->>RRP: pr
    RRP-->>Skill: view, checks, alwaysFixSeverities, next
    Skill->>gh: fetch comments, inline comments, reviews
    Skill->>RRV: pr
    RRV-->>Skill: thread status
    Note over Skill: verify, evaluate, self-critique
    Note over Skill: mark pre-approved findings
    Skill->>User: analysis, plan, drafted replies
    User-->>Skill: implement
    Note over Skill: apply and verify fixes one by one
    Skill->>SS: healing_record per fixed finding
    Skill->>SS: defer per unfixed finding
    Skill->>SS: harden_clusters
    Skill->>RRV: writeReplyBodies with content
    Skill->>LV: reply bodies file
    LV-->>Skill: all ok
    Skill->>User: summary, ledger, reply prompt
    User-->>Skill: yes
    Skill->>gh: post in-thread replies
    Skill->>RRV: pr
    RRV-->>Skill: outstanding 0
```

#### Scenario: No change before consent
- **WHEN** the skill has evaluated all items
- **AND** the Step 10 prompt has not been answered
- **THEN** no file has been edited and no reply has been posted

#### Scenario: Every finding pre-approved
- **WHEN** the run is in manual mode
- **AND** every finding is a pre-approved "agree, will fix" finding
- **THEN** the skill asks no Step 10 prompt
- **AND** the skill starts the Step 11 fix pass

#### Scenario: Run finishes
- **WHEN** the run changed files and the replies are posted and verified
- **THEN** the skill appends one entry with `learnings_log` action `append`

#### Scenario: Run with no changed file
- **WHEN** the run changed no file and found a lesson
- **THEN** the summary has a line that starts with `Lesson: `
- **AND** the skill does not call `learnings_log`

### Requirement: Defer fallback and unaccounted findings
When the `warnings` of a `defer` call contain `Item file not written:`, the skill SHALL NOT retry `defer` and SHALL call `ship_state({action: "deferred_add", ...})` once.

| `deferred_add` field | Value |
|---|---|
| `id` | `received-review-<short slug>-<YYYYMMDDThhmmssZ>` |
| `description` | `<file>:<line> [<severity>] <title> — reason: <reason>. <reasoning>` |
| `source` | `received-review` |
| `priority` | `high` for critical/high, `medium` for medium, `low` for low/info |

- When both calls fail, the finding is named as UNACCOUNTED in the Step 12 ledger; the run does not abort.

#### Scenario: Durable write fails twice
- **WHEN** `defer` warns `Item file not written:` and `deferred_add` also fails
- **THEN** the Step 12 ledger names that finding as UNACCOUNTED

### Requirement: Summary and findings ledger
The skill SHALL print a summary and a ledger line that accounts for every finding the run touched, grouped by deferred `reason`.

```text
Review findings: 14 total = 9 fixed + 5 deferred
  needs-direction  2
  disagree         2
  wont-fix         1
Run /sdlc:deferred to act on the 5 deferred findings.
```

- A finding counts as deferred only when it has an item file (`defer` with no write warning, or `deferred_add` returning `{ok, id}`) or `itemHeld: true`.
- The ledger adds the term `+ <S> skipped at Step 10` when S findings were skipped at the Step 10 prompt; the term shows only when S is not 0.
- When fixed + deferred + skipped at Step 10 is not the total: `... — <n> UNACCOUNTED. Names: <file:line>, ...`. The total is never adjusted.
- The `/sdlc:deferred` line appears only when the deferred count is not zero.
- The summary also lists comments skipped as already addressed, when any, and the line `S findings skipped at the Step 10 prompt (no fix, no reply, no record)` when S is not 0.
- The summary counts fixed, pushed-back and intentionally skipped comments only among the findings that Step 11 acted on.

#### Scenario: Nothing deferred
- **WHEN** all findings were fixed
- **THEN** there is no `Run /sdlc:deferred` line

#### Scenario: Held finding
- **WHEN** `defer` stores one finding with `itemHeld: true`
- **THEN** the ledger counts it as deferred
- **AND** the reply to the reviewer names the report of this run

#### Scenario: Partial skip
- **WHEN** 14 findings exist, 3 pre-approved findings are fixed, and 11 findings are skipped at the Step 10 prompt
- **THEN** the ledger line is `Review findings: 14 total = 3 fixed + 0 deferred + 11 skipped at Step 10`
