# Tasks

Group order:

```mermaid
flowchart LR
  G1["1. Card tool"] --> G3["3. Skills"]
  G2["2. Card view"] --> G4["4. Docs"]
  G3 --> G4
  G1 --> G5["5. End-to-end test"]
```

## 1. Card tool

- [ ] 1.1 Add the plan run card, its text form and the new descriptions in internal/tools/dashboard_card.go — verify: go test ./internal/tools/ && go test ./internal/skillcheck/... <!-- ref:1-1-add-the-plan-run-card-its-text-form-f5872d -->
- [ ] 1.2 Add the preplan topic card in internal/tools/dashboard_card_topic.go and the topic input in internal/tools/dashboard_card.go — verify: go test ./internal/tools/ && go test ./internal/skillcheck/... <!-- ref:1-2-add-the-preplan-topic-card-in-intern-192791 -->

## 2. Card view

- [ ] 2.1 Add the plan rows, the topic rows, the labels and the row overflow fix in internal/tools/dashboard_card.html — verify: node --test internal/dashboard/web/testdata/card_view.test.cjs <!-- ref:2-1-add-the-plan-rows-the-topic-rows-the-d3bd8c -->

## 3. Skills

- [ ] 3.1 Add the run card rule and the card points in plugins/sdlc/skills/plan/SKILL.md — verify: go test ./internal/skillcheck/... <!-- ref:3-1-add-the-run-card-rule-and-the-card-p-01c2da -->
- [ ] 3.2 Add the topic card rule and the card points in plugins/sdlc/skills/preplan/SKILL.md — verify: go test ./internal/skillcheck/... <!-- ref:3-2-add-the-topic-card-rule-and-the-card-b29186 -->

## 4. Docs

- [ ] 4.1 Update the card sections in docs/dashboard.md and the plan and preplan pages under docs/skills/ — verify: go test ./internal/skillcheck/... <!-- ref:4-1-update-the-card-sections-in-docs-das-feb540 -->
- [ ] 4.2 Update the claims in site/src/data/features.mjs, the two pages in docs/internal/ and the purpose line of openspec/specs/tool-dashboard-card/spec.md — verify: task site:test <!-- ref:4-2-update-the-claims-in-site-src-data-f-288c9b -->

## 5. End-to-end test

- [ ] 5.1 Add the plan and topic card test in tests/integration/plan_preplan_card_test.go — verify: go test -tags integration ./tests/integration/ -run TestMCPStdio_PlanPreplanCard <!-- ref:5-1-add-the-plan-and-topic-card-test-in-4513e0 -->
