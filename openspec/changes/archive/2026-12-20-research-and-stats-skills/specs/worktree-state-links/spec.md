## ADDED Requirements

### Requirement: Research folder link
In a linked worktree, the system SHALL make `research/` a symlink to `<main-worktree>/.sdlc-v2/research/`. The `research/` entry SHALL follow every rule of an entry in the "Link" column of the linked entry set.

#### Scenario: Research folder is linked
- **WHEN** a session starts in a linked worktree that has no `.sdlc-v2/research`
- **THEN** `.sdlc-v2/research` is a symlink whose target is `<main-worktree>/.sdlc-v2/research`

#### Scenario: Real research folder
- **WHEN** a session starts in a linked worktree that has a real `.sdlc-v2/research` folder
- **THEN** the folder stays a real folder
