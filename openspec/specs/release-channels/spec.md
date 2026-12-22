# release-channels Specification

## Purpose

Users install the plugin from a stable, an RC or a local dev route, and each route gets skill files and a binary of one version.

## Requirements

### Requirement: Stable marketplace entry
The root marketplace entry `sdlc` SHALL read `plugins/sdlc` from the protected branch `stable` through a `git-subdir` source.

#### Scenario: Stable install
- **WHEN** a user runs `/plugin install sdlc@sdlc-plugin`
- **THEN** Claude Code copies `plugins/sdlc` from branch `stable`

### Requirement: Dev marketplace
The file `plugins/.claude-plugin/marketplace.json` SHALL define the marketplace `sdlc-plugin-dev` with source `./sdlc`.

#### Scenario: Local dev install
- **WHEN** a maintainer adds the local `plugins` folder as a marketplace and installs `sdlc@sdlc-plugin-dev`
- **THEN** Claude Code uses the local `plugins/sdlc` checkout

### Requirement: RC channel
The static branch `rc-channel` SHALL hold only the marketplace `sdlc-plugin-rc`, which reads `plugins/sdlc` from branch `rc`.

#### Scenario: RC install
- **WHEN** a tester runs `/plugin marketplace add rnagrodzki/sdlc-plugin#rc-channel` and installs `sdlc@sdlc-plugin-rc`
- **THEN** Claude Code copies `plugins/sdlc` from branch `rc`

### Requirement: RC pre-releases
Each RC tag SHALL get a GitHub pre-release with the `sdlc-X.Y.Z-rcN-<os>-<arch>` assets and `checksums.txt`.

#### Scenario: RC tag build
- **WHEN** `release.yml` runs for `v0.8.0-rc1`
- **THEN** goreleaser publishes a release marked as pre-release (`prerelease: auto`)

### Requirement: Dispatch of the run tag
`release-dispatch.yml` SHALL dispatch `release.yml` for the release tag on the run `head_sha` or on a commit whose first parent is `head_sha`.

#### Scenario: One tag
- **WHEN** `find-run-tag.cjs` finds one tag
- **THEN** stdout holds only the tag name and the workflow dispatches it

#### Scenario: No tag
- **WHEN** no release tag sits on `head_sha` or its child
- **THEN** stdout is an empty line, stderr has a `::notice::` line that names each skipped tag of the run, and nothing is dispatched

#### Scenario: Two tags
- **WHEN** two release tags match
- **THEN** the highest tag by `compareReleaseVersions` is dispatched and the others go to stderr as a `::notice::` line

#### Scenario: Git failure
- **WHEN** git fails, or `head_sha` is not a commit of the checkout
- **THEN** the script exits 1 with an `::error::` line, the job fails, and nothing is dispatched

### Requirement: Channel branch moves
The job `move-channel-branches` of `release.yml` SHALL run after goreleaser and SHALL move `rc` for an RC tag, and `stable` and `rc` for a final tag, only to a higher version.

#### Scenario: Final tag
- **WHEN** `v0.8.0` publishes and its tree names `0.8.0`
- **THEN** `stable` and `rc` move to the release commit with `--force-with-lease`

#### Scenario: Tree version mismatch
- **WHEN** the tag tree does not name the tag version
- **THEN** the job exits 1 and moves nothing

#### Scenario: No version increase
- **WHEN** the branch version is equal or higher
- **THEN** the job skips the branch and prints a notice

#### Scenario: Missing branch
- **WHEN** `stable` does not exist
- **THEN** the job exits 1 with `Branch stable does not exist. Create and protect it first. See https://github.com/rnagrodzki/sdlc-plugin/blob/main/docs/versioning.md#channel-branches`

### Requirement: Separate cleanup pools
`release-cleanup.cjs` SHALL keep 10 stable releases, SHALL delete each RC whose base is at or below the highest stable version, and SHALL keep 5 RCs of open series.

#### Scenario: Promoted series
- **WHEN** `v0.8.0` exists and `v0.8.0-rc2` exists
- **THEN** the cleanup deletes the `v0.8.0-rc2` release and keeps its tag

#### Scenario: Bad keepRc
- **WHEN** the second argument is not a whole number of 1 or more
- **THEN** the script exits 1 with `Invalid keepRc: expected a whole number of 1 or more`
