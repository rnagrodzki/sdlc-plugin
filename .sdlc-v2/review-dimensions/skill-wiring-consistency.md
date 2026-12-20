---
name: skill-wiring-consistency
description: Validates that SKILL.md dispatch args match actual MCP tool *In struct JSON tags AND that every tool reference is registered in internal/skillcheck shared registries — catches silent parameter drops and missing tool registrations.
triggers:
  - "plugins/sdlc/skills/**"
  - "internal/tools/**"
  - "internal/skillcheck/**"
  - "internal/shipmeta/**/*.go"
  - "internal/setupmeta/**/*.go"
severity: high
---

Review changes to skill SKILL.md files and tool `*In` structs for parameter
wiring consistency. When a skill dispatches an MCP tool, every parameter
name in the dispatch args must match a `json:"..."` tag on the tool's `*In`
struct. A mismatch means the value is silently dropped — the tool never
receives it.

## What to check

### Parameter name alignment

When a SKILL.md contains a tool dispatch instruction like:
```
Call pr_apply with title, body, releaseLevel, skipReleaseCheck: true
```

Verify each parameter name (`title`, `body`, `releaseLevel`, `skipReleaseCheck`)
exists as a `json:"..."` tag value on `PRApplyIn`. Flag any name that does
not match.

Common mismatch patterns:
- camelCase in skill vs snake_case in json tag (or vice versa)
- Renamed field in Go struct but stale name in SKILL.md
- New field added to struct but not wired in skill dispatch
- Typo in parameter name

### Conditional dispatch completeness

When a skill conditionally includes parameters, verify that ALL required
conditional parameters are included together. Example: `releaseLevel` requires
`releaseSource` — if the skill forwards one but not the other, flag it.

### Output field references

When a skill reads a tool's output (e.g., "if pr_prepare returns
accountMismatch: true"), verify the field name matches the tool's `*Out`
struct's `json:"..."` tag.

## What NOT to flag

- Parameter values (this dimension checks names and the form of a value, not
  its content), except a literal value for a guard-overriding argument (see
  Dispatch args notation clarity) and the form checks of Dispatch value form
- Skill prose that mentions a parameter name in explanatory text rather
  than in a dispatch instruction
- Parameters documented with `omitempty` that are intentionally absent in
  a specific dispatch path

### Skillcheck registry coverage

When a SKILL.md file gains or modifies a tool dispatch, verify every
`internal/skillcheck/skillcheck_*_test.go` file that enumerates MCP tools
has a matching `Register*Tools()` call. Example: if `skills/execute/SKILL.md`
adds a call to `learnings_log`, then `internal/skillcheck/skillcheck_plan_test.go`'s
`planSkillsListTools` must call `tools.RegisterLearningsTools(srv)`. A
missing registration causes the skillcheck validator to reject the tool
reference with an "unknown tool" error, but only when skillcheck's own
tests run — not during the touched package's unit tests.

### Input structure and type validation

Verify parameter names, types, and structure in a SKILL.md's constructed
tool-call args match the tool's documented schema, including for
composite/nested types.

### Output verification before downstream dispatch

Verify a tool's output structure (e.g. presence of a `## Contract` section)
before downstream tasks consume it as input.

### Sub-skill approval-gate orchestration

When a SKILL.md dispatches another skill via the Agent tool, verify that
any approval gates in the dispatched skill are satisfied at the
orchestrator level, not assumed to work within the sub-agent. Agent-tool
sub-agents cannot call AskUserQuestion directly. If a dispatched skill has
a step calling AskUserQuestion, the orchestrator must explicitly plan to:
(1) receive the paused sub-agent's request for approval, (2) call
AskUserQuestion from the orchestrator context, (3) send the user's answer
back to the sub-agent via SendMessage. Flag any dispatch of a skill with
documented approval gates that lacks an explicit orchestration strategy.

### Dispatch args notation clarity

When a SKILL.md documents a tool dispatch with flag arguments, verify the
notation is unambiguous — show a concrete filled example or explicitly
document shorthand/interpolation, rather than bare flags a reader could
take literally.

A dispatch block must also not hard-code a literal value for an argument that
overrides a guard (for example `overwrite: true` or `force: true`) on the
default path that every run takes. The default block must omit the argument or
pass false. A block that passes true must sit under the flag, mode or user
choice that the prose names as its condition. This rule and Dispatch value form
are the two exceptions to the 'Parameter values' exclusion in What NOT to flag.

### Dispatch value form

When a dispatch sets a field to a value that the step builds or copies (a
question, a title, a summary, a note, text from a reply), read the
jsonschema_description and the handler check of that field for its limits: a
cap in bytes, runes or entries, one line only, a closed set, a required prefix
or shape. Confirm that the value meets each limit on every route that reaches
the dispatch. A value that can be longer than the cap, or can hold a line break
where the field takes one line, is a finding unless the step cuts or reshapes
it and says how. A placeholder that stands for a whole question or body text,
set into a capped one-line field, is a finding.

### wave-start / task-done field name and encoding wiring

When a SKILL.md documents dispatching `wave-start` or `task-done`, verify
task-object field names match the tool's schema exactly (`name`, not
`title`), and that any field requiring JSON-encoded string input (e.g.
`filesAdded`, `verifyToken`) is documented as such in the skill's dispatch
instructions, not left implicit.

### Line-keyed pin drift

When a SKILL.md file's prose is edited in a way that shifts line numbers
(lines added or removed above a pinned reference), verify every
line-number-keyed exception map or pin table in
`internal/skillcheck/*_test.go` (or elsewhere) that references a line in
the edited file was re-derived against the new numbering. A pin left
pointing at its old line number after the file shifted silently protects
the wrong line — or no line at all — and skillcheck's own tests will not
catch this unless they assert on line content, not just line number. This
is a recurring failure mode in this repo (see commit d0567d5, "repair
line-number-keyed pins after execute SKILL.md rewire"): treat any SKILL.md
diff that adds/removes lines above a location a pin table references as
requiring the pin table to be checked, not just the SKILL.md content.

## Cross-references

- `mcp-tool-review.md` covers general tool quality.
- `mcp-contract-compliance.md` covers struct-level tag requirements.
- `skill-flow-soundness.md` covers the shape of a single skill's flow
  (reachability, gate consistency), a different failure mode from the
  parameter-wiring and pin-drift checks in this file.
- Guardrail: `skill-tool-param-sync` (execute) enforces this at execution time.
