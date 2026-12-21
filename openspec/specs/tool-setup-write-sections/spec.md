# tool-setup-write-sections Specification

## Purpose
`setup_write_sections` writes caller-assembled field values into one or more sections of `.sdlc-v2/config.toml` or `.sdlc-v2/local.toml`. The `setup` skill and its sub-flows call it after collecting answers. Output follows docs/internal/mcp-output-contract.md.

## Requirements

### Requirement: Input field
The tool SHALL accept two input fields: `sectionsJson`, holding a JSON object whose keys are section keys and whose values are JSON objects (or `null`), and the optional `target`.

| Field | Type | Required | Encoding | Meaning |
|---|---|---|---|---|
| `sectionsJson` | string | yes | JSON object, e.g. `{"version":{"mode":"file","versionFile":"package.json"}}` | Section key → complete field-value object. A key may be dotted, e.g. `plan.tasks`. A key that replaces a whole guardrails table must keep every guardrail id of the file (see "Whole guardrails table keeps every id"). |
| `target` | string (enum `project`, `user`) | no | plain text, e.g. `user`; default `project` | Where local sections go: `project` (`.sdlc-v2/local.toml`) or `user` (the user file, see "Save target for local sections"). |

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| `sectionsJson` is `""` | `DomainError` | `setup_write_sections: sectionsJson is required` / pass a JSON object of section id to field-value object |
| Not valid JSON, or a value is not an object or `null` | `DomainError` | `setup_write_sections: invalid sectionsJson: <parse error>` / fix the JSON syntax |
| Object has no keys | `DomainError` | `setup_write_sections: sectionsJson must contain at least one section` / pick a section id from `setup_prepare` |
| `target` is not empty, `project` or `user` | `DomainError` | Suggestion `Set target to project or user, or leave it empty.`; nothing is written |
| A key `plan`, `plan.guardrails`, `execute` or `execute.guardrails` removes one or more guardrail ids of `config.toml` | `DomainError` | `setup_write_sections: key "<key>" would remove guardrails [<ids>] from <section>.guardrails. Nothing was written.` / write each guardrail as `<section>.guardrails.<id>`; send `null` on one id to remove it; for the array-of-tables form, convert it to named tables by hand |
| The call holds such a key and `config.toml` is not valid TOML | `DataError` | `setup_write_sections: <path> is not valid TOML: <cause>` / fix the TOML syntax, then retry; nothing was written |
| The call holds such a key and `config.toml` is larger than 1048576 bytes | `DataError` | `setup_write_sections: <path> is <n> bytes, over the 1048576 byte limit of the guardrail check` / write one guardrail at a time, or reduce the file; nothing was written |
| The call holds such a key and `config.toml` cannot be statted or read | `InfraError` | `setup_write_sections: read <path>: <cause>` / check that the path is a readable file; nothing was written |

#### Scenario: Scalar section value
- **WHEN** `sectionsJson` is `{"version":"x"}`
- **THEN** the tool returns a `DomainError` starting `setup_write_sections: invalid sectionsJson:`
- **AND** writes nothing

#### Scenario: Empty object
- **WHEN** `sectionsJson` is `{}`
- **THEN** the tool returns a `DomainError` `setup_write_sections: sectionsJson must contain at least one section`

#### Scenario: Invalid target
- **WHEN** `target` is `home`
- **THEN** the tool returns a `DomainError` with Suggestion `Set target to project or user, or leave it empty.`
- **AND** writes nothing

### Requirement: Output fields
The tool SHALL return the fields below.

| Field | Meaning |
|---|---|
| `ok` | `true` when every section was written. |
| `written` | Section keys written, in sorted order. |
| `root` | Absolute path of the worktree that holds the written `.sdlc-v2/config.toml` and any scaffolded CI files. |
| `errors` | One `section <key>: <cause>` entry per failed section; omitted when none. |
| `next` | Recovery step when a section was not written because a rewrite would delete comments (see "File text kept outside the written section"); omitted otherwise. |
| `scaffold` | CI file reports from the `version` auto-scaffold; omitted when it did not run. |
| `warnings` | Full-rewrite warnings for files with no comment line (see "File text kept outside the written section") and scaffold warnings; omitted when none. |

#### Scenario: Single section written
- **WHEN** `sectionsJson` is `{"commit":{"style":"conventional"}}`
- **THEN** `ok` is `true`
- **AND** `written` is `["commit"]`
- **AND** `next` is omitted

### Requirement: File routing
The tool SHALL route each section key by its first dotted segment and SHALL reject the whole call, before writing anything, when any key has a non-empty first segment outside both sets below.

| First segment | Target file |
|---|---|
| `version`, `jira`, `commit`, `pr`, `plan`, `execute` | `.sdlc-v2/config.toml` |
| `review`, `style`, `planStyle`, `ship`, `receivedReview`, `github`, `executePrefs`, `workspace`, `automation` | `.sdlc-v2/local.toml`; the user file when `target` is `user` |

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| One or more keys have an unknown first segment | `DomainError` | `setup_write_sections: unknown section keys [<keys>]; allowed top-level keys: [<sorted allowed keys>]` / fix each key to an allowed first segment (the section's `configPath` from `setup_prepare`); nothing was written |

- The local set is the top-level properties of `plugins/sdlc/schemas/sdlc-local.schema.json`, minus its integer `version` property.
- An empty first segment (e.g. `.guardrails`) is not an unknown key; it fails per section as described under "Wholesale write at the named key".
- The tool creates `.sdlc-v2/` and the target file when absent.
- Writes are atomic per file.

#### Scenario: Dotted project key
- **WHEN** `sectionsJson` is `{"pr.labels":{"mapping":{"fix":"bug"}}}`
- **THEN** `.sdlc-v2/config.toml` gets `pr.labels`
- **AND** `.sdlc-v2/local.toml` is not written

#### Scenario: Local key
- **WHEN** `sectionsJson` is `{"ship":{"draft":true}}`
- **THEN** `.sdlc-v2/local.toml` gets the `ship` table

#### Scenario: Misspelled key rejected
- **WHEN** `sectionsJson` is `{"commit":{"style":"conventional"},"shp":{"draft":true}}`
- **THEN** the tool returns a `DomainError` starting `setup_write_sections: unknown section keys [shp]`
- **AND** the message lists the allowed top-level keys
- **AND** neither `.sdlc-v2/config.toml` nor `.sdlc-v2/local.toml` is written

### Requirement: Wholesale write at the named key
The tool SHALL replace the table at the named key wholesale and SHALL leave every other key in the file unchanged, except that a key which replaces a whole guardrails table SHALL keep every guardrail id of the file (see "Whole guardrails table keeps every id"). For a dotted key it SHALL replace only the leaf table, keep siblings under the same parent, and create missing parent tables.

- A `null` value on `plan.guardrails.<id>` or `execute.guardrails.<id>` deletes that table. A missing table changes nothing, and the summary says `<id>: not present, nothing deleted`.
- A guardrail table that holds a comment line is not deleted: the call returns the comment refusal.
- A `null` guardrail id with `target: "user"` returns a DomainError `guardrail ids live in config.toml`.
- A `null` value on any other key writes an empty table at that key, which clears it. The exception is a `null` on `plan`, `plan.guardrails`, `execute` or `execute.guardrails` while `config.toml` holds a guardrail id in that section: the call is refused.
- Callers pass the complete object for the key; the tool does not patch individual fields.
- A key with an empty dotted segment (e.g. `plan.`, `.guardrails`, `plan..tasks`) fails with `config: invalid section name "<key>"` in `errors`.

#### Scenario: Other sections kept
- **WHEN** `config.toml` has a `version` table
- **AND** the call writes `{"jira":{"defaultProject":"TEST"}}`
- **THEN** `version` is unchanged
- **AND** `jira.defaultProject` is `TEST`

#### Scenario: Dotted leaf keeps siblings
- **WHEN** `config.toml` has `plan.guardrails`
- **AND** the call writes `{"plan.tasks":{...}}`
- **THEN** `plan.guardrails` is unchanged

#### Scenario: Null clears a leaf
- **WHEN** the call writes `{"plan.tasks":null}`
- **THEN** `plan.tasks` becomes an empty table

#### Scenario: Null deletes a guardrail
- **WHEN** `config.toml` has `[plan.guardrails.dry]` and `[plan.guardrails.dry-old]`
- **AND** the call writes `{"plan.guardrails.dry-old":null}`
- **THEN** the `[plan.guardrails.dry-old]` block is gone
- **AND** the `[plan.guardrails.dry]` block is byte-identical

#### Scenario: Null on a guardrails table with no ids
- **WHEN** `config.toml` has an empty `[plan.guardrails]` table
- **AND** the call writes `{"plan.guardrails":null}`
- **THEN** `plan.guardrails` stays an empty table

### Requirement: File text kept outside the written section
The tool SHALL change only the lines of changed keys in the written section and SHALL keep every comment line, blank line and other section of the target file unchanged, except for the commented example and header lines that a new key or section takes over and the tip lines that tip restore adds.

- The section's text is every table header at or below the key (`[x]`, `[x.y]`, `[[x.y]]`), from the header line through its last key/value line, plus any key/value line outside those tables whose full key is at or below the key (e.g. `y.z = 1` under `[x]` when the key is `x.y`).
- A changed key keeps its key text, indentation and trailing `# comment`. Only its value text changes.
- An unchanged key keeps its bytes, order and quote style. A write with no value change leaves the file byte-identical.
- A removed key loses its key/value lines. A removed sub-table loses its header line, its key/value lines and one blank line after it. Comment lines stay.
- A new key replaces the first commented example line for it (`# <key> = <value>`, any spacing) between its table header and the next header, and keeps that line's trailing `# <tip>` with its spacing. A commented line inside a multi-line value is never taken for an example. With no example line, a new key goes after the last key of its table. A new sub-table goes after the last line of its section. When every old block of the section is removed, new sub-tables go at the first old block.
- A key that is an array of tables, or that changes between a table and an array of tables, is encoded again at its first old block, below its old comment lines.
- When the file has no table for the key and has a commented header line for the key (`# [x]`), that line becomes the live header `[x]`, and each new key of the section replaces its commented example line below that header as described above. Otherwise the new text is appended at the end of the file after exactly one blank line.
- Headers are found with the go-toml parser, so `[` inside a multi-line string, a multi-line array or a comment is never taken for a header.
- Line endings: when the file's first line ends in `\r\n`, the new text and the blank-line separator before an appended section use `\r\n`; otherwise they use `\n`.
- Safety check: the edited text must decode to exactly the data a full rewrite of the merged file would decode to. The edit cannot run when the key lives inside an inline table, a dotted key that defines a parent, or an array of tables that is a strict ancestor of the key.
- When the edit cannot run or fails the safety check and the file has a comment line, the section is not written. `errors` gets `section <key>: <cause>`, and `next` gets `Edit section <key> in <file> by hand, then run setup again for that section. Other sections were written.` When more than one section is refused in one call, `next` names each of them, in sorted order: `Edit section <key1> in <file1> by hand; Edit section <key2> in <file2> by hand, then run setup again for those sections. Other sections were written.`
- When the edit cannot run or fails the safety check and the file is missing or has no comment line, the tool rewrites the whole file from parsed data and adds a `warnings` entry `Section <key>: could not edit <file> in place; the file had no comments, so it was rewritten and template tips were added`.
- Tip restore: after each write of `config.toml`, `local.toml` or the user file, each key and header in the whole file gets the shipped template's tip inserted above it when the file has no comment line directly above it. A key or header that already has a comment line directly above it is not changed. The file that was not written gets no tip.
- Template tips: a live template key's tip is the comment block above it. A key that the template shows only as a commented example (`# <key> = <value>   # <tip>`) has as its tip the comment block above that line, then its trailing `# <tip>` as one `#` line; when both are empty, the key has no tip. A commented header (`# [x]`) in the template sets the section of the example lines below it. A comment block stops at a commented example or commented header line. When a live key and a commented example have the same path, the live key's tip is used.
- The tip restore adds only comment lines. When the restore fails, or its output decodes to other data, the tool writes the text without the restore and reports no error.
- `config.toml` and `local.toml` use the same writer.

#### Scenario: Template comments survive a write
- **WHEN** `.sdlc-v2/config.toml` holds the shipped commented template
- **AND** the call writes `{"commit":{"allowedTypes":["feat","fix"],"allowedScopes":["api"]}}`
- **THEN** only the value text of `allowedTypes` and `allowedScopes` changes
- **AND** every comment line of the template is still in the file
- **AND** `warnings` is omitted

#### Scenario: No value change
- **WHEN** the call writes the values that the file already holds
- **AND** each key of the file that the template documents already has a comment line directly above it
- **THEN** the file is byte-identical to its old content

#### Scenario: No value change, tip missing
- **WHEN** the call writes `{"ship":{"bump":"patch","draft":false}}` to a `local.toml` that already holds those values with no comment line above `bump` or `draft`
- **THEN** the key and value lines of `bump` and `draft` are byte-identical to their old text
- **AND** the template tips for `bump` and `draft` are inserted directly above those keys

#### Scenario: Absent section appended
- **WHEN** `config.toml` has no `jira` table and no `# [jira]` comment line
- **AND** the call writes `{"jira":{"defaultProject":"PROJ"}}`
- **THEN** `[jira]` is appended at the end of the file after one blank line
- **AND** the line above `defaultProject` is its template tip
- **AND** all earlier text is unchanged

#### Scenario: Absent section placed after its commented header
- **WHEN** `config.toml` has no `jira` table and has a comment block with the line `# [jira]`
- **AND** the call writes `{"jira":{"defaultProject":"PROJ"}}`
- **THEN** the line `# [jira]` becomes `[jira]`
- **AND** `jira.defaultProject` is `PROJ`
- **AND** every other comment line of that block stays

#### Scenario: Commented header and example uncommented
- **WHEN** `local.toml` has no `review` table and holds the template lines `# [review]`, `# scope = "working"` and `# maxParallelDimensions = 8`
- **AND** the call writes `{"review":{"scope":"diff"}}`
- **THEN** `# [review]` becomes `[review]`
- **AND** `# scope = "working"` becomes a live `scope` line with the value `diff`
- **AND** `# maxParallelDimensions = 8` stays a comment line

#### Scenario: Commented example replaced, trailing tip kept
- **WHEN** the `[style]` table of `local.toml` holds `# audience = "functional"      # technical | functional | executive | general | beginner` and no live `audience`
- **AND** the call writes `{"style":{"audience":"technical"}}`
- **THEN** that line becomes `audience = 'technical'      # technical | functional | executive | general | beginner`
- **AND** no other `audience` line is added

#### Scenario: Two examples for one key
- **WHEN** the `[style]` table has two commented example lines for `tone`
- **AND** the call writes `tone`
- **THEN** the first example line becomes the live key
- **AND** the second example line stays a comment line

#### Scenario: Comment inside a multi-line value
- **WHEN** a multi-line array in the `[ship]` table holds the line `# auto = false`
- **AND** the call writes `ship` with a new key `auto`
- **THEN** that line inside the array is not changed

#### Scenario: Sub-tables replaced as one unit
- **WHEN** `config.toml` has `[plan.guardrails.a]` and `[plan.guardrails.b]`, with a `[jira]` table between them
- **AND** the call writes `{"plan.guardrails":{"a":{"severity":"error"},"b":{"severity":"error"},"c":{"severity":"error"}}}`
- **THEN** `[plan.guardrails.a]`, `[plan.guardrails.b]` and `[plan.guardrails.c]` are written at the place of the old `[plan.guardrails.a]` block
- **AND** the old header and key/value lines of `[plan.guardrails.a]` and `[plan.guardrails.b]` are replaced by the new text
- **AND** the comment lines above both old tables stay
- **AND** the `[jira]` table and its comments are unchanged

#### Scenario: CRLF file keeps CRLF
- **WHEN** `config.toml` uses `\r\n` line endings and has a `[commit]` table and no `[jira]` table
- **AND** the call writes `{"commit":{"allowedTypes":["fix"]},"jira":{"defaultProject":"PROJ"}}`
- **THEN** every line of the file, including the new `[commit]` and `[jira]` text and the restored tips, ends in `\r\n`
- **AND** `warnings` is omitted

#### Scenario: Layout that cannot be spliced
- **WHEN** `config.toml` defines `plan = { tasks = { note = "old" } }`
- **AND** the call writes `{"plan.tasks":{"note":"new"}}`
- **THEN** `plan.tasks.note` is `new`
- **AND** `warnings` has an entry starting `Section plan.tasks: could not edit .sdlc-v2/config.toml in place`

#### Scenario: Layout that cannot be spliced, file with comments
- **WHEN** `config.toml` has a comment line and defines `plan = { tasks = { note = "old" } }`
- **AND** the call writes `{"plan.tasks":{"note":"new"}}`
- **THEN** the file is unchanged
- **AND** `ok` is `false`
- **AND** `errors` has an entry starting `section plan.tasks:`
- **AND** `next` starts `Edit section plan.tasks in .sdlc-v2/config.toml by hand`

#### Scenario: Layout that cannot be spliced, file without comments
- **WHEN** `config.toml` has no comment line and defines `plan = { tasks = { note = "old" } }`
- **AND** the call writes `{"plan.tasks":{"note":"new"}}`
- **THEN** `plan.tasks.note` is `new`
- **AND** `warnings` has an entry starting `Section plan.tasks: could not edit .sdlc-v2/config.toml in place; the file had no comments`

#### Scenario: Lost tips restored
- **WHEN** `local.toml` has a `[ship]` table with no comment lines
- **AND** the call writes `ship`
- **THEN** each `[ship]` key that the template documents has its template tip directly above it
- **AND** only comment lines are added outside the `ship` keys that changed

#### Scenario: Tips restored in another section
- **WHEN** `local.toml` has a `[style]` table with a live `audience` key and no comment line above it
- **AND** the call writes `ship`
- **THEN** the line `# technical | functional | executive | general | beginner` is inserted directly above `audience`

#### Scenario: Key with a comment above is not changed
- **WHEN** a key in `local.toml` has a user comment line directly above it
- **AND** the call writes any section of `local.toml`
- **THEN** no tip is inserted above that key
- **AND** the user comment line is unchanged

### Requirement: Dotted field names expanded
The tool SHALL expand dotted field names inside a section value into nested tables before writing. Keys that share a prefix SHALL merge into one nested table.

#### Scenario: Version tag fields
- **WHEN** `sectionsJson` is `{"version":{"tag.enabled":true,"tag.prefix":"v"}}`
- **THEN** `config.toml` holds `version.tag.enabled = true`
- **AND** `config.toml` holds `version.tag.prefix = "v"`

### Requirement: Whole numbers written as integers
The tool SHALL write every JSON number that has no fraction as a TOML integer, at any depth in the section value, including inside arrays. A number with a fraction SHALL stay a TOML float.

| JSON value | Written TOML |
|---|---|
| `60` | `60` |
| `60.0` | `60` |
| `0.5` | `0.5` |
| `[1, 2.5]` | `[1, 2.5]` |

- On the full-rewrite fallback, the same rule applies to every section of the file, not only the one being written. The parsed file holds every number as a float, so each whole number is converted back to an integer before the file is written.

#### Scenario: Nested integer fields
- **WHEN** `sectionsJson` is `{"automation":{"reviewFixIterations":3,"drift":{"maxErrorRate":0.5,"minErrorFloor":2}}}`
- **THEN** `local.toml` holds `reviewFixIterations = 3`
- **AND** `local.toml` holds `minErrorFloor = 2`
- **AND** `local.toml` holds `maxErrorRate = 0.5`

#### Scenario: Full-rewrite fallback keeps other integers
- **WHEN** `local.toml` defines `workspace = { tasks = { note = "old" } }` and a `[ship]` table with `executeWaveInterval = 60`
- **AND** the call writes `{"workspace.tasks":{"note":"new"}}`
- **THEN** the whole file is rewritten and `warnings` has an entry starting `Section workspace.tasks: could not edit .sdlc-v2/local.toml in place`
- **AND** `local.toml` holds `executeWaveInterval = 60`, not `60.0`

### Requirement: Per-section failures do not stop the batch
The tool SHALL process section keys in sorted order and SHALL continue after a section fails. A failed section SHALL add an `errors` entry and set `ok: false`; it SHALL NOT produce a tool error.

- Before writing `config.toml`, the tool checks that every top-level key in the merged file is one of `version`, `jira`, `commit`, `pr`, `plan`, `execute`.
- Failure cause: `config: unknown top-level keys in .sdlc-v2/config.toml: [<keys>]`.
- A TOML parse error in the existing target file is also a per-section failure.

#### Scenario: Existing file has an unknown key
- **WHEN** `.sdlc-v2/config.toml` already has a top-level key `foo`
- **AND** the call writes `{"version":{"mode":"file"}}`
- **THEN** `ok` is `false`
- **AND** `errors` has an entry starting `section version: config: unknown top-level keys`
- **AND** `config.toml` is not changed

### Requirement: CI scaffold after version write
When `version` is in `written`, the tool SHALL run the `scaffold_ci` logic once with force off, under the same root as `.sdlc-v2/config.toml`, and SHALL report its file reports in `scaffold`. Scaffold failure SHALL NOT fail the call.

- `scaffold[]` entries: `path`, `action`, `installedVersion`, `currentVersion`, `group`. See the `tool-scaffold-ci` spec for the file list.
- Scaffold warnings are appended to `warnings`.
- A scaffold error becomes a `warnings` entry `scaffold_ci: <cause>`; `ok` is unaffected.
- No scaffold runs when `version` is not written.

#### Scenario: First version write
- **WHEN** `sectionsJson` is `{"version":{"tag.enabled":true,"tag.prefix":"v"}}` in an empty directory
- **THEN** `scaffold` has 8 entries, each with `action: "created"`
- **AND** `.github/workflows/release-on-main.yml` exists

#### Scenario: Repeat version write
- **WHEN** the same call runs a second time
- **THEN** `ok` is `true`
- **AND** every `scaffold` entry has `action: "skipped"`

#### Scenario: Non-version write
- **WHEN** `sectionsJson` is `{"commit":{"style":"conventional"}}`
- **THEN** `scaffold` is omitted
- **AND** `.github/workflows/release-on-main.yml` is not created

#### Scenario: Version write with releases off
- **WHEN** `sectionsJson` is `{"version":{"tag.enabled":false,"versionFile.enabled":false}}` in an empty directory
- **THEN** `ok` is `true`
- **AND** every `scaffold` entry has `action: "skipped"`
- **AND** `.github/workflows/release-on-main.yml` is not created

### Requirement: Project root
The tool SHALL write `.sdlc-v2/config.toml` and the auto-scaffolded CI files under the active worktree root, SHALL write `.sdlc-v2/local.toml` under the main worktree root, SHALL write the user file at its own path when `target` is `user`, and SHALL use the current working directory for a root that cannot be resolved.

| File | Root | Why |
|---|---|---|
| `.sdlc-v2/config.toml` | active worktree (`git rev-parse --show-toplevel`) | git-tracked; the change belongs to the checked-out branch |
| `.github/scripts/*`, `.github/workflows/*` | active worktree | git-tracked |
| `.sdlc-v2/local.toml` | main worktree | gitignored per-user state shared by all worktrees |
| user file (`$SDLC_USER_CONFIG`, else `~/.sdlc/local.toml`) | none; outside every repository | personal settings shared by all projects |

| Condition | Class | Message / Suggestion (short) |
|---|---|---|
| A root and the current directory both unresolvable | `InfraError` | `resolve project root: <cause>` / restart the sdlc MCP server from an existing directory, then retry `setup_write_sections` |

- Annotations: `Title: "Write SDLC config sections"`, `ReadOnly: false`, `Destructive: true`, `Idempotent: false`, `OpenWorld: false`.

#### Scenario: Called from a linked worktree
- **WHEN** the tool runs from a linked git worktree with `sectionsJson` `{"version":{"tag.enabled":true},"review":{"scope":"diff"}}`
- **THEN** `.sdlc-v2/config.toml` and `.github/workflows/release-on-main.yml` are written under the linked worktree
- **AND** `.sdlc-v2/local.toml` is written under the main worktree
- **AND** `root` is the linked worktree path

### Requirement: Save target for local sections
With `target: "user"`, the tool SHALL write every local section to the user file (`$SDLC_USER_CONFIG`, else `~/.sdlc/local.toml`) and SHALL NOT write `.sdlc-v2/local.toml`.

- Empty `target` or `project` keeps the project routing.
- The user file gets the same comment-safe write and tip restore. The tool creates it and its directory when absent.
- Each `next`, `errors` and `warnings` text that names a file names the user file path.

#### Scenario: Tool description names the user target
- **WHEN** a client reads the `setup_write_sections` tool description
- **THEN** it states that `target` `user` writes the user file outside every repository
- **AND** it states that a project section with `target` `user` is rejected and nothing is written

#### Scenario: Local section to the user file
- **WHEN** `SDLC_USER_CONFIG` is `/tmp/u/local.toml`
- **AND** the call passes `target: "user"` and `sectionsJson` `{"style":{"audience":"technical"}}`
- **THEN** `/tmp/u/local.toml` has `[style]` with `audience = "technical"`
- **AND** `.sdlc-v2/local.toml` is not written

#### Scenario: Two calls to the user file
- **WHEN** one call writes `style` with `target: "user"`
- **AND** a second call writes `review` with `target: "user"`
- **THEN** the user file has both `[style]` and `[review]`

#### Scenario: Refused section names the user file
- **WHEN** the call passes `target: "user"`
- **AND** the user file has a comment line and the section cannot be edited in place
- **THEN** `next` starts `Edit section <key> in <user file path> by hand`

### Requirement: User target rejections
With `target: "user"`, the tool SHALL return a `DomainError` with a `Suggestion` and write nothing when any key is a project section (`version`, `jira`, `commit`, `pr`, `plan`, `execute`), or when `SDLC_USER_CONFIG` is unset and no home directory is available.

- No home directory: Suggestion `Set SDLC_USER_CONFIG to a file path, or use target project.`

#### Scenario: Project section with the user target
- **WHEN** the call passes `target: "user"` and `sectionsJson` `{"commit":{"style":"conventional"}}`
- **THEN** the tool returns a `DomainError` with a `Suggestion`
- **AND** neither `.sdlc-v2/config.toml` nor the user file is written

#### Scenario: No home directory
- **WHEN** `SDLC_USER_CONFIG` is unset and no home directory is available
- **AND** the call passes `target: "user"` with a local section
- **THEN** the tool returns a `DomainError` with Suggestion `Set SDLC_USER_CONFIG to a file path, or use target project.`
- **AND** nothing is written

### Requirement: Flag-set answers stored as tables
Before it writes any section, the tool SHALL convert each `flag-set` field answer (`ship.steps`, `ship.quick`) from an array of selected step names to a table of every step name → `true` or `false`, and SHALL write nothing when an answer is not valid.

- A table answer passes through with no added keys. A JSON `null` answer clears the key, as today.
- An error is a `DomainError` with a `Suggestion`. The scenarios below give each error text.

#### Scenario: Array answer becomes a table
- **WHEN** `local.toml` has `[ship]` with `steps = ["execute", "review", "harden"]` and `bump = "patch"`
- **AND** the call writes `{"ship":{"steps":["execute","review","harden"],"bump":"patch"}}`
- **THEN** the file has a `[ship.steps]` table with all ten step names
- **AND** `execute`, `review` and `harden` are `true` and the other seven are `false`
- **AND** `ship.bump` is still `patch` and the old `steps = [` line is gone

#### Scenario: Quick answer becomes a table
- **WHEN** `local.toml` has `quick = ["execute"]` under `[ship]`
- **AND** the call writes the `ship` section with `"quick": ["execute","pr"]`
- **THEN** the file has a `[ship.quick]` table with ten keys
- **AND** only `execute` and `pr` are `true`

#### Scenario: Empty answer
- **WHEN** the call writes `{"ship":{"steps":[]}}`
- **THEN** the `[ship.steps]` table has ten keys and every value is `false`

#### Scenario: Table answer passes through
- **WHEN** the call writes `{"ship":{"steps":{"execute":true,"harden":true}}}`
- **THEN** the step table holds only the keys `execute` and `harden`

#### Scenario: Old multi-line list replaced
- **WHEN** `local.toml` has `steps = [` followed by `"execute",` and `]` on separate lines under `[ship]`
- **AND** the call writes a `steps` array answer
- **THEN** the old list is gone and the step table is written

#### Scenario: Old inline table replaced
- **WHEN** `local.toml` has `steps = { execute = true }` under `[ship]`
- **AND** the call writes a `steps` array answer
- **THEN** the old inline table is gone and the step table is written

#### Scenario: Existing header table replaced
- **WHEN** `local.toml` already has a `[ship.steps]` header table
- **AND** the call writes a `steps` array answer
- **THEN** the file has exactly one `[ship.steps]` table, with the new values

#### Scenario: Unknown step name
- **WHEN** the call writes `{"ship":{"steps":["hardn"]}}`
- **THEN** the tool returns a `DomainError` with the message `ship.steps answer has an unknown step "hardn".`
- **AND** the `Suggestion` is `Use only these names: execute, commit, review, verify-openspec, archive-openspec, harden, learnings-commit, pr, verify-pipeline, await-remote-review.`
- **AND** no section of the call is written

#### Scenario: Unknown key in a table answer
- **WHEN** the call writes `{"ship":{"steps":{"hardn":true}}}`
- **THEN** the tool returns a `DomainError` that names `hardn`
- **AND** the file is unchanged

#### Scenario: Non-bool table value
- **WHEN** the call writes `{"ship":{"steps":{"harden":"yes"}}}`
- **THEN** the tool returns a `DomainError` with the message `ship.steps.harden must be true or false, got "yes".`
- **AND** the `Suggestion` is `Send true or false for each step, or send an array of step names.`
- **AND** the file is unchanged

#### Scenario: Scalar answer
- **WHEN** the call writes `{"ship":{"steps":"harden"}}`
- **THEN** the tool returns a `DomainError` with the message `ship.steps answer must be an array of step names or a table of step → true/false, got string.`
- **AND** the `Suggestion` is `Send an array of step names, for example ["execute","review"].`
- **AND** the file is unchanged

#### Scenario: Same answer twice
- **WHEN** the call writes the same `steps` array answer two times
- **THEN** the file bytes after the second write equal the file bytes after the first write

#### Scenario: Old list replaced by a table
- **WHEN** `local.toml` has `steps = ["execute"]` under `[ship]`
- **AND** the call writes a `steps` array answer
- **THEN** no `steps = [` line remains in the file

### Requirement: Whole guardrails table keeps every id
The tool SHALL refuse a call, before it writes any key, when a key `plan`, `plan.guardrails`, `execute` or `execute.guardrails` would remove a guardrail id that `config.toml` holds in that section.

- A covered key counts with an object value and with `null`.
- The new value keeps an id only when the id holds a table.
- The tool reads `config.toml` once, only when the call holds a guardrail key.

#### Scenario: Null id in the new value
- **WHEN** `config.toml` has `[plan.guardrails.a]` and `[plan.guardrails.b]`
- **AND** the call writes `{"plan.guardrails":{"a":{"severity":"error"},"b":null}}`
- **THEN** the tool returns a `DomainError` containing `would remove guardrails [b]`

#### Scenario: Whole table drops an id
- **WHEN** `config.toml` has `[execute.guardrails.a]` and `[execute.guardrails.b]`
- **AND** the call writes `{"execute.guardrails":{"a":{"severity":"error","description":"d"}}}`
- **THEN** the tool returns a `DomainError` containing `would remove guardrails [b]`
- **AND** `config.toml` is byte-identical

#### Scenario: Null on a table that holds ids
- **WHEN** `config.toml` has `[plan.guardrails.a]`
- **AND** the call writes `{"plan.guardrails":null}`
- **THEN** the tool returns a `DomainError` containing `would remove guardrails [a]`
- **AND** `config.toml` is byte-identical

#### Scenario: Section key without guardrails
- **WHEN** `config.toml` has `[plan.guardrails.a]`
- **AND** the call writes `{"plan":{"tasks":{}}}`
- **THEN** the tool returns a `DomainError` containing `would remove guardrails [a]`

#### Scenario: Whole table keeps every id
- **WHEN** `config.toml` has `[execute.guardrails.a]` and `[execute.guardrails.b]`
- **AND** the call writes `execute.guardrails` with the ids `a`, `b` and `c`
- **THEN** the tool writes the three tables

#### Scenario: Array-of-tables form
- **WHEN** `config.toml` holds `[[plan.guardrails]]` entries with the ids `a` and `b`, and one more entry with the id `a`
- **AND** the call writes `plan.guardrails` with only the id `a`
- **THEN** the tool returns a `DomainError` containing `would remove guardrails [b]`
- **AND** the id `a` is not listed twice

#### Scenario: One-id key keeps the others
- **WHEN** `config.toml` has `[execute.guardrails.a]` and `[execute.guardrails.b]`
- **AND** the call writes `{"execute.guardrails.a":{"severity":"warning","description":"d"}}`
- **THEN** `[execute.guardrails.b]` is unchanged

#### Scenario: Two refused keys
- **WHEN** `plan.guardrails` and `execute.guardrails` each drop an id
- **THEN** the tool returns one `DomainError` that names both keys in sorted order

#### Scenario: Refused key stops the whole call
- **WHEN** one key of the call is a one-id key
- **AND** another key would remove a guardrail id
- **THEN** the tool returns the `DomainError`
- **AND** no key of the call is written

#### Scenario: Absent config file
- **WHEN** `.sdlc-v2/config.toml` does not exist
- **AND** the call writes `{"execute.guardrails":{"a":{"severity":"error","description":"d"}}}`
- **THEN** the tool writes the file

#### Scenario: Guardrails value is not a table
- **WHEN** `config.toml` holds `plan.guardrails = "x"`
- **AND** the call writes `plan.guardrails` with the id `a`
- **THEN** the tool replaces the value, because a value that is not a table holds no ids

#### Scenario: Invalid TOML
- **WHEN** `config.toml` is not valid TOML
- **AND** the call holds a guardrail key
- **THEN** the tool returns a `DataError` containing `is not valid TOML`
- **AND** nothing is written

### Requirement: Keys inside an array-of-tables guardrails section are refused
The tool SHALL refuse a call, before it writes any key, when a key inside a guardrails table (`<section>.guardrails.<...>`, with a value or `null`) targets a section that `config.toml` holds as a non-empty array of tables (`[[<section>.guardrails]]`). The write would replace the whole array and remove its other entries.

#### Scenario: One-id key on the array form
- **WHEN** `config.toml` holds `[[plan.guardrails]]` entries with the ids `a` and `b` and no comment line
- **AND** the call writes `{"plan.guardrails.c":{"severity":"warning","description":"d"}}`
- **THEN** the tool returns a `DomainError` containing `holds as an array of tables ([[plan.guardrails]])`
- **AND** the Suggestion tells the user to convert each entry to a named table `[plan.guardrails.<id>]`
- **AND** `config.toml` is byte-identical

### Requirement: Field value check
Before any write, the tool SHALL check each new value of a form field against the field list. A refused value SHALL stop the call with a `DomainError` that names each field, its form section id, its config path, and what the field accepts. No file SHALL change.

#### Scenario: Bad new value
- **WHEN** a call sets `ship.bump` to `huge` and the target file holds `bump = "patch"`
- **THEN** the call returns a `DomainError` that names `ship.bump` and the options `patch`, `minor`, `major`
- **AND** the bytes of each file stay the same

#### Scenario: Section id in the error
- **WHEN** a call sets a bad `style.tone`
- **THEN** the error names the section `communication-style` and the path `style.tone`

#### Scenario: Unreadable target file
- **WHEN** the target file is larger than the size limit of the check
- **THEN** the call returns a `DataError` that names the file, its size, and the limit

### Requirement: Values with no check
The check SHALL pass, with no check, a value that equals the value in the target file, a JSON null, and a key with no form field.

#### Scenario: Stored value passes
- **WHEN** a call sends `ship.bump = "rc"` and the target file already holds `bump = "rc"`
- **THEN** the check does not refuse `ship.bump`

#### Scenario: Null value passes
- **WHEN** a call sends `ship.bump` as JSON null
- **THEN** the check does not refuse `ship.bump`

### Requirement: Limits of one value
The check SHALL refuse a new value that is outside the limits of its field type. The limits come from the `type`, `options`, `min` and `max` of the field in the field list.

#### Scenario: Boolean field
- **WHEN** a new value of a `boolean` field is not `true` or `false`
- **THEN** the check refuses the value

#### Scenario: Enum field
- **WHEN** a new value of an `enum` field is a text that is not in `options`
- **THEN** the check refuses the value

#### Scenario: Multi-enum field
- **WHEN** a new value of a `multi-enum` field is not a list, holds an entry that is not in `options`, or holds an entry twice
- **THEN** the check refuses the value

#### Scenario: Number field
- **WHEN** a new value of a `number` field is not a whole number, is below `min`, or is above `max`
- **THEN** the check refuses the value
- **AND** with no `max`, the check refuses a value above 2147483647

#### Scenario: String field
- **WHEN** a new value of a `string` field is not a text, or is a text of more than 1024 bytes
- **THEN** the check refuses the value

#### Scenario: List field
- **WHEN** a new value of a `list` field is not a list of texts, has more than 64 entries, or has an entry of more than 1024 bytes
- **THEN** the check refuses the value

#### Scenario: Push secret name
- **WHEN** a new value of the `version` field `pushAuth.secretName` is a name that the CI script generator does not accept
- **THEN** the check refuses the value
- **AND** an empty text passes

### Requirement: Research section goes to the local file
The tool SHALL route the section key `research` to `.sdlc-v2/local.toml`, because `research` is a top-level property of `plugins/sdlc/schemas/sdlc-local.schema.json`.

| Key | Type | Default | Values |
|---|---|---|---|
| `research.maxParallelWorkers` | integer | 4 | 1 to 8 |

#### Scenario: Research key written
- **WHEN** `sectionsJson` is `{"research":{"maxParallelWorkers":4}}`
- **THEN** `.sdlc-v2/local.toml` gets the `research` table
- **AND** `.sdlc-v2/config.toml` is not written
- **AND** the tool returns no error

### Requirement: releaseCommit pair check on write
A write of the `version` section SHALL refuse `versionFile.releaseCommit = true` unless `versionFile.enabled` and `tag.enabled` are both `true`.

#### Scenario: Valid pair
- **WHEN** the write sends `releaseCommit = true` and both switches `true`
- **THEN** the write succeeds

#### Scenario: Bad pair
- **WHEN** the write sends `releaseCommit = true` and a switch `false` or absent
- **THEN** the write returns `SetupFieldError` with path `version.versionFile.releaseCommit` and message `needs version.versionFile.enabled = true and version.tag.enabled = true. Set both to true, or set releaseCommit to false`
- **THEN** nothing is written

#### Scenario: Key omitted
- **WHEN** the write omits `releaseCommit`
- **THEN** the key is dropped and the config loads it as `false`
