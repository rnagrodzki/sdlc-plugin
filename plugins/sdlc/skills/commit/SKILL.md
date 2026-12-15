---
name: commit
description: "Use this skill when committing changes, creating a git commit, or generating a commit message. Analyzes the staged diff and recent commit history to generate a message matching the project's style, then commits after user confirmation. Commits tracked changes (modified and deleted files, except those under the .sdlc-v2 data directory) together with whatever is already staged; commits the item files of the .sdlc-v2 data directory in a second commit; never stages untracked files, never stashes, never amends. At least one file must be staged first, unless only item files changed. Arguments: [--scope <scope>] [--type <type>] [--auto] [--force-default-branch] [--push] [--no-instructions]. Use --auto to skip interactive approval. Use --push to push the branch after the commit (best effort). Use --no-instructions to skip the commit instructions of the config. Triggers on: commit changes, create commit, write commit message, git commit, smart commit, commit staged, stage and commit."
user-invocable: true
argument-hint: "[--scope <scope>] [--type <type>] [--auto] [--force-default-branch] [--push] [--no-instructions]"
model: haiku
---

# Smart Commit Skill

Call the `commit_prepare` MCP tool for commit context, generate a commit message matching
the project's style, and commit after user confirmation via the `commit_apply` MCP tool.

**Announce at start:** "I'm using commit (sdlc v{sdlc_version})." — extract the version from the `sdlc:` line in the session-start system-reminder. If no version is in context, omit the parenthetical.

**Communication style:** Follow `style.guide` from `commit_prepare` for every explanation, status line, summary, and AskUserQuestion text in this skill. If this skill has no such call, or the call failed, follow the `sdlc communication style` block in session context. Do not apply it to commit messages, PR bodies, review comments, or Jira text: they follow their own templates and config.

## Port Notes (read before using this skill)

This is a Go/MCP port of the original script-driven skill. Its tool surface
(`commit_prepare`, `commit_apply`) is narrower than the original script's flag set.
Concretely:

- `--no-stash` and `--amend` are legacy flags from the script-driven skill. They are no
  longer in the argument-hint; ignore them if a user still types them. This port never
  stashes anything (see Step 5) and always creates a new commit.
- `--scope <scope>` / `--type <type>` reach drafting only as the optional `SCOPE_HINT:` /
  `TYPE_HINT:` lines of the orchestrator prompt (Step 2). `commit_prepare` takes no such
  input: its `flags.scope` / `flags.type` are always `null`. No tool validates or enforces
  the hints; Step 2 drops a hint that `commitConfig` does not allow.
- `--force-default-branch` is a no-op. There is no automatic block on committing to the
  default branch in this port to override — see Step 0's default-branch note.
- `--auto` still works, but purely as your own interpretation of the skill's invocation
  arguments. `commit_prepare` takes no auto input and always returns `flags.auto: false`
  in this port — ignore that field.
- Item files are the files under `.sdlc-v2/items/`. `commit_prepare` lists them in `itemPaths`.
  The list also holds `.sdlc-v2/.gitignore` when `commit_apply` adds a missing ignore rule to it.
  Treat that path like an item file. `commit_apply` writes the rule itself: never edit the file.
  `commit_apply` commits them in a second commit, the item commit, after the code commit. The
  skill drafts the message of that commit itself (Step 5) and sends it as `itemsMessage`.
  When only item files changed, the skill sends `itemsOnly: true` and no `message`.
- `--push` and `--no-instructions` are read from your own invocation arguments, like `--auto`.
  They are independent of each other and of `--auto`. `--push` with `--force-default-branch`:
  the second flag is a no-op, and the push still skips the default branch with a warning.
  `--push` sends `push: true` to `commit_apply` (Step 5). `--no-instructions` skips Step 0a
  and Step 7.

## When to Use This Skill

- Committing staged plus tracked changes with an auto-generated message
- Generating a commit message that matches the project's existing style
- Detecting (not auto-squashing — see Step 1c) WIP commits made by execute

## Workflow

### Step 0 — Plan Mode Check

If the system context contains "Plan mode is active":

1. Announce: "This skill requires write operations (git commit). Exit plan mode first, then re-invoke `/commit`."
2. Stop. Do not proceed to subsequent steps.

---

### Step 0a — Resolve instructions

Skip this step when `--no-instructions` was passed. Otherwise, before any other call, run:

```
instructions_resolve({ key: "commit" }) → INSTRUCTIONS
```

Keep `INSTRUCTIONS.instructions` for Step 7. The list is empty when the config has none.

**On tool error (a DataError for bad config content, or an InfraError):** print the error
message and its suggestion, then stop before Step 0. No step ran. The user fixes the config
and runs `/commit` again.

---

### Step 0 (CONSUME): Call `commit_prepare`

```
commit_prepare({ skipConfigCheck: false, sessionID: "" }) → COMMIT_CONTEXT
```

Leave `sessionID` empty unless you already know the session identifier from context — it is
only an override, not a required field.

**On tool error:** show the error to the user and stop.

Treat the returned result as `COMMIT_CONTEXT`. When `manifestPath` names a file, the tool has
already written the manifest to disk. A temp-dir or temp-file write failure is soft: the tool
still returns, `manifestPath` renders as `(none)`, and a `manifestPath:` entry is added to
`warnings` — see the guard in Step 2.

**If `COMMIT_CONTEXT.errors` is non-empty**, show each error message and stop. (This
includes "no files staged for commit" and any config-check failure — this port has no
config-migration surface to fold into a separate `migration` notice; `commit_prepare`'s
`migration` field is always `null`.)

**If `COMMIT_CONTEXT.warnings` is non-empty**, show the warnings to the user before
continuing.

**Routes.** The state after `commit_prepare` picks one route. Each route has its own step text,
marked with the route name in bold:

| State after `commit_prepare` | Route | Steps | `commit_apply` input |
|---|---|---|---|
| `staged.fileCount` above 0, `itemPaths` empty and `errors` empty | `code` | 1 to 6 | `message` |
| `staged.fileCount` above 0, `itemPaths` not empty and `errors` empty | `code and items` | 1 to 6 | `message` and `itemsMessage` |
| `staged.fileCount` is 0, `itemPaths` not empty and `errors` empty | `items only` | 5 and 6 | `itemsOnly: true` and `itemsMessage` |
| `errors` not empty | `nothing` | none | no call |

**Route code.** Go to Step 1.

**Route code and items.** Go to Step 1. Step 5 shows two messages and asks one question.

**Route items only.** Skip Step 1 to Step 4: no code message is due. Go to Step 5 with
`itemsOnly: true`. The tool states this route in its `next` value ("Only item files changed").

**Route nothing.** Show each error and stop. Do not call `commit_apply`.

| Value of `next` | Target step |
|---|---|
| `commit_prepare`: "Call commit_apply with the prepared payload." | Step 1 |
| `commit_prepare`: "Only item files changed. …" | Step 5 with `itemsOnly: true` |
| `commit_apply`: a commit was made | Step 6 |
| `commit_apply`: "No item file changed. Continue." | What's Next |

**Default-branch note:** If `COMMIT_CONTEXT.onDefaultBranch` is `true`, warn the user before
Step 5 that they are about to commit directly to the default branch. There is no automatic
block in this port (unlike the original script's `--auto` + missing `--force-default-branch`
rejection) — the Step 5 approval prompt is the only gate.

### Step 0.5 (BRANCH-GUARD): not functional in this port

`COMMIT_CONTEXT.branchGuard` is always `{ ok: true }` in this port — there is no
`active`/`expectedBranch` concept, and `commit_prepare` accepts no branch-guard input. Skip
this check entirely and proceed to Step 1.

---

### Step 1 (CONSUME): Quick Context Read

Read from `COMMIT_CONTEXT`: `currentBranch`, `staged.files`, `staged.fileCount`,
`staged.diffStat`, `staged.diff` (or `staged.diffStat` plus `staged.truncatedFiles` when
`staged.diffTruncated` is true), `unstaged.hasChanges`, `unstaged.files`,
`unstaged.fileCount`, `untracked.files`, `itemPaths`, `recentCommits`, `commitConfig.subjectPattern`,
`commitConfig.subjectPatternError` (`commitConfig` is `null` when the project has no `commit`
config section — treat every `commitConfig.*` gate below as skipped in that case).

`unstaged.files` matters for the Step 5 plan: `commit_apply` stages those tracked files too,
except any under `.sdlc-v2/`. The list holds no item file. Split it on the prefix `.sdlc-v2/`
when you render the plan: the files under that prefix stay left out.

`itemPaths` holds the item files under `.sdlc-v2/items/` that have a change. `commit_apply`
commits them in a second commit, after the code commit. `untracked.files` is never committed, and
it never lists an item file.

### Step 1c (WIP-commit squash detection — reporting only)

Read the `wipSquash` section of `COMMIT_CONTEXT`. It renders as a `## wipSquash` section with
a `- commits:` bullet list (one `<sha>\t<subject>` entry per line) and a `- stagedClean: true`
bullet.

`commits[]` lists commits between the branch's fork-point and `HEAD` whose subject starts
with `wip(` or `wip:` (case-insensitive).

**This port does not auto-squash WIP commits.** If `wipSquash.commits` is non-empty, tell the
user: "Detected N WIP commit(s) from execute. This port does not squash them
automatically — they will remain as separate commits in history; the new commit you are
about to make is additional, not a replacement. Squash them yourself beforehand if you want
a single commit for this change." Then proceed to Step 2 regardless.

**Final-message invariant (no `wip:` prefix) — LLM-side only, no deterministic script check
in this port:** When drafting the commit subject (Step 2), never generate one starting with
`wip:` or `wip(execute):` — those are internal markers. Before showing the message in Step 5,
check it yourself against that rule; if it matches, revise it before presenting.

### Step 2 (PLAN): Dispatch the commit-orchestrator Agent

On route `items only`, skip this step: no code message is due. The orchestrator drafts the
code message only. It never drafts the message of the item commit (Step 5).

`sdlc:commit-orchestrator` only has Read tool access — it cannot call MCP tools itself. Point
the agent at the manifest file `commit_prepare` already wrote to disk — forward its
`manifestPath` value verbatim, with no Write-tool step of your own.

**Guard (check before dispatching):** if `manifestPath` is empty or renders as `(none)`, the
manifest was never written. Do NOT dispatch the agent — it would read a missing file. Show the
`manifestPath:` warning from `COMMIT_CONTEXT.warnings` to the user and stop. An empty
`manifestPath` is a write failure, not an `errors[]` hit, so the Step 0 `errors` check does not
catch it.

- `subagent_type`: `sdlc:commit-orchestrator`
- `model`: `haiku`
- `prompt` (the two required lines, then at most the two optional hint lines, no other
  content):

  ```text
  MANIFEST_FILE: <the manifestPath value from commit_prepare>
  PROJECT_ROOT: <cwd>
  TYPE_HINT: <the --type value>
  SCOPE_HINT: <the --scope value>
  ```

  Add `TYPE_HINT:` only when `--type` was passed, and `SCOPE_HINT:` only when `--scope` was
  passed. Drop a hint, and tell the user it was ignored, when `commitConfig.allowedTypes`
  (for `--type`) or `commitConfig.allowedScopes` (for `--scope`) is set and does not
  contain the value. `commitConfig` rules win over the flags.

The orchestrator reads the manifest, uses `TYPE_HINT` / `SCOPE_HINT` when present, applies
every `commitConfig` constraint (`subjectPattern`, `allowedTypes`, `allowedScopes`,
`requireBodyFor`, `requiredTrailers`), detects style from `recentCommits`, runs its own self-critique loop, and returns ONLY the
final commit message string. It does not call `git`, does not write files, does not invoke
`gh`, and cannot call MCP tools.

Capture the orchestrator's return value as `MESSAGE`. If `MESSAGE` is empty, the orchestrator
detected an `errors[]` array in the manifest — surface those errors and stop.

**OpenSpec scope hint (main context, optional):** If no `--scope` was passed, Glob for
`openspec/config.yaml`. If found, Glob `openspec/changes/*/proposal.md` (exclude
`archive/`). If exactly one active change exists, or one matches the current branch name,
append an `OpenSpec-Change: <change-directory-name>` trailer to `MESSAGE` (after a blank
line; only if `MESSAGE` already has a body). The hook context fast-path applies: if the
session-start system-reminder has an `OpenSpec active:` line, use it instead of Glob.

### Step 3 (CRITIQUE) and Step 4 (IMPROVE)

The orchestrator agent owns Steps 3 and 4 internally. The main context does not re-run them;
the orchestrator's returned `MESSAGE` is already self-critiqued against the gate table below.
On route `items only`, skip both steps.

### Step 5 (DO): Present and Execute

**This port commits every tracked change except under `.sdlc-v2/`, plus what is already
staged, in one code commit. The item files in `itemPaths` go in a second commit, the item
commit. Other untracked files are never staged for you, and there is no stash-isolation and no
amend support.** At least one file must already be staged. The one exception is a run with
item files in `itemPaths` and no tracked change at all, staged or not staged. In each other case,
`commit_prepare` fails with "no files staged for commit", so Step 0 would already have stopped.

**Failure log entry (before the plan).** Skip this part on route `items only`. When Step 1 or
Step 2 showed a lesson about this project's commit style, or an edge case, write the entry now,
before you show the plan:

```
learnings_log({action: "append", entry: "## YYYY-MM-DD — commit: <brief summary>\n<what was learned about this project's commit style or any edge case encountered>"}) → { id, changed }
```

- `changed` is true: the call made the file `.sdlc-v2/items/<id>.md`. Add this file to the
  `Items` block of the plan, marked `(new)`. On route `code` the run now follows route
  `code and items`.
- `changed` is false: the same entry text is in an item file already. Add no second file. An
  interrupted run that starts again from Step 0 ends here.
- Tool error: print the error and go on with no entry.

**Plan on route code.** Draft nothing more. Show the plan with `MESSAGE` and the files of the code commit.

**Plan on route code and items.** Draft `ITEMS_MESSAGE` yourself. Do not dispatch the orchestrator. It
follows the commit rules of this repository: the style of `recentCommits`, and each gate of
`commitConfig` (`subjectPattern`, `allowedTypes`, `allowedScopes`, `requireBodyFor`,
`requiredTrailers`). `--scope` and `--type` change `MESSAGE` only. The subject names the number
of item files, for example `chore(sdlc): update 2 item files`. When `itemPaths` holds
`.sdlc-v2/.gitignore` only, use a subject such as `chore(sdlc): update the ignore rules`. It is 72 characters at most. The whole
message is 2000 characters at most. The message has no `wip:` prefix. With `--auto`, draft it with no question.

**Plan on route items only.** Draft `ITEMS_MESSAGE` the same way. There is no `MESSAGE`. Show the plan
with the `Items` block only.

Show the full commit plan to the user before the question. The plan holds the code message, the
item message, the staged-file summary from Step 1, the `itemPaths` list with the file of the
failure log entry, and the `unstaged.files` / `untracked.files` breakdown. `MESSAGE` was
drafted from the **staged** diff only; if the also-staged files change what the commit means,
say so and let the user pick `edit`.
**Do not call `commit_apply` before receiving explicit user approval via AskUserQuestion.** The
one approval covers both commits.

**Auto mode:** If `--auto` was passed to this skill invocation, skip the AskUserQuestion
prompt entirely. Still display the full commit plan for visibility, then proceed directly to
execution. Treat the response as an implicit `yes`. (This is your own reading of the
invocation arguments, not a tool-reported flag — see Port Notes.)

```
Commit plan
────────────────────────────────────────────
Code:       3 files    feat(auth): add OAuth2 PKCE flow         (omit on route items only)

            Replaces the implicit flow with PKCE to comply with
            the new OAuth 2.1 requirements.

Staged:     3 files changed, +142, -12
  src/auth/pkce.ts
  src/auth/index.ts
  tests/auth/pkce.test.ts

Also staged by commit_apply:          (unstaged.files, minus .sdlc-v2/ — omit when empty)
  src/auth/session.ts

Items:      1 file     chore(sdlc): add 1 deferred item         (itemPaths — omit when empty)
            .sdlc-v2/items/20261213T101500Z-3f9a1c.md (new)

Left out (.sdlc-v2/):                 (unstaged.files under .sdlc-v2/ — omit when empty)
  .sdlc-v2/config.toml

Not committed (untracked):            (untracked.files — omit when empty)
  src/auth/notes.md

Trailer:    OpenSpec-Change: add-oauth2-pkce  (if applicable)

Note:       the code message describes the staged diff only; the "also staged"
            files are committed with it. No stash-isolation in this port.
────────────────────────────────────────────

```

Use AskUserQuestion to ask:
> Commit as shown?

Options:
- **yes** — commit as shown
- **edit** — tell me what to change
- **cancel** — abort

**On `yes`:**

0. **Subject pattern gate (hard gate, LLM reasoning — no tool for this):** If
   `commitConfig.subjectPattern` is set, check yourself whether the subject line of each message
   (`MESSAGE`, and `ITEMS_MESSAGE` when due) matches that pattern as a regular expression. Do
   not run any command to do this.

   - If it matches: continue to step 1.
   - If it does not match: show the message from `commitConfig.subjectPatternError` if set,
     otherwise the pattern itself as a fallback. Do **not** proceed with the commit. Use
     AskUserQuestion to offer:
     - **edit subject** — let the user revise the subject line to match the pattern; re-check
       it yourself before proceeding
     - **harden** — run `/harden` to analyze why this failed and propose stronger
       guardrails. Opt-in — no surface is edited without your approval. Suppressed when
       `--auto` is set. When selected, dispatch `Skill(harden)` with
       `--failure-text "Subject pattern reject: subject does not match commitConfig.subjectPattern"`,
       `--skill commit`, `--step "Step 5 — subject pattern gate"`,
       `--operation "subject pattern validation"`.
     - **cancel** — abort the commit
     Do not allow overriding this gate via a non-edit choice.

1. **Link verification — HARD GATE.** Write the commit message body to a scratch file (via
   the Write tool). With two messages, write both bodies to the same file. Then:

   ```
   links_validate({ file: "<scratch file path>", offline: false }) → { results: [...] }
   ```

   Any `results[]` entry whose `status` is `"violation"` is a hard-gate failure (`"ok"` and
   `"skipped"` are both fine — `"skipped"` means the URL matched an intentional skip-list, not
   a problem). On any `"violation"` entry, do NOT proceed. Surface the full violation list
   (`url`, `line`, `reason`, `detail`) to the user. Stop. Do not retry. Do not edit URLs
   without user input. Pass `offline: true` in sandboxed/offline environments to skip network
   reachability checks while keeping context-aware ones.

2. Call the commit tool. The input depends on the route:

   ```
   # route code
   commit_apply({ message: MESSAGE, skipConfigCheck: false, sessionID: "", push: <true — only when --push was passed> })
   # route code and items
   commit_apply({ message: MESSAGE, itemsMessage: ITEMS_MESSAGE, skipConfigCheck: false, sessionID: "", push: <true — only when --push was passed> })
   # route items only: no message
   commit_apply({ itemsOnly: true, itemsMessage: ITEMS_MESSAGE, skipConfigCheck: false, sessionID: "", push: <true — only when --push was passed> })
   # the result carries a `- sha: <sha>` bullet and a `- itemsSha: <sha>` bullet, plus `warnings` when an item commit failed or the push was skipped or failed
   ```

   **On tool error:** show the error to the user and stop.

**On `edit`:** Ask what to change, revise `MESSAGE` or `ITEMS_MESSAGE`, and present the plan
again. Loop until explicit `yes` or `cancel`. Re-dispatching the orchestrator is not required
for small wording tweaks — apply user-supplied edits to the message directly and re-check the
subject-pattern gate before re-presenting.

**On `cancel`:** Abort. Nothing changes in git. A failure log entry that this step wrote
before the plan stays as an item file, and the next commit includes it.

**Hook failure handling:** If `commit_apply` fails because a pre-commit hook rejected the
code commit, tell the user: "The commit hook rejected this commit. Fix the hook issue and re-run
`/commit`." Nothing is committed, and there is no stash to restore in this port. If the hook
rejects only the item commit, the code commit exists: Step 6 prints the warning and its recovery.

### Step 6 (CRITIQUE): Verify

`sha` is `(none)` when no code commit was made, and `itemsSha` is `(none)` when no item commit was
made. Any other value is the id of a commit that landed. No further command is needed to verify either. `commit_apply` also returns
`itemPaths`, `summary`, `skippedUntrackedPaths`, `skippedTrackedPaths` and a `**Next:**` line —
read all of them. **Never report a skipped path as committed.** The result `No item file
changed. Continue.` ends the skill at What's Next: nothing was committed, so Step 7 does not run.

Show the result:

```
✓ Committed: a1b2c3d feat(auth): add OAuth2 PKCE flow      (omit on route items only)
✓ Items:     e4f5a6b chore(sdlc): add 1 deferred item        (itemsSha — omit when none)
    .sdlc-v2/items/20261213T101500Z-3f9a1c.md                (the itemPaths of the result)
  <the summary value, verbatim>

  Not committed (untracked):    (omit this block when skippedUntrackedPaths is (none))
    src/auth/notes.md
  Not committed (.sdlc-v2/):    (omit this block when skippedTrackedPaths is (none))
    .sdlc-v2/config.toml
```

(Use the first 7 characters of `sha` in place of `a1b2c3d`, and of `itemsSha` in place of `e4f5a6b`. Quote `summary` as returned —
do not recompute the file count or invent a diff stat; `commit_apply` returns neither.)

**Item commit failed:** When `warnings` says that the item commit failed, the code commit
exists and the item files are NOT committed. Print the warning verbatim. Then print the
recovery: fix the cause the warning names, then run `/commit` again. The preparation finds
item files only and takes route `items only`. A warning that says that the item commit may already
have landed names its own check: print it verbatim and do that check first.

**Push warnings:** When the result has push warnings (only with `--push`), print each one after
the result block, verbatim. A push warning never fails the commit: the commit landed. Example:
`push skipped: main is the default branch`.

After the warnings, print the next action for each kind once:

| Warning | Kind | Next action |
|---|---|---|
| skipped: default branch | by design | none; push by hand only on purpose |
| skipped: no remote `origin` | permanent | add the `origin` remote, then `git push -u origin HEAD` |
| skipped: cannot read the current branch or remote `origin` | unknown | read the error, fix the repository, then push |
| failed (`auth`) | permanent | fix the credentials (`gh auth status`, SSH key), then push |
| failed (`rejected`) | permanent | fetch and integrate the remote commits, then push |
| failed (`network`) | transient | push again later |
| failed (`no-remote`) or (`other`) | unknown | read the message, fix the cause, then push |

A warning that starts with `default-branch check skipped:` means the push ran with no default-branch check. Tell the user to confirm that the branch is not the default branch.

**When either skipped list is non-empty:** if the result carries a `**Next:**` line, follow
it verbatim. If it does not, tell the user to `git add <the listed paths>` and run `/commit`
again — and say plainly that this creates a **second** commit, because the first one already
landed.

### Step 7 — Run instructions

Skip this step when `--no-instructions` was passed, or when `INSTRUCTIONS.count` is 0.
Run it only after Step 6 shows a landed commit. A cancel at Step 5 or a tool error in
Step 0 to Step 6 ends the skill with no list run.

Read [`../ship/instructions-run.md`](../ship/instructions-run.md) and follow its "Loop without run state"
section. The run mode comes from the `--auto` token of the arguments of this skill. Run each
instruction of `INSTRUCTIONS.instructions` in order, in this session. Then print the summary line:

```text
Instructions (commit): N total, X done, Y failed, Z not run.
- `commit #1 (team) failed: <one line of cause>`
```

There is no run state to write. If the list stops before its end (an interrupt), print:
`Run the remaining instructions by hand. A new run of the skill runs the whole list again unless you pass --no-instructions.`

---

## Quality Gates

| Gate | Check | Pass Criteria |
| ---- | ----- | ------------- |
| Style match | Message follows project's commit style | Consistent with `recentCommits` patterns |
| Subject length | Subject ≤ 72 characters | `len(subject) <= 72` |
| Accuracy | Message describes the actual staged diff | Every claim traceable to `staged.diff` or `staged.diffStat` (when `staged.diffTruncated` is true) |
| Type correctness | Commit type matches the change | `feat`=new feature, `fix`=bug fix, `refactor`=restructure, `chore`=maintenance |
| Imperative mood | Subject uses imperative form | "add" not "adds" or "added" |
| No fabrication | Nothing invented beyond the diff | Every claim backed by staged changes |
| Body relevance | Body adds value or is absent | Does not restate the subject; no filler |
| No WIP prefix | Subject does not start with `wip:`/`wip(` | See Step 1c invariant |
| Pattern match | Subject matches `commitConfig.subjectPattern` regex | Regex passes; skip when `commitConfig` is null or `subjectPattern` is absent |
| Required body | Body present when type in `commitConfig.requireBodyFor` | Body non-empty for the selected type; skip when `commitConfig` is null or `requireBodyFor` is absent |
| Required trailers | All `commitConfig.requiredTrailers` keys present in body | Every listed trailer key appears; skip when `commitConfig` is null or `requiredTrailers` is absent |

## Best Practices

1. Read the full staged diff when available; when `staged.diffTruncated` is true, combine included diffs with `staged.diffStat` for truncated files
2. Match the project's commit style from `recentCommits`
3. Prefer conventional commits when the project uses them
4. Keep the subject concise — details go in the body
5. Body explains "why"; subject explains "what"
6. Present the full diff stat so the user can verify scope before confirming

## DO NOT

- Call `commit_apply` without explicit user approval (`yes`) (unless `--auto` was passed)
- Dispatch the orchestrator for `ITEMS_MESSAGE`, or put an item file in the code message
- Call `learnings_log` after `commit_apply`: a file written after the commit stays uncommitted
- Fabricate changes not present in `staged.diff`
- Skip the critique step (Step 3, owned by the orchestrator)
- Include file paths in the subject line
- Claim this port stashes or amends anything — it does neither (see Port Notes)
- Silently drop detected WIP commits without telling the user (Step 1c)

## Error Recovery

| Error | Recovery | Invoke error-report? |
| ----- | -------- | ------------------------- |
| `commit_prepare` tool error | Show the error, stop | No — usually a user/config issue |
| No staged changes (`errors` includes it) | Inform user, suggest staging files | No — user action needed |
| `commit_apply` tool error (pre-commit hook) | Show the error; inform user there is no stash to restore; suggest fixing the hook and retrying | No — hook failure is expected |
| `commit_apply` tool error (other) | Show the error | Yes, if it looks like a defect rather than a user/config issue |
| `commit_apply` warning: the item commit failed | Print the warning and the recovery of Step 6. The code commit stays | No — the cause is in the warning |
| `learnings_log` tool error (Step 5, before the plan) | Print the error, go on with no entry | No |
| `links_validate` reports violations | Show the violation list, stop, do not retry automatically | No — user needs to fix the links |
| `instructions_resolve` tool error (Step 0a) | Show the error and its suggestion, stop before Step 0 | No — the user fixes the config |

When invoking `error-report`, provide:
- **Skill**: commit
- **Step**: the step where the tool call failed
- **Operation**: the MCP tool name and input
- **Error**: the tool's returned error message
- **Suggested investigation**: check git identity; verify no branch protection rules

---

## Gotchas

- **No stash isolation**: unlike the original script-driven skill, this port commits every
  tracked change except under `.sdlc-v2/`, plus whatever is already staged. Untracked files
  are never committed — `git add` a new file first. The one exception is the item files under
  `.sdlc-v2/items/`: the item commit holds them, after the code commit. Staging a subset does **not** narrow the
  commit: the unstaged tracked edits go in too. For a partial commit, move the edits you want
  left out with `git stash push -- <paths>` before invoking this skill, or commit by hand with
  plain `git commit` outside it.
- **Two commits**: with item files and code, one `commit_apply` call makes two commits. The
  item commit holds item files only. The other files under `.sdlc-v2/` stay out of both. If the
  item commit fails, the code commit stays, and the next `/commit` takes route `items only`.
- **No amend support**: to change the last commit, use another tool outside this skill.
- **WIP commits are not squashed**: see Step 1c — they remain as separate commits.
- **Commit on default branch**: a warning is shown (Step 0), but nothing blocks it — the
  Step 5 approval prompt is the only gate.
- **Empty body**: a commit body is optional. Only include one when the staged diff is
  non-trivial and the "why" adds real value.
- **Single commit in repo**: `recentCommits` may have fewer than 15 entries on a new repo.
  This is fine — fall back to conventional commits as the default style.

## Learning Capture

The failure log entry is written before the plan, in Step 5, so the item commit holds it. After
the `commit_apply` call, do not write a file and do not call `learnings_log`. When you learn
something new after the call, print one line in the result and nothing else:

```
Lesson: <what was learned about this project's commit style or any edge case encountered>
```

## What's Next

After completing the commit, common follow-ups include:
- `/review` — review the changes
- `/pr` — create a pull request
- the `Instructions (commit): …` line names each failed or skipped instruction. Run it by hand if you need it.

## See Also

- [`/review`](../review/SKILL.md) — review changes after committing
- [`/pr`](../pr/SKILL.md) — create a PR after committing
