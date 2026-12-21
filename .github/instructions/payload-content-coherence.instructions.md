---
applyTo: "internal/tools/payloads/**,.github/scripts/**"
---
# payload-content-coherence — Review Instructions

Error hints and log messages in scaffolded CI payloads (internal/tools/payloads/*.cjs, .github/scripts/*.cjs) must match the values the scaffolder rewrites and must make sense inside a consumer repo.

Default severity: high

## Checklist

- Hints that name config-controlled values (secret name, method, prefix) read that value at runtime or take it as a parameter. They never hardcode a value that `scaffold_ci` rewrites.
- Doc links in hints use absolute `https://` URLs, not relative paths that are dead in consumer repos.
- Recovery hints cover every reachable state. Do not assert one cause unconditionally when a configured App or PAT is also possible.
- Each option a hint offers helps for the rejected ref and is not a setting the run already uses. The hint takes the kind of the rejected ref as input (a tag, a branch, the `release/<tag>` branch of `version.method = "pr"`). Do not offer `version.method = "pr"` for a tag-push rejection or for a rejection of the `release/<tag>` push. A test renders the hint for each kind and asserts the whole text.
- Cleanup steps that fail after a failure log a WARNING, not a swallowed error.
- Cross-cutting consistency: when a classifier, hint, error branch or shared helper is added to one payload, check that every sibling payload sharing the same push helper or token chain gets it too. Payloads are copy-pasted, not imported.
- Error-swallowing helpers do not feed a condition where `null` reads as a real negative answer. A helper that returns `null` prints the failure with the program's stderr. A `catch` block tells the documented absence (such as `release not found`) from any other failure and prints the stderr of the other failure, never one fixed message. A lookup whose failure would skip a release step stops the run. An input the script skips (a malformed RC tag) is named in the log with the reason. A command run only for its effect (such as `git fetch --tags --force` before a tag read) has its exit status checked: a failed run stops the script or is logged with its stderr. A helper that runs a program pipes stderr (`stdio: 'pipe'`), so the error carries a reason.
- A rule that decides one thing (the strict RC tag form) is written once per payload as a named helper or constant that every site calls. Sibling payload copies accept and reject the same inputs, and a test feeds each copy the same forms.
- A rule that decides what a value is (the accepted form of an RC tag, a version, a branch name) and that a payload shares with Go code or another language is checked in every place that decides it. Every place accepts and rejects the same inputs, and a test feeds one shared table of accepted and rejected forms to each place. A place with its own typed-in pattern and no shared table is a finding.
- A message that a script or loader throws or logs when it rejects an input names the rejected value (quoted), the place that holds it (the file path, or the full dotted config key), the rule it broke, and the allowed values or the next step. A fixed text such as `No version found` with no file, no key and no allowed list is a finding. A check that fails closed on one malformed old record (such as a bad `Sdlc-Release-Source` trailer) names that record and the step that clears it, or skips it and logs the reason.
- A value that a helper can return as `null` (a commit SHA, a tag, a date) is checked before each later use in a string, a git argument, a comparison or a push. A `null` stops the run with a message that names the lookup, or skips the step with a logged reason.
