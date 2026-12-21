---
name: test-coverage-review
description: New or changed Go source must ship with corresponding _test.go coverage, per this project's own plan.guardrails policy.
triggers:
  - "internal/**/*.go"
  - "cmd/**/*.go"
severity: medium
---

This repository already has 56 `_test.go` files plus `tests/integration/`
and `tests/acceptance/` suites, and `.sdlc-v2/config.toml`'s own
`plan.guardrails` states explicitly: "Every task that creates or modifies
source code must include corresponding test cases" (severity: error). Hold
new changes to that same bar:

- A new or materially-changed exported function/method in `internal/**` has
  a corresponding test in the same package (or, for behavior spanning
  packages, in `tests/integration/` or `tests/acceptance/`).
- New MCP tool handlers in `internal/tools/*.go` are covered by both a
  narrow unit test and, where the tool has side effects on the filesystem
  or git state, an integration-tagged test (`-tags integration`, matching
  what `.github/workflows/test.yml` runs).
- Error paths (not just the happy path) are exercised — this project favors
  sentinel errors and `errors.Is`/`errors.As`; tests should assert against
  the sentinel, not just a non-nil error. Each fallible call that new code
  makes (a folder listing, a stat, a read, a write) has a test in which that
  call fails; the test asserts the refusal text and the cause. Each size cap
  on a listing or a file has a test at the cap and a test one past it. In a
  table-driven test every failure row asserts its own cause with `errors.Is`
  or `errors.As`, not only the message; a row that checks the text alone
  leaves the cause unpinned. A row that injects its failure through a seam
  uses its own sentinel error and asserts it with `errors.Is`, so a failure
  at another step cannot pass; a row that checks only that an error came
  back pins nothing. The same holds for a row of bad input whose result is a
  warning, a skipped entry or a refused value and carries no error value: the
  row asserts the text or the entry that names its own defect, and the row
  differs from a valid row in that one property, so a row for another defect
  cannot pass. Example: a handler with no test for a failed
  folder listing and none for an oversize folder, and a table of bad-text
  rows that each assert only that the row was not accepted.
- Table-driven tests follow the style already established in sibling
  `_test.go` files in the same package rather than introducing a new
  pattern.
- No test is skipped or `t.Skip()`-guarded without a linked follow-up
  explaining why.
- Data-structure edge cases are tested, especially in output
  serialization: nil vs empty collections, zero counts, boundary
  conditions, and all possible output states from tool handlers (clean
  pass, empty results, error cases). Tests must verify that null never
  appears where an empty array/object is expected. A field the caller acts
  on, such as a list of skipped or empty parts, is also pinned through the
  MCP layer: one test calls the registered tool and asserts the rendered
  line, including the `(none)` form of an empty value. A test of the Go
  struct alone does not pin the rendering.
- A new or changed output field of a tool, including a value nested in a
  container field that holds extension data (for example a field of an `ext`
  map), is pinned through the MCP layer in its set form as well as its empty
  form: one test calls the registered tool with input that fills the field
  and asserts the rendered line of the field with its value. A test of the
  Go struct, or of the helper that builds the value, does not show that the
  renderer prints it. A field that no test reads through the registered tool
  is a finding. This extends the MCP-layer bullet above, which names the
  empty form of a field that the caller acts on. Example: an overview value
  added to the output of a poll tool with no test through the registered
  tool.
- Test fixtures that hardcode system state (e.g. Register*Tools call lists
  in skillcheck helpers) must be maintained in a single location, not
  duplicated across multiple test files. When system state changes, all
  dependent fixtures must be updated consistently.
- When a struct's field type changes (int -> *int) or a JSON tag changes
  (removing omitempty), identify and update every existing test in the same
  package that asserts the old serialization or default-value behavior.
  Existing tests not listed in the plan's file scope represent missed
  change scope.
- When a task modifies plugins/sdlc/skills/*/SKILL.md to add or change an
  MCP tool dispatch, verify every corresponding Register*Tools call is
  present in the matching internal/skillcheck/skillcheck_*_test.go
  registry -- grep all Register*Tools patterns before finalizing the
  task's file list. Plan Verification for such tasks must include
  `go test ./internal/skillcheck/...` (or full `go test ./...`), not just
  the modified package's unit tests.
- JS/Node test files (run via `node --test`) must be wired
  into CI (`.github/workflows/*.yml`), not just present locally — verify
  against the actual workflow file, not assumed.
- A test must actually exercise the code path it claims to cover; an empty
  body or an assertion the code never reaches does not count as coverage —
  verify by reading the test body, not by the presence of a `_test.go` or
  `.test.js` file alone. The claim includes the test name and comment: a
  name such as `LiveRunWinsOverKeptRun` needs a fixture in which the two
  sides differ and an assertion that fails when the other side wins. A name
  or comment that claims more than the assertions pin is a finding: narrow
  the name or add the assertion.
- A passing read-only preflight check does not prove a subsequent write
  operation will succeed (permission requirements can differ). Tests that
  validate preflight behavior must be distinguished from tests that
  validate the write operation itself.
- When code dispatches over a static table or enum (e.g. four moved keys:
  pr.expectedAccount, execute.auto, execute.quality,
  execute.highRiskAutoApprove), tests must exercise every entry. Count the
  table entries and verify the test case count matches; a gap means
  unreachable code under normal operation.
- Multi-step file writes (e.g. atomic writes to two files in sequence) must
  have each failure point tested: first write succeeds/second fails, first
  write fails, and both succeed. Assert the on-disk state after each
  failure to verify partial writes do not corrupt state. A restore or
  rollback that runs after a failure is a failure point too: each
  failed-restore test asserts the files on disk (which were restored, which
  were left, and that no temp or backup file remains), not only the returned
  error.
- Fallback branches that contain inner error guards (e.g., a file-write
  fallback that itself checks for read errors) must have test cases
  exercising both the primary failure (triggering the fallback) and the
  inner error condition. When the inner error cannot be produced via a real
  temp-dir filesystem (e.g., a permission error in the middle of reading),
  the code must expose an injectable seam; the test task must introduce
  that seam before the test task that exercises it (per
  no-real-fs-git-in-tests guardrail).
- When a refactor removes or widens a guard (e.g. drops a `method ==`
  check so more inputs reach a rewrite or splice), every newly admitted
  input combination needs its own test case. Removing a guard is the same
  as adding a branch: apply the same coverage bar.
- When a function has two or more discriminating inputs (e.g. a bool
  parameter combined with an enum, intent value, or configuration flag),
  every reachable combination's output must be asserted directly in a test
  case. A test exercising only one leg of a bool parameter or one value of
  an enum/intent discriminator is partial coverage; verify each combination
  named by the function's branch structure is invoked and its output state
  asserted. The discriminating inputs may come from two producers, for
  example the status field a ship run writes and the status field an
  execute run writes, which one reader merges into one result. Then at
  least one test case sets both fields in the same fixture and asserts the
  merged result; tests that set one field at a time do not show how the two
  interact.
- A handler action that serves several kinds of input (a kind, a mode, a
  source type) is tested kind by kind. Each kind has one test that calls the
  registered tool, not only the helper, and that asserts the full Summary of
  that kind. This holds when the action only reads. Each refusal, skip or
  unavailable branch that several kinds can reach has one test for each kind
  that reaches it; a test of two kinds out of four leaves the other two
  unpinned. Count the kinds in the code and the kinds in the test, and
  confirm that the two numbers match. Example: a guardrails-unavailable
  branch that is tested for two of its four kinds. This extends the
  discriminating-inputs bullet above from a bool or an enum parameter to each
  kind of an action.
- A handler whose behavior depends on a setting read from stored config (a
  mode such as `off`, `ask` or `auto`, a flag, a threshold) is tested value by
  value through the registered tool. Each valid value, including the explicit
  value that equals the default, has one row that asserts the whole output. A
  row for a value that disables or ignores an input sets that input to a valid
  value and to an invalid value, and asserts the stated result: a refusal, or
  a warning that names the field. At least one row of each value sets the
  other inputs that the handler reads (a draft flag, a base branch) to
  non-default values. A table of bad setting values uses more than one bad
  form (empty, wrong case, wrong type), not one string. A table that holds
  only valid inputs passes when the mode ignores the wrong field or reads a
  default. This extends the discriminating-inputs bullet above from a bool or
  an enum parameter to a value read from config. Example: an `off` table whose
  rows used only valid release values, set no `Draft` or `Base`, and never set
  `releaseIntent = 'ask'` through the tool.
- A new optional input of a handler action that the code passes on to a call
  that can fail (an open, a write, a launch) is tested on each outcome branch
  that the input reaches, not only on success. One test sets the input and makes
  the call fail, and asserts the whole error: the `Msg`, the `Suggestion` and
  the cause with `errors.Is` or `errors.As`. Count the outcome branches of the
  action (success, already running, call failed, input refused) and the
  branches on which a test sets the input, and confirm that the two numbers
  match. A branch tested only with the input unset leaves the path of the input
  through that branch unpinned. This extends the kind-by-kind bullet above,
  which covers kinds of input and not the outcome branches that one input
  reaches. Example: a `tab` input tested on the success branch of `ensure` and
  not on the branch where the open fails.
- A new or changed input of a tool that has several actions or several values
  (a `tab`, a kind, a mode) is pinned through the registered tool, not only
  through the handler function. Each value of a closed-set input has one test
  that calls the registered tool and asserts the whole output for that value.
  A value tested through one path leaves the other values unpinned. Each action
  that must refuse the input has one test that sets it and asserts the whole
  refusal: the `Msg`, the `Suggestion` and the cause with `errors.Is` or
  `errors.As`. A test that asserts only that an error came back, or only one
  phrase of the text, is a finding. An unknown value has one test that asserts
  the whole error text and that the call changed nothing. Count the values and
  the actions in the code and in the tests, and confirm that the numbers match.
  This extends the optional-input bullet above, which covers the outcome
  branches of one action. Example: a `tab` input with a test for the `setup`
  value through `ensure` only, an unknown-tab test that checks one phrase, and a
  `status` and `stop` rejection test that checks only for an error.
- A new unexported helper that holds logic of its own (it parses a file or a
  text, derives a set from a source, loops with a branch) has a test of its own
  that calls it with its edge inputs and asserts the whole result. A test of the
  handler that calls the helper does not count, unless one case reaches each arm
  of the helper and fails when the helper breaks. A helper with no test of its
  own is a finding. This extends the first bullet, which names exported
  functions only. Example: a helper that reads the tab names out of a
  JavaScript file, tested only through the handler that uses it.
- Every rejection branch of an input check needs its own test: a test for
  a nil `wave` does not cover the separate `wave < 1` branch. For an
  error-classification switch (e.g. a helper mapping sentinel errors to
  DomainError/InfraError), count its cases and verify one test case per
  case, asserting the error class, Msg and Suggestion, not just the Go type
  of one branch. An error branch that needs an unusual external condition
  (e.g. a git command exiting non-zero without leaving state behind) still
  needs a test when a PATH stub can reach it.
- When a task adds new config keys (e.g. `[execute] baseSync`,
  `[git] baseBranch`), each key must be named literally in a test case or
  assertion, not only exercised by a generic map-based walker, so a reviewer
  can see its coverage without reverse-engineering the test's iteration
  logic.
- Config-read error paths must be tested. When an MCP tool handler calls
  `config.Read`, `config.ReadSection`, or a similar config-loading function,
  the error path (parse failure, permission error, the `ErrNotFound`
  distinction) must have an explicit test case exercising it, not only the
  happy path where config is present. Tests must verify the error reaches
  the caller as a structured error (DomainError/InfraError with Suggestion)
  rather than being silently treated as "not configured".
- A test that injects a failure into a read of stored config or state (a fake
  loader, an injected seam) returns the form that the real loader returns: the
  same `%w` wrap and context, not a bare sentinel such as
  `config.ErrNotFound`. A bare sentinel passes when the code compares with
  `==` and fails in production, where the read wraps the cause. The test lists
  each error class that the real loader returns (not found, a legacy layout, a
  permission error, a parse error) and has one case for each class through the
  registered tool. Each case asserts the error class, the `Msg`, the
  `Suggestion` and the cause with `errors.Is` or `errors.As` through the wrap.
  A class with no case is a finding. This extends the config-read-error bullet
  above, which names a parse failure, a permission error and `ErrNotFound`,
  and not the wrap of the injected error or the legacy-layout class. Example:
  a `pr_apply` read-error test that injected a bare `config.ErrNotFound` and
  had no case for a legacy layout or a permission error.
- When a code path produces a warning or error message (warning fields in
  *Out structs, Msg, Suggestion, next fields in structured errors, or
  rendered log text), the test must assert the message text itself, not
  only that the error condition occurred. A test exercising an
  error-producing branch that does not verify the message text is
  incomplete coverage — the text may change and silent drift would occur.
  Exclude errors.New/fmt.Errorf return values (which follow Go convention
  and stay lowercase); focus on text that reaches the user or LLM renderer.
  The assertion covers the whole text. A Summary, Next, Msg, Suggestion or
  warning that holds several parts is asserted in full, which also pins the
  order of the parts and of the output fields. A lone `strings.Contains` of
  one phrase (for example a `Suggestion` checked only for a limit such as
  `8 MiB`) passes when another part is dropped, reworded or moved; use it only
  to skip a part that varies by design (a path or a time) and assert every
  other part. A failure test that asserts only the Go type of the error, with
  a bare type assertion, leaves the `Msg`, the `Suggestion` and the cause
  unpinned. This extends the outcome-and-warning bullet below, which asks for
  the full text in one case.
- A test that proves a warning, a refusal or a masked value by an absence (a
  raw token that is not printed, a field that is not set, a row that is not
  listed) also asserts the positive result: the whole warning or `Msg` text,
  the masked form, or the kept row. An assertion of an absence alone passes
  when the whole warning is missing or the output is empty. The fixture holds
  the value that must be hidden, so the absence check can fail, and the test
  fails when the code that makes the warning is deleted. This extends the
  message-text bullet above, which asks for the whole text of a warning.
  Example: an unreadable-plan warning pinned only by a check that the raw
  token is not in the output.
- When a guard or refusal condition evaluates a collection (sections,
  files, keys, rows in a table), test coverage must exercise both
  single-element and multi-element cases. A single-element test that passes
  does not prove the multi-element path works — guards that check
  boundaries or relationships between elements may fail only when two or
  more elements exist. Example: a batch write that refuses several
  sections must be tested with two refused sections, to confirm the
  recovery message names each one and not only the first. The same holds
  for a check that collects what it finds into a list (the conflicts of a
  merge, the findings of a scan): one test gives it two or more items and
  asserts that the output names each one, in order, not only the first.
- A check that reports, counts or drops repeated entries (a duplicate warning,
  a dedupe, a warn-once counter) is tested with a value that repeats three
  times and with copies that are apart in the list, not only with one pair. A
  pair shows that the second copy is caught. It does not show whether the third
  copy is reported again, merged into the first warning or dropped. Each test
  asserts the number of warnings, their full text and the items that stay. This
  extends the single-element and multi-element bullet above, which covers
  guards and refusals. Example: a list with one repeated severity, where the
  test covered the second copy only. The same holds for a counter of the items
  that a list leaves out (a tail such as `and N more`, a hidden count). The
  test uses a count of 1, a count of 2 and a count above 2, and a list at the
  cap, one past the cap and well past it, and asserts the full text each time.
  One repeat shows only that the first extra item is counted. It does not show
  whether N adds up, whether the text reads right for 1 and for many, or
  whether the shown items and the counted items together equal the whole list.
- When a function instantiates a structured error (InfraError,
  DomainError, DataError) in a default or catch-all arm (e.g., after
  specific-condition checks fail), test the default arm directly: use an
  injectable seam to reach it if the failure is unproducible via the real
  filesystem, and assert the error class, Msg, and Suggestion.
- When a config key, schema field, or handler default carries a specific
  value (e.g. a cap, limit, or threshold), a test must assert the default
  value at the tool output boundary (manifest, `*Out` struct) for every
  consumer mode or downstream phase that reads it. A unit test of the
  resolver or factory function alone does not prove the default reaches a
  specific phase like `plan_critique`; the boundary test must verify
  end-to-end propagation from default value to the consumer.
- A negative or decoy test (an input that must be rejected, skipped or
  ignored) differs from a valid input only in the property under test and
  satisfies every other condition of the check, so that condition alone
  decides the outcome. Confirm the test fails when that condition is
  removed: a decoy that an earlier condition already rejects does not cover
  the later one. Example: a decoy name meant to fail a date check that also
  fails the suffix check.
- A classifier that tries checks in order (an if chain, a switch with
  overlapping cases, a list of patterns, a mapper of an error or of stderr
  text to a typed error or a message), or a function that picks a `Next`
  text or a route from several state flags (an account mismatch, an error, a
  mode), has tests that pin the order. For each
  pair of arms that one input can match both of, one test gives an input
  that matches both and asserts that the earlier arm wins: its class, its
  Msg and its Suggestion. For each later arm, one decoy row satisfies every
  condition of that arm and no condition of an earlier arm, so the later arm
  alone decides the outcome. A test set where each input matches one arm
  passes when two arms are swapped. Confirm that the tests fail when two
  arms are swapped. This extends the decoy bullet above and the
  error-classification-switch bullet. Example: an issue-view error mapper
  with no decoy rows for the order of its arms. A change that adds an arm to an
  existing chain pairs the new arm with each earlier arm that it can overlap,
  and asserts that the earlier arm wins. Example: a `Next` selector that
  gained an `off` arm with no test that an account mismatch or an error wins
  over it.
- A check of a Markdown block that has several accepted shapes (a table, a list, a labelled line such as a pending or none label) has one test for each shape and for each per-field check of it, through the real entry point. Shapes to cover: a row with no header (a bare row), a table split by a blank line or a text line, a row with the wrong cell count, a one-line form with a repeated, a malformed and a missing id, and each label form. Each arm of a label chain (for example each pending label) has a test with an input that only that arm accepts. A shape or arm with no test is a finding. This extends the rejection-branch bullet above and the classifier-order bullet, which count branches and not the shapes of the block. Example: a contract check with no test for a bare table row, a split table, the id checks of its one-line form, and each pending-label arm.
- A limit, cap or maximum count is tested on both sides of its boundary: one
  case exactly at the limit (accepted) and one case at limit+1 (rejected,
  and the error text names the limit and the value). Derive both inputs
  from the limit constant or variable, not from a hand-typed number, so a
  changed limit cannot leave the test passing. When the real limit is too
  costly to reach, lower it through an injectable seam. A test far from the
  boundary (an empty input, or many times the limit) does not pin it.
- A validator or pattern that accepts a range of forms (a hash of 40 or 64
  hex digits, a name pattern, a length range) is tested at the shortest
  accepted form, the longest accepted form, one form below, one form
  above, and a character of the wrong class, each built from the constants
  of the pattern. A test with one accepted form leaves the bounds unpinned.
  Code that cuts text to a byte or rune cap has a test whose cut falls
  inside a multi-byte character and a test with invalid UTF-8, each
  asserting the exact result and the warning. Every row of a table-driven
  test runs in its own `t.Run` with a name that states the row, so a
  failure names the row. This extends the limit-boundary bullet above to
  format ranges and cuts.
- A test checks the error of every call it uses to inspect state (for
  example `os.ReadDir` or `os.ReadFile`). A discarded error makes a failed
  inspection read as an empty result, and the assertion passes for the
  wrong reason. When the code under test wraps a lower-level error (a
  typed error with a `Cause`, or `%w`), the test asserts the cause with
  `errors.Is` or `errors.As`, not only the message text.
- A failure test that needs an operating-system condition (for example a
  `chmod` that denies access) and skips when the process runs as root
  (`os.Geteuid() == 0`) gives no coverage in a root container, because it
  never runs there. Reach the same failure through an injectable seam or
  through a condition that root cannot bypass, such as a regular file where
  a directory is required. The same holds for a test or table row that skips
  when the host lacks a tool or feature (for example no `mkfifo` for a named
  pipe): build the state in process or through a seam. A skip that stays
  prints a message that names the missing tool and the state left untested;
  a silent skip reads as a pass. This extends the `t.Skip()` rule above.
- When a change adds a new accepted form of an input next to a form that
  stays supported (a new file-name scheme beside the legacy name, a new key
  beside the old key), each error-path and edge-case test of that input
  runs with both forms, or the test states why one form cannot reach the
  branch. Tests updated for the happy path only leave the failure branches
  of the new form unexercised.
- A write that updates an existing row or record (a status change, an upsert
  that matches an existing key) needs a test that seeds the row with a field
  the update does not supply, such as a linked ID, runs the update, and
  asserts the field is still there. A test that starts from an empty row, or
  that asserts only the field the update sets, passes when the update drops
  the other fields.
- A write that replaces a whole table or section (a guardrail table, a settings
  block) needs a test that seeds what the write does not name: a comment line,
  an entry that stays, and the id of each kept entry. The test runs the write
  and asserts that each seeded item is unchanged. A test that starts from an
  empty table passes when the write drops them. This extends the row-update
  bullet above from one row to a whole-table rewrite.
- Code that reads or writes a target chosen from more than one candidate (the
  main root or the active worktree, a user file or a project file) needs a test
  in which the candidates differ, such as two directories with different
  content. The test asserts that the chosen candidate is read or changed and
  that the other one is left alone. A test with one candidate, or with equal
  candidates, passes whichever one the code reads. A path given in relative
  form counts: when each candidate (for example two worktrees) can resolve it,
  the test puts a file of that relative name in each candidate with different
  content, and asserts that the content of the chosen one is read. A fixture
  where the name exists in one candidate only, or holds equal content, cannot
  tell the candidates apart. Example: a relative plan-file test with the same
  file in both worktrees.
- A test of code that copies, maps or counts fields of one record into another
  gives each source field its own value, and asserts each output field against
  its source. A fixture that holds the same value in two fields, or the same
  count in two buckets, passes when the code reads the wrong field. Confirm
  that the test fails when two output fields are swapped. This extends the
  candidates-differ bullet above, which covers a target chosen from several
  candidates. Example: a funnel test whose inputs did not show which input
  field fed which output field.
- A test set for a guard (a check that decides whether a write, a delete or a
  rewrite goes ahead) covers every key the guard protects, a key nested or
  dotted inside a guarded value, and the empty and wrong-type forms of each.
  When a parity test compares the guard with a reference decoder, it includes
  each shape the reference special-cases (an array-of-tables form, a missing
  key, a comment-only file). A parity test that skips one of those shapes does
  not show that the two agree. This extends the static-table bullet above to
  guards, nested forms and parity tests.
- Code that finds text in a stored file and reads or replaces it (the line
  under an anchor, a marker, a section) needs tests at the edges of what the
  search can reach: a match on the first line, a match on the last line, an
  end of file with no trailing newline, a match exactly at the edge of a
  read or search window with one just past it, and a match that starts
  inside the window and ends past it. Each edge also runs on a damaged file
  (for example a missing heading or an unclosed code fence) and with CRLF
  line ends, not only on a well-formed LF file. Each test asserts the full
  resulting text, not only that the anchor is still present. A test set that
  matches only in the middle of a well-formed file passes when the replace
  drops or doubles the last line. The text that the write puts in also runs
  in each blank form: empty, spaces only, and line ends only (LF and CRLF).
  Each form can reach another branch of the blank check, and a text made of
  line ends alone can read as blank or as one empty line. A test set with one
  blank form leaves the others unpinned.
- A parser or check that classifies the lines of a text it reads (a review
  overview, a Markdown file, a stored list), with or without a replace, needs
  damaged-input tests. One test per form drives the parser with a row or
  heading with leading spaces, CRLF line ends, bytes that are not valid UTF-8,
  a block that never closes (an unclosed code fence or `<details>` element), a
  row with a missing cell, and a number that is missing, not a number or out
  of range. A function that turns the bytes of a file into text, such as a
  reader of a plan file, also gets a file that holds only bytes that are not
  valid UTF-8, and a test asserts the refusal or the warning for it. Each test
  asserts the whole parsed result and the count of skipped rows, or the
  warning that names them, and compares the result with the plain form of the
  same input.
  A test set with well-formed rows only passes when the parser drops a damaged
  row with no signal or reads a number error as zero. Each marker form that
  the parser or the writer recognizes (a start line, an end line, a flag
  value) and each duplicate of one (the same marker twice, one inside another
  block, one with the end line missing) has its own test that asserts the
  whole result and the warning. A branch that handles a marker or a duplicate
  and that no test reaches is a finding. This extends the
  find-and-replace bullet above, whose edges name a search window and a
  replace, not a read-only parser. Example: an overview parser with no test
  for an indented row, CRLF line ends, an unclosed `<details>` block or a
  count that `strconv.Atoi` cannot read, or a section writer with a marker
  branch and a duplicate-entry branch that no test reaches.
- When an action can return a normal outcome and a warning in one result (an
  existing file that is reused and a warning about it), one test asserts both
  the outcome and the warning text, for every action that reaches the state.
  A result that changes nothing (zero rows added, zero files replaced) is an
  outcome too. When it carries a warning, for example one for a config value
  of the wrong shape, one test asserts the full text of the result, not a
  substring, so a dropped or reworded sentence fails it. A later edit that
  weakens that test to a substring check is a masked regression.
  When two actions or tools share a resource, a state that a test pins for one
  action is pinned for the other, or the test states why the other action
  cannot reach it. A test that checks only the outcome, or only one of the two
  actions, passes when the other action drops the warning or reports another
  outcome.
- A test of an action that has several modes or paths (plain, force, update, migrate, legacy name) runs the checks above in each mode, not only in the default mode. Each test of a path that can warn asserts the whole Warnings list, also when it must be empty, so a migrate test that skips the warnings leaves them unpinned. A limit that more than one mode reads is tested at the limit and one past it in each mode, with both sizes built from the limit constant. A failure test asserts the Msg, the Suggestion and the cause (`errors.Is` or `errors.As`); a test that asserts only the Msg, or only the Go type of the error, leaves the other fields unpinned. A write that replaces a file through a temp file and a rename has a success-path test that asserts the new bytes, the mode and that no temp file remains, next to the failure test that fails the write step itself (not an earlier refusal) and asserts the old bytes. This extends the limit-boundary, message-text and multi-step-write bullets above.
- Code that picks one item from a list by a key (the latest by timestamp, the highest by rank, the first match) is tested with two items that share the key, with an item whose key is missing, zero or unparsable, and with the input in a different order. Each test asserts which item wins and that the tie rule holds. A test set with distinct keys in one order passes when the comparison runs the wrong way or a tie breaks by chance. Example: a latest-review selection with no tie test and no test for a missing timestamp.
- A test that asserts the size or the members of a set that the code or a data file owns (the fields of a form, the sections of a config) takes its expected value from an independent source (the schema, the template, a fixture) or names each member. A typed-in count is a finding, unless the count is the contract and is built from a named constant. A list input that the handler stores is tested with two bad entries in one call as well as one bad entry at an index other than 0, and the test asserts every index that the error names. Example: a test that hard-codes the number of form fields, and a validator with no test for several bad targets.
- A validator or pattern that accepts a range of forms (a hash of 40 or 64
  hex digits, a name pattern, a length range) is tested at the shortest
  accepted form, the longest accepted form, one form below, one form
  above, and a character of the wrong class, each built from the constants
  of the pattern. A test with one accepted form leaves the bounds unpinned.
  Code that cuts text to a byte or rune cap, including a helper that quotes,
  previews or labels a value, has a test whose cut falls inside a multi-byte
  character and a test with invalid UTF-8, each asserting the exact result
  and the warning. A cut helper with no test of its own is a finding. Every
  row of a table-driven test runs in its own `t.Run` with a name that states
  the row, so a failure names the row. This extends the limit-boundary
  bullet above to format ranges and cuts.
- A check that bans or allows a class of characters (control characters, whitespace, path separators, a set of symbols) is tested with a row for the lowest member and the highest member of the class, a row for each named member that the code or its message lists (for example NUL, LF, CR, tab, DEL), and a row for one character just outside the class on each side. Build the rows from the bounds of the class, not from the first characters that come to mind. A test with LF and tab only passes when the code checks the wrong range. Each row asserts the whole refusal: the `Msg`, the `Suggestion` and the cause. This extends the format-range bullet above, which names one character of the wrong class and not the edges of a banned class. Example: a control-character check tested with LF and tab only.
- A handler or validator that checks several inputs, or several rules of one input, in a fixed order has a test for each pair of checks that one call can fail together. The test breaks both in one call and asserts that the earlier check wins: the whole `Msg` and `Suggestion`, and the cause with `errors.Is` or `errors.As`. A test that breaks one rule at a time still passes when two checks swap places. Example: a call with a run ID and an action that does not accept it, where no test showed which of the two errors the caller gets.
- A change that makes an action read a value from a source that it did not read before (another record of the same tool, the state of a sibling tool, an environment variable, a second config section) is pinned by tests that drive the new read. One test seeds the new source with a value that differs from the value of the old source, and asserts that the output holds the value of the new source. Further tests leave the new source missing, leave it damaged or malformed, and give it a record of another scope; each asserts the whole output and the warning. Each test calls the registered tool, not only the helper. Confirm that the tests fail when the new read is deleted. A test set that sets only the old source passes when the new read is removed. This extends the candidates-differ bullet above, which covers a target chosen from several candidates and not a read added to an existing action. Example: a change to `resolve-config` that added a cross-read and had no test that pins it.
- A test of output that the code builds from several sources or levels (a join of two records, a list nested inside a parent, a rule that one source wins over another, a `Next` or summary text that depends on the state of a sibling source) calls the registered tool and gives each source and each nested item its own value. The test asserts the whole rendered output, so a renderer that drops the nested part, reads the wrong source or ignores the state fails it. A fixture with an empty nested list, or with the same value in two sources, passes in each of these cases. A rule of precedence (final wins, live wins) is pinned through the registered tool, not only through the helper that applies it. Each branch of the join (a source missing, a source damaged, both sources set) has a test of its own. Confirm that the test fails when the nested part is deleted from the output and when the two sources are swapped. This extends the discriminating-inputs bullet, which covers fields from two producers, to nested parts, precedence rules and state-dependent text. Example: a ship-waves test whose fixture held no nested waves, and a final-wins rule that only its helper test pinned.
- A test of a refusal asserts the entry that the refusal names (the path, the id or the index of the refused item) as well as the `Msg`, the `Suggestion` and the cause. A refusal of a whole call, which writes nothing, also asserts that the stored file is unchanged. A test that pins only the generic `Suggestion` passes when the refusal names another entry. A table of refusal rows gives each input shape its own row (an empty id, a missing id, a duplicate id, a refused array form). Each row asserts the text that names its own defect, and the row differs from a valid row in that one property. A refusal row that asserts only that an error came back, or only part of the text, is a finding. This extends the failure-test bullets above from the form of the assertion to the item that the refusal names. Example: rule-error rows that did not assert the refused path, and an array-form refusal case that did not assert the message text.
- A table of outcome rows (ok, refused, skipped) asserts, for each ok row, the write that the row makes: the stored bytes or the entries on disk. A test that asserts only the status of an ok row passes when the write drops or changes the data. A call that handles several entries and can end with mixed outcomes (some written, some refused) has one test of its own. That test seeds one valid entry and one refused entry in one call, and asserts three things: the valid entry is on disk, the refused entry is not, and the output holds one row for each outcome in order. A test set with all-ok calls and all-refused calls passes when a refusal of one entry blocks the others or hides their result. This extends the multi-element guard bullet and the whole-table write bullet above to a call whose outcomes differ by entry.
- Code that handles two or more sibling members of one kind (a plan list and an execute list, an array form and a named-table form, a user file and a project file) is tested for each member. A state or output test that fills and asserts one member leaves its sibling unpinned. Give each member its own value, and assert each member in the whole output. Each edge case of one member (a refused form, a duplicate id, an empty id) runs for each sibling that can reach it, or the test states why the sibling cannot reach it. Confirm that the test fails when the two members are swapped or when the output of one is dropped. This extends the discriminating-inputs bullet above from fields of two producers to sibling members of one set. Example: a state test that pinned the plan guardrail list and not the execute guardrail list, and a duplicate-id case for the array form that no test reached.
- A test that enforces a rule by scanning a set of sibling files (for
  example a scan that bans code that starts a shell in a family of
  scripts) reads every file of the family from one shared list and applies
  the same ban list to each file. The ban list names each spelling that the
  language allows, not only the first spelling the change met. The scan
  fails when it reads no file or when a named member is missing from the
  files it read, so a pass over an empty set is a finding. The test of the
  detector has one row for each file of the family and one row for each
  banned spelling, and each row asserts that the detector reports it. A
  file with a weaker check than its siblings, or a family member with no
  row, is a finding.
- A handler with two or more writes whose failures take different arms (a store, a delete, a state row, a held or pending outcome) is tested for each write that fails alone, and also for two writes that fail in the same call (for example a failed delete followed by a failed state write). Each outcome arm is tested with each kind of record present (an item with a fix row and one without). Each test calls the registered tool and asserts the whole output, the files on disk and the state row, and that the later failure did not drop or overwrite the earlier one. A table that tests each failure point only alone leaves the double failure and the arm-by-record combinations unpinned. This extends the multi-step-write bullet above, which names each failure point of one write sequence. Example: a held arm of a state-write error with no test, a held item with a fix row with no test, and a failed delete plus a failed state write with no test.
- An action with more than one outcome (committed, held, nothing to commit, failed) has one test for each outcome. Each test calls the registered tool and asserts the whole `Next` text, the `Warnings` and the status of each item. A handler that processes a list of items one at a time is tested with the first item failing, a later item failing and the last item failing, each with a good item on each side. Each test asserts the status of every item, the files on disk and that an earlier success is kept. A `Next` text that no test pins, or a failed later item with no test, is a finding. A test that covers only the default outcome or only the first failing item leaves the rest unpinned. This extends the multi-step-write bullet above, which names the failure points of one write sequence and not the outcomes of an action or the items of a list. Example: no test of the `Next` texts of `commit_apply`, and none for a failed second item.
- A function that classifies or maps the codes of an external format (the status letters of `git status --porcelain`, the exit codes of a program, the states of a stored record) is tested with a table that has one row for each member that the code names and one row for each member that the format documents and the code does not name. Take the list of members from the documentation of the program or the format, not from the `switch` in the code. Each row runs in its own `t.Run` and asserts the whole result: the class, the label and any warning. A member with no row, and a default arm that no row reaches, is a finding. Confirm that a row fails when two arms swap. This extends the expected-set bullet above, which takes the expected set from an independent source for sets that the project owns and not for the codes of an external format. Example: a status classifier with no row for an unmerged path and none for a staged change.
- A `defer` that calls `recover()`, a panic guard, or another defensive arm that normal input cannot reach has a test that triggers it. The test reaches the arm through an injectable seam or through a call that really panics, and asserts the whole result: the returned error with its cause (`errors.Is` or `errors.As`), the warning text, and that nothing else changed. A recover arm that no test triggers is a finding. Confirm that the test fails when the arm is deleted. When no seam can reach the arm, the review asks to delete it or to state why it cannot run. This extends the default-arm bullet above, which names a structured error in a catch-all arm and not a recover arm. Example: a `recover()` branch in a file reader with no test.
- Code that reads a field out of a JSON or TOML file, or that opens a path that a caller or a file names, is tested with each value type that the field can hold and with each state of the path. For a field, one test for each JSON type: a string, a number, `null`, an object, an array, an empty string and a missing key. For a path, one test for a folder where a file is expected, an unreadable file, and a file at the size cap and one past it. Each test asserts the whole result, a refusal or a warning that names the field or the path, and never a silent default. A test set with a string value and a missing key passes when `null`, a number or a folder is read as a valid value or as a crash. This extends the guard bullet above, which covers wrong-type forms of a guarded key only. Example: a marketplace `source` field with no test for `null` or a number, and a plugin file path with no test for a folder.
- A helper with logic of its own has one test case for each arm: count its guards, `switch` cases and early returns, and count the cases that reach them; the two numbers match. A case that reaches only the first arm of a helper with several guards leaves the others unpinned, and an arm that no case reaches is a finding, also when the package coverage is high. Each case asserts the whole result of its arm, and arms that return a value differ in that value, so a swapped arm fails a case. This extends the unexported-helper bullet above, which asks for a test of its own and names one case for each arm only when a handler test stands in for it. Example: a source-resolving helper with several guards and a test for two of them.
