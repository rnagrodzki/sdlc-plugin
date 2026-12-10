# Ship Pipeline — Entry-Mode Handlers

On-demand companion for `ship/SKILL.md` (implements R-progressive-disclosure). These handlers short-circuit the pipeline — they run instead of the normal `ship it` flow. Read this file only when the corresponding flag is passed; never preemptively.

## --init-config handler (R16)

If `--init-config` was passed:

**Redirect only.** Tell the user: "Run `/setup` instead — it covers ship configuration as part of unified project setup." Then stop. No pipeline execution.

There is no walkthrough fallback in this port. The source skill's `ship-init.js` interactive-walkthrough script (steps multi-select, bump type, auto, threshold, workspace isolation, optional `--quick` profile) has no Go equivalent — `/setup` is the only supported path to `.sdlc-v2/local.toml` configuration. Do not attempt to reconstruct the walkthrough inline even if the user insists on `--init-config`; redirect every time.

## --resume handler

If `--resume` was passed (or the pipeline auto-detects an in-flight run — see SKILL.md's Step loop, item 2), do **not** call `ship_prepare`. Call:

```
ship_state({action:"read"})
```

A resumed run makes no `dashboard_card` call and opens no run panel (SKILL.md, item 6c and the run card rule). Print one line: `Run card: not shown on a resumed run.` A card that the first invocation showed keeps its last state.

If the response carries a `resumeBriefing` block, the pipeline is genuinely in flight. Render `resumeBriefing.display` **verbatim** (it is a pre-formatted markdown progress block — do not paraphrase or reformat it), then run the open lists ("Open lists first" below) and continue the pipeline from the step named by `resumeBriefing.next.id` using the `flags`/`steps`/`decisions` and `releaseIntentMode` already in the state object. A state with no `releaseIntentMode` (written before this key existed) counts as `"ask"`. A resumed run does not read the config again: a change of `[pr] releaseIntent` takes effect on the next fresh run. `resumeBriefing` fields:

```
resumable        bool
lastStep         string
lastStepStatus   string   // a "failed" step still reports resumable:true, never an error
sideEffects      string[] // one summary line per journaled side effect — see state-format.md
summary          string
display           string  // markdown — render verbatim
timing            {stepSeconds, pipelineSeconds, idleSeconds, human}
next              {id, instruction, etaSeconds, etaBasis}   // id is the step to resume from
```

There is no run to resume in three cases. `read` returns a `DataError` when no ship state file exists for the branch. `read` succeeds with **no** `resumeBriefing` when the only file found is already stamped terminal, or when a state file exists but no step in it ever actually started (nothing was in flight to resume). All three are safe to treat identically. Fall through to the normal fresh-start path (SKILL.md's Step loop, items 3-4). Each state write of a new run deletes every other `ship-<slug>-*.json` file of the branch, a file in which no step started included. It keeps only a completed run that is not a dry-run (`pipelineStatus:"completed"` and no `flags.dryRun:true`). GC deletes a kept file later.

### Open lists first

Before you follow `resumeBriefing.next`, run the open instruction lists of the completed steps. A stop can leave a record pending or running after its step completed, and `next` skips a completed step. Run each list in this main session, with the 7g loop of SKILL.md item 7:

```text
read → for each steps[] entry with status completed, in steps[] order: 7g loop {key:<step name>}
     → when received-review is completed: 7g loop {key:"commit-fixes"}
     → resume at resumeBriefing.next, or 9-pre (SKILL.md) when resumeBriefing.next is absent (every step is done)
```

- A list with no open record returns `(none)` at the first `instructions-next` call. Go to the next step.
- A record left running is marked failed by the next `instructions-next` call (outcome `result not recorded, not run again`), and the loop runs the rest of the list. Never run that instruction again.
- A failed step has no open record: its `fail` swept them.
- Run these lists before the received-review recovery below. That recovery runs the received-review and commit-fixes lists of the step it completes.

### Received-review recovery

Check the seeded `received-review` entry before you follow `resumeBriefing.next`. `next` skips a `pending` entry, because it has a `condition`. When the `review` entry is not `completed`, this section does not apply: follow `next`.

- `completed`: no received-review call. commit-fixes already ran before `complete-step`. Run rebase, then go to the next configured main-loop step.
- `pending`, `in_progress` or `failed`: do the recovery below.

Do not run step 8 again, and never dispatch received-review again for these findings. The resumed session no longer holds review's output, so step 8 has no findings to route. A repeated `defer` adds a duplicate entry, and an earlier received-review worker can still run. The recovery is the same under `--auto`, with no question:

1. `in_progress` or `failed` only: run `git status --porcelain -- . ':!.sdlc-v2/'`. Empty output: go to item 2.
   - Output not empty, and a `reportData.healing.fixProgress` record with `origin:"local-review"` has `status:"fixing"`: a fix can be half done. Call `ship_state({action:"fail", step:"received-review", detail:{error:"received-review: resumed with a fix in progress; check the uncommitted changes, commit or discard them, then run /ship --resume"}})`. Print the resume instruction ([`reference.md`](reference.md)'s Error Recovery) and stop.
   - Output not empty, no such record: the changes are the finished fixes of the stopped worker. Run commit-fixes as step 8 does: stage, dispatch commit, record `ship_state({action:"decide", step:"commit-fixes", detail:{text:"<outcome>"}})`. A failed commit takes the step 8 failure row.
2. `ship_state({action:"begin-step", step:"received-review"})`.
3. `ship_state({action:"decide", step:"received-review", detail:{text:"resumed after a stop: review output lost; findings with no fix or deferral record stay unaccounted"}})`.
4. `ship_state({action:"complete-step", step:"received-review", detail:{outcome:"success", result:"resumed — review output lost"}})`. Apply loop items 7b and 7d to items 2 and 4.
5. Print one line: `Run /sdlc:review and then /sdlc:received-review to recover findings lost in the stop.` Step 10 names their count as `UNACCOUNTED` when review's total was recorded.
6. Run the lists as SKILL.md item 8 does: the 7g loop for key `received-review`, then the 7g loop for key `commit-fixes` when item 1 ran commit-fixes, else `ship_state({action:"instruction-record", detail:{key:"commit-fixes", instructionAll:true, instructionStatus:"not run", instructionOutcome:"step did not run"}})`.
7. Run rebase, then go to the next configured main-loop step.

## --gc handler (R39)

If `--gc` (with optional `--ttl-days <N>`) was passed, call the `ship_prepare` tool with the GC short-circuit and stop — no pipeline composition:

```
ship_prepare({gc: true[, ttlDays: N]})
```

This is a distinct GC path from `ship_state({action: "gc"})` (used elsewhere for state-file-only garbage collection): `ship_prepare`'s GC branch additionally sweeps stale Explore-mode tempdirs (`exploreTempdirs` in the report), which the `ship_state` GC action does not. Do not substitute one for the other.

Read the tool's output. `action` will be `"gc"`; `report` contains:

```json
{
  "ttlDays": 7,
  "ship": {"deleted": [...], "kept": [...]},
  "execute": {"deleted": [...], "kept": [...]},
  "plan": {"deleted": [...], "kept": [...]},
  "commit": {"deleted": [...], "kept": [...]},
  "exploreTempdirs": {"deleted": [...], "kept": [...]}
}
```

Print each bucket's deleted and kept entries:
```
[ship]            deleted: ship-deletedbranch-20240101T000000Z.json
[ship]            kept:    ship-main-20260505T120000Z.json
[execute]         deleted: (none)
[exploreTempdirs] deleted: (none)
```

Unlike the source script, this report does not carry a per-file prune reason (e.g. "stale+branch-gone" vs "ttl-fresh") — the underlying Go GC sweep reports flat deleted/kept lists per bucket only. Do not fabricate a reason string; list files without one.

If `errors` is non-empty, display them. Then stop. Do not proceed to step 1b. The pipeline does not run.

## Dry-run mode (R15, R59)

If `--dry-run`, display the full pipeline table and stop. The steps shown below reflect `ShipBuiltInDefaults` (patch bump, threshold info, rebase on) — substitute the actual merged `flags.steps`/`flags.auto`/`flags.draft` from `ship_prepare`'s output when they differ:

```
Ship Pipeline (dry run)
────────────────────────────────────────────────────────────────
Step  Skill                 Status       Args              Pause?
────────────────────────────────────────────────────────────────
1     execute          will run     (none)             no
2     commit           will run     --auto            no
3     review           will run     (none)             no
4     received-review  conditional  (if findings)     YES
5     commit (fixes)   conditional  --auto            no
6     pr               will run     --draft            no
────────────────────────────────────────────────────────────────
Review threshold: every finding (info and above) triggers fix loop
Interactive pauses: received-review (if triggered)
```

After the table, print one line: `Run card: not shown in a dry run.`

Do not proceed to pipeline execution after printing this table.
