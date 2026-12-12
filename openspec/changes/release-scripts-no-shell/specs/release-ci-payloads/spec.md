# Spec Delta

## MODIFIED Requirements

### Requirement: Ref names validated before git and gh commands
`promote-release.cjs`, `release-on-main.cjs` and `verify-release-intent.cjs` SHALL start each git and gh command as a program with an argument list and no shell, so that a tag name, a tag prefix or a configured file path is never read as command text.

- `promote-release.cjs` and `release-on-main.cjs` SHALL also reject, with exit 1 and before any git write, a branch name they will push to that does not match `^[A-Za-z0-9._/-]+$`.

#### Scenario: Shell characters in the branch name
- **WHEN** `RELEASE_BRANCH` is `main$(id)`
- **THEN** `promote-release.cjs` exits 1 with a message containing `invalid branch name`
- **AND** no `git push` runs

#### Scenario: Command text in an RC tag name
- **WHEN** the tags `v1.4.10-rc1` and `v1.4.10-rc2$(touch${IFS}PWNED)` exist and `promote-release.cjs` runs with level `patch` over stable `v1.4.9`
- **THEN** the script tags `v1.4.10` at the commit of `v1.4.10-rc1`
- **AND** no file `PWNED` exists

#### Scenario: Command text in a configured path
- **WHEN** the configured changelog file is `C$(touch PWNED).md` and `release-on-main.cjs` commits a bump
- **THEN** the pushed commit contains the file `C$(touch PWNED).md`
- **AND** no file `PWNED` exists

#### Scenario: Command text in the tag prefix
- **WHEN** the configured tag prefix is `v$(touch PWNED)` and `verify-release-intent.cjs` checks the target tag
- **THEN** the script prints the literal target tag
- **AND** no file `PWNED` exists

## ADDED Requirements

### Requirement: Only exact RC tags count
`promote-release.cjs`, `release-on-main.cjs` and `verify-release-intent.cjs` SHALL count a tag as a release candidate only when it has the exact form `<prefix>X.Y.Z-rc<digits>`, and SHALL ignore each other tag.

| RC tags of `v1.0.1` | Next RC tag |
|---|---|
| none | `v1.0.1-rc1` |
| `rc1`, `rc2`, `rc7-test` | `v1.0.1-rc3` |
| `rc2`, `rc10` | `v1.0.1-rc11` |
| `rc` | `v1.0.1-rc1` |

#### Scenario: Text after the RC number in a promotion
- **WHEN** the tags `v1.3.0-rc2` and `v1.3.0-rc7-test` exist and `promote-release.cjs` promotes the series `1.3.0`
- **THEN** the final tag is at the commit of `v1.3.0-rc2`
- **AND** the release notes contain no text of `v1.3.0-rc7-test`

#### Scenario: RC numbers with two digits
- **WHEN** the tags `v1.4.10-rc2` and `v1.4.10-rc10` exist and `promote-release.cjs` promotes the series `1.4.10`
- **THEN** the final tag is at the commit of `v1.4.10-rc10`

#### Scenario: Text after the RC number in the next RC number
- **WHEN** the tags `v1.0.1-rc1`, `v1.0.1-rc2` and `v1.0.1-rc7-test` exist above stable `v1.0.0` and a pull request has the label `release:patch-rc`
- **THEN** `verify-release-intent.cjs` prints the target tag `v1.0.1-rc3`

#### Scenario: No exact RC tag
- **WHEN** the only RC tags are `v1.4.10-rc2x` and `v1.4.10-rc`
- **THEN** `promote-release.cjs` exits 1 with a message containing `No RC tags found`
- **AND** no tag is pushed

### Requirement: Promotion commit contains the RC changelog cleanup
When `changelog.enabled` is true, `promote-release.cjs` SHALL include each change of the changelog file in the bump commit, also when the heading of the final version already exists.

| Changelog before the run | Changelog in the pushed commit |
|---|---|
| no final heading, RC entries | final entry, no RC entries |
| final heading and RC entries | same final entry, no RC entries |
| final heading only | no change |

#### Scenario: Final heading and RC entries exist
- **WHEN** the changelog has the heading of `1.4.10` and entries of `1.4.10-rc1`, and the series `1.4.10` is promoted
- **THEN** the pushed changelog has one heading of `1.4.10` with its old text
- **AND** the pushed changelog has no entry of `1.4.10-rc1`
- **AND** `git status --porcelain` prints nothing after the run

#### Scenario: Nothing to change
- **WHEN** no version file is configured, the changelog has the heading of `1.4.10` and no RC entry, and the series `1.4.10` is promoted
- **THEN** the script makes no commit
- **AND** the tag `v1.4.10` is pushed
