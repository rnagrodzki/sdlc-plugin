# Tasks

Group dependencies (groups with no path between them can run in parallel):

```mermaid
flowchart TD
  G1["1. Config key and shared reader"] --> G2["2. pr_prepare mode"]
  G1 --> G3["3. pr_apply skip"]
  G2 --> G3
  G1 --> G4["4. ship_prepare mode and bump rules"]
  G2 --> G5["5. pr skill Step 1b"]
  G3 --> G5
  G3 --> G6["6. ship skill step 6b"]
  G4 --> G6
  G5 --> G7["7. openspec-save and versioning docs"]
  G1 --> G8["8. Setup form section pr-release"]
  G8 --> G9["9. Setup skill pr-release and pr merge"]
  G8 --> G10["10. Dashboard Setup tab tests"]
  G7 --> G11["11. Dashboard docs"]
  G9 --> G11
  G10 --> G11
  G2 --> G12["12. Parity test of three readers"]
  G3 --> G12
  G4 --> G12
```

## 1. Release intent config key and shared reader

- [ ] 1.1 Add the `[pr] releaseIntent` key ("ask" | "off", default "ask") and the shared parse with its value error in `internal/config/prrelease.go`, `internal/config/prrelease_test.go`, `plugins/sdlc/schemas/sdlc-config.schema.json`, `plugins/sdlc/templates/config.toml`, `internal/config/config_test.go` — verify: `go test ./internal/config/ && go test -tags integration ./internal/config/ && go test ./internal/tools/ -run 'TestTemplate'` <!-- ref:1-1-add-the-pr-releaseintent-key-ask-off-db914c -->

## 2. pr_prepare reports the release intent mode

- [ ] 2.1 Add the `releaseIntentMode` output field, the `[pr]` read with `errors` entries, the "off" `next` text and the tool description in `internal/tools/pr.go`, with `TestPRPrepare_ReleaseIntentMode` in `internal/tools/pr_test.go` — verify: `go test ./internal/tools/ -run 'TestPRPrepare|TestPrPrepare|TestPrBaseBranchConfig'` <!-- ref:2-1-add-the-releaseintentmode-output-fie-26ecca -->

## 3. pr_apply skips the release checks when the value is "off"

- [ ] 3.1 Make `pr_apply` read `[pr] releaseIntent`, skip the release checks with "off", warn once on sent release fields, return `DataError` / `InfraError` before any push or gh call, and update the tool description in `internal/tools/pr.go`, with `TestPRApply_ReleaseIntentOff`, `TestPRApply_ReleaseIntentReadError`, `TestPRApply_ReleaseIntentBadValue` and config stubs in `internal/tools/pr_test.go` — verify: `go test ./internal/tools/ -run 'TestPRApply|TestPrApply|TestReleaseSourceValidation|TestPrBaseBranchConfig'` <!-- ref:3-1-make-pr-apply-read-pr-releaseintent-24df89 -->

## 4. ship_prepare reports the mode and checks the bump inputs

- [ ] 4.1 Add the `[pr]` read, the `releaseIntentMode` output field and state key, the CLI `--bump` error, the local `ship.bump` warning, the dropped `flags.bump`, the "off" `next` text and the tool description in `internal/tools/ship.go`, with `TestShipPrepare_ReleaseIntent` and `TestShipPrepare_ReleaseIntentOff_StateAndReport` in `internal/tools/ship_test.go` — verify: `go test ./internal/tools/ -run 'TestShipPrepare'` <!-- ref:4-1-add-the-pr-read-the-releaseintentmod-2f6940 -->

## 5. pr skill skips Step 1b when the value is "off"

- [ ] 5.1 Add the `PR_CONTEXT.releaseIntentMode` row and the "off" texts of Step 1, Step 1b, Step 5 and Step 6 in `plugins/sdlc/skills/pr/SKILL.md`, and the Step 1b, "Asks the user" and release table rows in `docs/skills/pr.md` and `docs/skills/pr/flags-and-release.md` — verify: `go test ./internal/skillcheck/...` and `grep -n "releaseIntent" docs/skills/pr.md docs/skills/pr/flags-and-release.md` <!-- ref:5-1-add-the-pr-context-releaseintentmode-feda55 -->

## 6. ship skips step 6b and forwards no release fields when the value is "off"

- [ ] 6.1 Add the "off" texts of the step 6b lead, the pr dispatch, the `--resume` handler, the DO NOT list, the release paragraph and the `bump` row in `plugins/sdlc/skills/ship/SKILL.md`, `entry-modes.md`, `reference.md`, `config-format.md`, and the docs rows in `docs/skills/ship/pipeline-steps.md`, `docs/skills/ship/flags.md`, `docs/skills/ship/state-and-trace.md` — verify: `go test ./internal/skillcheck/...` <!-- ref:6-1-add-the-off-texts-of-the-step-6b-lea-f85452 -->

## 7. openspec-save and versioning docs follow the "off" mode

- [ ] 7.1 Add the "off" case to the release lines in `plugins/sdlc/skills/openspec-save/SKILL.md`, `docs/skills/openspec-save.md`, `docs/skills/openspec-save/flags-and-prerequisites.md`, and the subsection "Repos with no release pipeline" in `docs/versioning.md` — verify: `go test ./internal/skillcheck/...` and `grep -rn "releaseIntent" docs/versioning.md docs/skills/openspec-save* plugins/sdlc/skills/openspec-save` <!-- ref:7-1-add-the-off-case-to-the-release-line-14094a -->

## 8. Setup form section pr-release

- [ ] 8.1 Add the section `pr-release` (one enum field `releaseIntent`, options `ask`, `off`) after `pr` and its effects in `internal/setupmeta/sections.go` and `internal/setupmeta/effects.go`, with the count 19 to 20 and `TestPRReleaseSection` in `internal/setupmeta/sections_test.go` and `internal/prtemplate/prtemplate_test.go` — verify: `go test ./internal/setupmeta/... ./internal/prtemplate/... && go test ./internal/tools/ -run 'TestSetup|TestDashboardSetup'` <!-- ref:8-1-add-the-section-pr-release-one-enum-7b7e0e -->

## 9. Setup skill offers pr-release and keeps the other [pr] keys

- [ ] 9.1 Change the counts to 20, add the row state, the summary row, the `pr-release` merge, the keep-every-unset-key rule and the Read failure rows in `plugins/sdlc/skills/setup/SKILL.md`, the docs in `docs/skills/setup.md`, `docs/skills/setup/flags-and-sections.md`, `docs/getting-started.md`, the line keys in `internal/skillcheck/skillcheck_worktree_test.go`, and `TestSetupSkillsPRMergeKeepsKeys` in `internal/skillcheck/skillcheck_setup_test.go` — verify: `go test ./internal/skillcheck/...` <!-- ref:9-1-change-the-counts-to-20-add-the-row-ff8306 -->

## 10. Dashboard Setup tab tests for pr-release

- [ ] 10.1 Make the `pr` card count skip `releaseIntent` in `internal/tools/dashboard_setup.go`, and add the set, reset and refused-value tests and the 11-card browser wait in `internal/tools/dashboard_setup_test.go`, `internal/tools/dashboard_setup_write_test.go`, `internal/dashboard/web/setup_routes_test.go`, `internal/dashboard/web/browser_e2e_test.go` — verify: `go test ./internal/tools/ -run 'TestDashboardSetup' && go test ./internal/dashboard/web/ -run 'TestE2E_SetupSaveAndCreate' && go test -tags integration ./internal/dashboard/web/ -run 'TestBrowserE2E_Setup'` <!-- ref:10-1-make-the-pr-card-count-skip-release-5f9bf7 -->

## 11. Dashboard docs show the new form section

- [ ] 11.1 State 11 cards, 49 fields and the `pr-release` card in `docs/dashboard.md`, and add the setup and Setup tab path sentence in `docs/versioning.md` — verify: `grep -n "11 cards\|49 fields\|pr-release" docs/dashboard.md docs/versioning.md` <!-- ref:11-1-state-11-cards-49-fields-and-the-pr-f1943c -->

## 12. Parity test for the three readers of the setting

- [ ] 12.1 Add `TestReleaseIntentReaders_Parity` that runs each config state through `pr_prepare`, `pr_apply` and `ship_prepare` in `internal/tools/release_intent_parity_test.go`, then run the full suite — verify: `go test ./internal/tools/ -run 'TestReleaseIntentReaders_Parity'`, then `go test ./...` and `task test` at repo root <!-- ref:12-1-add-testreleaseintentreaders-parity-1812d5 -->
