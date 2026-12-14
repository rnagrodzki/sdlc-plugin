## MODIFIED Requirements

### Requirement: Learnings and follow-ups
The skill SHALL print a PR-related discovery as one line `Lesson: <text>` after the PR link, SHALL write no failure log entry, and SHALL suggest follow-up commands after publishing.

- Topics: PR conventions, branch naming, CI requirements, template preferences, Jira key patterns, review quirks.
- Follow-up: `/review`; after OpenSpec enrichment also `openspec validate --strict <change>`.
- The skill never suggests `openspec archive`; `/sdlc:ship` archives the change after validation passes.

#### Scenario: Lesson after the pull request
- **WHEN** the pull request is created and the skill found a lesson
- **THEN** the result has one line that starts with `Lesson: `
- **AND** the skill does not call `learnings_log`

#### Scenario: Enriched PR published
- **WHEN** the PR was enriched from change `add-login`
- **THEN** the follow-ups include `openspec validate --strict add-login`
- **AND** they do not include `openspec archive`

#### Scenario: No lesson to show
- **WHEN** the run has no discovery, or it ends with a cancel or an error
- **THEN** the line `Lesson:` is not shown
