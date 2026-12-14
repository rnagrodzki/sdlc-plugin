# Tasks

Group order:

```mermaid
flowchart LR
  G1["1. Item store"]
  G2["2. Git and commits"]
  G3["3. Deferred items"]
  G4["4. Failure log"]
  G5["5. Dashboard and removal of the old stores"]
  G6["6. Skills"]
  G7["7. Step order of ship"]
  G8["8. Docs"]
  G9["9. Final tests"]
  G1 --> G2
  G2 --> G3
  G3 --> G4
  G4 --> G5
  G5 --> G6
  G6 --> G7
  G7 --> G8
  G8 --> G9
```

## 1. Item store

- [ ] 1.1 Write the mask and the size limits of item text in internal/items/mask.go — verify: go test -race ./internal/items/ <!-- ref:1-1-write-the-mask-and-the-size-limits-o-4d455e -->
- [ ] 1.2 Write the item file format and its reader in internal/items/item.go — verify: go test -race -tags integration ./internal/items/ ./internal/frontmatter/ ./internal/dimensions/ ./internal/discovery/ ./internal/hooks/ ./internal/tools/ <!-- ref:1-2-write-the-item-file-format-and-its-r-90cb97 -->
- [ ] 1.3 Write create and list of the item store in internal/items/store.go — verify: go test -race -tags integration ./internal/items/ ./internal/paths/ ./internal/history/ ./internal/tools/ <!-- ref:1-3-write-create-and-list-of-the-item-st-263044 -->
- [ ] 1.4 Write delete and save of an item in internal/items/change.go — verify: go test -race ./internal/items/ <!-- ref:1-4-write-delete-and-save-of-an-item-in-dbe3b7 -->

## 2. Git and commits

- [ ] 2.1 Add the ignore rule and its check in internal/tools/setup.go — verify: go test -tags integration ./internal/gitx/ ./internal/tools/ <!-- ref:2-1-add-the-ignore-rule-and-its-check-in-9b9d74 -->
- [ ] 2.2 Add the second commit for item files in internal/tools/commit_items.go — verify: go test -tags integration ./internal/tools/ ./internal/skillcheck/... <!-- ref:2-2-add-the-second-commit-for-item-files-a99847 -->
- [ ] 2.3 Report item files in the commit preparation in internal/tools/commit.go — verify: go test -tags integration ./internal/tools/ ./internal/skillcheck/... <!-- ref:2-3-report-item-files-in-the-commit-prep-65769d -->
- [ ] 2.4 Exclude item files from wave commits, base sync and review in internal/tools/commit_items.go — verify: go test -tags integration ./internal/tools/ ./internal/skillcheck/... <!-- ref:2-4-exclude-item-files-from-wave-commits-a00291 -->

## 3. Deferred items

- [ ] 3.1 Collect the tests of the deferred store in internal/tools/ship_state_errors_test.go — verify: go test -tags integration ./internal/tools/ <!-- ref:3-1-collect-the-tests-of-the-deferred-st-9d19ae -->
- [ ] 3.2 Move the deferred actions to the item store in internal/tools/deferred_items.go — verify: go test -tags integration ./internal/tools/ ./internal/skillcheck/... <!-- ref:3-2-move-the-deferred-actions-to-the-ite-47c762 -->
- [ ] 3.3 Hold a finding after the pull request in internal/tools/ship_state.go — verify: go test -tags integration ./internal/tools/ ./internal/skillcheck/... <!-- ref:3-3-hold-a-finding-after-the-pull-reques-a6688d -->
- [ ] 3.4 Move issue drafts and the harden manifest to the item store in internal/tools/execute_state.go — verify: go test -tags integration ./internal/tools/ ./internal/skillcheck/... <!-- ref:3-4-move-issue-drafts-and-the-harden-man-2502e5 -->
- [ ] 3.5 Remove the old deferred helpers in internal/tools/ship_state.go — verify: go vet -tags integration ./... && go test -tags integration ./internal/tools/ <!-- ref:3-5-remove-the-old-deferred-helpers-in-i-e9069a -->

## 4. Failure log

- [ ] 4.1 Move the failure log tool to item files in internal/tools/learnings.go — verify: go vet -tags integration ./... && go test -tags integration ./internal/tools/ ./internal/skillcheck/... <!-- ref:4-1-move-the-failure-log-tool-to-item-fi-0ab8a3 -->
- [ ] 4.2 Count log entries from items for the run report in internal/tools/execute_state.go — verify: go test -tags integration ./internal/tools/ ./internal/skillcheck/... <!-- ref:4-2-count-log-entries-from-items-for-the-6fa5cf -->
- [ ] 4.3 Write the failure record of the item package in internal/items/failure.go — verify: go test -tags integration ./internal/items/ ./internal/tools/ <!-- ref:4-3-write-the-failure-record-of-the-item-9fa652 -->
- [ ] 4.4 Write an item for each MCP failure in internal/tools/links.go — verify: go test -tags integration ./internal/telemetry/ ./internal/tools/ ./internal/skillcheck/... <!-- ref:4-4-write-an-item-for-each-mcp-failure-i-86481b -->
- [ ] 4.5 Count items and name the missing ignore rule at session start in internal/hooks/session_start.go — verify: go test -tags integration ./internal/hooks/ <!-- ref:4-5-count-items-and-name-the-missing-ign-6902aa -->

## 5. Dashboard and removal of the old stores

- [ ] 5.1 Add a time limit and the query for items that git holds in internal/execx/execx.go — verify: go test -tags integration ./internal/execx/ ./internal/tools/ <!-- ref:5-1-add-a-time-limit-and-the-query-for-i-9d190d -->
- [ ] 5.2 Write the item functions of the dashboard in internal/tools/dashboard_items.go — verify: go test -tags integration ./internal/tools/ <!-- ref:5-2-write-the-item-functions-of-the-dash-d4f912 -->
- [ ] 5.3 Add the item routes in internal/dashboard/web/item_routes.go — verify: go test -tags integration ./internal/dashboard/web/ <!-- ref:5-3-add-the-item-routes-in-internal-dash-f9fe13 -->
- [ ] 5.4 Add the new fields of the dashboard rows in internal/tools/dashboard_snapshot.go — verify: go test -tags integration ./internal/tools/ && node --test internal/dashboard/web/testdata/view.test.cjs <!-- ref:5-4-add-the-new-fields-of-the-dashboard-cfaec5 -->
- [ ] 5.5 Read the dashboard data from item files in internal/tools/dashboard_activity.go — verify: go test -tags integration ./internal/tools/ ./internal/dashboard/... <!-- ref:5-5-read-the-dashboard-data-from-item-fi-56604a -->
- [ ] 5.6 Add filters, selection and bulk delete to the Activity tab in internal/dashboard/web/static/view.js — verify: node --test internal/dashboard/web/testdata/view.test.cjs <!-- ref:5-6-add-filters-selection-and-bulk-delet-dcb7b3 -->
- [ ] 5.7 Add the edit of an item to the detail viewer in internal/dashboard/web/static/view.js — verify: node --test internal/dashboard/web/testdata/view.test.cjs <!-- ref:5-7-add-the-edit-of-an-item-to-the-detai-9f78ee -->
- [ ] 5.8 Remove the old item routes in internal/dashboard/web/server.go — verify: go vet -tags integration ./... && go test -tags integration ./internal/dashboard/... ./cmd/sdlc/ <!-- ref:5-8-remove-the-old-item-routes-in-intern-7839ef -->
- [ ] 5.9 Remove the old delete of a deferred item in internal/tools/dashboard_delete.go — verify: go vet -tags integration ./... && go test -tags integration ./internal/tools/ <!-- ref:5-9-remove-the-old-delete-of-a-deferred-714b63 -->
- [ ] 5.10 Remove the old log readers of the dashboard in internal/tools/dashboard_delete_learning.go — verify: go vet -tags integration ./... && go test -tags integration ./internal/tools/ <!-- ref:5-10-remove-the-old-log-readers-of-the-d-da1518 -->
- [ ] 5.11 Write the browser test of the Activity tab in internal/dashboard/web/browser_e2e_test.go — verify: go test -v -tags integration ./internal/dashboard/web/ -run 'TestBrowser|TestViewJS' <!-- ref:5-11-write-the-browser-test-of-the-activ-778de6 -->
- [ ] 5.12 Remove the two old stores in internal/history/history.go — verify: go vet -tags integration ./... && go test -tags integration ./... <!-- ref:5-12-remove-the-two-old-stores-in-intern-ac2755 -->

## 6. Skills

- [ ] 6.1 Write the item commit message in the commit skill in plugins/sdlc/skills/commit/SKILL.md — verify: go test -tags integration ./internal/skillcheck/... <!-- ref:6-1-write-the-item-commit-message-in-the-2e0f14 -->
- [ ] 6.2 Change the deferred skill to item files in plugins/sdlc/skills/deferred/SKILL.md — verify: go test -tags integration ./internal/skillcheck/... <!-- ref:6-2-change-the-deferred-skill-to-item-fi-94cc5f -->
- [ ] 6.3 Change the harden skill to item files in plugins/sdlc/skills/harden/SKILL.md — verify: go test -tags integration ./internal/skillcheck/... <!-- ref:6-3-change-the-harden-skill-to-item-file-600d57 -->
- [ ] 6.4 Change the received-review skill to item files in plugins/sdlc/skills/received-review/SKILL.md — verify: go test -tags integration ./internal/skillcheck/... <!-- ref:6-4-change-the-received-review-skill-to-11d680 -->
- [ ] 6.5 Read past failures through the tool in the plan skill in plugins/sdlc/skills/plan/SKILL.md — verify: go test -tags integration ./internal/skillcheck/... <!-- ref:6-5-read-past-failures-through-the-tool-6a58d1 -->
- [ ] 6.6 Change the learning capture of the pr, jira and setup skills in plugins/sdlc/skills/pr/SKILL.md — verify: go test -tags integration ./internal/skillcheck/... <!-- ref:6-6-change-the-learning-capture-of-the-p-71ae38 -->
- [ ] 6.7 Change the execute and dashboard skill texts in plugins/sdlc/skills/execute/SKILL.md — verify: go test -tags integration ./internal/skillcheck/... <!-- ref:6-7-change-the-execute-and-dashboard-ski-621f4e -->

## 7. Step order of ship

- [ ] 7.1 Type the step order in one test file in internal/setupmeta/sections_test.go — verify: go test -tags integration ./internal/setupmeta/ ./internal/tools/ ./internal/hooks/ <!-- ref:7-1-type-the-step-order-in-one-test-file-d9a3a7 -->
- [ ] 7.2 Change the order and the texts of the team config in internal/config/instructions.go — verify: go test -tags integration ./internal/config/ ./internal/setupmeta/ ./internal/shipmeta/ ./internal/tools/ <!-- ref:7-2-change-the-order-and-the-texts-of-th-f521f1 -->
- [ ] 7.3 Move the log step before the pull request in internal/shipmeta/fields.go — verify: go test -tags integration ./internal/shipmeta/ ./internal/setupmeta/ ./internal/config/ ./internal/hooks/ ./internal/tools/ <!-- ref:7-3-move-the-log-step-before-the-pull-re-6908b1 -->
- [ ] 7.4 Commit item files at four points of ship in plugins/sdlc/skills/ship/SKILL.md — verify: go test -tags integration ./internal/skillcheck/... <!-- ref:7-4-commit-item-files-at-four-points-of-0edc50 -->
- [ ] 7.5 Change the labels of the log step in internal/setupmeta/effects.go — verify: go test -tags integration ./internal/shipmeta/ ./internal/setupmeta/ ./internal/tools/ <!-- ref:7-5-change-the-labels-of-the-log-step-in-10c110 -->

## 8. Docs

- [ ] 8.1 Update the docs of the ship pipeline in plugins/sdlc/skills/ship/config-format.md — verify: go test -tags integration ./internal/skillcheck/... ./internal/config/ <!-- ref:8-1-update-the-docs-of-the-ship-pipeline-b230bb -->
- [ ] 8.2 Update the dashboard docs in docs/dashboard.md — verify: go test -tags integration ./internal/skillcheck/... <!-- ref:8-2-update-the-dashboard-docs-in-docs-da-82b543 -->
- [ ] 8.3 Update the product page in site/src/data/features.mjs — verify: task site:test && task site:build <!-- ref:8-3-update-the-product-page-in-site-src-847527 -->
- [ ] 8.4 Update the docs of deferred items and harden in docs/skills/deferred.md — verify: go test -tags integration ./internal/skillcheck/... <!-- ref:8-4-update-the-docs-of-deferred-items-an-832f51 -->
- [ ] 8.5 Update the general docs in README.md — verify: go test -tags integration ./internal/skillcheck/... ./internal/config/ <!-- ref:8-5-update-the-general-docs-in-readme-md-ffc5ab -->
- [ ] 8.6 Update the docs of the commit, pr and received-review skills in docs/skills/commit.md — verify: go test -tags integration ./internal/skillcheck/... <!-- ref:8-6-update-the-docs-of-the-commit-pr-and-a4ceef -->
- [ ] 8.7 Write the contributor page of item files in docs/internal/item-files.md — verify: go test -tags integration ./internal/skillcheck/... ./internal/config/ <!-- ref:8-7-write-the-contributor-page-of-item-f-b51098 -->

## 9. Final tests

- [ ] 9.1 Write the end-to-end test with two branches in tests/integration/item_files_flow_test.go — verify: go test -race -tags integration ./tests/integration/ -run 'TestItemFiles' <!-- ref:9-1-write-the-end-to-end-test-with-two-b-fa6db8 -->
- [ ] 9.2 Search for old names and correct them in .sdlc-v2/review-dimensions/error-handling-review.md — verify: task check <!-- ref:9-2-search-for-old-names-and-correct-the-1cdbb8 -->
