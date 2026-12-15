## MODIFIED Requirements

### Requirement: Commit contents
The skill SHALL commit every tracked change outside `.sdlc-v2/` together with what is already staged. It SHALL commit new, changed and deleted item files under `.sdlc-v2/items/` in a second commit. It SHALL NOT stage any other untracked file, stash, or amend.

- At least one file must be staged, or at least one item file must be changed, before the run.
- `itemPaths` can also hold `.sdlc-v2/.gitignore`, when the plugin adds a missing ignore rule. The skill handles that path like an item file and never edits the file.
- Staging a subset does not narrow the commit: unstaged tracked edits outside `.sdlc-v2/` are committed too.

#### Scenario: Partial staging
- **WHEN** `a.ts` is staged and the tracked `b.ts` has unstaged edits
- **THEN** the commit holds both `a.ts` and `b.ts`
- **AND** the plan lists `b.ts` under `Also staged by commit_apply`
