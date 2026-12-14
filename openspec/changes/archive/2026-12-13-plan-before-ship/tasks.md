# Tasks

Group order:

```mermaid
flowchart LR
  G1["1. Shared check"] --> G2["2. Tools"]
  G2 --> G3["3. Skills"]
  G3 --> G4["4. Shared docs"]
  G2 --> G5["5. End-to-end test"]
```

## 1. Shared check

- [x] 1.1 Add a task heading to the test plans in internal/tools/ — verify: go test -tags integration ./internal/tools <!-- ref:1-1-add-a-task-heading-to-the-test-plans-7d4b7d -->
- [x] 1.2 Write the shared plan check and its case table in internal/tools/plan_source.go — verify: go test -tags integration ./internal/tools -run 'PlanSource|Preplan' <!-- ref:1-2-write-the-shared-plan-check-and-its-d4f9da -->
- [x] 1.3 Add the plan_source action and its descriptions in internal/tools/validators.go — verify: go test -tags integration ./internal/tools -run 'PlanSource|Validat|PlanGates' <!-- ref:1-3-add-the-plan-source-action-and-its-d-4a118b -->

## 2. Tools

- [x] 2.1 Refuse a file that is not a plan in internal/tools/ship.go — verify: go test -tags integration ./internal/tools -run 'ShipPrepare|Ship' <!-- ref:2-1-refuse-a-file-that-is-not-a-plan-in-50239c -->
- [x] 2.2 Refuse a file that is not a plan in internal/tools/execute_waves.go — verify: go test -tags integration ./internal/tools -run 'WaveCompute' <!-- ref:2-2-refuse-a-file-that-is-not-a-plan-in-dd010b -->
- [x] 2.3 Refuse a file that is not a plan in the init action in internal/tools/execute_state.go — verify: go test -tags integration ./internal/tools -run 'ExecState_Init|ExecuteInit|PlanPrepare_FromOpenspec|Staging' <!-- ref:2-3-refuse-a-file-that-is-not-a-plan-in-975f55 -->

## 3. Skills

- [x] 3.1 Add the plan file check and its docs in plugins/sdlc/skills/ship/SKILL.md — verify: go test -tags integration ./internal/skillcheck && task site:test <!-- ref:3-1-add-the-plan-file-check-and-its-docs-d95cde -->
- [x] 3.2 Add the plan file check and its docs in plugins/sdlc/skills/execute/SKILL.md — verify: go test -tags integration ./internal/skillcheck && task site:test <!-- ref:3-2-add-the-plan-file-check-and-its-docs-e2b4cc -->
- [x] 3.3 Add the next-step message and its docs in plugins/sdlc/skills/preplan/SKILL.md — verify: go test -tags integration ./internal/skillcheck && task site:test <!-- ref:3-3-add-the-next-step-message-and-its-do-4fd895 -->

## 4. Shared docs

- [x] 4.1 Update the plan file rows in docs/getting-started.md, docs/skills/execute/flags-and-configuration.md and docs/internal/plan-architecture.md — verify: task site:install && task site:test <!-- ref:4-1-update-the-plan-file-rows-in-docs-ge-5032f7 -->

## 5. End-to-end test

- [x] 5.1 Add the test of the four calls in tests/integration/plan_source_flow_test.go — verify: go test -tags integration ./tests/integration -run PlanSource <!-- ref:5-1-add-the-test-of-the-four-calls-in-te-73ffaa -->
