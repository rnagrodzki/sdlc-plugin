## MODIFIED Requirements

### Requirement: Learning capture
The skill SHALL record Jira discoveries (non-default field formats, workflow quirks, custom issue-type names, user lookup patterns, uncaptured required transition fields) with `learnings_log` `action` `append`.

- Entry heading: `## YYYY-MM-DD — jira: <brief summary>`.
- The entry is one item file of the active worktree. The skill makes no commit, and the next commit in that worktree includes the entry.
- MCP failures are written by `mcp_failure_record`, not by this free-form entry.

#### Scenario: Custom subtask type
- **WHEN** the project uses a subtask type named `Sub-bug`
- **THEN** the skill appends a `learnings_log` entry with heading `## <date> — jira: ...`
