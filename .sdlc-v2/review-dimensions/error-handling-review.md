---
name: error-handling-review
description: Sentinel-error and retry/backoff discipline established by internal/execx should extend consistently to other packages that shell out or call external services.
triggers:
  - "internal/execx/**"
  - "internal/tools/**"
  - "internal/jirakeys/**"
  - "internal/ghx/**"
  - "internal/gitx/**"
  - "internal/config/**"
  - "plugins/sdlc/skills/**"
severity: high
---

`internal/execx` sets the pattern for this codebase: a distinct sentinel
error (`ErrOutputCap`) that is never silently downgraded to a soft failure,
plus a documented `Retry` helper with 3 retries and 1s/2s/4s backoff.
Several `internal/tools/*.go` files already follow this with their own
`errors.Is`/`errors.As`/`var Err...` sentinel patterns. Check:

- New error conditions that callers need to branch on are exposed as
  sentinel errors (`var ErrX = errors.New(...)`) or typed errors checkable
  with `errors.As`, not as bare string-matched error text.
- An error or warning that carries the output of an external program (`gh`, `git`, `openspec`) keeps the trimmed stderr, cut to a named constant, in the `Cause` or a detail field. The `Msg` names the operation and the failure class. A handler picks the failure class from the exit code and a typed sentinel (`execx.ErrOutputCap`, a missing binary) before it matches any stderr text. A stderr match is anchored to the documented phrase of the program, not to a short substring such as `auth` that a repository name can hold. A default branch that copies the whole stderr into `Msg` is a finding. A caller-visible class that rests on an unanchored substring is a finding. This extends the string-matched-error bullet and the sentinel bullets above, which do not bound the stderr text or say how a failure class is chosen. Example: a `gh issue view` failure classified by substring, with the default branch putting the whole stderr in `Msg`.
- Wrapping preserves the chain (`%w`, not `%v`) so `errors.Is`/`errors.As`
  keeps working through intermediate layers (MCP tool handler wrapping a
  lower-level package error).
- Retry logic added elsewhere doesn't silently swallow a terminal error
  (like `execx.ErrOutputCap`) inside a retry loop — a caller needs to be
  able to tell "retried and still failed" apart from "succeeded on a later
  attempt."
- MCP tool handlers in `internal/tools/**` translate lower-level errors
  into actionable tool-error responses rather than leaking a raw Go error
  string with no remediation hint (see also `mcp-tool-review`).
- A layer that turns a typed error into another form for the caller (an HTTP
  response body, a wrapped `error`, a rendered line) carries the `Msg`, the
  `Suggestion`, the class and the `Cause` across. A conversion that keeps the
  `Msg` and drops the `Suggestion`, or that maps every class to one status or
  one text, is a finding: the caller loses the recovery step that the handler
  wrote. For every route or entry point that serves an error, read the code
  between the `DomainError`, `InfraError` or `DataError` and the bytes that the
  caller receives, and check that a test reads the `Suggestion` from the real
  response. This extends the actionable-response bullet above: that bullet
  asks a handler to write a remediation hint, not that the hint reach the
  caller. Example: a detail route set a `Suggestion` on its error and the
  response held only the message.
- A function that renders, flattens or classifies a typed error into text (a type switch or an `errors.As` chain over `DomainError`, `InfraError` and `DataError`) handles every member of the family, or has a default arm that keeps the `Msg` and the `Suggestion`. An arm that handles two classes and leaves the third to a fallback that drops its `Suggestion` is a finding. The function reads the fields through the accessor or shared helper that the error package offers (when one exists), not by copying `Msg` and `Suggestion` by hand at each site. When the function joins several parts (a `Msg` and a `Suggestion`, a list of items), each join has a separator and punctuation, and no part leaves a leading or trailing space when another part is empty. A test passes one error of each class, with and without a `Suggestion`, and asserts the whole text. This extends the layer-conversion bullet above, which checks that the `Msg`, the `Suggestion` and the class cross a conversion but not that every class is handled, nor how the parts are joined. Example: a drift-text builder that handled `DataError` and `InfraError` only, dropped the `DomainError` `Suggestion`, and left a trailing space.
- A step that sorts a failure into kinds (an enum such as rejected, no upstream, auth, other) gives each kind its own `Suggestion`, and the text of each names the step that changes the cause of that kind. One `Suggestion` that every kind shares, or a default text for kinds that need different recovery, is a finding: a caller who gets the wrong recovery step cannot fix the failure. Read the code between the classifier and the error it builds, and list each kind with its text. Each kind has one test that asserts the kind, the `Msg`, the `Suggestion`, and the cause with `errors.Is` or `errors.As`. This extends the bullet above that a conversion mapping every class to one text is a finding, which names a layer that converts a typed error, not a classifier of the failures of one program. Example: a push helper that returned one `Suggestion` for a rejected push, a missing upstream and a failed lease.
- External-service call sites (`internal/jirakeys`, `internal/ghx`,
  `internal/gitx`) distinguish transient failures (network, rate limit —
  worth retrying) from permanent ones (bad credentials, 404 — not worth
  retrying) rather than treating every error identically.
- Call sites that map an error to a benign zero-value result (probes returning
  false, lookups returning empty) must first check terminal sentinels via
  `errors.Is` (e.g., `execx.ErrOutputCap`) and propagate them — never
  downgrade a terminal error into "not found / no access."
- Package documentation must accurately reflect the error-handling semantics
  that callers actually implement, not speculative retry behavior.
- Skills that invoke external tools (`gh`, `docker`, `jira`, `git`) must
  document what each non-zero exit code means and distinguish
  transient/retryable errors (network timeouts, rate limits, checks
  pending) from permanent failures (bad credentials, 404, not found).
  Example: `gh pr checks` returns exit code 8 when checks are still
  running — this must be handled as "transient, poll later", not
  "permanent failure." Skills must warn users about machine-global or
  out-of-scope side effects of external tool commands (e.g. `gh auth
  switch` is global to the machine and persists after the script ends, not
  scoped to the repo or session).
- Do not discard errors from file-system operations (`os.WriteFile`,
  `os.Remove`, `os.MkdirTemp`) or state-persistence operations
  (`state.Write`, state reads) when the next line reports success to the
  caller — never discard a file-system or state-persistence error when the
  next line reports success to the caller.
- A conversion or parse call whose error is assigned to `_` (`n, _ := strconv.Atoi(s)`,
  `strconv.ParseInt`, `time.Parse`, `url.Parse`) is a finding unless a comment on the line states why the zero value is safe. The zero
  value then flows into a count, a verdict or a sort key and reads as a real
  answer: a count that did not parse reads as `0`. Follow each such value to
  its use. When it reaches an output or a decision, the code MUST return the
  error, or skip the item and count it in a warning that names the text and
  the expected format. A guard on the input, such as a pattern that matches
  digits only, removes the finding only when the comment names it. A test
  passes an unparsable value and an out-of-range value, and asserts the result
  and the warning. This extends the discarded-error bullet above, which names
  file-system and state calls and not value conversions. Example: a count read
  from an overview heading with `strconv.Atoi` and the error ignored.
- When wrapping an error into a structured error type (`DataError`,
  `DomainError`, `InfraError`), the `Cause` field MUST be populated with
  the original error — never omit it. This preserves the error chain for
  `errors.Unwrap()` and debugging.
- Functions that return `(T, error)` and use nil-error-with-zero-T to
  signal not-found (as opposed to an actual error) MUST document this
  three-outcome contract in package godoc: found (value, nil), not-found
  (zero, nil), error (zero, error). Callers must handle all three cases
  explicitly and never collapse not-found into the same path as error.
- When a file implements two or more near-identical polling or retry loops,
  verify they agree on probe-vs-timeout ordering, error classification, and
  final-probe-on-timeout behavior; if a fix is applied to one loop, mirror it
  to the other or consolidate the loops to prevent drift. The same holds for
  two or more loops or passes over one set of items (the files of one snapshot,
  the rows of one table): each pass treats a per-item failure alike. An item
  that is gone when a pass reads it (`errors.Is(err, fs.ErrNotExist)` after a
  listing) gives the same result and the same warning text in every pass. A
  pass that warns while its sibling skips the item with no signal is a finding.
  Prefer one loop that all passes share. Example: a file deleted during a
  snapshot gave a warning in one loop only.
- A reader or builder that turns a failed read into an empty list, a zero count
  or `(none)` shows the user a false answer: a page that lists no deferred items
  because an item file could not be read looks the same as a directory with no
  items. Only `errors.Is(err, fs.ErrNotExist)` may give the empty result. Any
  other read error reaches the user as a structured error, or as a warning that
  names the source, the cause and the value used instead. When several builders
  read different sources for one output (for example the cache builders of one
  snapshot), each one treats a read error the same way. A fix at one source that
  leaves a sibling source dropping the error is a finding: check every source,
  not only the one that the change names. This extends the benign zero-value
  bullet and the per-item failure bullet above, which cover terminal sentinels
  and passes over one set of items. Example: a deferred-items read error shown
  as an empty backlog, while the other cached sources dropped their read errors
  too.
- A helper that answers a yes-or-no question about a file or folder from
  `os.Stat`, `os.ReadDir` or a similar probe (a folder check, an archive check,
  an artifact check) and returns `false` or an empty list for every error is a
  finding. Only `errors.Is(err, fs.ErrNotExist)` may give the negative answer.
  Any other error (permission denied, an I/O error, a path that runs through a
  file) reaches the caller as an `error`, or as a warning that names the path,
  the cause and the value used instead. A caller that then reports 'not a
  folder', 'no archive' or 'artifact missing' tells the user a false cause. The
  same holds for the `os.Stat` that reads the old mode before a rewrite: an
  ignored stat error resets the mode with no signal. This extends the
  reader-or-builder bullet above, which names readers and builders and not
  yes-or-no predicates. Example: a folder check that mapped every stat error to
  'not a folder', and an archive check that read every `ReadDir` error as 'no
  archive'.
- When handler code calls `os.ReadFile`, `os.Stat`, `filepath.ReadDir`, or
  similar filesystem probes, errors must be classified: use
  `errors.Is(err, fs.ErrNotExist)` to distinguish "file does not exist" from
  "permission denied", "I/O error", or other conditions. Never report all
  filesystem read errors uniformly as "file not found". Additionally, do not
  silently fall back to a default value or built-in template when a
  configured file is unreadable — surface the error to the caller so they
  can choose recovery.
- Pick the error class by cause, following the Error codes table in
  `docs/internal/mcp-output-contract.md`: `DomainError` for bad caller input,
  `InfraError` for filesystem, network, or process failures, `DataError` for
  parse or schema failures. A filesystem read failure returned as
  `DomainError` is a finding. Example: `openspec_save` mapped every plan read
  failure to a `DomainError`. The reverse is a finding too: a parse or rule
  failure of content the user wrote (a plan, a config file, a task body)
  returned as `InfraError`, because an `InfraError` reads as a plugin or
  environment fault and gives the user no text to fix. Return `DomainError` or
  `DataError` by cause, with a Suggestion that names the heading or line to
  fix. A runner of independent checks (for example a set of gates) records an
  error from one check as the result of that check and runs the others; one
  check's input error MUST NOT abort the batch. Example: plan-text errors
  returned as `InfraError` aborted all gate checks.
- Do not build an error message by string-replacing text in another error's
  message. Keep the failing values typed and format this call site's message
  from them. Example: `openspecSaveMaterializeError` edited its error text by
  string replacement.
- A handler or helper that tries more than one candidate target in turn (for
  example the main root, then the active worktree) reports every failed
  attempt when all of them fail: the returned error names each target and its
  cause. An error from an earlier attempt that a later attempt overwrites, that
  the code drops before the return, or that the code passes to a later function
  as an `error` parameter is a finding. Handle it where it arises, collect it
  in a list, or join it with `errors.Join`. This extends the chain-preservation
  bullet above, which keeps the chain of one error but not the errors of
  several attempts. Example: `openspec_save` lost the main-worktree error when
  the save failed.
- A typed error with no `Cause` needs a stated ground. When the branch holds a
  lower-level error (an `err` from a read, a stat, a parse or a call), the typed
  error that the branch returns sets `Cause` to it, also when a helper builds
  the error: the helper takes the error as a parameter. When no lower-level
  error exists (the code found an empty list, a missing record or a state that
  breaks a rule, and no operation failed), an `InfraError` is the wrong class,
  because it reads as a failed filesystem, network or process operation. Return
  a `DomainError` when the caller's input is wrong, or a `DataError` when stored
  data breaks a rule. An `InfraError` with no `Cause` is a finding on one of
  these two grounds. This extends the `Cause` bullet and the error-class bullet
  above: the first asks for `Cause` when an error is wrapped, and the second
  names two class mismatches but not an `InfraError` raised for a state.
  Example: a helper for a 'no topic file' state returned an `InfraError` with
  no `Cause`.
- A step that runs on a best-effort basis (its failure becomes a warning and the flow goes on, such as a push after a commit) keeps the error discipline of a required step. Walk each call of the step in order, including each lookup that runs before the main call (the current branch, a remote name, the default branch). (1) A lookup that fails is reported as a failure of that lookup, with its cause. The warning does not use the failure class of the main call. Example: a failed branch lookup reported as 'push failed (other)'. (2) A lookup of `git` or `gh` state that returns an empty string, `false` or a default value for every error is a finding, for the same reason as the file-probe bullet above. A documented not-found answer may give the empty result. Any other error becomes a warning that names the lookup, the cause and the value used instead. (3) Program output (stderr) in a warning is cut to a named constant and passes through the shared masking helper that the `security-review` dimension names. (4) A warning that says what a later step does (for example that the pr step pushes again) holds on every route that reaches the warning, or it states its condition. Read the later step to check. (5) Each failure arm of the step has a test that asserts the warning text and the cause. This extends the file-probe bullet above, which names `os.Stat` and `os.ReadDir` probes and not a `git` lookup, and the error-message accuracy section, which does not name a warning that promises later work. Example: a best-effort push that reported a failed branch lookup as 'push failed (other)', ignored a failed default-branch lookup, and promised a second push that one route skipped.
- A handler that migrates, renames or replaces a stored file (a legacy name moved to a new name, a rewrite through a temp file and a rename) writes and checks the new copy before it deletes or overwrites the old one. A delete or an overwrite that runs before the new write, or that runs when the new write can still fail, is a finding: a failed write leaves the user with neither copy. Read each call in order, including the guards that can refuse the new write (a size cap, a shape check), and confirm that every refusal comes before the first delete. A test makes the new write fail on a seeded old file and asserts that the old file is unchanged and that the output reports the failure. This extends the best-effort-step bullet and the discarded-error bullet above, which check that a failure is reported and not the order of the writes. Example: a migration removed the legacy `.js` file before the new `.cjs` file was written.
- A function that returns an error returns the `error` interface, never a concrete pointer type such as `*mcpserver.DomainError`, `*InfraError` or `*DataError`. A nil pointer of a concrete type stored in an `error` value is not equal to `nil`, so a caller's `err != nil` check reports a failure on success. A helper that builds a typed error for several callers returns `error` too, or its callers convert only when the pointer is non-nil. Read each signature that the change adds or edits and each `return` of a possibly nil typed pointer. A test calls the success path of each caller and asserts that the returned `error` is `nil`. This extends the three-outcome bullet and the `Cause` bullets above, which check what an error holds and not the type of the return value. Example: a `refusal()` helper returned a concrete `*mcpserver.DomainError`.
- A lookup whose error is dropped feeds a warning, a `Next` text, an outcome label or a skip. Walk each call of the changed code that asks `git`, `gh` or the file system a question and uses the answer in one of these ways: a revision lookup, a status read, a branch or remote lookup, a directory read. The step can be required or best-effort. An error that the code assigns to `_`, or turns into an empty string, `false`, an empty list or a `continue`, is a finding when the result then reads as a real answer. Only the documented absence (`errors.Is(err, fs.ErrNotExist)`, or the documented not-found text of the program) may give the empty result. Any other error is returned, or becomes a warning that names the lookup, the cause and the value used instead. A scan that skips an entry it cannot read counts each skipped entry and names it in a warning, so an unreadable entry does not look like an empty one. A test makes each lookup fail and asserts the whole warning and the cause with `errors.Is` or `errors.As`. This extends the best-effort-step bullet and the reader-or-builder bullet above: the first names a step that runs on a best-effort basis, the second names a read that feeds a page, and neither names a lookup that feeds a warning or a skip in any step. Example: a warning built after a commit that ignored the error of a revision lookup, and a scan that skipped an unreadable item directory with no signal.
- A function that sorts a failure or an outcome into kinds with a `switch`, an `errors.Is` chain or an `if` chain (a restore, a rollback, a cleanup, a classifier) ends the chain with a default arm for a failure that matches no kind. List each kind and each arm. The default arm returns the error with its cause, or reports it in a warning that names the step. It never drops the error and never reads it as success. A restore or a rollback is the sharpest case: a failed restore that falls out of the chain leaves files in a state that the output does not report. A test passes an error that matches no kind and asserts the whole output, the files on disk and the cause with `errors.Is` or `errors.As`. This extends the typed-error renderer bullet above, which names a function that renders `DomainError`, `InfraError` and `DataError`, to any chain that sorts a failure into kinds. Example: a restore helper for item files that had an arm for each known failure and no default arm.
- The text of a failed program call that a handler puts into a warning, a `Msg` or a `Cause` holds more than the stderr. It can hold the command line that the runner prints, and the command line holds each argument as the caller passed it: a commit message, a PR title or body, a branch name, a caller-sent text. Read the error text that the runner and the handler build. The text names the program and the subcommand and leaves out the arguments that carry free text. When an argument must show, it passes through the shared masking helper and then the cut to a named constant. A test fails the program with a long commit message that holds a token-shaped secret and asserts that the whole output holds neither the whole message nor the secret. This extends the stderr bullet above, which bounds the stderr text and does not name the argument list. Example: a failed commit whose error text held the whole commit message.

## File-system operation error discrimination

When reviewing code that uses `os.Stat`, `os.Open`, `filepath.ReadDir`, `filepath.Walk`, or similar file-system probes, verify that the code distinguishes "file or directory does not exist" from "other errors":

- Use `errors.Is(err, fs.ErrNotExist)` or `os.IsNotExist(err)` explicitly. Do not collapse this condition into a generic error handler that treats "file missing" the same as "permission denied" or "I/O error".
- Code that maps a file-system probe result to a benign zero-value (e.g., `if err != nil { return empty; }`  for a "not found" path) must first check for terminal errors like `execx.ErrOutputCap` via `errors.Is`, and propagate them rather than downgrading them to "not found."

## Config-read error discrimination

When handler code reads configuration via `config.Read`, `config.ReadSection`, or `configReadSection`, errors must be explicitly classified:

- Use `errors.Is(err, config.ErrNotFound)` to distinguish "section does not exist" (benign) from "actual read/parse/permission error" (requires propagation or explicit handling).
- A handler that maps a config-not-found result to a benign zero-value (e.g., "not configured") must check `errors.Is(err, config.ErrNotFound)` first and distinguish it from parse errors (`TOML syntax error`), permission errors (`access denied`), or other real failures. Never collapse these conditions — a malformed `.sdlc-v2/local.toml` or `.sdlc-v2/config.toml` must surface to the caller as an error, not silently treated as "not configured". Code that silently downgrades config parse/permission errors to "value not set" masks misconfiguration that the user should fix.
- When the calling tool's output struct has no field to carry a non-fatal warning (e.g. a `ValidateOut` with no `warnings` array), a discarded config-read error must still be routed somewhere the user can see it — either surfaced as a finding on that same call, or documented inline naming the sibling call/action that already surfaces the identical warning. A silent discard with no routing note is a finding even when a sibling action happens to cover it.

## Type assertion error handling in critical paths

When handler code performs a type assertion on a value that could be of the wrong type, use the two-result form: `value, ok := interfaceValue.(ConcreteType)`. Never drop the `ok` result in code paths where the type matters. If `ok` is false, the operation has failed and must be propagated as an error (DomainError, InfraError, or DataError with actionable Suggestion), not silently treated as a zero-value or absent result. Example: `validateCheckpointData` incorrectly dropped the `ok` result from a type assertion, causing incorrect behavior to pass undetected. Every type assertion in MCP handler logic must check and handle the false case explicitly.

- A small accessor that reads a key from a decoded map or an `any` value
  (for example a string or bool getter over a `detail` map) and returns the zero
  value both for a missing key and for a value of the wrong type is the same
  defect as a type assertion that drops `ok`. The caller cannot tell 'absent'
  from 'wrong type'. For a key that decides an action (a sync flag, a change
  name, a branch), the code uses a form that reports the wrong type: the call is
  refused with a `DomainError` that names the key, the type found and the type
  expected, or the output carries a warning with the same three facts and the
  value used instead. A test passes each wrong type (a string for a bool, a
  number for a string) and asserts the refusal or the warning. This extends the
  type-assertion section above, which names the two-result assertion and not the
  helper that wraps it. Example: a sync flag read with a bool accessor that
  ignored a string value, and a change name read with a string accessor that
  turned a number into an empty name.

## Error-swallowing pattern in MCP handler operations

MCP tool handlers must not silently treat operation errors as absent or default:
- When a code path can fail (config reads, type assertions, parsing, external calls), the error must be propagated as a structured response (DomainError, InfraError, DataError with Suggestion), not dropped or converted to "not configured" or empty.
- Pattern to catch: `loadPlanStyle` discarded config-read errors without distinguishing ErrNotFound from parse/permission errors, causing misconfiguration to be silently treated as "not configured". Always use `errors.Is(err, config.ErrNotFound)` to distinguish benign absence from actual read/permission/parse errors, then propagate non-benign errors.
- Every error-returning operation in a handler has a caller who needs to know if it failed. Swallowing the error removes the caller's ability to recover or inform the user.
- Three-outcome load contracts must stay three outcomes: when a callee returns found / not-found / error (e.g. `(nil, nil)` for not-found and `(nil, err)` for a read or decode failure), the caller must keep all three distinct. Never map the error outcome to the same "not found" response, because the caller then gets the wrong recovery suggestion. Example: `evidenceLoadRun` discarded the error from `state.LoadRun` and reported a corrupt or permission-denied run file as "plan run not found".
- Decode failures are not benign absence: never map a `json.Unmarshal`, `json.Marshal`, or TOML/YAML parse error to nil or a zero value as if the data were never written. Propagate it as a structured error with an actionable Suggestion. Example: `evidenceCheckpoint` returned nil on a decode failure, so a corrupt checkpoint looked the same as "never checkpointed".
- A parser or scanner of stored or user-written text (a table of rows, a list of lines, a block of items) that drops a row or line which does not match its pattern, with no signal, is a finding. A damaged row looks the same as a row that was never written, so the caller reads a partial result as the whole result. The function counts the skipped rows and returns them as a typed value (a count, the line numbers, a warning field). The output then warns with the count, a quote of the first skipped row and the effect on the result. An input with no matching row at all reports 'nothing parsed', never a clean empty result. A test puts one damaged row among valid rows and asserts the warning and that the valid rows are still read. This extends the decode-failure bullet above, which names a failed decode and not a row that fails a pattern inside text that decodes. Example: Decisions table rows and Smallest cut lines that were dropped with no warning.
- A check that reads a section, a block or rows out of Markdown or stored text (a heading, a table, a one-line form such as a `P12` row) tells apart each state of its input and gives each state its own result: heading absent, heading present with a blank body, body with valid rows, body with damaged rows, and a block that never closes (an unclosed code fence hides every later line from a line scan). A lookup that returns the same value for an absent heading and a blank body, or a scan that reports no gaps while a never-closed fence or an unreadable section hides the lines it must check, fails open: a verdict of 'clean' or 'all answered' then rests on text that the check never read. Such a check reports 'not checked' with the cause, or refuses, and never reports clean. A test seeds each state, calls the real entry point and asserts the whole result. This extends the unmatched-row bullet above, which names a row that fails a pattern inside text that parses, and not a lookup or a block that hides lines. Example: a contract check that read a missing `## Decisions` heading as a blank body, and that reported no gaps after an unclosed code fence.

## Error-message accuracy in InfraError Msg

When wrapping a shell command failure into an `InfraError`, the `Msg` field must name only the subcommand and flags that were actually invoked on that code path. Do not hardcode a message listing all possible flags (e.g., `'gh pr edit --add-label/--remove-label'`) when the conditional branch only appended one of them. Derive the message from the args slice actually sent: if `--remove-label` was not appended on this branch, omit it from Msg. This ensures the error message accurately describes the command that was attempted.

## Uniform error enrichment across gh call sites

When a tool's description promises uniform enrichment for a class of `gh` failures (e.g., "account-switch guidance for any gh permission error"), verify that every `gh` invocation site in the handler that can produce that failure calls the same enrichment helper. Grep the handler for each `gh` call and trace its error path — if one site calls `prEnrichPermissionError` and another does not, a code branch is not delivering the promised behavior. When adding a new `gh` call site, trace the failure to the enrichment helper used elsewhere and use the same one consistently.

## Error-message accuracy across failure paths

When a callee can fail for multiple distinct causes (e.g., splice failures distinguish layout-mismatch from parse error from read error), the caller must either: (1) receive the cause via sentinel/typed error and select a cause-specific recovery message, or (2) emit a cause-neutral message that applies across all failure paths. A cause-specific error message on a code branch that does not check the actual cause is a finding — the message may not reflect what actually failed. Example: reporting "could not rewrite table keys" when the actual failure was a file-read permission error violates this contract. Error message text must be derived from the actual condition detected on that code path, never hardcoded to assume one failure type when multiple are possible.
- A step on a failure or safety path that drops its own error is a finding when the output then reads as success or the check as passed. Walk each cleanup or rollback call on a failure path (`os.RemoveAll`, `os.Remove` of a temp path, a restore, a deferred `Close` of a written file) and each preparatory step that a safety check reads (a preview write, a copy, a parse before a data-loss or comment-loss check). (1) A cleanup error assigned to `_`, or dropped by a bare `return nil`, is joined into the returned error with `errors.Join`, or becomes a warning that names the path, the cause and the state left on disk. (2) A safety check whose preparatory step failed refuses the call with an error that names the step and the cause; it never skips the check and lets the write go ahead. (3) One test fails the cleanup and one test fails the preparatory step, and each asserts the whole output, the cause with `errors.Is` or `errors.As`, and that nothing was written. This extends the discarded-error bullet above, which names `os.WriteFile`, `os.Remove` and `os.MkdirTemp` calls that precede a success report, and not a cleanup on a failure path or a skipped check. Example: a `RemoveAll` error ignored after a failed save, and a preview write failure that skipped the comment-loss check.
- A write that can fail for several causes and returns one `Suggestion` for all of them is a finding, also when the code has no classifier. List each cause that the call returns: permission denied, a missing parent folder, a path that is a directory, a full disk, a target that changed on disk since the read. Pick the cause with `errors.Is` or `errors.As` before any default arm. Each cause has its own `Msg` and a `Suggestion` that changes the condition of that cause (a retry does not fix a permission error, a changed file needs a reload). A refusal text names the input, the rule and the next step in the text itself, also when a dashboard route sends it over HTTP: a bare 'cannot save' is a finding. This extends the failure-kinds bullet above, which names a step that already sorts failures into an enum and not a write with one shared text. Example: one `Suggestion` for every write failure of an instruction list, and a refusal text that named no rule.
- A handler that skips an optional part of its output (a diagnostics block, a section, a field) because a lookup failed, a read failed, a precondition is unmet or a config mode turns it off, and gives no sign of the skip, is a finding. The caller reads the missing part as 'nothing to report'. For each such part, list each cause of the skip (a failed read, a failed program call, a mode that disables it, a missing input). Each cause gives a warning that names the part, the cause and the effect (the part is left out of the output), or a field that says the check did not run. A mode that turns the part off on purpose says so in the output or in the tool description. A test for each cause asserts the whole output. This extends the benign zero-value bullet and the failed-read bullet above, which name a failed read shown as an empty list or a zero count, and not a part of the output that the handler leaves out as a whole. Example: a prepare action that left out its version diagnostics with no warning.
- The text of a parse or read error of a file that the user owns (a TOML or JSON parse error that quotes a line, a key or a path of the file) that a handler copies into a `Msg`, a `Cause`, a warning or a `Next` is outside text, as the stderr of a program is. The site passes it through the shared secret-masking helper, then cuts it to a named constant, and names the cut in the output. A line of a user config can hold a token, and a parser error often quotes that line. Masking runs before the cut. A test passes an error that quotes a token-shaped value and a text one byte over the cap, and asserts the whole output. This extends the external-program bullet above, which names the stderr of `gh`, `git` and `openspec` only. Example: a config TOML parse error copied into an error with no cap and no masking.
