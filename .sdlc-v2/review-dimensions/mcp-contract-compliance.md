---
name: mcp-contract-compliance
description: Validates MCP tool structs follow structural contracts — *In fields have jsonschema_description tags stating plain-text vs JSON-encoded input; closed sets have enum tags; *Out structs have Next; errors populate Suggestion.
triggers:
  - "internal/tools/**"
  - "internal/mcpserver/**"
severity: high
---

Review changed MCP tool structs for structural contract compliance.
These rules codify the patterns established by the MCP Tooling Hardening
plan and enforced by the `mcp-parameter-documented`, `mcp-error-has-suggestion`,
and `mcp-output-drives-behavior` guardrails.

## Input struct contracts (`*In`)

- Every exported field on an `*In` struct MUST have a `jsonschema_description:"..."`
  struct tag. The description should explain what the field does, when to set it,
  and what happens when omitted (for `omitempty` fields).
- Fields representing a closed set (validated by a `switch` statement or
  constant block in the handler) MUST additionally have a
  `jsonschema:"enum=val1,enum=val2"` tag listing all accepted values.
  Do NOT add enum tags to open-ended fields — only genuinely closed sets.
- Examples of closed sets in this codebase:
  - `releaseLevel`: major, minor, patch (validated at pr.go switch)
  - `releaseSource`: user, config, pipeline (validated at pr.go switch)
  - `quality`: full, balanced, minimal (ShipPrepareIn)
- Examples of open sets (do NOT enum):
  - `rebase`: ship SKILL.md says other strings are "informational"
  - `title`, `body`, `branch`: free-form text
- Handlers MUST validate input shapes and reject invalid schemas loudly
  before processing, rather than silently producing degraded output.
- A closed-set field's `jsonschema_description` MUST list every allowed value.
  A description that calls the field plain text or free text is a finding,
  even when the field has an enum tag.
- A closed set that a description names MUST be listed in full. This holds for
  a set inside a JSON-encoded or free-form field (for example the `reason`
  values of the `held` entries inside a `detail` object), not only for a field
  with an enum tag: the `jsonschema_description` of the outer field lists each
  key the handler reads and each value it accepts inside. A registered tool or
  action description that names the values of a closed set is built from the
  canonical list, not typed by hand, so a new member cannot leave it stale. A
  description that names some members, names a member the code lacks, or calls
  the set free text is a finding. A test compares the description with the
  canonical list. This extends the closed-set bullet above, which names a field
  with an enum tag only. Example: a `detail` description that described `held`
  incompletely, and a tool description that typed the held reasons by hand.

## Output struct contracts (`*Out`)

- Every `*Out` struct that serves as a tool's primary output MUST have a
  root `Next string json:"next"` field, which the renderer hoists to the
  result's `**Next:**` line. A genuinely terminal tool may omit it, but its
  tool description must say so.
- `Next` must be populated with an exact per-outcome string, not free-form
  interpolation. Pattern: `VersionPrepareOut.Next` at version.go.
- Every exported `*Out` field that the diff adds, or whose meaning the diff
  changes, MUST have a `jsonschema_description:"..."` tag. The tag says what
  the field holds, when the handler sets it, and when it is empty or left out
  (an `omitempty` or `omitzero` tag). A field added to an existing struct needs
  the tag even when the older fields of that struct have none. A `[]string`
  field that carries warnings or messages is a field like any other. A new
  `*Out` field with no tag is a finding. This extends the `*In` rule above,
  which names `*In` fields only. Verify: list each `*Out` field in the diff and
  read its tag. Example: a `Warnings` field added to an existing `*Out` struct
  with no tag.
- An `*Out` list or count field whose empty or zero value can come from two causes (nothing was found, and the check did not run, was skipped or failed) states both causes in its `jsonschema_description`, or the struct carries a second field (a status, a reason or a warning) that tells the causes apart. A tag that says only 'empty when none' for such a field is a finding: the caller reads 'not checked' as 'clean'. List each code path that leaves the field empty and read the tag against all of them. A test asserts the rendered output for each cause. This extends the `*Out` tag bullet above, which asks the tag to say when the field is empty but not that it names every cause. Example: a drift list that was empty both when no script had drifted and when the drift check did not run.
- The `jsonschema_description` rule covers every struct type that a tool schema or rendered output reaches, not only the top-level `*In` and `*Out` struct: the element type of a slice or map field, a nested struct field and a shared item type (for example a list of follow-up items). Every exported field of such a type MUST have a tag that says what it holds, its unit or format when it has one, and when it is empty or left out. A field of a nested or element type with no tag is a finding, also when the diff adds only the type. Verify: for each `*In` and `*Out` field in the diff, resolve its Go type. When the type is a slice, a map, a pointer or a struct, list each exported field of the resolved type and read its tag. This extends the `*In` and `*Out` tag bullets above, which name the fields of the top-level struct only. Example: a list item type whose fields had no tags.
- Every `*Out` type that the diff adds, and every `*Out` field that the diff adds or whose fill rule it changes (also a field of a nested or element type), MUST be pinned by a test that calls the registered tool, through the real registration in `internal/mcpserver`, and asserts the rendered output. A call of the handler function, or a render of the Go struct alone, does not count. The test covers each path that fills the field and each path that leaves it empty, and asserts the line of the field when it is filled and its line or its absence when it is empty (rule 14 in `docs/internal/mcp-output-contract.md`). Verify: list each new or changed `*Out` field in the diff, then grep the `_test.go` files of `internal/tools` and `internal/mcpserver` for its JSON key and confirm that each hit goes through the registered tool. A field that no registered-tool test reaches is a finding, also when the diff adds only the type. This extends the `*Out` tag bullets above, which check the tags and not the tests. Example: a new output type for a written report whose fields no registered-tool test reached.
- Tools publish no output schema. The renderer in `internal/mcpserver`
  shows the LLM the concrete shape by rendering every field with its JSON
  key as the label, so the output shape is visible in the result itself.
  Verify: `grep -rn 'OutputSchema' internal/ --include='*.go'` returns no
  non-test hit.
- Handler signatures SHOULD return a concrete `*Out` type. At least three tools
  return `any` across dozens of actions: `execute_state`
  (`internal/tools/execute_state.go`), `ship_state`
  (`internal/tools/ship_state.go`) and `jira` (`internal/tools/jira.go`).
  `setup_prepare` (`internal/tools/setup.go`) also returns `any`.
  The reflection renderer walks those too, so `any` is a readability cost,
  not a contract violation. A new tool with a single output shape has no
  reason to use it. (`poll_await` is NOT one of them — it returns a
  concrete `stepper.Envelope`.) Verify with
  `grep -rn 'mcpserver.Ctx, in [A-Za-z]*) (any, error)' internal/tools/*.go`.
  Do not expect a fixed hit count: the grep also lists handlers that the diff
  does not touch. Compare each hit with the tools above, and flag a hit that
  the diff adds for a tool with a single output shape.
- A nil or empty collection must render as `(none)`. The renderer does
  this at the dispatcher level (`renderNone` in
  `internal/mcpserver/render.go`), so handlers do not have to
  pre-initialize slices, and no result may show a blank line or an empty
  heading where a collection was.
- `omitempty` wins over `(none)`. Rule 14 in `docs/internal/mcp-output-contract.md`
  runs first, when the renderer collects a struct's fields: a field tagged
  `omitempty` or `omitzero` with an empty value is left out completely. Only
  an untagged field renders `- <key>: (none)`. So "absent" in a skill or doc
  means the field carries `omitempty`, and "`(none)`" means it does not.
  Decide per field: drop `omitempty` when the reader must see that the value
  is empty (for example `ShipVerifySideEffectOut.Expected`). When a doc says
  a field is absent, check its tag with `grep -n '<jsonKey>' internal/tools/*.go`.
- A `*Out` field, or a field of a nested card or element type, that carries text the code did not write (a plan path, a note read from a file, a copied line) has a `jsonschema_description` that states what the handler does to the text: secret-shaped parts are masked, the cap with its unit, and the marker that shows a cut. A tag that says only what the field holds, while the code masks and cuts the text, is a finding, because the caller cannot tell a cut value from a whole one. Every sibling output that carries the same text applies the same mask, cap and marker. A tag cannot be built from a constant, so a test compares the number in the tag with the constant. This extends the `*Out` tag bullets above, which check what a field holds and when it is empty, not the mask and the cut. Example: a card field for working notes whose tag said nothing about masking or the cut.
- The same field name or meaning in two outputs of one tool (two actions, two kinds of card, a card and a status record) has one shape. List each field of the diff that a sibling output also carries, and compare the Go type, the shape (string, object, list), the form of the value (a relative or an absolute path), the empty value and the JSON key. A pair that differs is a finding: give both one type and one builder, or rename the one that differs. A test fills the field in each sibling and asserts the same rendered shape. This extends the `*Out` tag bullets above, which check each field alone and not its sibling. Example: a `planFile` field that had two shapes in sibling outputs.

## Error contracts

- When a handler returns a `DomainError`, `InfraError`, or `DataError` with
  a recoverable condition (the caller can do something to fix it), the
  `Suggestion` field MUST be populated with a specific recovery instruction.
- A no-op or empty outcome (for example 'nothing to promote', 'already up
  to date', 'no changes') is recoverable by definition. Its handler MUST
  return a typed error with a specific `Suggestion`, or a success `*Out`
  with a specific `Next`, that states what makes the operation applicable
  or how to confirm the work is done. An untyped `errors.New` or
  `fmt.Errorf` return for this outcome, or reliance on the
  `defaultRecovery` fallback, is a finding.
- An `*Out` that states a refusal, a failed check or an unknown result in a verdict field (`ok`, a status, a `Details` text) and not as a typed error MUST set `Next` to a recovery step for each cause that reaches the value. A cause with no step is a finding. A diff that widens what a verdict value means (a new cause for `ok` false, a new status member) MUST update, in the same change, the `jsonschema_description` of the field, the description of each input that selects it, and each reader of the value. A test per cause calls the registered tool and asserts the whole `Next`. This extends the no-op bullet above, which covers empty outcomes and not failed verdicts. Example: a tag-ancestry check whose git-error and unknown-tag outcomes returned `ok` false with a `Details` text and no recovery step, after `ok` was widened to cover them.
- A `Suggestion` MUST name a recovery action the caller can perform. The named
  tool or action MUST accept the input that failed and MUST be able to change
  the failing condition. A `Suggestion` that sends the caller to a tool that
  cannot fix the error is a finding.
- For each error branch, list every input state that reaches it (for example a
  missing path, a directory, a symlink, an unreadable file, a file over a size
  cap) and check the `Msg`, the `Suggestion` and each registered description of
  the branch against every state. A retry or overwrite `Suggestion` for a
  state that a retry cannot change, a universal claim such as 'every state' or
  'always' that one state breaks, and a `Msg` that names one cause for a
  branch that several causes reach (for example 'hand-written' for a
  marker-less legacy file and an oversize file) are findings. Split the branch
  by cause, or word the text for the whole set. This extends the
  recovery-action bullet above, which checks only that the named tool accepts
  the failing input.
- The first step of a `Suggestion` MUST NOT repeat or cause the harm that the
  error reports. When the failing call can discard stored data (a rewrite that
  drops entries, an overwrite, a delete), the first step reads or backs up that
  data, or names a call that cannot discard it, and any retry of the same call
  comes after that step. A `Suggestion` that sends the caller to retry the
  write that discarded data is a finding. This extends the recovery-action
  bullet above, which checks that the named tool can change the failing
  condition but not that the step is safe to run.
- The error class MUST match the cause. `DomainError` means the caller's input
  is wrong. `InfraError` means a filesystem, network or process operation
  failed. `DataError` means stored data is wrong: it fails to parse, fails its
  schema, or breaks an invariant (for example two files for one key). Check
  the class against `docs/internal/mcp-output-contract.md`. A class that does not match
  the cause is a finding, because the renderer picks the default recovery text
  from the class.
- A `Next`, `Suggestion` or retry hint that tells the caller to call a tool
  again MUST pass every argument that selects the target record (a run ID, a
  worker ID, a branch, a path) with the value the handler resolved. A retry
  that drops a selecting argument can reach another record, such as the run of
  another session, and is a finding. Text built from a value that can be
  empty, or that the renderer shows as `(none)`, MUST leave out that clause or
  name the step that supplies the value; a hint that tells the caller to pass
  `(none)` is a finding. A test per state (value set, value empty) calls the
  registered tool and asserts the rendered text. This extends the per-outcome
  `Next` bullet and the recovery-action bullet above: they check that the text
  is specific and that the named tool can fix the error, not that the call it
  describes keeps the target. Example: a retry hint that omitted `runId`, and
  a `Next` that named a `runId` that could be `(none)`.
- A format check that reports each refusal as a finding or an error with its own `Msg` and `Suggestion` (a heading shape, a table layout, a one-line form such as a `P12` row) is read branch by branch. List each refusing branch and each cause that reaches it. These are findings: a `Suggestion` shared by several unlike causes; a `Suggestion` for a closed-set field (a `Kind`, a label) that omits an allowed value or types the list by hand; a fallback branch whose text does not print the offending line (cut to one named cap); a branch that two causes reach under one text (a repeated id and a malformed id). Split the branch by cause, or word the text for both. A test for each branch asserts the whole `Msg` and `Suggestion`. This extends the branch-state bullet above, which covers the error branches of a handler, to the findings of a format check. Example: one `Suggestion` that served about ten refusals of a format rule, and a fallback message with no offending line.

Every error result MUST render a non-empty `## Do this` section. When a typed
error carries no `Suggestion`, `defaultRecovery(code)` supplies one; a rendered
error with an empty or missing `## Do this` section is a defect.
`defaultRecovery` is called from `renderError`; locate both with
`grep -rn 'defaultRecovery' internal/`.

- An error or warning about a stored or skipped file (a file that failed to parse, a file that the handler skipped, a file over a cap) MUST name the file path and the cause. A `DataError` or `InfraError` sets `Cause` to the lower-level error, and its `Msg` names the file. A skip reported with no file name, or with a fixed text that drops the cause, is a finding: the caller cannot tell which file to repair or why. When the handler skips several files, the output names each one, or states the cap and the count left out. A test makes one file fail and asserts the whole `Msg`, the `Suggestion` and the cause with `errors.Is` or `errors.As`. This extends the error-class bullet above, which picks the class and does not require the file or the cause in the text. Example: a skipped-file `DataError` that named no file and no cause.

## Handler input validation

- When a handler receives new fields in an `*In` struct, it must explicitly
  validate each field's type and value before using it. Silent type
  coercion (e.g. accepting a string when an int is expected, silently
  falling back to a default value) is a defect. Handlers must fail-loud:
  validate or reject, never silently coerce. For example, if a field is
  expected to be one of a known set of values, the handler must check it
  against that set and reject unknown values with a `DomainError`, not
  silently fall back to a default.
- A handler input whose effect depends on another input, or on the caller's
  scope, MUST have a stated outcome for the case it does not support. An input
  that takes effect only with another input (for example a run ID that is read
  only when a resume flag is set) and is set alone MUST be rejected with a
  `DomainError`, or ignored with a warning that names the input and the
  effect. An input that selects a stored record (a run ID, a path) MUST state
  and test the result for a record of another scope (another branch, session
  or owner): refuse it, or accept it with a warning that names the owner. An
  input that the handler drops with no error and no warning is a finding. A
  test per case asserts the error or the warning. This extends the validation
  bullet above, which checks the type and value of each field and not its use
  together with other fields. Example: a run ID set without a resume flag was
  ignored, and a run ID of another branch was accepted.

## Output field conventions for []string

- A `[]string` output field carrying message content holds one message per
  array element. When a handler populates such a field with both an error
  message and a recovery suggestion from the same condition, each goes in a
  separate array element — do not splice them into one string. Example:
  `Errors: {mkErr.Error(), mk.Suggestion()}` for two elements, not
  `Errors: {mkErr.Error() + "\n" + mk.Suggestion()}` for one.

## Parameter contract versioning

- When an existing `*In` struct parameter gains a second effect or behavior
  (e.g., a `SkipConfigCheck` flag that previously only skipped preflight
  checks now also skips a new moved-keys migration), its
  `jsonschema_description` tag MUST be updated to document all effects. A
  parameter whose description is stale relative to its handler code is a
  contract violation because the LLM cannot determine when to set the flag
  based on incomplete documentation.
- Handlers must re-verify that all callers of the updated parameter
  understand its new behavior, and that code paths using the flag account
  for both effects.

## Output field contract versioning

- When an existing `*Out` struct field gains a second source or case (e.g.,
  an `Errors` field populated by a new code path, or a `Sources` map that
  now includes a value from a new config file), its `jsonschema_description`
  tag MUST be updated to document all sources/cases. An output field whose
  description is stale relative to the handler code is a contract violation
  because the LLM cannot determine the field's reliability or provenance.
- When a handler gains a new filesystem side effect or reads a new config
  source, the handler's registered tool/action description (passed to
  `RegisterTools` in `internal/mcpserver`) MUST be re-read and audited for
  claims now falsified by the new behavior. Example: a handler description
  claiming 'Stateless' or 'read-only' must be revised if the handler now
  writes files or reads a new config source.
- When an output field holds provenance/source labels (e.g., a `Sources` map
  whose values indicate where a setting came from), and a handler now reads
  from a new file or location, the provenance enum must be re-verified:
  (1) the label still accurately names the source;
  (2) any SKILL.md or sibling tool that gates behavior on the label
     (`if sources.X == "config"`) is checked to confirm the new behavior is
     semantically compatible with the gate.
- A description that says an action sets, links, clears or updates another
  record (a progress row, a status field, a stored ID) MUST state when it
  does so: for which outcome or kind, for which rows, and what happens when
  the other write fails or no row matches. A description that states the
  change as unconditional while the code skips it in one case (a failed
  write, a missing row, a different kind) overstates the behavior and is a
  finding. Trace each claimed side effect to the handler branch that
  performs it, and check both the `jsonschema_description` tags and the
  registered tool and action description. This extends the stale-description
  bullets above: those catch a description that omits new behavior, this
  catches one that claims more than the code does.
- Text that the calling model reads (a `jsonschema_description`, a
  registered tool or action description, an error `Msg` or `Suggestion`, a
  `Next` or warning text) MUST name only what the caller can see: a tool, an
  input or output field by its JSON key, a file path, or a value with its
  unit. It MUST NOT name a Go identifier (a constant, function, type or
  struct field), because the model cannot look it up or act on it. State the
  value instead, built from the constant. A Go identifier in such text is a
  finding. This extends the description bullets above, which check that the
  text is present and true, not that the model can use it. Example: an `*In`
  field description that named a Go identifier.
- A `jsonschema_description`, or a registered tool or action description, of a bool, status or reason field whose false, unset or failed value can come from several causes MUST name every cause: the action did not run, a check was skipped, a call failed, an input was refused, or a precondition was missing. The other choice is a second field in the struct (a reason or a warning) that tells the causes apart. A text that names one cause of several is a finding, because the caller reads each other cause as the named one. List each code path that sets the field to that value and read the text against all of them. A test asserts the rendered output for each cause. This extends the two-cause bullet for list and count fields, and the case-coverage bullet, which names forms of a value and the actions that take an input. Example: a `ShipDispatched` description that lists only one cause of `false`.

## Review procedure for closed-set enum tags and error-field coverage

When reviewing changes to MCP handler code, perform these concrete checks:

- **Enum-tag completeness:** For each modified handler function, identify every `switch` statement that validates a string field from an `*In` struct. Cross-reference each switched field against the struct definition and confirm it carries a `jsonschema enum=val1,enum=val2,...` tag matching the case labels. A switch on `Action` with cases "plan_format", "discovery", etc. must have `jsonschema enum=plan_format,enum=discovery,...` on the Action field.
- **Error field coverage (Suggestion):** List every point in the handler where a `DomainError`, `InfraError`, or `DataError` is instantiated (including default/fallthrough cases in switch statements). Verify each one populates the `Suggestion` field with a recovery instruction. This is a common miss in default cases — confirm they explicitly set Suggestion, not silently omit it.

## JSON-encoded string fields

- An `*In` field whose Go type is `string` but whose handler parses it via
  `json.Unmarshal` MUST have a `jsonschema_description` that explicitly
  states the JSON-encoding requirement, with an example value. A
  description that omits this (or says "free-text") while the handler
  requires JSON is a contract violation.
- For task-done/wave-done inputs: `filesAdded` must be a documented subset
  of `filesChanged`, and status fields must use the tool's declared enum
  (e.g. `DONE_WITH_CONCERNS` distinct from `DONE`) — flag any invented or
  conflated status string.
- A key that a handler reads from inside a JSON-encoded or free-form input (for example a `detail` object) is a handler input like a top-level field. The `jsonschema_description` of the outer field MUST state, for each key: its JSON type, its unit, its minimum and maximum (a number) or its maximum entry count (a list), the actions that read it, and the result when an action that does not read it receives it (rejected, or ignored with a warning that names the key). The handler MUST reject a key of the wrong type with an error that names the key, the type found and, for a list, the index of the bad entry. A read through a helper that turns a wrong type into an empty value is a finding. The value that the handler checks, stores and echoes is the same value, trimmed once. A key with no stated type or range, a key silently ignored on another action, and a wrong-typed key read as empty are findings. A test for each case calls the registered tool and asserts the whole error or warning. This extends the closed-set bullet and the validation bullets above, which cover the values of a set and the top-level fields only. Example: `seconds` and `ids` keys with no stated type or range that were silently ignored on other actions.
- A `jsonschema_description`, or a registered tool or action description, of a field MUST cover each case that the code tells apart for that field. (1) A value that the code builds in more than one form (a URL made from a host and a URL made from a path, a name with and without a prefix) is described in each form: a text that names one form is a finding. (2) An input that more than one action takes states, for each action, whether the action uses it, checks it or ignores it, and an action that accepts the value without checking it says so. This extends the JSON-encoded key bullet to top-level fields. It also extends the stale-description bullets above, which catch a text that omits new behavior or claims too much, not a text that is true but names one case of several. Verify: list the cases in the handler code for each field in the diff and read the text against each. Example: a preview URL field whose text gave one URL form, and a run ID input that one action accepted without checking while the text did not say so.

## Annotation reason accuracy

- A tool annotation (read-only, idempotent) with a reason string must be
  checked against an actual call-graph/reference search of the handler —
  a plausible-sounding reason is not evidence the annotation is correct. A
  tool annotation covers every action of the tool. When a change adds an
  action to an annotated tool, check the annotation against each side effect
  of the new action (a file write, a rename, a delete). An annotation that
  fits the old actions but not the new one (for example read-only on a tool
  whose new action writes a file) is a finding, unless
  `docs/internal/mcp-tool-annotations.md` names an exception that covers the action.

## Default and mode changes

- A diff that changes the default of a config setting that a tool reads, or adds or changes a mode value of that setting (for example a release mode such as `off`), re-states every text that names the old default or that describes what the action does in each mode: the `jsonschema_description` tag of each `*In` and `*Out` field that carries the setting, the registered tool and action description, the schema `description` and `default` keyword, the template comment and the docs page. Verify: grep `internal/tools`, `plugins/sdlc/schemas`, `plugins/sdlc/templates` and `docs` for the old default word (for example `ask`) beside the setting name, and read each tool and action description against every mode of the setting. A tag or description that still names the old default, or that lists what the action does and leaves out a mode, is a finding, also when the changed lines read correctly alone. This extends the `*In` and `*Out` tag bullets above, which check that a tag exists and that it lists a closed set, and not that it still states the current default. Example: a `releaseLevel` tag that named `ask` as the default after the default changed, and a `pr_prepare` description that was stale after the change.

## Cross-references

- General MCP tool quality rules are in `mcp-tool-review.md` — this
  dimension is specifically about structural tag/field contracts.
- Guardrails: `mcp-parameter-documented` (plan), `mcp-error-has-suggestion`
  (plan), `mcp-output-drives-behavior` (plan), `mcp-schema-tags-required`
  (execute).
