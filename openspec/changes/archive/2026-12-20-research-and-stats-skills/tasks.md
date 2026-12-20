# Tasks

Group dependencies. Each group holds a range of plan tasks in plan order.

```mermaid
flowchart LR
  G1["1. Stores and config"] --> G2["2. Dashboard page, research tool, card and hooks"]
  G1 --> G3["3. Research actions, history rows and stats"]
  G2 --> G3
  G2 --> G4["4. Skills"]
  G3 --> G4
  G1 --> G5["5. Docs and site"]
  G2 --> G5
  G3 --> G5
  G4 --> G5
```

## 1. Stores and config

- [x] 1.1 Add the research file store (plan Task 1) in internal/tools/research_store.go — verify: go test ./internal/paths/ ./internal/tools/ -run 'TestResearchStore|TestStateEntryListsCoverEveryEntry' <!-- ref:1-1-add-the-research-file-store-plan-tas-1e3eb5 -->
- [x] 1.2 Add the research worker limit config key (plan Task 2) in plugins/sdlc/schemas/sdlc-local.schema.json — verify: go test -tags integration ./internal/setupmeta/ ./internal/config/ ./internal/tools/ -run 'TestSchemaKeys_CoveredByFormOrDelegated|TestLocalSchemaSync|TestSchemaSync|TestSchema_ResearchMaxParallelWorkers|TestSetupWriteSections_ResearchKeyWritten|TestPayloads_SchemaChecksums|TestTemplate_' <!-- ref:1-2-add-the-research-worker-limit-config-68a245 -->
- [x] 1.3 Add the worker limit resolver (plan Task 3) in internal/tools/research_config.go — verify: go test ./internal/tools/ -run 'TestResolveResearch' <!-- ref:1-3-add-the-worker-limit-resolver-plan-t-752bba -->
- [x] 1.4 Add the usage and wait log store (plan Task 4) in internal/history/usage.go — verify: go test ./internal/history/ -run 'TestUsage|TestWaits|TestPrune|TestLastUsage' <!-- ref:1-4-add-the-usage-and-wait-log-store-pla-894fb6 -->
- [x] 1.5 Add the run history phase and issue fields (plan Task 5) in internal/history/history.go — verify: go test ./internal/history/ -run 'TestRunRecord|TestPhaseWait', then go test ./internal/tools/ -run 'TestPrepareOrchestrator' <!-- ref:1-5-add-the-run-history-phase-and-issue-286030 -->

## 2. Dashboard page, research tool, card and hooks

- [x] 2.1 Add the Research and Stats tabs to the page structure (plan Task 6) in internal/dashboard/web/static/index.html — verify: go test ./internal/tools/ ./internal/dashboard/web/ -run 'TestDashboardTabsMatchPage|TestDashboardInEnumsMatchLists|TestStaticIndex|TestDashboard', then node --test internal/dashboard/web/testdata/view.test.cjs, then go test -tags integration ./internal/dashboard/web/ -run 'TestBrowserE2E_Narrow|TestBrowserE2E_Vertical' <!-- ref:2-1-add-the-research-and-stats-tabs-to-t-e391af -->
- [x] 2.2 Add the research tool with the context and write actions (plan Task 7) in internal/tools/research.go — verify: go test ./internal/tools/ -run 'TestResearch|TestEveryToolMatchesItsAnnotationDecision|TestMCPToolParameterDescriptions' <!-- ref:2-2-add-the-research-tool-with-the-conte-5415de -->
- [x] 2.3 Add the dashboard research data (plan Task 8) in internal/tools/dashboard_research.go — verify: go test ./internal/tools/ ./internal/dashboard/web/ -run 'TestDashboardResearch|TestDashboardFixture', then node --test internal/dashboard/web/testdata/view.test.cjs <!-- ref:2-3-add-the-dashboard-research-data-plan-cdf80d -->
- [x] 2.4 Add the dashboard research status and delete routes (plan Task 9) in internal/tools/dashboard_research_actions.go — verify: go test ./internal/tools/ ./internal/dashboard/web/ -run 'TestDashboardResearchStatus|TestDashboardResearchDelete|TestDashboardResearchRoutesPreplanParity|TestHandler_Routes|TestHandler_GuardMutation|TestHandler_ServeWriteRepoLengthLimit|TestClearCache|TestWithToolRoutes' <!-- ref:2-4-add-the-dashboard-research-status-an-d3e946 -->
- [x] 2.5 Add the research card (plan Task 10) in internal/tools/dashboard_card_research.go — verify: go test ./internal/tools/ -run 'TestDashboardCard', then node --test internal/dashboard/web/testdata/card_view.test.cjs <!-- ref:2-5-add-the-research-card-plan-task-10-i-c53bc6 -->
- [x] 2.6 Add the skill usage hook (plan Task 11) in internal/hooks/skill_usage.go — verify: go test ./internal/hooks/ -run 'TestRecordSkillUsage|TestHooksJSON' <!-- ref:2-6-add-the-skill-usage-hook-plan-task-1-59cada -->
- [x] 2.7 Draw the Research tab and the Research box (plan Task 12) in internal/dashboard/web/static/render.js — verify: node --test internal/dashboard/web/testdata/view.test.cjs, then go test ./internal/dashboard/web/ -run 'TestResearchStatusMenuParity|TestStaticJS' <!-- ref:2-7-draw-the-research-tab-and-the-resear-5a4936 -->
- [x] 2.8 Add the wait log writers (plan Task 13) in internal/attention/attention.go — verify: go test ./internal/attention/ ./internal/hooks/ -run 'TestDelete|TestWaitKind|TestCloseSessionWaits|TestSessionStart_WaitLog' <!-- ref:2-8-add-the-wait-log-writers-plan-task-1-1da000 -->

## 3. Research actions, history rows and stats

- [x] 3.1 Add the research note and merge actions (plan Task 14) in internal/tools/research_notes.go — verify: go test ./internal/tools/ -run 'TestResearchNote|TestResearchMerge|TestResearchSubQuestions|TestResearchPreplanParity' <!-- ref:3-1-add-the-research-note-and-merge-acti-a9bba3 -->
- [x] 3.2 Add the plan phase to the plan history row (plan Task 15) in internal/tools/plan.go — verify: go test ./internal/tools/ -run 'TestPlanMark_PlanTiming' <!-- ref:3-2-add-the-plan-phase-to-the-plan-histo-43e0ed -->
- [x] 3.3 Add phases and issues to the ship history row (plan Task 16) in internal/tools/ship_state.go — verify: go test ./internal/tools/ -run 'TestShipState_HistoryRecord' <!-- ref:3-3-add-phases-and-issues-to-the-ship-hi-5b659c -->
- [x] 3.4 Add the stats data and the GET /api/stats route (plan Task 17) in internal/tools/dashboard_stats.go — verify: go test ./internal/tools/ ./internal/dashboard/web/ -run 'TestDashboardStats|TestHandler_Routes|TestWithToolRoutes' <!-- ref:3-4-add-the-stats-data-and-the-get-api-s-359164 -->
- [x] 3.5 Register the research tool and update the tool lists (plan Task 18) in cmd/sdlc/main.go — verify: go test -tags integration ./tests/integration/ ./internal/skillcheck/ -run 'TestMCPStdio|TestSkill', then manual: /reload-plugins, then one research context call <!-- ref:3-5-register-the-research-tool-and-updat-9529a2 -->
- [x] 3.6 Add the research check action (plan Task 19) in internal/tools/research_check.go — verify: go test ./internal/tools/ -run 'TestResearchCheck|TestResearchPreplanParity' <!-- ref:3-6-add-the-research-check-action-plan-t-7b4bc3 -->
- [x] 3.7 Draw the Stats tab (plan Task 20) in internal/dashboard/web/static/stats-view.js — verify: node --test internal/dashboard/web/testdata/stats-view.test.cjs internal/dashboard/web/testdata/view.test.cjs, then go test ./internal/dashboard/web/ -run 'TestStaticIndex|TestStaticJS|TestStaticJS_NoHTMLStringSinks|TestStaticCSS', then manual: the variant sweep grep of the plan Contract <!-- ref:3-7-draw-the-stats-tab-plan-task-20-in-i-76ba03 -->

## 4. Skills

- [x] 4.1 Write the research skill (plan Task 21) in plugins/sdlc/skills/research/SKILL.md — verify: go test ./internal/skillcheck/ -run 'TestResearchSkill|TestSkillFlagParity', then manual: the exit walk table after /reload-plugins <!-- ref:4-1-write-the-research-skill-plan-task-2-875ec3 -->
- [x] 4.2 Write the stats skill (plan Task 22) in plugins/sdlc/skills/stats/SKILL.md — verify: go test ./internal/skillcheck/ -run 'TestStatsSkill|TestSkillFlagParity' <!-- ref:4-2-write-the-stats-skill-plan-task-22-i-f2ff45 -->
- [x] 4.3 Add the research call to preplan (plan Task 23) in plugins/sdlc/skills/preplan/SKILL.md — verify: go test ./internal/skillcheck/ ./internal/tools/ -run 'TestPreplan|TestSkillFlagParity', then go test ./internal/skillcheck/, then manual: the reply walk table after /reload-plugins <!-- ref:4-3-add-the-research-call-to-preplan-pla-846f6e -->
- [x] 4.4 Add the research call to plan (plan Task 24) in plugins/sdlc/skills/plan/SKILL.md — verify: go test ./internal/skillcheck/ -run 'TestPlanSkill|TestSkillFlagParity', then go test ./internal/skillcheck/, then manual: the reply walk table after /reload-plugins <!-- ref:4-4-add-the-research-call-to-plan-plan-t-de63f9 -->

## 5. Docs and site

- [x] 5.1 Write the research docs pages (plan Task 25) in docs/skills/research.md — verify: task site:test <!-- ref:5-1-write-the-research-docs-pages-plan-t-6eac94 -->
- [x] 5.2 Write the stats page and update the dashboard docs (plan Task 26) in docs/skills/stats.md — verify: task site:test <!-- ref:5-2-write-the-stats-page-and-update-the-911499 -->
- [x] 5.3 Add the stats rows to the skills index and the tool count to the README (plan Task 27) in docs/skills/README.md — verify: task site:build <!-- ref:5-3-add-the-stats-rows-to-the-skills-ind-1dddd8 -->
- [x] 5.4 Add research as an optional step to the site workflow map (plan Task 28) in site/src/data/workflow.mjs — verify: task site:test, then task site:build, then manual: grep -c '>optional</span>' site/dist/index.html prints 1 <!-- ref:5-4-add-research-as-an-optional-step-to-4a8788 -->
- [x] 5.5 Add the research feature, the research benefit and the stats claim (plan Task 29) in site/src/data/features.mjs — verify: task site:test <!-- ref:5-5-add-the-research-feature-the-researc-51825a -->
