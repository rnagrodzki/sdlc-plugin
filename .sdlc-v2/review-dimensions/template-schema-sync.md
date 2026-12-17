---
name: template-schema-sync
description: Template files (plugins/sdlc/templates/*.toml) must not diverge from the JSON schema (plugins/sdlc/schemas/*.json) — defaults and comments must accurately reflect all enum constraints, required properties, minItems, and other schema validation rules.
triggers:
  - "plugins/sdlc/templates/**"
  - "plugins/sdlc/schemas/**"
severity: high
---

When a schema enum, property set, minItems, or other constraint changes, audit all template files:

- Every default value in templates must be a valid enum member (or valid type) per the schema.
- Every comment that lists valid options must enumerate exactly what the schema permits, not a stale subset.
- Every key whose schema sets an enum, minItems, a minimum or maximum bound, or a rejected empty value must have a comment that states that constraint. A key with no such comment, or a comment that gives only the default, is a finding even when the default is valid.
- Examples in comments (e.g. `rebase = auto`) must validate against the schema.
- If a schema property is renamed or removed, the corresponding template entry must be updated or removed.
- Every live line of a template, a placeholder with an empty value too (for example `fileType = ''` or `defaultProject = ''`), validates against the schema: check each enum, pattern, minLength and format. A comment that tells the user to set a value leads to a config that passes the schema: follow the instruction of the comment and validate the result. A live placeholder that the schema rejects is a finding, and so is a comment that calls a constrained key free-form. A key with a pattern, a length limit, an item limit (minItems, maxItems) or a numeric limit has a comment that states that limit, as an enum does. A comment on a table names each key of the table that the schema allows, or says that it names only some (a table comment that leaves out `changelog.enabled` is a finding). After a default or a mode changes, grep the template for the old default and for comment text that states it. This extends the constraint-comment bullet above, which names enum, minItems, bounds and rejected empty values, and not a pattern, a length limit, a live placeholder, an omitted key or a stale default.

Mismatches here create user confusion: a user follows the template's guidance only to have their config rejected at runtime.
