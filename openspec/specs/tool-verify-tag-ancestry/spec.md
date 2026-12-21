# tool-verify-tag-ancestry Specification

## Purpose
MCP tool `verify_tag_ancestry` checks whether a git tag is an ancestor of HEAD. It is registered as `INTERNAL — called by sdlc skills only`; no current skill calls it, and `plugins/sdlc/skills/ship/reference.md` forbids calling it from the ship pipeline. Output follows docs/internal/mcp-output-contract.md.

## Requirements

### Requirement: Input and output fields
The tool SHALL accept one input field, `tag`, and return exactly the fields `ok` and `details`.

| Field | Type | Required | Encoding | Meaning |
|---|---|---|---|---|
| `tag` | string | yes (empty is handled, see below) | plain text, e.g. `v1.2.0` | Git tag to check against HEAD |

#### Scenario: Meaning of the output fields
- **WHEN** the tool returns a result
- **THEN** each field has the meaning of its row, and the output rule below the table applies

| Field | Meaning |
|---|---|
| `ok` | `true` only when the tag exists and its source commit is an ancestor of HEAD. For a tag commit with no `Sdlc-Release-Source` trailer, the source commit is the tag commit |
| `details` | Plain text that explains the result and, on a failure, gives the next step. The tag name and git error text are masked by `telemetry.Redact` and cut to 200 runes |

- The output has no `next` field, so the result carries no `**Next:**` line.

#### Scenario: Result shape
- **WHEN** `verify_tag_ancestry` is called and the project root resolves
- **THEN** the result carries `ok` and `details`
- **AND** the result carries no `**Next:**` line

### Requirement: Check order and git commands
The tool SHALL first confirm the tag exists, then find the source commit, then test ancestry, running each git command in the main worktree root.

Order of checks for one call:

```mermaid
sequenceDiagram
    participant Skill
    participant T as verify_tag_ancestry
    participant git
    Skill->>T: "tag"
    alt tag is empty
        T-->>Skill: "ok false, details: tag is required"
    else tag is set
        T->>git: git rev-parse --verify refs/tags/{tag}
        alt tag not found
            T-->>Skill: "ok false, unknown tag"
        else tag found
            loop at most 5 hops
                T->>git: git log -1 (Sdlc-Release-Source trailer)
                git-->>T: next commit, or no trailer
            end
            alt more than 5 hops
                T-->>Skill: "ok false, hop limit"
            else source found
                T->>git: git merge-base --is-ancestor {source} HEAD
                git-->>T: exit 0, 1, or other
                T-->>Skill: "ok and details for that exit code"
            end
        end
    end
```

- Commands run in the main worktree root, not in an active linked worktree.
- The tool never writes to the repository.

#### Scenario: Empty tag skips git
- **WHEN** `tag` is `""`
- **THEN** no git command runs
- **AND** `ok` is `false` with `details` `tag is required`

#### Scenario: Working tree unchanged
- **WHEN** the tool runs with an unknown tag such as `v0.0.0-does-not-exist`
- **THEN** the git working tree is unchanged after the call

### Requirement: Outcomes reported as payload
The tool SHALL report every tag outcome as a normal result with `ok` and `details`, never as a tool error.

#### Scenario: Result for each condition
- **WHEN** one condition of this table holds
- **THEN** `ok` and `details` are those of the row

| Condition | `ok` | `details` |
|---|---|---|
| `tag` empty | `false` | `tag is required` |
| `refs/tags/<tag>` not found | `false` | `unknown tag: '<tag>' does not exist in this repository (refs/tags/<tag> not found). Run git fetch --tags, then run this check again.` (the command is in backticks) |
| no trailer, `git merge-base --is-ancestor` exits 0 | `true` | `Tag '<tag>' is an ancestor of HEAD.` |
| trailer, `git merge-base --is-ancestor` exits 0 | `true` | `Tag '<tag>' sits on a release commit. Its source commit <sha> is an ancestor of HEAD.` |
| `git merge-base --is-ancestor` exits 1 | `false` | `Tag '<tag>' (source commit <sha>) is not an ancestor of HEAD. The release was made from another branch. Switch to the branch that holds commit <sha>, then run this check again.` |
| the trailer chain has more than 5 hops | `false` | `Tag '<tag>': the release chain has more than 5 hops (stopped at <sha>). Check the Sdlc-Release-Source trailer of each commit from the tag down.` |
| a trailer is not one full SHA, or git cannot read a commit of the chain | `false` | `Cannot follow the Sdlc-Release-Source trailers of tag '<tag>': <error>. Run git fetch --all --tags, then run this check again. If it fails again, check the Sdlc-Release-Source trailer of each commit from the tag down.` (the command is in backticks) |
| `git merge-base` fails any other way | `false` | `git merge-base error for tag '<tag>': <git error>. Run git log -1 to check that HEAD names a commit, then run this check again.` (the command is in backticks) |

#### Scenario: Tag on an ancestor commit
- **WHEN** tag `v1.0.0` points at a commit before HEAD on the current branch
- **THEN** `ok` is `true`
- **AND** `details` is `Tag 'v1.0.0' is an ancestor of HEAD.`

#### Scenario: Tag on a side branch
- **WHEN** tag `v2.0.0` points at a commit that exists only on another branch
- **THEN** `ok` is `false`
- **AND** `details` contains `not an ancestor`

#### Scenario: Unknown tag
- **WHEN** tag `v99.99.99` does not exist in the repository
- **THEN** `ok` is `false`
- **AND** `details` contains `does not exist`

#### Scenario: Other git failure
- **WHEN** `git merge-base --is-ancestor` exits with a code other than 0 or 1
- **THEN** `ok` is `false`
- **AND** `details` starts with `git merge-base error for tag '<tag>':`

### Requirement: Project root failure
The tool SHALL return an `InfraError` only when it cannot resolve the main worktree root.

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| Main worktree root cannot be resolved | `InfraError` | `resolve project root: <error>` / run `git worktree list --porcelain` to see why, fix it, retry `verify_tag_ancestry` |

#### Scenario: Not a git repository
- **WHEN** the main worktree root cannot be resolved
- **THEN** the tool returns an `InfraError` whose message starts with `resolve project root:`

### Requirement: Tool annotations
The tool SHALL register as read-only, idempotent, and closed-world.

| Annotation | Value |
|---|---|
| Title | `Check release tag ancestry` |
| `ReadOnly` | `true` |
| `Idempotent` | `true` |
| `OpenWorld` | `false` |

#### Scenario: Client lists tools
- **WHEN** an MCP client lists tools
- **THEN** `verify_tag_ancestry` reports `ReadOnly` `true` and `OpenWorld` `false`

### Requirement: Release commit chain rule in tag ancestry
`verify_tag_ancestry` SHALL check a tag on a release commit through its source commit, found by the `Sdlc-Release-Source` trailer, for at most 5 hops.

#### Scenario: Source commit on HEAD history
- **WHEN** the tag sits on a release commit whose source commit is an ancestor of HEAD
- **THEN** the tool returns `OK: true` and Details names the source commit

#### Scenario: Tag with no trailer
- **WHEN** the tag commit has no trailer
- **THEN** the tool behaves as today

#### Scenario: Non-ancestor
- **WHEN** the source commit is not an ancestor of HEAD
- **THEN** Details does not tell the user to delete the tag

#### Scenario: Hop limit
- **WHEN** the chain has 6 hops
- **THEN** the tool returns `OK: false` with the hop-limit Details

#### Scenario: Long tag in Details
- **WHEN** the caller passes a 300-rune tag
- **THEN** Details holds the tag masked by `telemetry.Redact` and cut to 200 runes
