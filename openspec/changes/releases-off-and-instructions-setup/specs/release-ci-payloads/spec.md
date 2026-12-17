## ADDED Requirements

### Requirement: Release on main does nothing when releases are off
When `[version]` turns releases off, `release-on-main.cjs` SHALL print `Releases are off in .sdlc-v2/config.toml. Skipping release.` and end with code 0, before any `git` or `gh` call. Its script number SHALL be 12.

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

### Requirement: Promotion refuses a repo with releases off
When `[version]` turns releases off, `promote-release.cjs` SHALL end with code 1 before any `git` call. The error SHALL be `Releases are off in .sdlc-v2/config.toml. Set version.tag.enabled to true to promote a release: a promotion needs the RC tags that release-on-main.cjs creates.` Its script number SHALL be 12.

#### Scenario: Repo with RC tags
- **WHEN** releases are off and the repo has the tag `v1.2.0-rc.1`
- **THEN** the script ends with code 1
- **AND** it creates no tag

### Requirement: Release intent check does nothing when releases are off
When `[version]` turns releases off and the PR has a `release:*` label, `verify-release-intent.cjs` SHALL print `Releases are off in .sdlc-v2/config.toml. Skipping release-intent check.` and end with code 0, before it reads the PR body and before any `git` call. Its script number SHALL be 6.

#### Scenario: PR with a release label and no markers
- **WHEN** releases are off and a PR has the label `release:minor` and no release markers
- **THEN** the script ends with code 0
