## MODIFIED Requirements

### Requirement: Scaffold directories and gitignore blocks
In scaffold mode the tool SHALL create `.sdlc-v2/` and `.sdlc-v2/runs/`, and SHALL write one managed block into `.sdlc-v2/.gitignore` and one into the root `.gitignore`.

`.sdlc-v2/.gitignore` managed block:

```text
# >>> sdlc-v2 managed (do not edit) — selective ignores
*
!.gitignore
!config.toml
!review-dimensions/
!review-dimensions/**
!items/
!items/**
# <<< sdlc-v2 managed
```

Root `.gitignore` managed block:

```text
# >>> sdlc-v2 managed v3 (do not edit) — transient skill artifacts
*-context-*.json
*-manifest-*.json
*-prepare-*.json
# <<< sdlc-v2 managed
```

- An existing block, and the older v1/v2 root blocks, are removed and replaced by the current block.
- Lines outside the block are kept. A bare line equal to a managed pattern is dropped.
- Blank lines outside the block are trimmed at the ends and collapsed to one.
- The block is appended after the user lines.
- Result per file: `created` (file was absent), `changed` (content differed), or nothing (content equal).
- `runs/` is not named in `.sdlc-v2/.gitignore`; the `*` pattern covers it.

#### Scenario: Empty project
- **WHEN** scaffold mode runs in an empty directory
- **THEN** `.sdlc-v2/runs/` exists
- **AND** `.sdlc-v2/.gitignore` contains `!config.toml`
- **AND** the root `.gitignore` contains `*-context-*.json`

#### Scenario: Legacy v1 root block upgraded
- **WHEN** the root `.gitignore` holds `node_modules/`
- **AND** holds a block starting `# >>> sdlc-v2 managed (do not edit) — transient skill artifacts`
- **THEN** after scaffold mode the file contains `managed v3`
- **AND** still contains `node_modules/`
- **AND** no longer contains the v1 block

#### Scenario: Old block gets the item rules
- **WHEN** `.sdlc-v2/.gitignore` holds a managed block with no `!items/` line
- **THEN** after scaffold mode the block holds `!items/` and `!items/**`
- **AND** git does not ignore `.sdlc-v2/items/x.md`
- **AND** git still ignores `.sdlc-v2/runs/x.json`

#### Scenario: No duplicate block on re-run
- **WHEN** scaffold mode runs twice
- **THEN** `.sdlc-v2/.gitignore` contains the begin marker exactly once

### Requirement: Template ship keys are commented examples
The shipped `plugins/sdlc/templates/local.toml` SHALL hold no live key under `[ship]`; each `[ship]` key SHALL be a commented example whose value equals the built-in ship default.

- The `[ship]` header stays live, so `local.toml` still carries `ship`.
- Every key keeps its tip comment.
- A new project uses the built-in ship defaults or the user file. An existing `local.toml` is not changed.
- The `steps` example is one inline-table line under `[ship]`: `# steps = { execute = true, commit = true, review = true, archive-openspec = true, learnings-commit = true, pr = true }`.
- The `steps` tip says that `true` runs a step and `false` skips it, that the plugin fixes the order, and that a step not listed uses its default. It lists the step names in the fixed order: `execute`, `commit`, `review`, `verify-openspec`, `archive-openspec`, `harden`, `learnings-commit`, `pr`, `verify-pipeline`, `await-remote-review`.

#### Scenario: No live ship key
- **WHEN** the shipped `local.toml` template is decoded as TOML
- **THEN** the `ship` table has zero keys

#### Scenario: Example values equal the built-in defaults
- **WHEN** each commented `[ship]` example except `quick` is read from the template
- **THEN** its value equals the built-in ship default for that key
- **AND** the `steps` example decodes to a table whose keys are the default steps and whose values are all `true`

#### Scenario: Changed example values
- **WHEN** the template is read
- **THEN** it holds `# auto = false`
- **AND** it holds `# steps = { execute = true, commit = true, review = true, archive-openspec = true, learnings-commit = true, pr = true }`
- **AND** it holds no `# steps = [` line

#### Scenario: Unchanged example values
- **WHEN** the template is read
- **THEN** it holds `# bump = "patch"`, `# draft = false`, `# rebase = true` and `# reviewThreshold = "info"`
- **AND** it holds `# executeWaveInterval = 60`, `# executeWaveTimeout = 1800`, `# verifyPipelineInterval = 60`, `# verifyPipelineMaxIterations = 3` and `# verifyPipelineTimeout = 1200`
- **AND** it holds `# awaitRemoteReviewers = ["copilot"]`, `# awaitRemoteReviewInterval = 60` and `# awaitRemoteReviewTimeout = 600`

#### Scenario: New project uses built-in ship defaults
- **WHEN** scaffold mode writes `.sdlc-v2/local.toml` in an empty directory
- **AND** no user file sets `[ship]`
- **THEN** the ship pipeline uses `auto = false`
- **AND** the ship steps are `execute`, `commit`, `review`, `archive-openspec`, `learnings-commit`, `pr`
