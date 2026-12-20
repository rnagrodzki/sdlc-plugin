---
name: stats
description: "Use this skill to open the Stats tab of the local sdlc dashboard, then offer to triage the open deferred items. It takes no arguments. Triggers on: stats, open stats, sdlc stats, show stats, usage stats."
user-invocable: true
argument-hint: ""
model: haiku
---

# Stats (SDLC)

This skill opens the Stats tab of the local sdlc dashboard. Then it counts the open deferred items and offers to start `/sdlc:deferred`. It has no flags.

**Announce at start:** "I'm using stats (sdlc v{sdlc_version})." - extract the version from the `sdlc:` line in the session-start system-reminder. If no version is in context, omit the parenthetical.

**Communication style:** Follow the `sdlc communication style` block in session context for every explanation, status line, summary, and AskUserQuestion text in this skill.

---

## Step 1: Open the Stats tab

Make exactly one dashboard call: `dashboard({action:"ensure", open:true, tab:"stats"})`.

| Result | Print |
|---|---|
| Call succeeds, no `previewUrl` | `Stats: <url>` |
| Call succeeds, `previewUrl` set (T3 Code thread) | `Stats: <previewUrl>` |
| Tool error | The address and the cause, as the error states them. Then go on to Step 2 |

`<url>` is the tool's `url` field. A dashboard error never stops the skill.

## Step 2: Count the open deferred items

Call `ship_state({action:"deferred_list"})`. It returns `{issues, openCount, warnings, next}`. Keep `openCount`. This is the same call as step 1 of `/sdlc:deferred`, so both skills show one count.

If the call returns an error, print the error and end the skill.

## Step 3: Offer the triage

| `openCount` | Action |
|---|---|
| above 0 | Ask once with AskUserQuestion: `Start the deferred skill now?` with the options `Yes` and `No`. On `Yes`, start `Skill(sdlc:deferred, "")` and end. On `No`, end |
| 0 | Print `No deferred items open.` and end |

---

## Rules

- This skill is single-shot. It keeps no state, writes no file, and records nothing. A new run after a stop or a compaction repeats the dashboard call and the count call, with no other effect.
- It makes one `dashboard` call and one `ship_state` call. It starts no sub-agents.
- It takes no flags and no other argument.

Related: [`/sdlc:deferred`](../deferred/SKILL.md) triages the open items. [`/sdlc:dashboard`](../dashboard/SKILL.md) starts, reports on and stops the dashboard server.
