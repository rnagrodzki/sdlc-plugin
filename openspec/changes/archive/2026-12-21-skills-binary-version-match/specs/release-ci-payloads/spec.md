# Spec Delta

## MODIFIED Requirements

### Requirement: Release on main does nothing when releases are off
When `[version]` turns releases off, `release-on-main.cjs` SHALL print `Releases are off in .sdlc-v2/config.toml. Skipping release.` and end with code 0, before any `git` or `gh` call. A `version.versionFile.releaseCommit` of `true` SHALL be refused before this check. Its script number SHALL be 13.

#### Scenario: Releases off
- **WHEN** a push to `main` starts the script and both release switches are `false`
- **THEN** the script ends with code 0
- **AND** it creates no tag and no release

#### Scenario: PR with a release label
- **WHEN** releases are off and the merged PR has the label `release:minor`
- **THEN** the script ends with code 0
- **AND** it creates no tag and no release

#### Scenario: Empty version table
- **WHEN** `[version]` has no key
- **THEN** the script ends with code 1

#### Scenario: releaseCommit with releases off
- **WHEN** both release switches are `false` and `versionFile.releaseCommit` is `true`
- **THEN** the script ends with code 1 and prints `config: version.versionFile.releaseCommit = true needs version.versionFile.enabled = true and version.tag.enabled = true. Set both to true, or set releaseCommit to false`
- **AND** it creates no tag and no release

### Requirement: Promotion refuses a repo with releases off
When `[version]` turns releases off, `promote-release.cjs` SHALL end with code 1 before any `git` call. The error SHALL be `Releases are off in .sdlc-v2/config.toml. Set version.tag.enabled to true to promote a release: a promotion needs the RC tags that release-on-main.cjs creates.` A `version.versionFile.releaseCommit` of `true` SHALL be refused before this check. Its script number SHALL be 13.

#### Scenario: Repo with RC tags
- **WHEN** releases are off and the repo has the tag `v1.2.0-rc.1`
- **THEN** the script ends with code 1
- **AND** it creates no tag

#### Scenario: releaseCommit with releases off
- **WHEN** both release switches are `false` and `versionFile.releaseCommit` is `true`
- **THEN** the script ends with code 1 and prints `config: version.versionFile.releaseCommit = true needs version.versionFile.enabled = true and version.tag.enabled = true. Set both to true, or set releaseCommit to false`
