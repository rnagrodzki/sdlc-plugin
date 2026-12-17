---
name: schema-description-accuracy
description: Prose in JSON schema property descriptions, template comments and Go doc comments must match what the code actually needs, and every prose default must also be a structured schema "default" keyword.
triggers:
  - "plugins/sdlc/schemas/**"
  - "plugins/sdlc/templates/**"
  - "internal/config/**"
severity: high
---

Schema descriptions are part of the config contract. Users and LLMs provision tokens, pick values and trust defaults from this prose. A description that claims a narrower permission scope than the code needs, or a default that exists only in prose, leads to misconfiguration that fails later with no link back to the cause.

When a diff adds or changes a property description in `plugins/sdlc/schemas/sdlc-config.schema.json`, a comment in `plugins/sdlc/templates/*.toml`, or a doc comment on a struct in `internal/config/`, check:

- Permission-scope claims: grep the code that uses the value (for example the release payloads in `internal/tools/payloads/*.cjs` that call `gh pr create`, `gh pr merge` or `gh workflow run`) and confirm the stated scope covers every call. The schema description, the template comment and the Go doc comment must all state the same scope.
- Default claims: when prose says "default X", the property must also carry `"default": X`. Tooling that reads schema defaults never sees a prose-only default.
- Examples: an example value in prose must pass the property's own constraints (enum, pattern, type).
- Population and scope quantifiers: when prose says "every X", "all X", "any X" or "each X", grep the code's filtering or iteration logic and confirm the covered set is exactly X. Check both directions: prose broader than the code (for example "every repo" when only registered repos are covered) and prose narrower than the code.
- Sibling prose sites: the schema description, the template comment and the Go doc comment often repeat one claim. When any of them is wrong or is corrected in the diff, grep the same phrase in the other two and in `docs/` in the same pass, and report every divergence as one finding instead of one finding per site.
- Changed and conditional defaults: when a diff changes the default of a setting, adds a mode value, or makes the effective default depend on another setting or section (for example a default that holds unless the `[version]` section turns releases off), re-state every text that names the old default or that describes the setting in each mode. Sites: the schema `description` and `default` keyword of the property and of each sibling property, the template comment, the Go doc comment, the `docs/` pages and the SKILL.md steps. Grep each site for the old default word beside the setting name, and for the setting name beside each mode word. A text that still names the old default is a finding. So is a text that states a default and leaves out a condition that the code reads (the other key or section and its value), and so is a mode description that skips a condition the code checks. The `default` keyword and the `description` agree on the default, and the `description` names the condition. Report every stale site as one finding. This extends the default-claims bullet above, which checks that a prose default is also a `default` keyword, and not that it is still current or complete. Example: a release-intent default that still said `ask` after a releases-off mode was added, and prose that left out the changelog condition.

Do not wave off a stale description as "documentation only". A wrong description is worse than none.