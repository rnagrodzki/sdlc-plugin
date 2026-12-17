---
applyTo: "plugins/sdlc/templates/**,plugins/sdlc/schemas/**"
---
# template-schema-sync — Review Instructions

Template files (plugins/sdlc/templates/*.toml) must not diverge from the JSON schema (plugins/sdlc/schemas/*.json) — defaults and comments must accurately reflect all enum constraints, required properties, minItems, and other schema validation rules.

Default severity: high

## Verification Checklist
- Each template key whose schema sets an enum, minItems, a bound, or a rejected empty value has a comment that states that constraint.
- Each live line of a template validates against the schema, a placeholder with an empty value too. A comment that tells the user to set a value leads to a config that passes the schema. A key with a pattern, a length limit or an item limit has a comment that states it. A comment on a table names each key that the schema allows, or says that it names only some. A comment that calls a constrained key free-form, or that states an old default, is a finding.
