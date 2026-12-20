# Design

## Context

The live start card refreshes while a run runs. It already shows the steps, the review rounds and the waves. The middle cards draw the same data once and do not refresh, so they add only chat length.

Preplan writes the topic file through `plan_support` `preplan_write`. The file has 8 skeleton sections, an optional `## Open questions` section and a `**Status:**` line with three values. Notes and draft answers live only in the session.

## Goals / Non-Goals

**Goals:**
- Show 2 cards in preplan, plan and execute, and about 5 in ship.
- Store each preplan note and each answer in the topic file at once.
- Mark each topic file that a plan used, with the plan file path.

**Non-Goals:**
- No new MCP tool. `preplan_write` and `dashboard_card` get new inputs and fields.
- The dashboard Preplans tab shows no Working notes and no plan file. Only the chat topic card shows them (D3).
- No change to the live start card or to the end card.

## Runtime flows

Cards of one run, before and after:

| Skill | Before | After |
|---|---|---|
| preplan | start, check card in each check, end | start, end |
| plan | start, draft card, round card in each round, end | start, end |
| execute | start, wave card after each wave but the last, end | start, end |
| ship | start, step card at each step but the first, end | start, milestone card after execute, review and pr, end |

Topic file status, after:

```mermaid
stateDiagram-v2
  [*] --> inprogress: preplan Step 2
  inprogress --> ready: preplan Step 5, after the Working notes delete
  inprogress --> paused: cancel
  paused --> inprogress: new preplan run
  ready --> planned: /sdlc:plan Step 7, with the Plan line
  planned --> inprogress: new preplan run
  ready --> inprogress: new preplan run
```

## Persisted state

| Item | Shape | Writer | Readers |
|---|---|---|---|
| `## Working notes` | bullets `- <tag>: <text>`, tag `idea:`, `finding:`, `draft:` or `check in progress:`; after `## Decisions` | preplan through `preplan_write` | preplan, `dashboard_card` topic card. `/sdlc:plan` and verify-requirements skip it |
| `**Status:** planned` | fourth status value | `/sdlc:plan` Step 7, the dashboard menu | preplan, the dashboard, `dashboard_card` |
| `**Plan:** <path>` | head line right after the Status line | `preplan_write` with `topicStatus: "planned"` and `planFile` | `dashboard_card` topic card. A later status write keeps it |
| `topic-files` evidence item | one line `<path>\t<topic>` for each topic file | `/sdlc:plan` Step 1 | `/sdlc:plan` Step 7 |

## Data contracts

- `preplan_write` `planFile`: required with `topicStatus: "planned"`, refused with any other status, with `section` and with any other action. An absolute path of at most 4096 bytes with no control character. Errors give a byte count or a position, never the value. The tool stores the path as text and never opens it.
- `dashboard_card` topic result: `planFile` (masked), `workingNotes` (at most 20, each text masked, then cut to 500 bytes with a `…` marker) and `workingNotesLeft`. Each field is absent when the file has no such data.

## Decisions

- D1: create this OpenSpec change from the reviewed plan.
- D2: card changes are allowed. Ship keeps one milestone card after execute, review and pr, because a client with no live card sees the waves only there.
- D3: Working notes and the Plan line show in the chat topic card only.
- D4: the dashboard menu can set `planned`, so a user can fix a mark that failed.
- The idea note goes only to a file that `preplan_context` created. An existing file keeps its notes, and Step 2 lists them as not checked.
- `/sdlc:plan` marks the topic files in Step 7, after `criticalDecisions` and before `done`. A plan that stops or fails marks nothing. A failed mark prints a warning and the plan continues.
- The Plan line stays on a later status write, so the history of the file stays visible.

## Risks / Trade-offs

- A failed mark leaves a topic file at `ready for plan`. Mitigation: a warning line, and the dashboard menu can set `planned`.
- A hand-edited title can make the topic name pick another file. Mitigation: Step 7 prints a warning when the returned file differs from the read path.
- Skill text cannot be tested with a failing tool call. Mitigation: tool tests pin the file bytes after a refused write, and skillcheck tests pin the route text.
- Removing card points changes `TestDashboardCard_Registration` and the skillcheck pins in one change. The full suite runs after the last task.
