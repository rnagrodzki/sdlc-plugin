# Design

## Context

- Release tags sit on merge or bump commits. Their tree can name the previous version (v0.7.0 tree says `0.6.7`).
- The marketplace entry reads `main` HEAD, so stable users get unreleased skill files.
- The launcher caches any binary that passes the checksum. The banner shows one version.
- See `proposal.md` for the motivation.

## Goals / Non-Goals

**Goals:**

- Every release tag tree names the tag version.
- Stable, RC and dev routes each get skill files and a binary of one version.
- The launcher and the banner show a mismatch at once.

**Non-Goals:**

- No per-OS binaries in the plugin folder.
- No launcher fallback to an older cached binary.
- No rebuild of v0.7.0 or older releases.
- No route choices in the site install box.

## Architecture

Touched parts and their links:

```mermaid
flowchart LR
  subgraph CI["GitHub Actions"]
    ROM[release-on-main.cjs] --> RC[release commit + tag]
    PR[promote-release.cjs] --> RC
    RD[release-dispatch.yml + find-run-tag.cjs] --> RY[release.yml]
    RY --> GR[goreleaser]
    GR --> MB[move-channel-branches.cjs]
    CL[release-cleanup.cjs]
  end
  subgraph Plugin["plugins/sdlc"]
    LA[sdlc-launcher.sh]
    PJ[.claude-plugin/plugin.json]
  end
  subgraph Go["Go binary"]
    SS[internal/hooks/session_start.go]
    VT[verify_tag_ancestry]
    DV[validate discovery PD4]
    SW[setup_write_sections]
    CFG[internal/config]
  end
  subgraph Ext["external"]
    GIT[(git refs: stable, rc, rc-channel, tags)]
    GH[(GitHub releases)]
  end
  RC --> GIT
  MB --> GIT
  GR --> GH
  CL --> GH
  LA --> GH
  LA --> PJ
  SS --> PJ
  VT --> GIT
  SW --> CFG
```

## Main runtime flow

An RC release from merge to tester session:

```mermaid
sequenceDiagram
  participant M as Maintainer
  participant ROM as release-on-main.cjs
  participant RD as release-dispatch.yml
  participant RY as release.yml
  participant G as git / GitHub
  participant T as Tester session
  M->>ROM: merge PR with RC label
  ROM->>G: release commit on merge commit, tag vX.Y.Z-rcN
  RD->>G: find tag on head_sha or its child
  RD->>RY: dispatch vX.Y.Z-rcN
  RY->>G: goreleaser pre-release with assets
  RY->>G: move branch rc (force-with-lease)
  T->>G: plugin update from marketplace sdlc-plugin-rc
  T->>T: launcher checks binary version against plugin.json
  T->>T: banner prints both versions
```

## Persisted state

Channel branch states:

```mermaid
stateDiagram-v2
  [*] --> AtV070: bootstrap at 3c7cbe76
  AtV070 --> AtRC: RC tag publishes (rc only)
  AtRC --> AtRC: next RC publishes (rc only)
  AtRC --> AtFinal: final tag publishes (stable and rc)
  AtFinal --> AtRC: next RC publishes (rc only)
```

Config change:

```diff
 [version.versionFile]
 enabled = true
+releaseCommit = true   # default false. Needs versionFile.enabled and tag.enabled
```

Release commit message:

```text
release: v0.8.0-rc1

Sdlc-Release-Source: <40-hex merge commit sha>
```

## Decisions

| Decision | Chosen | Rejected alternatives | Reason |
|---|---|---|---|
| Stable channel | marketplace entry reads `plugins/sdlc` from branch `stable` | `main` HEAD | stable users must not get unreleased files |
| Release commit per tag | behind `releaseCommit`, default `false`, this repo `true` | always on | downstream projects keep the old behavior until they opt in |
| Release commit marker | subject `release: <tag>`, trailer `Sdlc-Release-Source`, at most 5 hops | `chore(release): <version>` subject | the subject would match the old re-run grep |
| Release commit build | git plumbing: blob, temp index, tree, commit | checkout and commit | the checkout and `main` do not move |
| Direct final release | `push`: tag on the bump commit. `pr`: tag on a release commit | release commit for both | the `push` bump commit already names the version |
| RC channel | static branch `rc-channel` with marketplace `sdlc-plugin-rc` reading branch `rc` | marketplace on `main` | the channel file must not depend on `main` |
| Branch moves | last job of `release.yml`, release App token | job in `release-on-main.yml` | a branch never names a version whose binary is absent |
| Dispatch lookup | tag on `head_sha` or its first-parent child | `main` HEAD | RC tags sit off `main` |
| Launcher check | re-sign on macOS, run `version` once, compare | check on every start | a cached binary starts with no extra cost |
| Printed version mask | print only a version that matches the shape and has 64 bytes or fewer | print raw output | a secret cannot match the shape |
| Banner | both versions, one warning line, `CLAUDE_PLUGIN_ROOT` first | binary version only | the home scan can find a stale copy |
| Cleanup | 10 stable, 5 open-series RCs, promoted RCs deleted | one pool of 10 | RCs of a promoted series have no use |

## Risks / Trade-offs

| Risk | Impact | Mitigation |
|---|---|---|
| Claude Code keeps an old cache after a force-moved branch | users stay on an old version | each move raises the version. A manual check after the merge (plan section Manual steps, step 2) records the result |
| Branch move fails after the binaries publish | channel lags one release | the job fails with a clear error. A re-run moves the branch |
| Old-style tag re-run (tree names another version) | `stable` could point at a wrong tree | the job checks the tree version and moves nothing on a mismatch |
| Launcher refuses a good binary | first session has no binary | the launcher exits 0 and never blocks the session. The next start retries |
| A writer omits `releaseCommit` | this repo silently turns the switch off | the key drop is pinned by a test. Setup sends the key |
| One task holds several helpers (Task 3) | larger review | kept together because the helpers share one test file. This departs from the `single-responsibility-tasks` warning guardrail on purpose |
