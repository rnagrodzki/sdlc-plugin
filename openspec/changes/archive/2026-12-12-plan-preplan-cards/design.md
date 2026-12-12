# Design

## Context

- See proposal.md for the problem and the evidence.
- The dashboard page already computes the five plan steps, the rounds and the guardrail counts (`internal/tools/dashboard_plan.go:22-117`).
- One function finds and reads a topic file, with every error class (`internal/tools/plan_support.go:2330-2350`).
- The registration helper of the card tool sets no output schema (`internal/mcpserver/register.go:116-125`). Two output shapes can share one tool.
- The plan skill and the preplan skill run in plan mode. A dashboard start writes files, so the two cards never order it.

Parts of the change:

```mermaid
flowchart LR
  subgraph skills
    P[plan skill]:::changed
    Q[preplan skill]:::changed
    S[ship and execute skills]
  end
  subgraph tools["MCP tools"]
    C[dashboard_card]:::changed
    T["topic card"]:::new
    V["card view"]:::changed
  end
  subgraph internal["internal packages"]
    D["dashboard plan reader"]
    R["topic file reader"]
  end
  subgraph files["filesystem"]
    F1[".sdlc-v2/runs"]
    F2[".sdlc-v2/preplan"]
  end
  P -->|runId| C
  S -->|runId| C
  Q -->|topic| C
  C --> D --> F1
  C --> T --> R --> F2
  C --> V
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
  classDef changed fill:#8a6d00,stroke:#4a3a00,color:#ffffff,stroke-width:2px
```

## Goals / Non-Goals

**Goals:**

- The card and the dashboard page read a run or a topic with the same code, so both show the same state.
- The payload and the text of a ship or execute run do not change.
- A card call is the last action of a card point. It cannot lose an answer or a state write.

**Non-Goals:**

- an approve action in the card
- cards at the start and at the end only
- eight steps in the plan card
- a change to the dashboard page
- a thread id for plan runs
- new product screenshots

## Main flow

One card point of the plan skill:

```mermaid
sequenceDiagram
  actor U as user
  participant S as plan skill
  participant M as plan_mark
  participant C as dashboard_card
  participant F as filesystem
  S->>M: checkpoint, round record, done or stopped
  M->>F: write the run state
  S->>C: runId, snapshot or final
  C->>F: read the run state
  alt client shows cards
    C-->>U: card view
  else client shows no card
    C-->>S: Markdown result with the text field
    S-->>U: text card in a code block
  else card error
    C-->>S: error with a Suggestion
    S-->>U: one warning line, only for the first error
  end
  S->>S: continue with the same step
```

## Data contracts

The change stores no new state. It changes only tool input and tool output.

Input of `dashboard_card`:

| Field | Type | Encoding | Example |
|---|---|---|---|
| `runId` | string, optional | plain text | `plan-feat-x-20261212T091500Z` |
| `topic` | string, optional | plain text, 1 to 50 characters | `login code` |
| `final` | bool | plain JSON bool | `true` |
| `snapshot` | bool | plain JSON bool | `true` |

New output fields of a plan run. Each one is optional, so a ship or execute payload does not change:

| Field | Type | Encoding | Example |
|---|---|---|---|
| `planFile` | string | plain text, base name | `2026-12-12-feat-x.md` |
| `guardrails` | object | JSON | `{"total":66,"error":45,"warning":21}` |
| `findings` | object | JSON | `{"found":5,"fixed":5}` |
| `steps[].durationMs` | int | plain JSON number | `505000` |
| `steps[].rounds` | array | JSON | `[{"round":1,"status":"Issues Found","found":5,"fixed":5}]` |

Output of a topic:

```json
{
  "summary": "preplan topic login code is ready for plan.", "kind": "preplan",
  "topic": "login code", "topicFile": "2026-12-12-login-code.md",
  "status": "ready for plan", "final": true, "startedAt": "2026-12-12T09:02:00Z",
  "sections": [{ "name": "Flows", "status": "filled" }],
  "proposals": { "pass": 2, "kept": 1, "dropped": 0 }, "openQuestions": 1,
  "next": "Card shows topic login code (ready for plan). Continue the current step."
}
```

## Decisions

| Decision | Chosen | Rejected alternatives | Reason |
|---|---|---|---|
| Tool for the two new subjects | extend `dashboard_card` | a new tool | each tool adds text to every model call |
| Output | two output shapes | one shape with empty run fields | a topic has no steps and no issues. An empty field looks the same as a real value |
| Both subjects or none | refuse the call | let one subject win | an ignored input hides a mistake |
| Topic reader | the read function of `preplan_check` | a second reader | both callers give the same errors |
| Place of a card call | after the state write | before it | the card then shows the new state |
| End label of a plan run that ended with an error | `Not finished` | `Stopped by you`, `Failed` | the state holds no error marker, and the user did not stop the run |
| Dashboard start | never from a plan or topic card | the rule of the ship text card | the start writes files, and both skills run in plan mode |
| Start card after a compaction at checkpoint 0 | skip it and print one line | show it again | two start cards for one run confuse the user |
| Print rules of the text card (departs from the warning guardrails `dry` and `mcp-deterministic-work-split`) | a copy in each skill | move them into the tool | ship and execute use the same rules. A move changes both skills, which is not in this change |
| Empty `issues` of a plan run (departs from the warning guardrail `payload-clarity-for-llms`) | keep the field with `{}` | remove the field | the approved contract holds it, and the view reads it for each kind of run |
| Task 4.2 holds three small edits (departs from the warning guardrail `single-responsibility-tasks`) | one task | three tasks | each edit is one to three lines, and one person can review all of them |

## Risks / Trade-offs

| Risk | Impact | Mitigation |
|---|---|---|
| A card error stops the plan or the dialogue | the user loses work | the card comes after the state write. Each skill has an own rule and a test for a card error |
| The shared card changes for ship or execute | wrong data in the current cards | the stored ship text and the ship payload tests stay unchanged |
| More card calls in a long plan | more text in a client with no card | a text card has at most 80 lines, and the middle cards do not refresh |
| An interrupt between a state write and its card | one card is absent | the next card shows the full state |
| Nobody tested the new cards in T3 Code | a layout defect can stay unseen | two manual checks in `docs/internal/t3-card-check.md` |
