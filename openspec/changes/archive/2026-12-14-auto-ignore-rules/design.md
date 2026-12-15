# Design

## Context

See proposal.md - Why. Facts that shape the approach:

- `ensureManagedBlock` (`internal/tools/setup.go`) rewrites the block at the end of the file, changes the blank lines of the user, and reads a file that it cannot open as empty. That is fine for a command that a person starts. It is not safe at each session start.
- Session start runs in each project, also in one that does not use sdlc.
- Git checks `.sdlc-v2/.gitignore` as it is on disk, so a rule works before its commit.
- Ship makes an item commit directly before a rebase, so the changed file does not stop the rebase.

## Goals / Non-Goals

**Goals:**
- No `/sdlc:setup` run after a plugin update.
- No commit of a change that the plugin did not make.
- Two plugin versions in one team do not undo the change of each other.

**Non-Goals:**
- The root `.gitignore`. The plugin does not edit the rules of the project.
- A removal of old rules. The update only adds.
- A config key to stop the update. A rule such as `items/` after the block has that effect.

## Decisions

| Decision | Reason | Rejected |
|---|---|---|
| A separate function that only adds rules | It keeps each other byte, and an older plugin version has nothing to undo | `ensureManagedBlock`: moves the block and changes blank lines |
| The update runs at each session start and in `commit_apply` | The user chose the session start. `commit_apply` covers a server that runs longer than one version | Only at the write of an item: the file is correct later than the first need |
| The item commit holds the file when `HEAD` plus the missing rules equals the file | This proves that the change is only the rules of the plugin | A commit of each change in the file: it can hold an edit of the user |
| `commit_prepare` computes the result and writes nothing | It is a read-only tool, and its route must match the one of `commit_apply` | A write in `commit_prepare` |
| A file with text and no block stays as it is | The person wrote that file | A new block: its `*` can cancel a rule of the person |

## Risks / Trade-offs

- [`git pull` and `git switch` refuse when the incoming version also changes the file] → the docs name `git restore .sdlc-v2/.gitignore`. The two versions hold the same rules.
- [A wave commit of execute stages each changed file] → the ignore file can land in a code commit. The content is the same, so nothing is lost.
- [A read-only checkout] → one line at each session start. The session continues.
