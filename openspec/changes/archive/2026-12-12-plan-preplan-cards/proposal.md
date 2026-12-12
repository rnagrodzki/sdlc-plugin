# Proposal

## Why

- Problem: the chat shows no full state of a plan run or a preplan topic. The user sees only status lines.
- Evidence: `dashboard_card` refuses each `plan-` run id (`internal/tools/dashboard_card.go:108-123`), and it has no input for a topic. The plan skill and the preplan skill make no card call.
- Why now: ship and execute show cards in every client. Plan and preplan are the two steps before them, and they show none.

## What Changes

| Area | Before | After |
|---|---|---|
| `dashboard_card` input | `runId` of a ship or execute run | `runId` of a ship, execute or plan run, or `topic` of a preplan topic. Exactly one of the two |
| `dashboard_card` with a `plan-` run id | DomainError | a plan run card: five steps with times, review rounds, guardrail counts, found and fixed counts |
| `dashboard_card` with a topic | not possible | a topic card: status, 8 sections, proposal counts, open questions |
| Stopped plan run | status `failed` in the dashboard data | status `stopped` in the card |
| Client with no card | text card of a ship or execute run | the same, and a text card of a plan run or a topic. These two never order a dashboard start |
| Plan skill | no card call | start card, draft card, one card after each review round, end card |
| Preplan skill | no card call | start card, one card after each guardrail check, end card |
| Wave rows in the ship card | the row text can leave the card | the wave rows and the round rows stay inside the card |
| Docs and product page | cards of ship and execute | cards of plan and preplan too |

Flow of a plan run after the change:

```mermaid
flowchart LR
  A1["plan_prepare and checkpoint 0"] --> A2[start card]:::new
  A2 --> A3[checkpoint 3] --> A4[draft card]:::new
  A4 --> A5[review round] --> A6[round card]:::new
  A6 --> A5
  A6 --> A7["done or stopped marker"] --> A8[end card]:::new
  A8 --> A9["menu or last message"]
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
```

Flow of a preplan topic after the change:

```mermaid
flowchart LR
  B1["topic file opened"] --> B2[start card]:::new
  B2 --> B3[question and answer] --> B4[preplan_check] --> B5[check card]:::new
  B5 --> B3
  B5 --> B6["ready or paused status"] --> B7[end card]:::new
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
```

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `tool-dashboard-card`: the tool takes a plan run or a preplan topic, and both have a card, a text form and their own end labels.
- `skill-plan`: the skill shows a run card at fixed points, and a card error never stops the plan.
- `skill-preplan`: the skill shows a topic card at fixed points, and a card error never stops the dialogue.

## Impact

| Path | Kind | Change |
|---|---|---|
| `internal/tools/dashboard_card.go` | MCP tool | plan run card, `topic` input, shared rules, description |
| `internal/tools/dashboard_card_topic.go` | MCP tool | new file: topic output and topic text |
| `internal/tools/plan_support.go` | MCP tool | recovery texts for a card call |
| `internal/tools/annotations_test.go` | MCP tool | title and reason of the card tool |
| `internal/tools/dashboard_card.html` | MCP tool | plan rows, topic rows, labels, row overflow |
| `plugins/sdlc/skills/plan/SKILL.md` | skill | run card rule and card points |
| `plugins/sdlc/skills/preplan/SKILL.md` | skill | topic card rule and card points |
| `docs/dashboard.md`, `docs/skills/plan.md`, `docs/skills/plan/conclude-and-recovery.md`, `docs/skills/preplan.md`, `docs/skills/preplan/dialogue.md` | doc | card moments, input, output, errors |
| `docs/internal/mcp-tool-annotations.md`, `docs/internal/t3-card-check.md` | doc | what the tool reads, two manual checks |
| `site/src/data/features.mjs` | doc | two claims of the dashboard feature |
| `openspec/specs/tool-dashboard-card/spec.md` | doc | purpose line |
| `tests/integration/plan_preplan_card_test.go` | CI | new end-to-end test |
