# Proposal

## Why

- Problem: research happens in the chat, and a context compaction loses the answer and its sources. The user also does not see how fast open items increase or which items wait longest.
- Evidence: no research run is stored today, and on 2026-12-14 only 15 of 179 recorded items (about 8 percent) are closed. No hook watches the Skill tool (`plugins/sdlc/hooks/hooks.json`), and the plugin deletes a closed wait record (`internal/attention/attention.go`).
- Why now: the user asked for research that preplan and plan can use, and for stats about plugin use. Both preplan topic files passed every guardrail check.

## What Changes

| Area | Before | After |
|---|---|---|
| Research | no skill, no stored file | `/sdlc:research <question>` writes one checked research file under `.sdlc-v2/research/` |
| MCP tools | 35 tools | 36 tools: the new `research` tool with the actions `context`, `write`, `note`, `merge` and `check` |
| Local config | no research key | `[research] maxParallelWorkers`, 1 to 8, default 4 |
| `/sdlc:preplan` | writes each answer | offers a research run when an answer needs outside facts, and notes the research file |
| `/sdlc:plan` Step 1 | explorers read the codebase | also asks one question, then runs research for outside facts and records an `RS<n>` evidence item |
| Hooks | no record of skill starts or closed waits | a new `record-skill-usage` hook writes `usage.jsonl`. The wait hooks write `waits.jsonl` |
| Run history | one row with the total time | plan and ship rows also hold `phases`. Ship rows hold `issues` |
| Dashboard | five tabs | seven tabs: Research and Stats added, two new POST routes and `GET /api/stats` |
| `dashboard_card` | `runId` or `topic` | exactly one of `runId`, `topic`, `research` |
| Stats | no skill | `/sdlc:stats` opens the Stats tab and offers the deferred skill |
| Docs and site | no research or stats pages | pages for both skills, research as an optional workflow step |

Research in the workflow, after the change:

```mermaid
flowchart TB
  A1["/sdlc:preplan"]:::changed --> A2["/sdlc:research (optional)"]:::new
  A1 --> A3["/sdlc:plan"]:::changed
  A2 --> A3
  A3 --> A4["/sdlc:ship"]
  A2 --> F1[".sdlc-v2/research/DATE-SLUG.md"]:::new
  F1 --> D1["dashboard Research tab"]:::new
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
  classDef changed fill:#8a6d00,stroke:#4a3a00,color:#ffffff,stroke-width:2px
```

Usage data, after the change:

```mermaid
flowchart TB
  S1[Skill starts] --> H1["record-skill-usage hook writes usage.jsonl"]:::new
  H1 --> S2[Skill works]
  S2 --> H2["wait hooks write waits.jsonl"]:::new
  H2 --> S3[Plan or ship ends]
  S3 --> R1["runs.jsonl row with phases, wait time and issues"]:::changed
  R1 --> T1["GET /api/stats and the Stats tab"]:::new
  classDef new fill:#1f7a3a,stroke:#0b3d1c,color:#ffffff,stroke-width:2px
  classDef changed fill:#8a6d00,stroke:#4a3a00,color:#ffffff,stroke-width:2px
```

## Capabilities

### New Capabilities

- `tool-research`: the `research` MCP tool owns the research file, its notes folder, the merge and the tool checks.
- `skill-research`: the `sdlc:research` skill plans sub-questions, starts the workers, runs the checks and returns 5 lines to a caller.
- `skill-stats`: the `sdlc:stats` skill opens the Stats tab and offers the deferred skill.
- `hook-skill-usage`: the `record-skill-usage` hook writes one usage record for each skill start of this plugin.

### Modified Capabilities

- `pipeline-dashboard`: the Research tab, the Stats tab, the research routes and `GET /api/stats`. The Activity tab gets a Research box, and the tab row wraps below 1240 px.
- `tool-dashboard`: the `tab` input takes `research` and `stats`.
- `tool-dashboard-card`: the `research` input, the research card and the masked `topic` of a research card.
- `skill-preplan`: the research offer in Step 3, the reply routes, the `Research:` note and two bullets, and one sub-agent exception.
- `skill-plan`: the research question in Step 1, the `RS<n>` evidence item and its resume rule.
- `hook-attention-records`: the closed-wait log, the session-start and session-end log and the 12-month prune.
- `hook-record-user-input`: the answer hook and the prompt hook append one wait log line for each wait record that they delete.
- `tool-plan-mark`: the `done` row holds one `plan` phase with its wait time.
- `tool-ship-state`: the `history_record` ship row holds phases and issues.
- `worktree-state-links`: `research/` joins the linked entries.
- `tool-setup-write-sections`: a `research` section goes to `local.toml`.
- `product-site`: research as an optional workflow step, a research feature page and a stats claim.

## Impact

| Path | Kind | Change |
|---|---|---|
| `internal/tools/research.go`, `research_store.go`, `research_config.go`, `research_notes.go`, `research_check.go` | MCP tool | new `research` tool |
| `cmd/sdlc/main.go`, `tests/integration/mcp_stdio_test.go` | MCP tool | register the tool, 36 tools |
| `plugins/sdlc/schemas/sdlc-local.schema.json`, `plugins/sdlc/templates/local.toml`, `internal/config/config.go` | schema | `research.maxParallelWorkers` |
| `internal/paths/paths.go` | schema | `research` linked state entry |
| `internal/history/usage.go`, `waits.go`, `phases.go`, `history.go` | schema | usage log, wait log, `phases` and `issues` row fields |
| `internal/hooks/skill_usage.go`, `plugins/sdlc/hooks/hooks.json` | hook | new `record-skill-usage` hook |
| `internal/attention/attention.go`, `internal/hooks/attention_hooks.go`, `internal/hooks/session_start.go` | hook | wait log writers and prune |
| `internal/tools/plan.go`, `internal/tools/ship_state.go` | MCP tool | phases and issues in history rows |
| `internal/tools/dashboard.go`, `dashboard_research*.go`, `dashboard_stats*.go`, `dashboard_card*.go`, `internal/dashboard/web/server.go` | MCP tool | tabs, research data, routes, stats route, research card |
| `internal/dashboard/web/static/*` | template | Research and Stats tabs, `stats-view.js` |
| `plugins/sdlc/skills/research/SKILL.md`, `plugins/sdlc/skills/stats/SKILL.md` | skill | new skills |
| `plugins/sdlc/skills/preplan/SKILL.md`, `plugins/sdlc/skills/plan/SKILL.md` | skill | research callers |
| `docs/skills/research.md`, `docs/skills/research/*.md`, `docs/skills/stats.md`, `docs/dashboard.md`, `docs/skills/README.md`, `README.md` | doc | new and changed pages |
| `site/src/data/workflow.mjs`, `features.mjs`, `benefits.mjs`, `site/src/components/WorkflowSteps.astro`, `site/src/pages/index.astro` | doc | site workflow, feature and benefit |

- Design: [design.md](design.md). Tasks: [tasks.md](tasks.md).
- Failure audience of research: false facts in plans, lost or double findings, a worker limit that spends too many tokens, a skipped approval.
- Failure audience of stats: a usage write that disturbs normal work, wrong counts, private data in a record.
