## MODIFIED Requirements

### Requirement: Store access through ship_state only
The skill SHALL read and change deferred items only through `ship_state` actions and SHALL NOT read or edit the item files in `.sdlc-v2/items/` directly.

| Action | Returns | Notes |
|---|---|---|
| `deferred_list` | `issues`, `openCount` | `issues` holds open items only; no `display` |
| `deferred_propose_followups` | `openCount`, `groups`, `display` | `groups` maps `high` / `medium` / `low` to open items; `display` is empty when `openCount` is 0 |
| `deferred_resolve` (`detail.id`) | `ok`, `id` | Unknown key is a DomainError pointing at `deferred_list`; an item id with no file succeeds |

- An item has `id`, `key`, `created`, `source`, `priority`, `description`, `repeats`, and may have `severity`, `file`, `line`, `reason`.
- The skill never adds an item.

#### Scenario: Unknown id
- **WHEN** `ship_state({action:"deferred_resolve", detail:{id:"nope"}})` is called and no open item has the key `nope`
- **THEN** it returns a DomainError whose suggestion names `deferred_list`

#### Scenario: Resolve by id or by key
- **WHEN** `detail.id` is an item id or a key of an open item
- **THEN** `deferred_resolve` deletes the item files of that item
- **AND** the result also has `key`, `deletedFiles`, `alreadyClosed`, `warnings` and `next`

#### Scenario: Item id with no file
- **WHEN** `detail.id` is an item id with no file
- **THEN** the call succeeds and changes nothing

### Requirement: List mode
With `--list`, the skill SHALL call `ship_state({action:"deferred_list"})` and print a Markdown table of open items only, then stop without asking or changing anything.

| Column | Value |
|---|---|
| `ID` | `id` |
| `Priority` | `priority` |
| `Reason` | `reason`, else `source` |
| `Created` | `created` |
| `Description` | `description`, plus ` (file:line)` when `file` is set; `:line` dropped when `line` is 0 |

- Rows: high priority first, oldest first within one priority.
- When `openCount` is 0 it prints exactly `No deferred items open.` and no table.

#### Scenario: No open items
- **WHEN** `deferred_list` returns `openCount: 0`
- **THEN** the skill prints `No deferred items open.`

#### Scenario: Resolved items hidden
- **WHEN** one item is open and one item was resolved
- **THEN** the table has one row

#### Scenario: Item with a repeat
- **WHEN** the store holds one root item with one repeat
- **THEN** the table has one row

### Requirement: Resolve mode
With `--resolve <id>`, the skill SHALL call `deferred_resolve` directly with the given item id or key, and SHALL report the result of the tool.

| Result of `deferred_resolve` | Output |
|---|---|
| Item files deleted | `Resolved <id> without filing an issue.` and the hint that the next commit includes the delete |
| `alreadyClosed: true` | `<id> is already resolved.` |
| Any other error | The message and the suggestion as given |

- This mode asks no question and calls no `gh` command.

#### Scenario: Id already resolved
- **WHEN** `--resolve` gets an item id that has no file
- **THEN** the skill prints `<id> is already resolved.`

#### Scenario: Open id resolved
- **WHEN** `--resolve lint-fail` names one open item by its key
- **THEN** the skill calls `ship_state({action:"deferred_resolve", detail:{id:"lint-fail"}})`
- **AND** prints `Resolved lint-fail without filing an issue.`
- **AND** says that the next commit includes the deleted item files

#### Scenario: Key of two items
- **WHEN** the key names two open items
- **THEN** the skill prints the error with both item ids
- **AND** nothing is deleted
