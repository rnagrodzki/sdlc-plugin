# release-commits Specification

## Purpose

Release tags sit on commits whose version file names the tag version, so skill files, `plugin.json` and the binary built from the tag name one version.

## Requirements

### Requirement: Release commit switch
The config key `version.versionFile.releaseCommit` SHALL default to `false`, and the config SHALL refuse `true` unless `version.versionFile.enabled` and `version.tag.enabled` are both `true`.

#### Scenario: Key absent
- **WHEN** `.sdlc-v2/config.toml` has no `releaseCommit` key
- **THEN** the config loads `releaseCommit` as `false`

#### Scenario: Non-bool value
- **WHEN** the key holds the string `"true"`
- **THEN** the config loads `releaseCommit` as `false`

#### Scenario: Bad pair
- **WHEN** `releaseCommit = true` and `version.versionFile.enabled = false`
- **THEN** the load fails with `config: version.versionFile.releaseCommit = true needs version.versionFile.enabled = true and version.tag.enabled = true. Set both to true, or set releaseCommit to false`

#### Scenario: Bad pair in a release script
- **WHEN** `release-on-main.cjs` or `promote-release.cjs` reads a bad pair
- **THEN** the script exits 1 with the same text before any write and before the releases-off exit

### Requirement: Release commit shape
A release commit SHALL change only the version file of its parent, SHALL have the subject `release: <tag>` and SHALL carry the trailer `Sdlc-Release-Source: <40-hex source sha>`.

#### Scenario: Commit built with git plumbing
- **WHEN** the script makes a release commit on `parentSha`
- **THEN** the commit parent is `parentSha`
- **THEN** the tree differs from the parent tree only in the version file, with the same file mode
- **THEN** HEAD and the working tree do not change

### Requirement: RC release commit
With the switch on, an RC merge SHALL tag a release commit on the merge commit, and `main` SHALL NOT move.

#### Scenario: RC merge
- **WHEN** a PR with an RC label merges and `releaseCommit = true`
- **THEN** a release commit on the merge commit sets the version file to `X.Y.Z-rcN`
- **THEN** the tag `vX.Y.Z-rcN` goes on the release commit
- **THEN** only `refs/tags/vX.Y.Z-rcN` is pushed

#### Scenario: RC re-run
- **WHEN** Release on Main runs again for the same merge commit
- **THEN** the run reuses the RC tag whose source is that merge commit and makes no new tag

#### Scenario: Switch off
- **WHEN** `releaseCommit = false`
- **THEN** every tag goes where it goes today

### Requirement: Final release commit
With the switch on, each final release SHALL tag a commit whose version file names the final version.

#### Scenario: Promote
- **WHEN** `promote-release.cjs` promotes `rcSha` and `releaseCommit = true`
- **THEN** the tag goes on a release commit on `rcSha` with the final version
- **THEN** the bookkeeping commit on `main` is made as today

#### Scenario: Direct final with method push
- **WHEN** a final release runs with `method = "push"`
- **THEN** the tag goes on the bump commit

#### Scenario: Direct final with method pr
- **WHEN** a final release runs with `method = "pr"`
- **THEN** the tag goes on a release commit on top of the merge commit

### Requirement: Source commit chain rule
The release scripts SHALL resolve the source commit of a tag by the `Sdlc-Release-Source` trailer, for at most 5 hops (`RELEASE_CHAIN_MAX_HOPS`).

#### Scenario: Chain resolves
- **WHEN** a chain has 5 hops
- **THEN** `resolveSourceCommit` returns the first commit with no trailer

#### Scenario: Chain too long
- **WHEN** a chain has 6 hops
- **THEN** `resolveSourceCommit` throws an Error

#### Scenario: Reachability and notes window
- **WHEN** a tag sits on a release commit off `main`
- **THEN** `checkTagState` returns `reachable` when the source commit is on `main`
- **THEN** `collectNotesSinceTag` dates the window from the source commit

### Requirement: Release-flow proof
The test `release-commit-flow.test.cjs` SHALL prove that every tag tree names its own version.

#### Scenario: Full flow
- **WHEN** the test runs RC merge, RC merge, feature merge, promote, RC merge, and two direct finals
- **THEN** for each tag the version file in the tag tree equals the tag version
- **THEN** no RC release commit is an ancestor of `origin/main`
