# Design

## Context

- Preplan topic files already have a store with dated files, section writes and a status list (`internal/tools/plan_support.go`, `internal/tools/preplan_write.go`). The research store copies this pattern with its own skeleton and status list.
- The run history row (`internal/history/history.go`) has no phase or issue fields. Plan and ship step times and the review ledger exist.
- The plugin deletes a closed wait record and keeps no record of sessions (`internal/attention/attention.go`). No hook watches the Skill tool.
- Each dashboard preplan feature has a source to copy (`internal/tools/dashboard_preplans.go`). The Activity box does not draw again on a snapshot frame today.

## Goals / Non-Goals

**Goals:**
- One checked research file for any question, with a sourced finding or a stated gap for each sub-question.
- Preplan and plan use the research file as a source.
- A Stats tab that shows items, pipelines, skills, phase times and issues for all registered repos.

**Non-Goals:**

| Topic | Option not picked |
|---|---|
| research | a second config key for the tool-call budget, a time or cost stop rule, an eval set |
| research | commit research files to git, keep notes after `complete` |
| research | a caller interface only, preplan only, a named topic before the question |
| research | one verifier for all sources, unchecked quotes, a config list of sources |
| stats | stats for the plugin authors, run success and failure counts, a plan quality score |
| stats | stats of the current repository only, stats as chat tables |
| stats | 90-day or unlimited retention, pause time apart from wait time |
| stats | phase times of skills other than plan and ship, learning entries in the item counts |

## Architecture

Touched parts. New parts are green, changed parts are amber.

```mermaid
flowchart TB
  subgraph Skills
    SR["sdlc:research"]:::new
    SS["sdlc:stats"]:::new
    SP["sdlc:preplan"]:::changed
    SPL["sdlc:plan"]:::changed
  end
  subgraph MCP_tools["MCP tools"]
    TR["research"]:::new
    TDC["dashboard_card"]:::changed
    TD["dashboard"]:::changed
    TPM["plan_mark"]:::changed
    TSS["ship_state"]:::changed
  end
  subgraph Hooks
    HU["record-skill-usage"]:::new
    HA["attention, SessionStart, SessionEnd hooks"]:::changed
  end
  subgraph Internal["internal packages"]
    IH["internal/history: usage, waits, phases"]:::changed
    IW["internal/dashboard/web: routes, Research and Stats tabs"]:::changed
  end
  subgraph External["filesystem and git"]
    FR[".sdlc-v2/research/"]:::new
    FH[".sdlc-v2/history/ usage.jsonl, waits.jsonl, runs.jsonl"]:::changed
    G["git log of .sdlc-v2/items"]
  end
  SP --> SR
  SPL --> SR
  SR --> TR
  SR --> TDC
  TR --> FR
  TDC --> FR
  SS --> TD
  HU --> IH
  HA --> IH
  TPM --> IH
  TSS --> IH
  IH --> FH
  IW --> FR
  IW --> FH
  IW --> G
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
  classDef changed fill:#8a6d00,stroke:#4a3a00,color:#ffffff,stroke-width:2px
```

## Main runtime flow

One research run of a user, standard tier, with one wave.

```mermaid
sequenceDiagram
  participant U as user
  participant K as sdlc:research
  participant T as research tool
  participant W as workers (sonnet)
  participant F as filesystem
  U->>K: /sdlc:research "question"
  K->>T: context
  T->>F: create .sdlc-v2/research/2026-12-20-slug.md
  T-->>K: researchFile, maxParallelWorkers, today
  K->>T: write Question, then write Sub-questions
  K->>U: approve the plan
  U-->>K: approve
  K->>W: start one wave in one message
  W->>T: note (items as found)
  T->>F: append slug.notes/w1.jsonl
  K->>T: merge
  T->>F: write the research file, then merge.json
  K->>T: check
  T->>F: append check.jsonl, write the Validation line
  K->>T: write Answer with researchStatus polishing
  K->>T: check with final true
  T->>F: status complete, delete the notes folder
  K-->>U: Markdown return lines and the end card
```

## Persisted state

Research file status:

```mermaid
stateDiagram-v2
  [*] --> inprogress: context creates the file
  inprogress --> polishing: write, step 7
  inprogress --> paused: write, or the dashboard menu
  polishing --> paused: write, or the dashboard menu
  paused --> inprogress: write, or the dashboard menu
  polishing --> complete: check final true, no failed check
  polishing --> partial: check final true, a failed check
  inprogress --> complete: check final true, no failed check
  inprogress --> partial: check final true, a failed check
  complete --> inprogress: write in progress (reopen)
  partial --> inprogress: write in progress (reopen)
```

| Item | Shape | Writer | Readers |
|---|---|---|---|
| `.sdlc-v2/research/YYYY-MM-DD-<slug>[.<n>].md` | 5 head lines, 7 sections | `research` tool | `research` tool, `dashboard_card`, dashboard |
| `<file stem>.notes/<worker-id>.jsonl` | one masked note item for each line | `research` `note` | `research` `merge`, `context` |
| `<file stem>.notes/merge.json` | `{"<worker-id>.jsonl": <merged line count>}` | `research` `merge` | `research` `context`, `merge` |
| `<file stem>.notes/check.jsonl` | `quote-check` and `check-run` lines | `research` `check` | `research` `merge`, `context`, `check` |
| `.sdlc-v2/history/usage.jsonl` | one usage record for each skill start | `record-skill-usage` hook | `GET /api/stats`, the hook |
| `.sdlc-v2/history/waits.jsonl` | one wait record for each closed wait, session start and session end | attention, SessionStart and SessionEnd hooks | `plan_mark` `done`, `ship_state` `history_record` |
| `.sdlc-v2/history/runs.jsonl` | `phases` and `issues` added to the row | `plan_mark`, `ship_state` | `GET /api/stats`. The History tab ignores the new fields |
| linked entry `research/` | symlink in each linked worktree | SessionStart link step | every worktree |

- The notes folder goes after a final check that sets `complete`. A paused or partial run keeps it.
- A reopen starts a new notes folder.
- The SessionStart hook with the source `startup` removes usage and wait records older than 12 months.

## Data contracts

`research` tool input:

```go
type ResearchIn struct {
    Action         string             `json:"action"`                   // context | write | note | merge | check
    Topic          string             `json:"topic"`
    Caller         string             `json:"caller,omitempty"`         // user | preplan:<topic> | plan:<run id>
    Fresh          bool               `json:"fresh,omitempty"`
    Section        string             `json:"section,omitempty"`        // Question | Sub-questions | Answer | Open questions
    Content        *string            `json:"content,omitempty"`
    ResearchStatus string             `json:"researchStatus,omitempty"` // in progress | polishing | paused
    WorkerID       string             `json:"workerId,omitempty"`
    Items          []ResearchNoteItem `json:"items,omitempty"`
    Final          bool               `json:"final,omitempty"`
}

type ResearchNoteItem struct {
    Kind       string   `json:"kind"` // claim | inference | gap | conflict | source | search | quote-check
    Q          string   `json:"q,omitempty"`
    Text       string   `json:"text,omitempty"`
    Sources    []string `json:"sources,omitempty"`
    Quote      string   `json:"quote,omitempty"`
    ID         string   `json:"id,omitempty"`
    Title      string   `json:"title,omitempty"`
    Location   string   `json:"location,omitempty"`
    SourceKind string   `json:"sourceKind,omitempty"` // primary | secondary | code | doc | internal
    Date       string   `json:"date,omitempty"`       // YYYY-MM-DD | undated
    Query      string   `json:"query,omitempty"`
    Result     string   `json:"result,omitempty"`     // useful | empty | weak | found | not-found | unverified
    Source     string   `json:"source,omitempty"`     // quote-check: S<n>
}
```

Usage and wait records, and the run row fields:

```go
type UsageRecord struct {
    Timestamp string `json:"ts"`                // UTC RFC 3339, skill start
    Skill     string `json:"skill"`             // e.g. "plan"
    StartedBy string `json:"started_by"`        // "user" | "skill"
    Version   string `json:"version"`           // plugin version
    Session   string `json:"session,omitempty"` // read only by the 5-second rule
}

type WaitRecord struct {
    Timestamp string `json:"ts"`
    Kind      string `json:"kind"`          // "question" | "permission" | "session-start" | "session-end"
    Session   string `json:"session"`
    Start     string `json:"start"`         // UTC RFC 3339
    End       string `json:"end,omitempty"` // question and permission only
}

// added to history.RunRecord
Phases []Phase  `json:"phases,omitempty"`
Issues *Issues  `json:"issues,omitempty"`

type Phase struct {
    Name       string `json:"name"`
    DurationMs int64  `json:"duration_ms"`
    WaitMs     *int64 `json:"wait_ms,omitempty"` // absent when the wait log is not read
}

type Issues struct {
    Found    int `json:"found"`
    Fixed    int `json:"fixed"`
    LeftOpen int `json:"left_open"`
}
```

Dashboard snapshot entry and inputs:

| Field | Type | Encoding | Example |
|---|---|---|---|
| `repos[].research[].slug` | string | file name without `.md` | `2026-12-20-oauth-scopes.2` |
| `repos[].research[].topic`, `status`, `startedAt`, `caller` | string | masked, cut to 500 characters | `in progress` |
| `repos[].research[].unread` | bool | JSON bool | `false` |
| `dashboard` `tab` | string | one of 7 tab names | `stats` |
| `dashboard_card` `research` | string | 1 to 50 characters | `oauth scopes` |

`GET /api/stats` gives `generatedAt`, `totals` and `repos`. The full payload is in the `pipeline-dashboard` delta spec.

## Config change

```diff
 # .sdlc-v2/local.toml (or the user local file)
+[research]
+# Most research workers that run at the same time. Whole number, 1 to 8. Default 4.
+maxParallelWorkers = 4
```

- The local schema `plugins/sdlc/schemas/sdlc-local.schema.json` refuses 0, 9, 2.5, `"4"` and an unknown key such as `[research] other = 1`.
- The template `plugins/sdlc/templates/local.toml` shows the key as a comment with its default 4.

## Decisions

| Decision | Chosen | Rejected alternatives | Reason |
|---|---|---|---|
| Tool shape | a new `research` MCP tool | new actions on `plan_support` | the research tool serves a separate skill, and a test pins the action list of `plan_support`. The kept warning `mcp-tool-count-discipline` is accepted for this reason |
| Worker mode | foreground Agent calls | background workers | each worker call ends when the worker ends. No caller must stop a worker |
| Preplan sub-agent rule | one exception for the research workers | no research in preplan | the workers run in the foreground inside the research skill |
| Final status | only `check` with `final` true sets `complete` or `partial` | a direct `write` of `complete` | a direct write skips the checks and the notes delete |
| Notes format | JSON lines, one file for each worker | Markdown notes | only the tool reads notes. JSON lines merge with no Markdown parser. Two parallel workers keep every update |
| Merge | build Findings, Sources and Search log again from every notes line, counts in `merge.json` | an incremental merge | a full build gives the same file after a failed or repeated merge. Resume rule R2 reads the counts |
| Quote results | the check writes each file quote result to `check.jsonl` | results only in the file | a full merge must keep the Gap lines that the check makes |
| Round count | count of `check-run` lines | a count in the session | a resume reads it from the file |
| Slug | the preplan slug rule | a new slug rule | one slug rule for topic and research files. Only the lookup is new, because of the suffix rule |
| Fixed limits | 12 sub-questions, quotes of 300 characters, a cap for each note field | open limits | the topic file leaves these values to the plan |
| Config key place | hand-edited `[research] maxParallelWorkers` in the local file | a setup section | each developer picks a limit. A setup section changes 20 pinned section lists |
| Typed `--caller` | accepted from a user | refused | the value only skips one approval question. It gives no access |
| Plan research gate | one question before each run, none under `--auto` with an `asked=no` row | no gate | a research run costs time and tool calls |
| Skill models | research `opus`, workers `sonnet`, stats `haiku` | one model | synthesis and checks need judgement. Search work and the stats skill need less judgement |
| Wait time source | a new wait log | the attention records | the plugin deletes a closed wait record today |
| Log place | git-ignored history folder, 12-month prune at `startup` | committed logs | the logs hold session ids and stay local |
| Session start log | `startup` and `clear` only, prune on `startup` only | every source | a compaction is not a new session |
| Usage dedupe | skip a `Skill` record within 5 seconds of a `user` record of the same skill and session | count both | a typed command can also fire the Skill event |
| Sub-agent Skill call | `started_by` `skill` when `agent_id` is not empty or a ship run advances | always `user` | the hooks reference puts `agent_id` only on a sub-agent hook input |
| Skill names | `sdlc:<name>` and short names with a plugin skill folder | every name | other plugins are not use of this plugin |
| Stats scope | read-only, every registered repo | the current repo | stats change no file and compare repos |
| Pipeline count | one run for each distinct `skill`, `branch`, `started_at` | one run for each row | ship writes two rows for a failed run |
| Severity high | high and critical | high only | critical is more severe. Without it, the list hides the worst items |
| Weekly series | the last 12 weeks | open length | the topic file shows weeks but no count |
| Wait sessions | the waits of the session id of the run state | every session of a resumed run | the run state keeps one session id |
| Tab row | wraps below 1240 px | sideways scroll | a scrolled row hides tab buttons outside the window |
| Repo filter | applies to Research, not to Stats | both | Stats show all repos by design |
| Research in the workflow map | an optional step | a main step | the main loop stays preplan, plan, ship |
| Stats feature | claims on the existing `stats` feature | a second feature entry | one feature page for run cost and stats |

## Guardrail departures

The plan breaks no `error` guardrail. These `warning` guardrails have a departure:

| Guardrail | Departure | Why |
|---|---|---|
| `mcp-tool-count-discipline` | a new MCP tool | see the Tool shape decision |
| `dry` | the research list, routes and card copy the preplan paths | the plan states the copy and adds parity tests that detect drift. It gives no reason for no shared code |
| `mcp-deterministic-work-split` | the step 0 `--context` file check is a Read call in the skill | the plan states the fact and gives no reason |
| `skill-mcp-connectivity` | the step 0 `--context` file check names no tool call | the plan states the fact and gives no reason |
| `refactoring-includes-doc-sweep` | the stats and dashboard docs task has no grep for the old five-tab and route-count text | the plan states the fact and gives no reason |
| `single-responsibility-tasks` | one task delivers the note and the merge action, one task delivers stats and dashboard docs | the plan states the fact and gives no reason |

## Risks / Trade-offs

| Risk | Impact | Mitigation |
|---|---|---|
| a false fact goes into a plan | a wrong plan task | each claim needs a source id and a quote. The check finds file quotes. The verifier checks web quotes. A not-found quote becomes a Gap line |
| the merge loses findings or counts them two times | a wrong answer | a full build from every notes line. Two merges in a row give the same file |
| a broken worker limit | too many tokens | a resolver with a range check. A read error never falls back to the default |
| a caller skips the approval by mistake | a run with no user approval | only the `--caller` flag skips step 3, with a fixed value table. Text that names a caller is ignored |
| a usage or wait write fails | a disturbed session | each hook exits 0 with no stdout. The log write comes after the delete |
| private data in a record | a leak in local logs | records hold no prompt text, file name or branch name. Copied causes are masked and cut |
| the research copies drift from the preplan paths | a fix in one path only | parity tests for the list, the routes, the card and the write action |
| a worker times out and still runs | a late note | a note on a complete or partial file is refused. On an open file the next merge takes it |
| a hand edit in a `### Q` block with notes | the edit is lost at the next merge | the tool description states the replace |
| a large history or log file | a slow stats route | bounds: 10000 rows, 16 MiB of a log, 4 MiB of git output, 8192 bytes of each `SKILL.md` |
