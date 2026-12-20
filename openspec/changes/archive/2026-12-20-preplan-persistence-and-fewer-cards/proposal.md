# Proposal

## Why

- Problem 1: each run of preplan, plan, execute and ship shows middle cards. Each middle card repeats the data of the live start card, and the cards move the questions and the results out of view in the chat.
- Problem 2: preplan keeps its dialogue data only in the session. A compaction or a crash loses the notes, and a topic file that a plan used still shows as `ready for plan`.
- Evidence: a preplan run shows 4 to 6 cards, a plan run 4 to 6, and a ship run about 9. The topic file has no place for notes and no status for a used file.

## What Changes

| Area | Before | After |
|---|---|---|
| `/sdlc:preplan` cards | start card, a check card in each guardrail check, end card | start card and end card |
| `/sdlc:plan` cards | start card, draft card, a round card after each review round, end card | start card and end card |
| `/sdlc:execute` cards | start card, a wave card after each wave that another wave follows, end card | start card and end card |
| `/sdlc:ship` cards | start card, a step card at each step after the first, end card | start card, a milestone card after execute, review and pr, end card |
| Topic file | no notes section, three statuses | optional `## Working notes` section, a fourth status `planned` and a `**Plan:**` line |
| `/sdlc:preplan` dialogue | keeps notes in the session, writes Decisions later | writes each note before it asks, writes each answer at once, prints the topic file link, deletes the notes before the `ready for plan` write |
| `/sdlc:plan` Step 7 | leaves each topic file at `ready for plan` | marks each topic file that the plan read `planned` and writes the plan file path |
| Topic card | sections, counts and status | also the Working notes, the plan file and the status `planned` |
| Dashboard Preplans tab | chips and menu with three statuses | a `planned` chip and menu entry |

## Capabilities

### New Capabilities

(none)

### Modified Capabilities

- `skill-preplan`: the topic card shows only at the start and the end. The dialogue writes Working notes and answers at once, prints the topic file link, and deletes the notes before the ready write.
- `skill-plan`: the run shows only the start card and the end card. Step 7 marks each topic file `planned`.
- `skill-execute`: the wave card goes.
- `skill-ship`: the step card goes. A milestone card follows execute, review and pr.
- `tool-plan-support`: `preplan_write` takes the `Working notes` section, the status `planned` and the `planFile` input.
- `tool-dashboard-card`: the topic card returns the Working notes, the plan file and the status `planned`.
- `pipeline-dashboard`: the Preplans tab and the status route accept `planned`.

## Impact

- Skills: `preplan`, `plan`, `execute`, `ship` and `verify-requirements` SKILL.md files, with their skillcheck tests.
- Go tools: `plan_support` (`preplan_write`, `preplan_check` head lines) and `dashboard_card` (topic card).
- Dashboard web page: the status list, marks and colors of the Preplans tab.
- Docs: `docs/skills/*.md`, `docs/dashboard.md`, `docs/internal/t3-card-check.md`, `docs/internal/mcp-tool-annotations.md`, and the site data files.
- Failure audience: each user who runs these skills in one chat. A wrong card point hides run data. A wrong topic file write blocks a later preplan or plan run.
