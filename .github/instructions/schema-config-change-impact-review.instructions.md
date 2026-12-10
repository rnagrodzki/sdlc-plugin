---
applyTo: "internal/config*/**/*.go,internal/**/config*.go,plugins/sdlc/schemas/**,plugins/sdlc/templates/**"
---
# schema-config-change-impact-review — Review Instructions

Config and schema structure changes must identify all secondary readers (migrators, codegen, test fixtures) alongside primary writers

Default severity: high

- Verify that config template files in `plugins/sdlc/templates/`
  (config.toml, local.toml) have field names and enum examples that match
  the updated schema — renamed schema fields must be reflected in template
  comments and defaults.
- When new config keys are added, verify each is named literally in a test
  case list (a table-driven test's case entries or direct assertions), not
  only exercised by generic map-based iteration — reviewers must see the
  coverage in the diff without reading the test's walker logic.
- When a change adds a key to a config table that more than one writer changes (two setup sections, a dashboard form, a skill step), check that each writer keeps the keys that it does not own, that each set or unset predicate counts the same keys in Go code, the dashboard and SKILL.md, and that a text that names the shared keys lists every one.
