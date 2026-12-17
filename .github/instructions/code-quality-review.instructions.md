---
applyTo: "**/*.go"
---
# code-quality-review — Review Instructions

General Go code quality — idiomatic style, error handling shape, naming, dead code, package boundaries, and doc comment conventions across the sdlc-plugin module.

Default severity: medium

## Checks

- An MCP tool annotation (read-only, idempotent, open-world) covers every action of the tool. Search the call graph of each action, and of each action the change adds or changes. List each file write, rename or delete, and each call that leaves the process (a git push, a `gh` call, a network request). When any action makes such a call, the open-world hint must be true. A wrong annotation is a finding unless docs/internal/mcp-tool-annotations.md names an exception.
- A conversion or parse call (`strconv.Atoi`, `strconv.ParseInt`, `time.Parse`) whose error goes to `_` needs a comment on the line that states why the zero value is safe. Without it, a value that did not parse reads as a real zero in a count or a verdict.
- A parser of text that the code did not write (a review overview, a Markdown file) returns an error, or counts and warns, for a row it cannot read. It does not drop the row with no signal. Its tests cover an indented row, CRLF line ends, a block that never closes and a number that does not parse.
- A check that reads a heading, a table or a one-line form out of text that the code did not write tells apart each state: heading absent, heading present with a blank body, valid rows, damaged rows, and a block that never closes (an unclosed code fence hides the lines after it). It does not read an absent heading as a blank body. It does not report 'no gaps' or 'all answered' while a never-closed fence or an unreadable section hides lines that it must check. It reports 'not checked' with the cause, or refuses. A test seeds each state and asserts the whole result.
- A helper that two or more handlers, tools or routes call builds error and warning text with no tool, action or route name of its own. Each caller passes its name or adds its own prefix, and has a test that asserts the whole text. A reader that copies another reader and changes only a size cap, an error prefix or a type is a finding: give the existing reader a parameter.
- A type assertion on a value read from a stored file or a state map uses the two-value form (`v, ok := x.(T)`) and handles `ok == false` with an error that names the file and the key. The same assertion on one key at two or more sites is one helper that every reader calls. An unchecked copy at any site is a finding.
- A comment on a struct field that has a `jsonschema_description` tag adds only what the tag cannot say, or is left out. A comment that repeats the tag text is a finding, because the two copies drift when one is edited.
- A constant that names one member of a family of literals of one kind (prefixes, markers, separators) has a constant for each sibling in the same block, or all members come from one helper. A one-member constant beside inline copies of the other members is a finding, because the copies drift when a prefix changes.
- A change that grows a function or a type declaration (a struct with its fields, tags and comments) to about 80 lines or more, or a function to about 8 return statements or more, is a finding, even when it stays under the hard limit of about 100 lines or about 10 returns. Put the new block in a named helper, or split the type into named parts, or state why it stays whole.
- A hand-written loop that reimplements a standard-library helper is a finding: a membership test over a slice (`slices.Contains`, `slices.Index`), a copy, a sort, a minimum or maximum, or the key list of a map (`slices.Sorted(maps.Keys(m))`). A copy written as `append([]T(nil), x...)` and a small named helper that only wraps such a loop are the same finding: call `slices.Clone` or the standard-library function and delete the helper. Check the Go version in `go.mod` and call the helper. A membership test over a closed set reads the one canonical list of the set and keeps no second typed-in list.
- A number that follows the content of a list (a column width from the longest name, the count of members) is computed from that list, not typed as a literal. A typed value breaks with no compile error when a longer name or a new member arrives. A test adds a longer member and asserts the layout.
- A number or a count that a struct tag states (`first 4096 bytes`, `8 sections`) has a test that reads the tag and compares the number with the constant, or the count with the length of the canonical list, because a tag cannot be built from a constant. A stated number with no such test is a finding.
- A rule that decides what a value is (the accepted form of an item file name, an id, a slug) is written once, in the package that owns the value, and every other site calls it. A second site that types the rule again (a character loop, a prefix check, a regexp), in the same package or in another, is a finding. When an import cycle blocks the call, one table of accepted and rejected forms is fed to both sites by a test.
- A message fragment (a refusal sentence, a `Suggestion` clause) or a list of record field names that two or more sites write is defined once, as a constant or a builder, and every site calls it. A typed copy of a clause or of a field-name list is a finding, because the copies drift when one is edited. A field-name list is built from the canonical list, or a test compares it with the struct.
- A `:=` or `var` in a nested block (an if, else, for, switch or case body, or a closure) that redeclares a name that the enclosing function holds, most often `err`, is a finding when the block was meant to set the outer value or the code after the block reads it. Assign with `=` to the outer variable, or rename the inner name.

## Note

In Claude Code reviews, files matching these patterns are excluded: **/*_test.go, **/testdata/**.
Copilot path-specific instructions do not support exclusion patterns — use judgment when findings apply to these files.
