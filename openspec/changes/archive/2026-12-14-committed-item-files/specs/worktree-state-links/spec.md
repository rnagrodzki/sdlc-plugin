## MODIFIED Requirements

### Requirement: Linked entry set
In a linked worktree, the system SHALL make each entry in the "Link" column a symlink to the same entry under `<main-worktree>/.sdlc-v2/`, and SHALL never link an entry in the "Never link" column.

| Link (run-generated) | Never link |
|---|---|
| `runs/` | `config.toml`, `.gitignore`, `review-dimensions/`, `items/` (tracked by git) |
| `reports/` | `local.toml`, `local.json`, `config.json`, `*.bak` (config) |
| `history/` | `jira-templates/` (user templates) |
| `evidence/` | `execution/` (legacy, migrated into `runs/`) |
| `learnings/` | `plan-template.md`, `pr-template.md` (setup-written templates) |
| `reviews/` | `scratch/`, `backups/` (no code writes them; never created) |
| `state/` | |
| `preplan/` | |
| `run-archive/` | |
| `openspec-staging/` | |
| `timings.json` | |

#### Scenario: Fresh linked worktree
- **WHEN** a session starts in a linked worktree that has no `.sdlc-v2/runs`
- **THEN** `.sdlc-v2/runs` is a symlink whose target is `<main-worktree>/.sdlc-v2/runs`
- **AND** `.sdlc-v2/config.toml` is a regular file, not a symlink

#### Scenario: Item directory of a linked worktree
- **WHEN** a session starts in a linked worktree
- **THEN** `.sdlc-v2/items` is not a symlink
- **AND** the stray-state check accepts a real `.sdlc-v2/items` folder

#### Scenario: Live view
- **WHEN** execute writes a state file under `<main-worktree>/.sdlc-v2/runs/`
- **THEN** the same file is readable at `<linked-worktree>/.sdlc-v2/runs/` without any copy step

#### Scenario: Preplan and archive folders are linked
- **WHEN** a session starts in a linked worktree that has no `.sdlc-v2/preplan` and no `.sdlc-v2/run-archive`
- **THEN** both are symlinks to the same entries under `<main-worktree>/.sdlc-v2/`

#### Scenario: Staging folder is not linked
- **WHEN** a session starts in the main worktree and `.sdlc-v2/openspec-staging` is a real folder
- **THEN** `.sdlc-v2/openspec-staging` stays a real folder, not a symlink

#### Scenario: Staging folder is linked in a linked worktree
- **WHEN** a session starts in a linked worktree that has no `.sdlc-v2/openspec-staging`
- **THEN** `.sdlc-v2/openspec-staging` is a symlink whose target is `<main-worktree>/.sdlc-v2/openspec-staging`

#### Scenario: Entry in one column only
- **WHEN** the MCP server or a hook writes a `.sdlc-v2/` entry
- **THEN** the entry is in exactly one of the two columns
