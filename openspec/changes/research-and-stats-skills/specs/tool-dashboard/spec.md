## MODIFIED Requirements

### Requirement: Actions and inputs
The tool SHALL select its operation from `action`, one of `ensure`, `status`, `stop`, and SHALL read `open` and `tab` only for `ensure`.

| Input | Encoding | Example |
|---|---|---|
| `action` | plain text, `ensure`, `status`, or `stop` | `ensure` |
| `open` | JSON bool, `ensure` only | `true` |
| `tab` | plain text, `ensure` only, one of `pipelines`, `activity`, `history`, `preplans`, `research`, `stats`, `setup` | `setup` |

#### Scenario: Unknown action
- **WHEN** the call passes `action:"restart"`
- **THEN** the result is a `DomainError` that lists `ensure`, `status`, `stop`
- **AND** the error has a Suggestion

#### Scenario: Unknown tab
- **WHEN** the call passes `action:"ensure"` and `tab:"bogus"`
- **THEN** the result is a `DomainError` that lists `pipelines, activity, history, preplans, research, stats, setup`
- **AND** the error has a Suggestion
- **AND** no server starts

#### Scenario: Tab with status or stop
- **WHEN** the call passes `action:"status"` or `action:"stop"` with a `tab` that is not empty
- **THEN** the result is a `DomainError` with the message `dashboard: tab is for action ensure only, got action "<action>"`
- **AND** no server starts or stops

#### Scenario: Open the Stats tab
- **WHEN** the call passes `action:"ensure"`, `open:true` and `tab:"stats"`
- **THEN** the tool opens `http://127.0.0.1:<port>#stats`
