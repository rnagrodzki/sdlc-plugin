## MODIFIED Requirements

### Requirement: Release intent off
When `PR_CONTEXT.releaseIntentMode` is `"off"` (set in `[pr] releaseIntent`, or because `[version]` turns releases off), the skill SHALL skip the release intent gate in interactive and `--auto` mode, ask no release question, show no `Release:` line, and call `pr_apply` with no release field and no `skipReleaseCheck`, even when release fields were supplied. `--auto` does not stop for missing release intent. This rule wins over the other release rules of this skill.

#### Scenario: Auto run with release intent off
- **WHEN** `/pr --auto` is invoked with no release intent
- **AND** `[pr] releaseIntent` is `"off"`
- **THEN** the skill does not stop for release intent

#### Scenario: Supplied fields with release intent off
- **WHEN** release fields were supplied at invocation
- **AND** `PR_CONTEXT.releaseIntentMode` is `"off"`
- **THEN** `pr_apply` receives no release fields and no `skipReleaseCheck`

#### Scenario: Standalone auto run with release intent off
- **WHEN** `/pr --auto` runs with no `releaseLevel` supplied
- **AND** `PR_CONTEXT.releaseIntentMode` is `"off"`
- **THEN** the skill does not stop
- **AND** `pr_apply` is called with no release fields

#### Scenario: Interactive run with release intent off
- **WHEN** `/pr` runs with no `releaseLevel` supplied
- **AND** `PR_CONTEXT.releaseIntentMode` is `"off"`
- **THEN** the skill asks no release question

#### Scenario: No release line with release intent off
- **WHEN** `releaseLevel: "minor"` was passed at invocation
- **AND** `PR_CONTEXT.releaseIntentMode` is `"off"`
- **THEN** the approval step shows no `Release:` line

#### Scenario: Release intent off call
- **WHEN** `PR_CONTEXT.releaseIntentMode` is `"off"`
- **THEN** `pr_apply` receives `title`, `body` and `autoMode` and no release field

#### Scenario: Releases off in the version section
- **WHEN** `/pr` runs, `[pr]` has no `releaseIntent` and `[version]` turns releases off
- **THEN** the skill asks no release question
- **AND** the approval step shows no `Release:` line
