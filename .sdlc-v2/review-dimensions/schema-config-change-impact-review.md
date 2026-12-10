---
name: schema-config-change-impact-review
description: Config and schema structure changes must identify all secondary readers (migrators, codegen, test fixtures) alongside primary writers
severity: high
triggers:
  - 'internal/config*/**/*.go'
  - 'internal/**/config*.go'
  - 'plugins/sdlc/schemas/**'
  - 'plugins/sdlc/templates/**'
  - 'internal/history/**/*.go'
  - 'internal/setupmeta/**'
---

## Scope
- Identify all direct readers via grep and package imports
- Identify secondary consumers: migrators (internal/configmigrate), codegen, test fixtures, validators
- Verify each secondary consumer explicitly handles the schema version
- Run full module tests (go test ./...) to surface cross-package regressions
- Template files in `plugins/sdlc/templates/*.toml` are secondary readers
  of the config schema — when schema field names, enum values, or structure
  changes, validate that corresponding template comments, defaults, and
  field names stay synchronized.
- CI workflow files (`.github/workflows/*.yml`) and doc files (`docs/**`,
  `README.md`) that reference schema/config field names or paths are also
  secondary readers — check they stay in sync with a schema/config change.
- Config section registration: when a new section ID is added to
  `LocalSections` (`internal/config/config.go`) or any other config section
  list, verify one of two outcomes. Either the section is registered in
  `setupmeta.Sections()` (`internal/setupmeta/sections.go`) so `/setup` can
  discover it, or its user documentation (`docs/`, a SKILL.md, or the template
  comment) states that it is hand-edited only and excluded from `/setup`.
  Some sections (e.g. `executePrefs`, `workspace`) are deliberately absent from
  `setupmeta.Sections()`, so absence alone is not a defect; an undocumented
  omission is.
- When any Go struct serialized to JSON (especially `*In`/`*Out` structs
  for MCP tools) gains new exported fields, the corresponding JSON schema
  under `plugins/sdlc/schemas/` MUST be updated in the same change to
  document the new fields. Schema-code drift — schemas lacking new fields
  that the Go code writes, or vice versa — breaks downstream consumers.
  Audit: for each new exported field added to a serialized struct, grep the
  schema file to confirm a matching property definition exists with
  `jsonschema_description`.
- Shared config table: when a change adds a key to a config table that more
  than one writer changes (two `/setup` sections that map to one table, a
  dashboard form, a skill step, a tool action), grep for every writer and
  every reader of the table. Each writer changes only the keys that it owns
  and keeps the others. A write that replaces the whole table from a payload
  that lacks a key erases that key, and it is a finding. Each predicate that
  says the table is set, unset or configured (in Go code, in the dashboard,
  in a SKILL.md step) counts the same keys, and the text names each key that
  it excludes. A text that says the writers share only some keys (for
  example 'shares only `labels`') names every shared key after the change. A
  test seeds the table with the keys of every writer, writes through each
  writer, and asserts that the other keys are unchanged. Example: a `pr`
  write from the labels form that erased `releaseIntent` while a setup text
  still said that `pr` shares only `labels`.
