---
name: code-quality-review
description: General Go code quality — idiomatic style, error handling shape, naming, dead code, package boundaries, and doc comment conventions across the sdlc-plugin module.
triggers:
  - "**/*.go"
skip-when:
  - "**/*_test.go"
  - "**/testdata/**"
severity: medium
---

Review Go source changes for baseline code quality in this module
(`github.com/rnagrodzki/sdlc-plugin`):

- Idiomatic Go: no unnecessary interfaces, no premature abstraction, no
  stuttering names (`tools.ToolsX`), receivers named consistently per type.
- A hand-written loop that reimplements a standard-library helper is a finding:
  a membership test over a slice (`slices.Contains`, `slices.Index`), a copy, a
  sort, a minimum or maximum, or the key list of a map (`maps.Keys`,
  `slices.Sorted`). Check the Go version in `go.mod`, grep the package for the
  helper before writing the loop, and call the helper. A membership test over a
  closed set reads the one canonical list of the set and does not keep a second
  typed-in list. This extends the idiomatic-Go bullet above. Example: a `for`
  loop that tested whether a tab name was in the list of known tabs.
  A copy written as `append([]T(nil), x...)` is the same finding: call
  `slices.Clone`, which also keeps a nil slice nil. A small named helper that
  only wraps such a loop (for example `sliceContainsStr`) is a finding too:
  grep the package and the module for its callers, replace each call with the
  standard-library function, and delete the helper. This extends the bullet
  above, which names loops only. Example: `append([]string(nil), x...)` used
  as a copy, and a helper that wrapped a membership loop.
- A conditional reads in one pass. An `else if` whose init statement assigns a
  value that the code after the chain uses, or that drops the `ok` of a type
  assertion, is a finding. So is a conversion such as `error(nil)` that exists
  only to make one branch compile. Write the assignment as its own statement
  before the `if`, give each branch one condition, and use early returns.
  Check each `if` and `else if` chain that the change adds or changes. This
  extends the idiomatic-Go bullet and the two-value type assertion bullet.
  Example: an `else if` that set a result with `error(nil)` and an assignment
  in its header, and an `else if` that dropped the `ok` of a type assertion.
- Errors are wrapped with context (`fmt.Errorf("...: %w", err)`) and never
  silently discarded (`_ = err` requires a comment justifying it).
- A conversion or parse call (`strconv.Atoi`, `strconv.ParseInt`, `time.Parse`, `json.Unmarshal`) whose error goes to `_`, or is folded into a condition that skips the entry (`err == nil` in an `if` header, `err != nil || ...`), needs a comment on the line that states why the zero value or the skip is safe. Without it, a value that did not parse reads as a real zero or as an absent entry, and a count or a verdict is wrong with no signal. A parser of text that the code did not write returns an error, or counts and warns, for each entry it cannot read. Two readers of one stored format (for example a check reader and a notes reader) give one result and one warning for a line that does not parse. A form that only one reader skips is a finding. This extends the error-wrapping bullet above, which names `_ = err` only. Example: `num, _ := strconv.Atoi(m[1])` with no comment, and two readers that treated an unparseable line in different ways.
- Exported identifiers in `internal/**` are still worth doc comments even
  though the package is unexported at the module boundary — this repo's
  existing packages (`internal/execx`, `internal/dimensions`,
  `internal/paths`) consistently lead with a package doc comment; new
  packages should follow the same convention.
- No dead code, no commented-out blocks left behind, no debug
  `fmt.Println`/`log.Printf` calls outside of intentional CLI output paths.
- Function length and cyclomatic complexity are reasonable; large
  `internal/tools/*.go` handler files should still keep each MCP tool's
  logic separable and testable.
- A new or changed function longer than about 100 lines, or with more than
  about 10 return statements, must split into named helpers, or the review
  must state why it stays whole. Example: `openspecSave` was about 160 lines
  with about 20 return paths.
- A change that grows a function to about 80 lines or more, or to about 8 return
  statements or more, is a finding too, even when the function stays under the
  limit above. Put the new block in a named helper instead of adding to the
  function, or state why the function stays whole. A change that grows a type
  declaration (a struct with its fields, tags and comments) to about 80 lines or
  more is a finding in the same way: count its lines from `type` to the closing
  brace, and split the type into named parts that it embeds or holds as fields,
  or state why it stays whole. This extends the limit rule above. Example:
  `dashboardPreplans`, flagged as near the limit after a change added to it, and
  `DashboardSetupState`, flagged as a type near the limit.
- Package-scope regexes, constants, and helpers must not repeat an existing
  package-scope pattern. Before adding one, grep the package for the same
  literal and reuse the existing identifier. Example: `openspecStagingLineRe`
  duplicates `stagingHeaderRe`. A sibling pattern for the same kind of value
  or the same construct (a path in backticks, a table separator row, a code
  fence line) that differs only in what it accepts (an extra extension, a path
  with a slash) is a finding too: widen the existing identifier, or build the
  sibling from it and state the difference in its doc comment. A third copy of
  such a pattern, or a second scan loop or extractor for a Markdown structure
  that the package already scans (fences, a section, a table), is a finding. A
  done-with-concerns note that names the duplicate does not resolve it.
  Example: `taskFilePathRe` beside `backtickPathRe`.
- A number or string derived from a format (the length of a date prefix, a
  separator width, a layout) is defined once, as a named constant or computed
  from the format. The same literal in two or more places drifts when the
  format changes. Grep the package for the literal before adding it; a
  repeated format-derived literal is a finding. This extends the package-scope
  pattern rule above.
- A size, count or retry limit (a read cap such as `1 << 20`, a maximum entry
  count) is defined once as a named constant, never as an inline literal, and
  a limit with the same meaning reuses the existing constant. Text that states
  the limit (a tool or action description, an error or warning) builds the
  number from that constant, so a changed limit cannot leave a stale text. A Go
  doc comment cannot build a number, so it names the constant and not the
  number: a doc comment that gives the limit as a literal (`64 KiB`, `100`)
  beside the constant that holds it is a finding. Grep the package and the tool
  descriptions for the literal (`1048576`, `1 << 20`) before adding it; two
  inline copies of one limit, or a hard-coded number in a description, is a
  finding. This extends the format-derived literal rule above, which names only
  values derived from a format. Example: doc comments that restated a size
  limit as a number beside the constant that holds it.
- A number derived from the content of a list or a table (a column width from the longest name, the count of members, an offset after the last entry) is computed from that list in one place, never typed as a literal. A typed width or count passes until a longer name or a new member arrives, and then the output breaks with no compile error. For each numeric constant that the change adds beside a list of names, compare it with the longest member and with the length of the list, and derive it. A test adds a member longer than the current longest and asserts the layout. This extends the format-derived literal bullet above, which names a number derived from a format and not from a list. Example: a name width of 21 typed as a constant that matched the longest section name.
- A string that is a value of a closed set (a phase, a status, a step name, a
  reason) is not typed inline where the package names that set with constants.
  Grep the package for the literal and for the constants of the set before
  writing it in a comparison, an assignment or a map key, and use the
  constant. When the set has no constants and two or more sites use the
  literal, define them. This extends the format-derived literal rule above,
  which names only values derived from a format. Example: the phase `started`
  typed as an inline literal.
- The constants of one closed set (the section names of a file format, the
  actions of a tool, the statuses of a record) are defined in one place: one
  `const` block of one file. Constants of one set in two or more blocks or files
  are a finding, and so is a second constant for a value that the set already
  names. Merge them into one definition, and have each site use it. A list of
  the members of the set that a doc comment or a struct tag types again is built
  from the canonical list, or a test compares it with that list; a struct tag
  must be a string literal, so a tag needs the test. This extends the closed-set
  bullet above, which asks that a literal is replaced by a constant and does not
  say where the constants of a set live. Example: section-name constants defined
  in three places, and an action list typed in four places.
- A constant that names a value of one set (a status, a phase, a reason) is not used as display text. A label, a line of output or a placeholder that prints a status gets its own constant, or a helper that maps the status to its text. One constant with two meanings changes the output when the status is renamed, and changes the status check when the text is edited. For each status constant that the change adds, grep its uses and read whether each use compares it or prints it. This extends the name-states-its-value bullet below. Example: a section status constant that also served as display text on a summary line.
- A constant that names one member of a family of literals of one kind (a set of prefixes, markers or separators) MUST NOT sit beside inline copies of the other members. Grep the package for the sibling literals before adding the constant. Define one constant for each member in the one block that holds the family, or build each member from one helper, and use them at every site. A one-member constant with its siblings typed inline is a finding: a reader takes the constant for the full set, and the inline copies drift when a prefix changes. This extends the closed-set constants bullet above, which covers values of a set and not a family that is only partly named. Example: an inline prefix literal beside a constant for the other prefix.
- Naming is consistent with sibling files in the same package — check for
  drift before introducing a second convention.
- A parameter, closure parameter, local variable or named result must not take
  the name of an imported package (`path`, `filepath`, `strings`, `time`,
  `errors`) or of a predeclared identifier (`max`, `min`, `len`, `cap`, `new`,
  `copy`, `clear`, `close`, `error`, `string`, `any`). A name that shadows one
  of these hides the package or the built-in for the rest of its scope: a later
  edit that calls `path.Join` or `max(a, b)` there no longer compiles, and a
  reader takes the name for the package or the built-in. Check the parameter
  list of each function and closure that the change adds, and each `:=`. A
  shadowing name is a finding: rename it. Example: closure parameters named
  `path` and `max`.
- A name states what its value holds. A variable, field or result that merges
  three or more conditions (an `&&` or `||` chain, or one flag set on several
  paths) under a name that states one of them is a finding: the name misleads,
  and a reader cannot see which condition decided. Give each condition its own
  name, or name the merged value for all of them. Check the name of each new
  boolean or status value against the conditions that set it. A struct field or
  package variable that code assigns and no code reads is dead: delete it.
  Example: a variable named for the last check that merged three conditions.
- Documentation strings/doc comments citing paths (`.sdlc`, `.sdlc-v2`) or
  filenames must stay synchronized with the actual
  `paths.DataDir`/`paths.LegacyDataDir` constants and file-loading code.
- A comment must not locate other code by line number. A comment that cites a
  line number, or a `file:line` position, in another file or package goes
  stale on the next edit with no compile error, and a wrong number misleads
  the reader. Name the symbol and its package instead. When a comment must
  cite a position, open the cited code and confirm that it says what the
  comment claims. A citation that is wrong, or that points into another
  package, is a finding. This extends the path-citation rule above. Example:
  `siblingMeta` comments that cite line numbers in another package, where two
  of the numbers were wrong.
- A comment must name only files, functions, tools, flags and requirement ids
  that exist in the repository today. Grep for each name that a comment cites. A
  name with no match, such as a file from a removed or foreign port or an id
  from an old requirement list, is a finding: the reader cannot open it and the
  comment misleads. Name the symbol that exists, or delete the reference. This
  extends the path-citation rule and the planning-artifact rule above, which
  cover data-directory paths and plan references only. Example: a comment that
  cited `plan.js` when the repository has no such file.
- No exported identifiers with zero callers module-wide (verified via
  `grep -r`), no commented-out blocks, no debug `fmt.Println`/`log.Printf`
  outside intentional CLI output paths. Exported identifiers that compile
  but have no callers are still dead code. An unexported function whose only
  callers are `_test.go` files is dead code too: grep its callers and confirm
  that at least one is outside `_test.go` files. A parameter that the function
  body never reads is a finding: remove it and update the callers. A
  parameter kept to satisfy an interface or a function type is exempt.
  Example: `planDoneTiming` took an unused `mainRoot` parameter, and
  `planTimingReport` had no production caller.
- A function or method that takes five or more parameters of any type is a finding, also when no two neighbours share a type. A caller can swap two arguments of a similar kind (two counts, two flags, two lists of ids) and the code still compiles, and a reader cannot tell what each position means at the call site. Pass one named struct that holds the values, or compute the values inside the function from the one record they come from. Count a helper that a change extracts from a larger function. A final `error` and a comma-ok bool do not count. A parameter kept to satisfy an interface or a function type is exempt. This extends the unused-parameter rule above, which checks that each parameter is read and not how many a signature carries. Example: a `Next` builder that took five counts and flags that all came from one check result.
- When a struct field's type changes from non-pointer to pointer (`*int`,
  `*string`, `*bool`), every dereference site must be nil-guarded before
  use or use a local-default pattern (e.g. `value := 0; if ptr != nil {
  value = *ptr }`). An unguarded dereference of a newly-pointer field
  causes a nil-pointer panic for callers omitting that field.
- When a task introduces a new constant (e.g. `paths.RunsSubdir`) to
  replace hardcoded string literals (e.g. `"execution"`), code review must
  verify the replacement is complete across the codebase — a partial
  migration creates two silently-diverging sources of truth and is worse
  than no migration at all. The same applies to deleting an exported
  symbol entirely — grep the whole repo, not just the changed package,
  since callers in unrelated packages are easy to miss.
- CI workflow files (`.github/workflows/*.yml`) that reference schema/config
  field names or paths must stay synchronized when those fields change —
  treat them like any other doc-comment path reference.
- An MCP tool annotation (e.g. read-only, idempotent) with a reason string
  must be checked against an actual call-graph/reference search of the
  handler — a plausible-sounding reason is not evidence the annotation is
  correct.
- An MCP tool annotation (e.g. read-only, idempotent, open-world) with a reason string
  must be checked against an actual call-graph/reference search of the
  handler -- a plausible-sounding reason is not evidence the annotation is
  correct. An annotation covers every action of the tool, so run the search for
  each action, and for each action that a change adds or changes. List each side
  effect (a file write, a rename, a delete) and each call that leaves the process
  (a git push, a `gh` call, a network request). When any action makes such a
  call, the open-world hint MUST be true. An annotation that is true for the
  old actions but false for one action, or a call added to an existing action
  that makes the annotation false, is a finding unless
  `docs/internal/mcp-tool-annotations.md` names an exception that covers it.
  This extends the annotation bullet above, which asks for a call-graph search
  but does not name every action or the calls that leave the process. Example:
  a multi-action tool annotated as not open-world although one action pushes
  to the remote.
- Exported identifiers (`var`, `const`, `func`, `type`) must have an
  explicit `//` doc comment on the line immediately preceding them; a
  `//go:embed` directive alone is not sufficient — it is a compiler
  directive, not documentation. File-header comment blocks must be followed
  by a blank line before the `package` declaration, or they will be
  misattached as the package doc string rather than remaining as
  file-level comments.
- File-header to package doc separation: Any comment block appearing before
  the `package` declaration (file-header comments) must be separated from
  the declaration by exactly one blank line. Without this separation, the
  header comment is misattached as the package doc string rather than
  remaining a file-level comment. To detect: run
  `grep -B1 '^package ' <file>` and verify the line immediately before
  `package` is blank, not a comment line.
- Testable design: functions that are tested and access live filesystem,
  git state, or external services should expose injectable parameters or
  dependencies (e.g. directory overrides, mocked implementations) so tests
  can use mock/temporary implementations instead of real I/O. A function
  without such an injection point forces its tests to perform real I/O,
  violating the `no-real-fs-git-in-tests` guardrail.
- Doc comments must be verified against the code body they describe; a doc
  string claiming a function does X when it does Y, or describing four
  cases when only two execute, is a finding. Exported identifiers with zero
  module-wide callers are dead code, regardless of presence of a doc
  comment.
- Doc comments that state a template or schema default value must be
  verified against the actual template/schema file, not only against the
  code body or an existing passing test. A stale comment describing an
  outdated default is a finding even when a test covers the real behavior.
- Error types must use the `error` interface, never a concrete pointer type
  (`*MovedKeysErr`). Callers use `errors.As` to extract values. The
  nil-pointer-in-interface footgun occurs when a concrete type `nil` is
  stored in an `error` interface and later compared to `nil` — it does not
  equal `nil`. Use `error` at function boundaries.
- Inline and doc comments must not carry references to planning artifacts:
  step numbers (`// Step 10.`), Key Decision ids (`KD9`, or parenthetical
  citations like `(KD15)`), task IDs, or plan section names (`"Final Shape"`,
  `(Deviations)`). These are authoring leftovers introduced during initial
  development and must be cleaned before shipping. The plan file is not
  committed with the code, so these references mean nothing to a later
  reader. Run `grep -nE '\bKD[0-9]+\b|\((Deviations|Final Shape)\)|"Final Shape"|// Step [0-9]'`
  on modified `.go` files to catch these patterns.
- A comment states what the code does, not how it differs from an earlier
  version or from the state before the change. Wording such as 'as today',
  'no longer', 'previously' or 'used to' in a new or changed comment compares
  the code with a past that a later reader cannot see, and it goes stale on
  the next edit. Rewrite the comment to state the rule that holds now. Run
  `grep -nEi '\b(as today|no longer|previously|used to)\b'` on the added lines
  of modified `.go` files to find these. This extends the planning-artifact
  bullet above, which names step numbers, Key Decision ids, task IDs and plan
  section names only. Example: a comment that said 'as today' to describe how
  a lookup picks a run.
- Records passed as parameters or returned should use named structs, not
  positional tuples via arrays (`[2]string`) or a run of three or more return
  values of one kind. Positional syntax is fragile and does not scale when the
  record gains a fifth field. A failure travels as an `error` value, never as
  a `string` or `bool` in a return slot: a caller can ignore a string, and
  cannot test it with `errors.Is` or `errors.As`. Return a named struct and an
  `error`. This extends the `error`-interface rule above. Example:
  `stepTimeFields` returned a positional tuple whose last value was a string
  error.
- A function with about four or more parameters of the same type next to each
  other (for example five `string` parameters) is a finding: a caller can swap
  two arguments and the code still compiles. Pass a named options struct
  instead, or state in the review why the argument order cannot be swapped by
  mistake. This extends the named-struct rule above. Example: `PruneTargets`
  took five adjacent `string` parameters.
- A function or helper with about six or more parameters in total, counted after the change, is a finding even when no run of adjacent parameters shares one type. A change that grows a signature to that count is a finding too. Group the values that travel together into a named struct, or state in the review why the signature stays whole. A helper that takes a write entry and its outcome as separate parameters, when the caller already holds the entry, is a candidate for one record type. This extends the same-type-parameters bullet above, which counts only adjacent parameters of one type. Example: a collector helper that took eight parameters and rebuilt a write entry that its caller already held.
- A function must not take an `error` as an input parameter to decide its
  own result. The caller handles the error where it arises and passes the
  callee only the values that the callee needs; the callee returns its own
  failure as an `error`. A function whose job is to wrap, classify or render an
  error is exempt. An `error` parameter splits one error path across two
  functions. This extends the rule above that a failure travels as an `error`
  return value. Example: `openspecSaveRoots` took an `error` as an input
  parameter.
- Doc comments must be complete, not only accurate: when the code handles a
  case the doc comment does not mention (a second action that returns the
  same type with extra status values, a field populated on more paths than
  stated, or an additional DomainError failure mode), that omission is a
  finding, the same as a claim the code does not back. Check MCP tool
  description strings the same way.
- A doc comment that names the callers or users of an identifier ("Used by X
  and Y", "called from Z") makes a claim about code outside the function body,
  and the claim goes stale when a caller is added or removed. Grep the package
  for every caller and compare the list with the comment: a caller that the
  comment leaves out, or a named function that does not call the identifier, is
  a finding. Prefer a comment that states what the identifier does and names no
  caller. This extends the doc-comment completeness rule above, which checks
  the cases in the code body. Example: the doc comment of `hardenShipList`
  named one caller and was wrong, and the doc comment of `guardrailDescMaxBytes`
  named two users and missed `bytesOver`.
- A comment on a struct field, whether a doc comment or a trailing comment,
  must not restate the text of a tag on the same field (`jsonschema_description`,
  `json`). The comment and the tag are two copies of one fact, and the copies
  drift when one of them is edited. Delete the comment, or keep only what the tag
  leaves out, such as why the field exists or which code sets it. Compare the
  comment with the tag of each field that the change adds or changes. A comment
  that repeats its tag is a finding. This extends the doc-comment completeness
  rule above, which checks that a comment says enough, not that it adds nothing
  already stated beside it. Example: new `*Out` fields whose trailing comments
  repeated the text of their `jsonschema_description` tags.
- A trailing comment or a doc comment on a constant, variable or field must not restate the value that the declaration already shows (`maxBytes = 64 << 10 // 64 KiB`, `sectionID = "x" // the x section`). The comment and the value are two copies of one fact, and the comment goes stale when the value changes. Delete the comment, or keep only what the value does not show, such as why the value was chosen or which code reads it. Compare each comment on a constant that the change adds or changes with its value. This extends the limit bullet above, which names only a doc comment that gives a limit as a number, and the struct-tag comment bullet above. Example: trailing comments that repeated the value of the constant they sat beside.
- Functions or types with near-identical names (differing only by a package
  prefix or a single token, e.g. `openspec.StagedChangeFromPlan` vs a local
  `openspecChangeFromPlan`) that extract different things from the same
  input are a finding: rename one so the name states what it reads, or
  distinguish them clearly in each doc comment.
- User-facing output text (warning messages in reports, Markdown Next hints,
  rendered logs) must use sentence case — capitalize the first letter. Do not
  confuse this with Go error values in the `error` interface, which follow Go
  convention: they stay lowercase and end with no period or other final
  punctuation (`errors.New("file not found")`). A caller joins an error value
  into a longer message (`fmt.Errorf("read %s: %w", name, err)`), so a final
  period lands in the middle of that text. An error value that ends with a
  period is a finding. An error that a program prints whole as its last line to
  the user and never wraps follows the sibling messages of that file. Exported
  string constants representing user-visible text must start with a capital
  letter. A stored label or issue text that a page or report draws counts as
  user-facing text, and the strings of one list share one case: a new string
  matches its siblings. When a stored value stays lowercase, the display layer
  capitalizes it at one named site. Otherwise the stored value changes together
  with every test, fixture and spec line that pins it. The change states which
  of the two it uses, and a test pins the result. Example: an issue text in
  sentence case beside held labels in lower case; an error value that ended
  with a period.
- Validator functions must not duplicate input checks. When a handler
  validates the same input condition in more than one place (e.g. two
  separate "file is required" checks for the same action), consolidate into
  a single validation point and call it from both paths. Duplicate checks
  diverge when one is updated and the other is not, and they hide the real
  validation logic under repeated boilerplate.
- Convergence checks, loop-termination conditions and limit checks must avoid
  fragile exact-equality comparisons. For example, `round == maxRounds` fails
  when round is incremented past maxRounds; use `>=` instead. A convergence
  check like `score == prevScore` fails when score can skip the equality point;
  prefer monotone predicates or tolerance bands. A check of a count, a length
  or a size against a cap or a maximum (`len(items) == max`) fails the same way
  when the count can pass the limit value, for example when it grows by more
  than one step or when the limit changes: write `>=` or `>`. Equality-based
  termination in critical control flow is brittle and should be replaced with
  robust comparison patterns. Example: a cap check written with `==`.
- Redundant recomputation of values that are already available must be
  consolidated. When a function is called multiple times with the same
  inputs in the same scope (e.g. `LimitsFor` called in a loop with an
  invariant argument, or a cached value computed twice in different
  branches), consolidate to a single call and reuse the result. Redundant
  calls mask expensive operations and are worse than not optimizing at all. A
  scan is a recomputation too: when two loops or two passes (a regexp pass, a
  line walk) read the same text, slice or listing in one function, and the
  second pass finds again what the first pass found (for example one pass for
  the spans of a text and a second pass for the same spans), keep the first
  result and drop the second pass. Two passes can also disagree on an edge
  case, such as a fenced block or a last line with no newline. Example: a text
  scanned twice for the same spans.
- A check, validation or conversion that a caller runs on an input and that
  the function it calls runs again on the same input (for example an input
  validator that a handler runs, and that its core function runs again on the
  same fields) is a finding. The check runs once, at the entry of the chain,
  and the callee takes the checked value or the result. A second run reports
  one failure twice, repeats a side effect or a warning, and drifts from the
  first copy when one is edited. When a callee is also reached from an entry
  that does not check, the check stays in one helper that both call, and the
  review names that entry. Trace each function that the change adds or
  changes and each call it makes before its own work starts. This extends the
  redundant-recomputation bullet above, which names calls in one scope and
  passes over one text, not a check repeated across a call chain. Example: a
  handler that called an input validator and then called a core function that
  called the same validator.
- Type assertions use the two-value form (`v, ok := x.(T)`) and handle
  `ok == false`. A dropped `ok` is a silently discarded error, as in
  `commitBaseHead`. When the asserted value is a key of a stored file or state
  map (`healing, _ := data["healing"].(map[string]any)`), the `false` branch
  returns an error that names the file and the key (a `DataError` in
  `internal/tools`). Reading a damaged value as absent lets the next write
  overwrite it. Every reader of the same key treats a wrong type the same way:
  grep the package for the key and compare the readers. The same assertion on
  the same key written at two or more sites is one block: write the checked
  read once, in one helper that returns the value and the error, and call it
  from each reader. An unchecked copy of the assertion at each site is a
  finding for each copy, because a fix of one copy leaves the others unchecked.
  This extends the two-value rule above, which asks that each reader checks
  `ok` and not that the check is written once. Example: an unchecked assertion
  on the `fixed` value of a `healing` map, written at three sites.
- Helper duplication is checked by behavior, not only by literal. Before
  adding a helper, grep the package and the module for an existing function
  that does the same work, even under another name (for example
  `shipShortSHA` and `shortSHA`), and reuse it. A handler that hand-writes
  logic a shared core helper already performs (for example step completion
  instead of `shipCompleteStepCore`) is a finding. The check also covers
  helpers and handlers that the same change adds: two new functions with the
  same body, or that differ only in a name, a message string, a key or one
  called function (for example two handlers that load a record by a
  different key), are a finding, even when each one is short or serves its
  own route. Merge them into one function with a parameter that each caller
  passes. This extends the existing-function check above. Example:
  `guardReadError` and `mirrorReadError`, added in one diff.
- A split of an oversize function does not end the size rule. Each helper that
  the split creates meets the same limits as the function (about 100 lines,
  about 10 return statements): count the lines and the returns of each new
  helper (`grep -n '^func '` gives where each starts), and split it again or
  state why it stays whole. A loop, check or switch that appears in two or more
  helpers or functions of the same change, or two or more times in one
  function, and differs only in a name or a message, is one block: write it once
  in a shared helper that each site calls. A switch that maps one value to
  another in three or more branches counts too: written at two sites, it is one
  lookup helper or table that each site calls. A copy of the block in each
  helper is a finding, even when each copy is short. This extends the
  function-length bullets and the helper-duplication bullet above, which count
  one function and compare whole helper bodies. Example: a validation loop for
  surface, action and target file copied into three helpers, two helpers of 85
  and 90 lines with 11 and 13 returns, and a three-branch switch written twice.
- A list that a second site types again beside the code that reads the same
  members (the files that a cache signature covers, the keys of a copy step, the
  columns of a row builder) is built from the list that the reader uses, or a
  test compares the two lists. A signature that misses a member keeps a stale
  cache after that member changes, and nothing reports it. The read loop over
  that list is written once and called from each builder, as the loop-and-check
  rule above asks; a copy in each builder is a finding even when the change
  splits no function. This extends the closed-set bullet above, which names only
  a doc comment or a struct tag. Example: the file list of a cache signature
  typed apart from the loop that reads a rotated file set, and that loop copied
  into four builders.
- A parse, format or normalization of a value that the project stores in a known
  layout (a timestamp line, a dated file name, a stored heading) must call the
  helper that already reads or writes that layout. Before writing `time.Parse`,
  `strconv` or a regexp for such a value, grep the package and the module for
  the layout constant and for the helper that uses it. A hand-written parse
  beside an existing helper is a finding. This extends the helper-duplication
  rule above.
- A new read or decode of a stored file (a JSON state file, a meta file, a
  history record) must call or extend the function that already reads that
  kind of file. Before hand-writing `os.ReadFile` plus `json.Unmarshal`, grep
  the package for the file name or path constant and for the function that
  opens it. A second hand-rolled read beside the existing one is a finding:
  the two copies drift on a missing file, an empty file and a parse error.
  This extends the stored-layout rule above. Example: `readSiblingMeta`
  hand-rolls a JSON read next to `isDonePlanRun`.
- A rule that gives a stored value its meaning (an empty reason means
  below-threshold) lives in one named helper that every site calls. The same
  holds for reading a key of a stored record (a flag such as
  `m["fixedInRun"]`): grep the package for the key and call the helper that
  reads it. Before writing such a condition or key read inline, grep the
  package for it. A second inline copy is a finding, even when each copy is one
  line. A new function that differs from an existing one only in a label, a
  constant or a type is a finding: give the existing function a parameter.
  The helper checks the shape of the value, not only that the key exists: a
  predicate that tests presence of a marker key, or any non-nil value, reads an
  empty string, an empty map and a value of the wrong type as set. The helper
  states which shapes count (for example a non-empty string) and treats every
  other shape as not set or as a `DataError`. Each reader of the key, such as a
  dashboard view, gets a test with an empty value and a wrong-typed value. A
  predicate that accepts any value is a finding. This extends the
  helper-duplication and stored-layout rules above. Example: one default for an
  empty reason written at four sites, a flag read inline beside the helper that
  reads it, and `IsStoppedPlanRun` that accepted any `planIntegrity.stopped`
  value.
- Zero-argument clock reads (for example `now()`) count as the same inputs
  for the redundant-recomputation rule. Read the clock once per handler and
  reuse the value, so one record carries one timestamp.
- A file name, key or slug built from user input plus a generated part (a date
  prefix, a counter, a normalized form) must not collide with a name made by
  an older scheme or typed by the user. Check that input which already looks
  like the generated form (for example a topic that starts with a date) is
  rejected or told apart from a generated name. A name that can equal another
  entry's name with no check is a finding.
- A map, set or dedup key built from fields of several records (for example a
  key made of file, a separator and line) must include every field that tells
  the records it indexes apart. When two distinct records can share the key,
  the code must keep both, merge them by a stated rule, or report the dropped
  one; a record dropped or overwritten with no signal is a finding. Build the
  key in one named helper that every site calls, even when the separator is a
  named constant; two inline joins of the same fields are a finding. This
  extends the generated-name rule above. Example: a review queue that keyed
  deferred findings by file and line dropped one that shared both with a fix
  record, and built the key by hand at two sites.
- A branch must not decide by matching the text of a warning or an error
  message (`strings.Contains`, an equality test on a string, a regexp on a
  `Msg`). A text is written for the reader and changes with each rewording, so
  the branch breaks with no compile error. The function that makes the warning
  also returns a typed value, such as a field, a flag or a sentinel `error`,
  and the caller tests that value. A test changes the text and asserts that the
  branch does not change. A condition read from message text is a finding.
  This extends the rule above that a failure travels as an `error` value, not
  as a `string`. Example: a ready-list check that matched the text of a warning
  to decide that a file was ready.
- New code of a feature goes in the file that already holds that feature's
  code. A new function, type or constant that serves a feature with its own
  file in the package (a sibling file named for the feature, or code that it
  calls or that calls it) is a finding when the change adds it to a general or
  dispatch file instead. Check the file of each new symbol against the files
  of the code that it calls and that calls it. Move it to the feature file, or
  state why it stays. This extends the handler-file rule above, which asks that
  each tool's logic stays separable. Example: a run-end report added to the
  general ship state file while the OpenSpec code lives in its own file.
- A change that adds a variant (a state, a status, a stop cause, a kind, an
  error) beside an existing one is checked against every site that handles the
  existing variant. Grep the package, the tool and field descriptions,
  SKILL.md and the docs for the name, the constant and the predicate of the
  existing variant. A site that the change leaves unchanged and that gives a
  wrong answer for the new variant is a finding: a field description or a doc
  comment table that omits it, a text such as 'a done run is accepted', a
  message that says 'the run is stopped' on a path that also reaches the old
  state, a test that asserts only the old variant. A new function or block
  that copies the body of the existing variant's code (a predicate, a stamp
  block, a message builder) is a finding: give the existing code a parameter.
  A rule for the variant that is decided in two or more functions is a
  finding: it lives in one named helper. This extends the helper-duplication
  bullet, which compares bodies, and the doc-comment completeness bullet,
  which compares one comment with its code. Example: a stopped marker added
  beside a done marker with a copied predicate, an enum text that omitted it,
  and a repeat-stop rule spread over three functions.
- A comment that states a count or a list of the members of code near it (for example 'checks these 6 rules', or a list of the rule ids that the code below defines) makes a claim that goes stale when a member is added or removed. Count the members in the code and compare each number and each name in the comment with that count. A number or a name that differs is a finding. A comment that states what the group is for and gives no count or list is preferred. When a comment must give the size, it names the constant or the table that holds the members. This extends the size-or-count rule above, which names a limit that a constant holds, and the callers rule above, which names callers only. Example: a comment on `Rule` that hard-coded the number of the rule ids defined below it.
- A literal that repeats a value which the function already holds under a name is a finding: a resolved remote, branch, path or setting that the code read into a variable or a parameter (for example `pushRemote`) and then types again as a literal (`"origin"`) in the same function or in its helpers. When the setting changes, the literal stays old and two parts of one flow act on different values. Grep each changed function for the literal and for the variable that holds the value, and pass the variable down to each helper that needs it. This extends the closed-set and format-derived literal rules above, which name a set of values and a format, not a value that is already in scope. Example: a push helper that typed `origin` while the caller held the resolved `pushRemote`.
- Helpers that do one job in variants (a plain push, a push with a lease, a push that sets the upstream) have names that state the difference. A reader tells the variants apart from the names alone, and no name suggests a variant that the body does not run. List the sibling helpers of the changed code and compare each name with its body. Two names that read as synonyms, or a name that omits the variant it runs, is a finding: rename it, or merge the helpers when the bodies differ in one value. This extends the naming-consistency bullet and the rule above that a name states what its value holds, which cover a variable and a sibling convention, not the names of a set of helpers. Example: push helpers named `runPush`, `Push` and `pushWithLease`, where a reader could not tell which one forces the lease.
- A new read or decode of a stored file (a JSON or TOML state file, a meta file, a config file, a history record) must call or extend the function that already reads that kind of file. Before hand-writing `os.ReadFile` plus `json.Unmarshal` or a TOML decode, grep the package for the file name or path constant and for the function that opens it. A second hand-rolled read beside the existing one is a finding: the two copies drift on a missing file, an empty file and a parse error. A reader that copies an existing reader and changes only a size cap, an error prefix, a caller name or a target type is a finding too: give the existing reader a parameter, or build the new reader from it. This extends the stored-layout rule above. Example: `readSiblingMeta` hand-rolls a JSON read next to `isDonePlanRun`, and a setup reader copied the guardrail check reader with a new error prefix.
- A helper that two or more handlers, tools or routes call builds its error Msg, Suggestion and warning text without a caller name of its own. A text that names a tool, an action or a route (a prefix such as `setup_write_sections:`) names the first caller of the helper and misleads the user of the second one. Grep each helper that the change makes shared, or reuses for a new caller, for a tool name, an action name or a route name in the text it builds. A name of a caller that did not run is a finding. The helper takes the caller name as one parameter, or each caller adds its own prefix. Each caller has a test that asserts the whole text and the caller name. This extends the helper-duplication rule above, which asks to reuse a helper and says nothing about the text that the reused helper prints. Example: a config reader shared by a dashboard route and a tool, whose error text named the tool.
- A nil check guards the pointer that it names and no other. When code reads two or more pointer fields of one value (for example a done count and a total count, or a start and an end), each dereference follows a check of that same field, or a local-default pattern that covers it. A check on one field of a related set does not guard its siblings: `if s.Done != nil { use(*s.Done, *s.Total) }` panics for a record that sets `Done` and omits `Total`. Walk each `*x.Field` in the change and find the check above it. A dereference with no check of its own field is a finding. This extends the pointer-field bullet above, which asks for a guard at each dereference site of a field that changed type and does not say which pointer the guard must name.
- Code that indexes or slices the result of a lookup that can come back empty reads a length check or a `nil` check first. Such results are a `regexp` find call (`FindStringIndex`, `FindStringSubmatch`), `strings.Split` or `strings.Fields`, a map of slices, and a function that returns a slice or a pointer. `loc[0]` after `FindStringIndex` panics when the pattern did not match. A check made in another function, or in a branch that the index does not follow, does not guard the index. Walk each index expression that the change adds and find the guard above it on the same path. An index with no guard on its path is a finding, and so is a lookup whose empty result has no test. This extends the nil-check bullets above, which name pointer fields and not the result of a lookup. Example: `loc[0]` read with no check that the insert-after anchor matched.
- A sentence or a text block that two or more sites write as an inline literal (a `Next`, a `Suggestion`, a warning or a hint that repeats the same sentences) is a finding. Grep the package for a distinctive phrase of the text before adding it. Hold the shared text in one named constant or one helper, and have each site add only the part that differs. Two copies drift when one is edited, and a reader of one copy misses the change in the other. This extends the format-derived literal rule above, which names a number or a string derived from a format and not a repeated sentence. Example: two `Next` texts that repeated the same sentences as inline literals.
- A function signature that carries three or more related values by position MUST NOT use a run of same-type parameters, or a bare slice or array, to carry them. Three or more parameters of one type that sit next to each other (for example three `[]string` that hold staged paths, code paths and item paths), or a group returned as `[2]string`, let a caller swap two arguments with no compile error. Count the parameters of each function and each helper that the change adds or changes, and name each run of one type. Pass a named options struct, or give each kind of value its own named type, or state why the order cannot be swapped. A final `error` and a comma-ok `bool` do not count. A helper that the change extracts from a larger function is a new signature: count it too. Example: a `commitCode` function with three string slice parameters.
- A limit that sits in a family (a subject cap beside a body cap, a read cap beside an entry cap) has one named constant for each member, defined in one block. A constant for one limit beside inline numeric literals for its sibling limits is a finding: a reader takes the constant for the full set, and the literals drift when a limit changes. For each numeric literal in a comparison, a slice bound or a cap in a changed function, grep the package for a constant with the same meaning and use it. A test checks each limit at the limit and at the limit plus one, built from its constant. This extends the size, count and retry limit bullet above, which asks for one constant for a limit and does not say what to do when sibling limits stay typed inline. Example: limits of the commit message typed as literals beside the constants of their siblings.
- A rule that decides what a value is (the accepted form of a file name, an id, a slug, a tag) is written once, in the package that owns the value, as one exported function or one exported pattern. A second site that types the rule again, in another package or in another function of the same package (a loop over allowed characters, a prefix check, a length cap, a regexp), is a finding, also when the copy is correct today: the copies drift when the rule changes, and the two sites then accept different values. Grep the module for the characters, the prefix, the extension and the cap of each rule that the change adds, and call the owner. When an import cycle blocks the call, the copy says so in its doc comment, and a test feeds one table of accepted and rejected forms to both sites and asserts the same result. This extends the package-scope pattern bullet above, which names patterns inside one package. Example: the rule for the name of an item file typed again in a second package.
- A message fragment (a refusal sentence, a `Suggestion`, a clause that two messages share) or a list of the field names of a record (map keys, a column list, a list of entry fields beside a struct) that two or more sites write is defined once, as a constant or a builder function, and every site calls it. Grep the package for the text before adding it. A typed `Suggestion` literal that repeats a clause of a sibling literal, or a field-name list typed again beside the struct, is a finding: the copies drift when one is edited. A field-name list is built from the one canonical list, or a test compares it with the struct. This extends the closed-set and format-derived literal bullets above, which name values of a set and literals derived from a format, and not message text or field names. Example: the same refusal clause typed in three `Suggestion` literals, and entry field names typed again as string literals.
- A `:=` or `var` in a nested block (an `if`, `else`, `for`, `switch` or `case` body, or a closure) that declares a name that the enclosing function already holds, most often `err`, is a finding when the block was meant to set the outer value, or when the code after the block reads the outer value. The inner name hides the outer one, so the failure is lost or a later check reads a stale nil. For each `:=` that the change adds in a nested block, grep the enclosing function for the same name and read each later use. Assign with `=` to the outer variable, or give the inner name its own meaning (for example `parseErr`). A name that the block uses only inside itself, with no outer use, is exempt. This extends the shadowing bullet above, which names imported packages and predeclared identifiers only. Example: a shadowed `err` in a branch of a handler.
- A placeholder or sentinel string for an unknown, missing or default value (`?`, `unknown`, `n/a`, `none`) is a value of a closed set, even when the package names no set for it. A sentinel written at two or more sites is defined once as a named constant, or built by one helper, and each comparison that tests for it uses the same constant. A typed copy at any site is a finding: the copies drift when the sentinel changes, and a comparison with a typed copy stops matching with no compile error. Grep the package and the module for the literal before adding it, and count the sites. A sentinel that crosses a package boundary is exported once from the package that owns it. This extends the closed-set bullet above, which names a phase, a status, a step name and a reason and does not name a placeholder for an absent value. Example: a `?` version sentinel typed at seven sites.
- A package-scope regular expression, size or count limit constant, or validator for a value shape (a version, a tag, an id, a path form) is not defined again when another package of the module already holds it. Grep the whole module, not only the package, for the same pattern text, the same number (`1 << 20`) and the same accepted forms. A second definition with the same meaning is a finding: the second site imports the first, or both call one definition in the lowest shared package. A copy that differs in what it accepts is built from the existing one, and its doc comment states the difference. When an import cycle blocks the reuse, one table of accepted and rejected forms is fed to both definitions by a test. This extends the package-scope pattern bullet and the size-limit bullet above, which tell the reviewer to grep the package and so miss a copy in another package. Example: a fourth semver pattern, and a 1 MiB read cap that repeated the caps of other packages.
- Every package-scope `var`, `const`, `func` and `type` that the change adds has a `//` doc comment on the line before it, exported or not. An unexported function with logic of its own, such as a reader or a guard, is a finding when it has none. The comment states what the identifier does and agrees with the body. Grep the added `func`, `var`, `const` and `type` lines of each changed `.go` file and check the line above each match. This extends the exported-identifier doc comment bullet above, which names exported identifiers only. Example: an unexported reader function with no doc comment.
- A hand-written loop over the segments, characters or prefixes of a path, a name or a text that tests a property the standard library tests is a finding. Examples: a loop that splits a path and looks for a `..` segment (`filepath.IsLocal` tests that a path stays inside its base when its rules fit the check; `slices.Contains` over `strings.Split` tests one segment), a loop that checks a prefix or a suffix and cuts it (`strings.CutPrefix`, `strings.CutSuffix`, `strings.Cut`), and a loop that trims or splits fields (`strings.TrimFunc`, `strings.Fields`). Check the Go version in `go.mod`, grep the package for the helper, and call it, or state why its rules do not fit. This extends the standard-library bullet above, which names slices and maps only. Example: a hand-written loop that looked for a `..` segment.
- A length that cuts text (a rune or byte cap passed to a truncate, preview or label helper, or a slice bound such as `s[:100]` or `[]rune(s)[:100]`) is a size limit: it is a named constant, never an inline literal. A cut with the same meaning reuses the existing constant and the existing truncate helper; grep the package and the module for both before adding either. Text that states the cap builds the number from the constant. This extends the size, count or retry limit bullet above, whose examples name read caps and entry counts and not a cut length. Example: an inline `100` rune cap in a function that truncated a text for a message.
- Two guards, `switch` cases or `if` arms of one function that return the same value, run the same body or set the same fields are one arm: join the conditions (`a || b`, or one `case` list) and write the result once. A guard that an earlier guard already implies, or whose result the code after the chain returns anyway, is a finding: delete it. Check each helper that a change extracts from a larger function, because a split often leaves two guards with one result. This extends the one-pass conditional bullet above, which names the shape of one chain and not arms that repeat a result. Example: two guards of a source-resolving helper that returned the same value.
