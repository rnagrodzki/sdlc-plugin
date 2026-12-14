## MODIFIED Requirements

### Requirement: Summary and learning capture
The skill SHALL end with a `Setup complete` summary that lists only the config files, content, and migrations that were created, updated, or migrated, and SHALL log a learning with `learnings_log({ action: "append", entry })`.

- Learning entry heading: `## YYYY-MM-DD — setup: <brief summary>`.
- The summary SHALL also show a `CI scripts needing an update:` block built from `ciScriptDrift` of the latest drift result (the re-check of the CI script update step when it made one): one line per entry whose `action` is `outdated` or `missing`, as `<script> — <action> (installed v<installedVersion>, current v<currentVersion>)`, followed by the fix `Fix: run /setup again and choose Update, or call scaffold_ci({ updateOutdated: true }).` Any other `action` value counts as `current`, the same rule as the CI script update step. The block is omitted when no entry is shown.
- When `ciScriptDriftError` of that result is not empty, the summary SHALL print `CI script check failed. Tool error text (setup_prepare):` and then the value in a `text` fence, in place of the block. The summary is the only place that prints the drift error.
- When the re-check of the CI script update step returned a tool error, the summary SHALL omit the block and print `Run /setup again to check the CI scripts.`

#### Scenario: Ignore file updated
- **WHEN** setup added the `items/` rules to `.sdlc-v2/.gitignore`
- **THEN** the summary tells the user to commit `.sdlc-v2/.gitignore`

#### Scenario: Only jira configured
- **WHEN** only `jira` was written
- **THEN** the summary lists `.sdlc-v2/config.toml`
- **AND** omits the content and migration groups

#### Scenario: Outdated CI script shown
- **WHEN** the latest `setup_prepare` returns `ciScriptDrift` with one `outdated` entry and one `current` entry
- **THEN** the summary has a `CI scripts needing an update:` block with one line, for the `outdated` script
- **AND** the block names `scaffold_ci({ updateOutdated: true })` as the fix

#### Scenario: All CI scripts current
- **WHEN** every `ciScriptDrift` entry has `action: "current"`
- **THEN** the summary has no `CI scripts needing an update:` block

#### Scenario: Drift check failed
- **WHEN** the latest `setup_prepare` returns a non-empty `ciScriptDriftError`
- **THEN** the summary prints `CI script check failed. Tool error text (setup_prepare):` and the value in a `text` fence
- **AND** the summary has no `CI scripts needing an update:` block

#### Scenario: Re-check failed
- **WHEN** the user picks Update and the `setup_prepare` re-check returns a tool error
- **THEN** the CI script update step prints the error in a `text` fence
- **AND** the summary has no `CI scripts needing an update:` block
- **AND** the summary prints `Run /setup again to check the CI scripts.`

#### Scenario: Commit of the ignore file
- **WHEN** setup wrote `.sdlc-v2/.gitignore`
- **THEN** the summary tells the user to commit that file
- **AND** it says that git then shares the item files with the team

#### Scenario: Learning entry of setup
- **WHEN** setup logs its learning
- **THEN** the entry is one item file, and the next commit in that worktree includes it
