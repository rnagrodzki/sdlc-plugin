# Tasks

Dependencies of the task groups:

```mermaid
flowchart LR
  G1["1. Release rule"] --> G2["2. Setup guidance"]
  G1 --> G4["4. Setup page"]
  G3["3. Instruction lists on the server"] --> G4
  G2 --> G5["5. Docs, site and skill texts"]
  G4 --> G5
```

## 1. Release rule

- [ ] 1.1 Add the "releases off" rule, its case file and the changed check in internal/config/config.go — verify: `go test ./internal/config/ && go test ./internal/tools/ -run 'PrPrepare|DashboardSetup|TestTemplate|SetupWriteSections|Migrate'` <!-- ref:1-1-add-the-releases-off-rule-its-case-f-0883d2 -->
- [ ] 1.2 Read `[version]` when `releaseIntent` is absent, and change the texts, in internal/tools/pr.go and internal/tools/ship.go — verify: `go test ./internal/tools/ -run 'Release|PrPrepare|PRPrepare|Ship'` <!-- ref:1-2-read-version-when-releaseintent-is-a-81537c -->
- [ ] 1.3 End with code 0 when releases are off in .github/scripts/release-on-main.cjs and internal/tools/payloads/release-on-main.cjs — verify: `node --test .github/scripts/__tests__/release-on-main-changelog.test.cjs .github/scripts/__tests__/release-on-main-no-shell.test.cjs && go test ./internal/tools/ -run TestPayloads` <!-- ref:1-3-end-with-code-0-when-releases-are-of-f8a724 -->
- [ ] 1.4 Refuse the promotion when releases are off in .github/scripts/promote-release.cjs and internal/tools/payloads/promote-release.cjs — verify: `node --test .github/scripts/__tests__/promote-release-guard.test.cjs && go test ./internal/tools/ -run TestPayloads` <!-- ref:1-4-refuse-the-promotion-when-releases-a-101bbe -->
- [ ] 1.5 Create no missing CI file and report none as missing when releases are off in internal/tools/scaffold.go — verify: `go test ./internal/tools/ -run 'Scaffold|CIScriptDrift|DashboardSetupSave|SetupPrepare|Validate'` <!-- ref:1-5-create-no-missing-ci-file-and-report-d4359e -->

## 2. Setup guidance

- [ ] 2.1 Correct the texts of the release choices in internal/setupmeta/effects.go and internal/setupmeta/sections.go — verify: `go test ./internal/setupmeta/` <!-- ref:2-1-correct-the-texts-of-the-release-cho-e60edb -->
- [ ] 2.2 Ask first if the repo makes releases, and write the correct version shape, in plugins/sdlc/skills/setup/SKILL.md — verify: `go test ./internal/skillcheck/...` <!-- ref:2-2-ask-first-if-the-repo-makes-releases-e97909 -->

## 3. Instruction lists on the server

- [ ] 3.1 Export one parser for a decoded section in internal/config/instructions.go — verify: `go test ./internal/config/ -run Instruction` <!-- ref:3-1-export-one-parser-for-a-decoded-sect-d48d14 -->
- [ ] 3.2 Return the instruction lists in the setup state in internal/tools/dashboard_setup_instructions.go — verify: `go test ./internal/tools/ -run 'DashboardSetupState|SetupInstruction'` <!-- ref:3-2-return-the-instruction-lists-in-the-702aef -->
- [ ] 3.3 Check and write changed instruction lists in internal/tools/dashboard_setup_instructions_write.go — verify: `go test -tags integration ./internal/tools/ ./internal/dashboard/web/ -run 'Setup'` <!-- ref:3-3-check-and-write-changed-instruction-3e3804 -->

## 4. Setup page

- [ ] 4.1 Add the page helpers for the release state and the instruction changes in internal/dashboard/web/static/setup-view.js — verify: `node --test internal/dashboard/web/testdata/setup-view.test.cjs` <!-- ref:4-1-add-the-page-helpers-for-the-release-2e2aa4 -->
- [ ] 4.2 Show the release status, its button and the intent note in internal/dashboard/web/static/setup.js — verify: `go test -tags integration ./internal/dashboard/web/ -run 'TestBrowserE2E_Setup|TestStatic'` <!-- ref:4-2-show-the-release-status-its-button-a-6b876f -->
- [ ] 4.3 Show the instruction cards and the editor in internal/dashboard/web/static/setup.js — verify: `go test -tags integration ./internal/dashboard/web/ -run 'TestBrowserE2E_Setup|TestStatic' && go test -tags integration ./internal/config/ ./internal/tools/ -run 'Tip|Template|Migrate'` <!-- ref:4-3-show-the-instruction-cards-and-the-e-08261f -->

## 5. Docs, site and skill texts

- [ ] 5.1 Document releases off in docs/versioning.md and the pages of pr, ship and setup in docs/skills/ — verify: `git grep -nE "[Aa]t least one of .tag.enabled" docs/` gives no line <!-- ref:5-1-document-releases-off-in-docs-versio-0014c9 -->
- [ ] 5.2 Document the release status and the instruction editor in docs/dashboard.md and docs/instructions.md — verify: `go test ./internal/skillcheck/...`, and `git grep -nE "files by hand|these options by hand" docs/` gives no line about `[instructions]` <!-- ref:5-2-document-the-release-status-and-the-473a6a -->
- [ ] 5.3 Add two claims in site/src/data/features.mjs — verify: `task site:test && task site:build` <!-- ref:5-3-add-two-claims-in-site-src-data-feat-34de22 -->
- [ ] 5.4 Correct the release intent texts in plugins/sdlc/skills/pr/SKILL.md, plugins/sdlc/skills/openspec-save/SKILL.md, plugins/sdlc/skills/ship/reference.md and docs/skills/openspec-save.md — verify: `go test ./internal/skillcheck/...` <!-- ref:5-4-correct-the-release-intent-texts-in-9303f5 -->
