# skill-stats Specification

## Purpose

The `sdlc:stats` skill opens the Stats tab of the dashboard and offers the deferred skill when open items exist.

## Requirements

### Requirement: Stats skill frontmatter
The skill SHALL have the frontmatter `name: stats` and `model: haiku`, and SHALL take no flags.

#### Scenario: Frontmatter
- **WHEN** the plugin loads `plugins/sdlc/skills/stats/SKILL.md`
- **THEN** the frontmatter holds `name: stats`
- **AND** the frontmatter holds `model: haiku`

### Requirement: Stats skill steps
The skill SHALL open the Stats tab with one `dashboard` call and read the open item count with `ship_state` `deferred_list`. It SHALL offer the deferred skill only when the count is above 0. Step 0 SHALL announce the skill. Step 1 SHALL call `dashboard({action:"ensure", open:true, tab:"stats"})`. Step 2 SHALL call `ship_state({action:"deferred_list"})` and keep `openCount`.

```mermaid
sequenceDiagram
  participant U as user
  participant K as stats skill
  participant D as dashboard tool
  participant S as ship_state tool
  U->>K: /sdlc:stats
  K->>D: ensure, open true, tab stats
  K->>S: deferred_list
  alt openCount above 0
    K->>U: Start the deferred skill now?
    U-->>K: yes
    K->>K: Skill(sdlc:deferred, "")
  else openCount is 0
    K-->>U: No deferred items open.
  end
```

#### Scenario: Open items
- **WHEN** `deferred_list` returns `openCount` 12
- **THEN** the skill asks `Start the deferred skill now?`

#### Scenario: User answers yes
- **WHEN** the skill asks `Start the deferred skill now?`
- **AND** the user answers yes
- **THEN** the skill starts `Skill(sdlc:deferred, "")`

#### Scenario: User answers no
- **WHEN** the skill asks `Start the deferred skill now?`
- **AND** the user answers no
- **THEN** the skill ends

#### Scenario: No open item
- **WHEN** `deferred_list` returns `openCount` 0
- **THEN** the skill prints `No deferred items open.`
- **AND** the skill ends

#### Scenario: Dashboard error
- **WHEN** the `dashboard` call returns an error
- **THEN** the skill prints the address and the cause
- **AND** the skill continues with `deferred_list`

#### Scenario: Deferred list error
- **WHEN** the `deferred_list` call returns an error
- **THEN** the skill prints the error
- **AND** the skill ends

### Requirement: Stats skill is single-shot
The skill SHALL keep no run state and SHALL write no repo file and no item. The `dashboard` call MAY write outside the repo: it registers the repo in the dashboard registry (`~/.sdlc-cache/dashboard/roots/`, or under `$SDLC_CACHE_DIR`) and starts the server with its log file when no server runs. In a T3 Code thread the skill SHALL make at most one `mcp__t3-code__preview_open` call. A new run after a stop or a compaction SHALL repeat the same tool calls with no other effect.

#### Scenario: Run after a compaction
- **WHEN** a compaction stops a run before step 3
- **AND** the user runs `/sdlc:stats` again
- **THEN** the new run calls `dashboard` and `deferred_list` one time each, and `mcp__t3-code__preview_open` at most one time
- **AND** no repo file changes
- **AND** the run starts no second dashboard server
