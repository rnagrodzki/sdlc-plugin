## ADDED Requirements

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
