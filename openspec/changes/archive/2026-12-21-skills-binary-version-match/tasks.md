# Tasks

Group order:

```mermaid
flowchart LR
  G1["1. Config and setup"] --> G2["2. Release commits"]
  G2 --> G3["3. Release CI"]
  G1 --> G4["4. Launcher and banner"]
  G3 --> G5["5. Write check and switch"]
  G4 --> G5
  G5 --> G6["6. Docs"]
  G1 --> G5
```

## 1. Config and setup

- [x] 1.1 Add the key `version.versionFile.releaseCommit` and its pair check in `internal/config/config.go`, schema and template — verify: `go test ./... -skip TestSchemaKeys_CoveredByFormOrDelegated` <!-- ref:1-1-add-the-key-version-versionfile-rele-18eaa4 -->
- [x] 1.2 Add the setup form field and version routes for `releaseCommit` in `internal/setupmeta/sections.go` and `plugins/sdlc/skills/setup/SKILL.md` — verify: `go test ./...` <!-- ref:1-2-add-the-setup-form-field-and-version-0b4699 -->

## 2. Release commits

- [x] 2.1 Add release-commit helpers and the chain rule in `.github/scripts/release-on-main.cjs` — verify: `node --test .github/scripts/__tests__/*.test.cjs` <!-- ref:2-1-add-release-commit-helpers-and-the-c-3c15d7 -->
- [x] 2.2 Add the RC and pr-method release-commit paths in `.github/scripts/release-on-main.cjs` — verify: `node --test .github/scripts/__tests__/*.test.cjs` <!-- ref:2-2-add-the-rc-and-pr-method-release-com-e6e6f0 -->
- [x] 2.3 Add the final release commit in `.github/scripts/promote-release.cjs` — verify: `node --test .github/scripts/__tests__/*.test.cjs` <!-- ref:2-3-add-the-final-release-commit-in-gith-378f06 -->
- [x] 2.4 Add the release-flow end-to-end test in `.github/scripts/__tests__/release-commit-flow.test.cjs` — verify: `node --test .github/scripts/__tests__/release-commit-flow.test.cjs` <!-- ref:2-4-add-the-release-flow-end-to-end-test-bca5d1 -->
- [x] 2.5 Add the chain rule to `verify_tag_ancestry` in `internal/tools/scaffold.go` — verify: `go test ./internal/tools/...` <!-- ref:2-5-add-the-chain-rule-to-verify-tag-anc-db6fcc -->

## 3. Release CI

- [x] 3.1 Add the shared release-tag parser in `.github/scripts/release-tags.cjs` — verify: `node --test .github/scripts/__tests__/release-tags.test.cjs` <!-- ref:3-1-add-the-shared-release-tag-parser-in-a7b203 -->
- [x] 3.2 Build RC binaries as GitHub pre-releases in `.github/workflows/release.yml` and `.goreleaser.yaml` — verify: `goreleaser check && goreleaser release --snapshot --clean` <!-- ref:3-2-build-rc-binaries-as-github-pre-rele-5bd69f -->
- [x] 3.3 Dispatch the tag of the run in `.github/workflows/release-dispatch.yml` and `.github/scripts/find-run-tag.cjs` — verify: `node --test .github/scripts/__tests__/find-run-tag.test.cjs` <!-- ref:3-3-dispatch-the-tag-of-the-run-in-githu-31288a -->
- [x] 3.4 Move the `stable` and `rc` branches after publish in `.github/scripts/move-channel-branches.cjs` — verify: `node --test .github/scripts/__tests__/move-channel-branches.test.cjs` <!-- ref:3-4-move-the-stable-and-rc-branches-afte-73fe7c -->
- [x] 3.5 Count stable and RC releases apart in `.github/scripts/release-cleanup.cjs` — verify: `node --test .github/scripts/__tests__/release-cleanup.test.cjs` <!-- ref:3-5-count-stable-and-rc-releases-apart-i-76027a -->

## 4. Launcher and banner

- [x] 4.1 Add the version check after download in `plugins/sdlc/bin/sdlc-launcher.sh` — verify: `bash internal/launcher/launcher_test.sh` <!-- ref:4-1-add-the-version-check-after-download-fc59f0 -->
- [x] 4.2 Show both versions in the banner in `internal/hooks/session_start.go` — verify: `go test ./... -skip TestSchemaKeys_CoveredByFormOrDelegated` <!-- ref:4-2-show-both-versions-in-the-banner-in-d7e478 -->
- [x] 4.3 Accept a `git-subdir` object source in PD4 in `internal/discovery/discovery.go` — verify: `go test ./internal/discovery/... ./internal/tools/...` <!-- ref:4-3-accept-a-git-subdir-object-source-in-f38e95 -->

## 5. Write check and switch

- [x] 5.1 Refuse a bad `releaseCommit` pair on write in `internal/tools/setup_values.go` — verify: `go test ./internal/tools/...` <!-- ref:5-1-refuse-a-bad-releasecommit-pair-on-w-d4c6d0 -->
- [x] 5.2 Switch the marketplace files and repo config in `.claude-plugin/marketplace.json`, `plugins/.claude-plugin/marketplace.json` and `.sdlc-v2/config.toml` — verify: `go test ./...` <!-- ref:5-2-switch-the-marketplace-files-and-rep-8d2888 -->

## 6. Docs

- [x] 6.1 Document the install routes in `README.md`, `docs/getting-started.md` and `docs/local-install.md` — verify: `go test ./internal/skillcheck/...` <!-- ref:6-1-document-the-install-routes-in-readm-418d28 -->
- [x] 6.2 Update the versioning docs and setup reference in `docs/versioning.md` — verify: manual <!-- ref:6-2-update-the-versioning-docs-and-setup-451366 -->
- [x] 6.3 Add the install channels entry in `site/src/data/features.mjs` — verify: `cd site && bun run test` <!-- ref:6-3-add-the-install-channels-entry-in-si-c65a2b -->
