---
applyTo: "internal/**/*.go,cmd/**/*.go"
---
# test-coverage-review — Review Instructions

New or changed Go source must ship with corresponding _test.go coverage, per this project's own plan.guardrails policy.

Default severity: medium

## Checks

- A new or changed exported function, and an unexported helper with logic of its own, has a test that calls it with its edge inputs.
- A new MCP tool handler has a unit test. A handler that writes files or git state also has an integration-tagged test.
- Each fallible call has a test in which it fails. The test asserts the whole `Msg` and `Suggestion` text and the cause with `errors.Is` or `errors.As`, not only a non-nil error, the Go type of the error, or one `strings.Contains` phrase of the text.
- A test that proves a warning or a refusal by an absence (a raw token that is not printed) also asserts the whole warning or the masked form. An absence check alone passes when the warning is missing.
- Each rejection branch, each case of an error switch and its default arm has its own test.
- A test reaches the code that its name claims. A name or comment that claims more than the assertions pin is a finding.
- A new or changed output field is asserted through the registered tool, in its set form and its empty form. Null never appears where an empty list is expected.
- Each value of a closed set (a mode, a kind, a config setting, a table entry) has a test. Count the values in the code and in the tests.
- Two or more inputs that decide one result are tested in combination, not one at a time.
- Code that handles sibling members (a plan list and an execute list, a user file and a project file) is tested for each member, with fixtures that differ.
- Code that reads a target chosen from several candidates (the main root or the active worktree, a user file or a project file, a relative path that each root can resolve) is tested with a fixture that differs in each candidate. The test asserts which one is read.
- A limit is tested at the limit and at limit+1. Both inputs come from the constant, not from a typed number.
- A pattern or range is tested at its shortest and longest accepted form, one below, one above, and with a wrong character.
- A negative test differs from a valid input only in the property under test.
- A multi-step write is tested at each failure point, a failed restore included. The test asserts the files on disk.
- An update of a stored row or table is tested with data that the update does not name. The test asserts that this data stays.
- A parser of text has tests for damaged input: an indented row, CRLF line ends, a block that never closes, a wrong cell count.
- Code that picks one item by a key is tested with a tie and with a missing or unreadable key.
- Checks that run in a fixed order have a test that breaks two of them in one call and asserts which one wins.
- A test checks the error of every call it uses to inspect state. A discarded error can pass for the wrong reason.
- A skipped test has a linked follow-up. A test that skips as root gives no coverage in a root container.
- A changed field type or JSON tag updates every existing test that asserts the old form.
- A Node test file is wired into `.github/workflows/*.yml`.
- A test that scans sibling files for a banned construct reads every file of the family from one shared list, applies the same ban list to each, and fails when it reads no file or misses a named member.
- A handler with two or more writes is tested with each write failing alone and with two writes failing in one call. Each outcome arm (held, stored) is tested with each kind of record present. The test asserts the output, the files on disk and the state row.
- Each outcome of an action has its own test through the registered tool that asserts the whole `Next` text. A handler that processes a list of items is tested with a later item failing, and the test asserts the status of each item.
- A function that classifies the codes of an external format (the status letters of `git status --porcelain`, the exit codes of a program) has a table test with one row for each member that the format documents, taken from its documentation and not from the `switch` in the code. A member with no row (an unmerged path, a staged change) is a finding.
- A `defer` that calls `recover()`, a panic guard, or another defensive arm that normal input cannot reach has a test that triggers it through a seam or a real panic, and the test asserts the whole result and the cause. A recover arm that no test triggers is a finding.
- Code that reads a field out of a JSON or TOML file, or opens a path that a caller or a file names, is tested with each value type of the field (a string, a number, `null`, an object, an array, an empty string, a missing key) and each state of the path (a folder where a file is expected, an unreadable file, a file at the size cap and one past it). Each test asserts the whole refusal or warning that names the field or the path, never a silent default.
- A helper with logic of its own has one test case for each arm. Count its guards, `switch` cases and early returns, and count the cases that reach them; the two numbers match. An arm that no case reaches is a finding, also when the package coverage is high. Each case asserts the whole result of its arm, and arms that return a value differ in that value, so a swapped arm fails a case.
