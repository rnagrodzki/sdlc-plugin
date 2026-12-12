# Proposal

## Why

- Problem: the release scripts join tag names, tag prefixes and configured paths into one command line that a shell runs. A person who can push a tag or merge a config change can run commands in a job with write access.
- Evidence: issue #110. Reproduced with the RC tag `v1.4.10-rc2$(touch${IFS}PWNED_TAG)` and the changelog path `C$(touch PWNED_PATH).md` (`internal/tools/payloads/promote-release.cjs:587-603`, `:750`, `:790-793`). The same script also leaves the RC changelog cleanup out of the commit when the final heading exists (`:778-785`).
- Why now: an automated review of a project that uses the scripts reported the problems. The current spec asks only for quotes around each ref, and quotes do not stop `$(...)`.

## What Changes

| Area | Before | After |
|---|---|---|
| Commands in `promote-release.cjs`, `release-on-main.cjs`, `verify-release-intent.cjs` | one command line, read by a shell | program name plus argument list, no shell |
| RC tag match | `v1.3.0-rc7-test` counts as RC 7 in some steps | only `<prefix>X.Y.Z-rc<digits>` counts, in each step |
| Changelog in a promotion | RC cleanup is lost when the final heading exists | the promotion commit always contains the cleanup |
| Load of `verify-release-intent.cjs` in a test | the script starts at once | the script starts only when it is the program |
| Script versions | promote 10, release-on-main 10, verify 4 | 11, 11, 5. `/setup` reports installed copies as `outdated` |

Flow of a promotion after the change (changed steps marked):

```mermaid
flowchart TD
  A["SDLC Promote Release workflow"] --> B["find RC tags with the strict pattern"]
  B --> C["read notes of each RC tag, no shell"]
  C --> D["remove RC entries and add the final entry if absent"]
  D --> E["stage the changelog in each case"]
  E --> F{"staged diff empty?"}
  F -- no --> G["commit and push the bump"]
  F -- yes --> H["push the final tag at the RC commit"]
  G --> H
  class B,C,E changed
  classDef changed fill:#8a6d00,stroke:#4a3a00,color:#ffffff,stroke-width:2px
```

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `release-ci-payloads`: the rule for refs in git and gh commands changes from quotes to no shell. New rules for the RC tag match and for the RC changelog cleanup.

## Impact

| Path | Kind | Change |
|---|---|---|
| `internal/tools/payloads/promote-release.cjs` | CI | no shell, one strict RC list, changelog always staged, version 11 |
| `internal/tools/payloads/release-on-main.cjs` | CI | no shell, strict RC number, version 11 |
| `internal/tools/payloads/verify-release-intent.cjs` | CI | no shell, strict RC number, guard for `main()`, version 5 |
| `.github/scripts/` | CI | byte-identical copies of the three scripts, new and changed tests in `__tests__/` |
| `internal/tools/scaffold_payloads_test.go` | CI | test against a shell in the payload scripts |
| `docs/versioning.md` | doc | RC tag form and changelog cleanup |
