// Package setupmeta is the Go port of scripts/lib/setup-sections.js
// (sdlc-utilities plugin). It provides the canonical SETUP_SECTIONS
// descriptor list consumed by the setup skill and the setup_prepare tool.
//
// The section IDs are frozen — skills reference them verbatim and they must
// match the source in both content and order.
package setupmeta

import (
	"strings"

	"github.com/rnagrodzki/sdlc-plugin/internal/commstyle"
	"github.com/rnagrodzki/sdlc-plugin/internal/dimensions"
	"github.com/rnagrodzki/sdlc-plugin/internal/shipmeta"
)

// Field describes one configuration field within a setup section.
// It mirrors the shape { name, label, type, options, default, description }
// from the Node.js source's field arrays (VERSION_FIELDS, JIRA_FIELDS, etc.).
//
// Validate functions and runtime-computed defaults (detectBaseBranchSafe,
// parseRemoteOwner) are deliberately omitted: validation is enforced at
// prepare time by the consuming tool, not by the descriptor.
type Field struct {
	Name        string   // config key name
	Label       string   // short human-readable label
	Type        string   // "string" | "enum" | "boolean" | "number" | "multi-select" | "multi-enum" | "flag-set" | "list"
	Options     []string // valid values for enum/multi-select/multi-enum/flag-set/boolean; nil when unconstrained
	Default     any      // default value (string, bool, int, []string, or nil)
	Description string   // one-or-two-sentence description naming the consuming skill

	// Details is the longer explanation setup_prepare returns when asked
	// (the "explain" input) and the setup skill shows on request. Unlike
	// Description, it is never truncated for use as inline helper text.
	Details string

	// Examples holds 1 to 3 sample values, each shaped
	// "<TOML value> — <meaning>". For enum and multi-enum fields, every
	// quoted value named in an example must be one of Options.
	Examples []string

	// Min and Max constrain numeric fields. nil means unconstrained on that end.
	// Mirrors min/max from the Node.js source field descriptors.
	Min *int
	Max *int

	// WhenStepInActiveSteps, when non-empty, indicates this field is
	// conditionally displayed only when the named step is in the active
	// steps list. Mirrors `when: { stepInActiveSteps: '...' }` from the
	// Node.js source.
	WhenStepInActiveSteps string
}

// Section describes one setup configuration section.
// Order and IDs match the source SETUP_SECTIONS array exactly.
type Section struct {
	ID              string   // canonical section id (used by --only flag)
	Label           string   // short human-readable name (menu row)
	Purpose         string   // one-paragraph runtime explanation
	ConfigFile      string   // ".sdlc-v2/config.toml" | ".sdlc-v2/local.toml" | "<delegated>" | path
	ConfigPath      string   // dot-path within ConfigFile, or "" for delegated/content sections
	ConsumedBy      []string // skill ids that read this section at runtime
	FilesModified   []string // workspace artifacts created or touched
	Optional        bool     // true → safe to leave unset
	DelegatedTo     string   // sub-skill id (for content/conditional sections) or ""
	ConfirmDetected bool     // true → ask "use detected? / customize / skip"
	Fields          []Field  // configuration fields; empty for delegated sections

	// DefaultTarget is the save-target setup_write_sections defaults to for
	// a local.toml row when the user has not yet chosen one explicitly:
	// "user" (~/.sdlc/local.toml, shared across every project on the
	// machine) or "project" (.sdlc-v2/local.toml, this project only). Empty
	// for every config.toml row and every delegated row, which have no
	// save-target choice.
	DefaultTarget string // "user" | "project" | "" (non-local rows)
}

// --- Field arrays ---
// Mirrors VERSION_FIELDS, JIRA_FIELDS, REVIEW_FIELDS, RECEIVED_REVIEW_FIELDS,
// SHIP_FIELDS from the Node.js source. Ship fields are a package-level slice
// so the ship section references the same data (Go equivalent of the JS
// identity check `_shipEntry.fields === SHIP_FIELDS`).

var versionFields = []Field{
	{
		Name:        "tag.enabled",
		Label:       "Enable tag release path",
		Type:        "boolean",
		Options:     []string{"yes", "no"},
		Default:     true,
		Description: "Enables the tag release path: creates a git tag (and GitHub Release) on every version bump. Independently toggleable from versionFile and changelog — tag creation is never blocked by file-write failures on the other two paths. To turn releases off, set both tag.enabled and versionFile.enabled to false and do not set changelog.enabled to true.",
		Details:     "The tag path runs independently of versionFile and changelog. Turn it off when the project does not release with git tags. When versionFile.enabled is also false and changelog.enabled is not true, releases are off: the config is valid, no release runs, and the release intent defaults to \"off\". Both keys must be written as false. With changelog.enabled true, the same config is an error.",
		Examples:    []string{"true — creates a git tag (and GitHub Release) on every version bump", "false — skips tag creation; versionFile can still run. With versionFile.enabled also false and changelog.enabled not true, releases are off"},
	},
	{
		Name:        "tag.prefix",
		Label:       "Git tag prefix",
		Type:        "string",
		Options:     nil,
		Default:     "v",
		Description: "Prefix prepended to the version when the tag path creates a release tag (e.g., prefix `v` produces `v1.2.3`). Empty string is allowed for projects that tag with bare semver. Detected from existing tags when possible. Ignored when tag.enabled is false.",
		Details:     "setup detects this value from existing tags when possible. An empty prefix matches a project that tags with bare semver.",
		Examples:    []string{"\"v\" — produces tags like v1.2.3", "\"\" — produces tags like 1.2.3"},
	},
	{
		Name:        "versionFile.enabled",
		Label:       "Enable version-file release path",
		Type:        "boolean",
		Options:     []string{"yes", "no"},
		Default:     true,
		Description: "Enables the version-file release path: writes the bumped version into a tracked file on every bump. Independently toggleable from tag and changelog. To turn releases off, set both tag.enabled and versionFile.enabled to false and do not set changelog.enabled to true.",
		Details:     "The version-file path writes the bumped version into a tracked file on every bump. Turn it off when the project version lives only in git tags. When tag.enabled is also false and changelog.enabled is not true, releases are off: the config is valid, no release runs, and the release intent defaults to \"off\". Both keys must be written as false. With changelog.enabled true, the same config is an error.",
		Examples:    []string{"true — writes the bumped version to versionFile.path on every bump", "false — skips the version-file write; tag can still run. With tag.enabled also false and changelog.enabled not true, releases are off"},
	},
	{
		Name:        "versionFile.path",
		Label:       "Version file path",
		Type:        "string",
		Options:     nil,
		Default:     "package.json",
		Description: "Path to the file that holds the canonical version string, relative to the main worktree root. setup auto-detects common paths (package.json, Cargo.toml, pyproject.toml, plugin.json) but you can override here. Ignored when versionFile.enabled is false.",
		Details:     "setup auto-detects common paths for this field. Enter a different path when the project keeps its version string somewhere else.",
		Examples:    []string{"\"package.json\" — the Node.js default", "\"Cargo.toml\" — the Rust default"},
	},
	{
		Name:        "versionFile.fileType",
		Label:       "Version file format",
		Type:        "enum",
		Options:     []string{"package.json", "cargo.toml", "pyproject.toml", "pubspec.yaml", "plugin.json", "version-file"},
		Default:     "package.json",
		Description: "Format used to parse and rewrite the version file. The default `package.json` reads the top-level `version` key; `version-file` is a plain-text file containing only the version string. Ignored when versionFile.enabled is false.",
		Details:     "This value tells the release scripts which parser to use for versionFile.path. Pick version-file when the file holds nothing but the version string.",
		Examples:    []string{"\"package.json\" — reads the top-level version key", "\"version-file\" — reads a plain-text file holding only the version string"},
	},
	{
		Name:        "versionFile.releaseCommit",
		Label:       "Tag a release commit",
		Type:        "boolean",
		Options:     []string{"yes", "no"},
		Default:     false,
		Description: "Makes the version file at each release tag name the tag version. The release adds a release commit off main when the tagged commit does not name it. Needs tag.enabled and versionFile.enabled.",
		Details:     "With yes, an RC tag, a promoted final tag and a final tag with method pr sit on a release commit off main whose version file names the tag version. A final tag with method push stays on the bump commit, which already names it. The binary built from the tag then reports that version.",
		Examples:    []string{"true — each tag tree names its own version", "false — no release commit: an RC tag sits on the merge commit"},
	},
	{
		Name:        "changelog.enabled",
		Label:       "Enable changelog release path",
		Type:        "boolean",
		Options:     []string{"yes", "no"},
		Default:     false,
		Description: "Enables the changelog release path: prepends a release entry to a changelog file on every bump. Independently toggleable from tag and versionFile.",
		Details:     "The changelog path prepends a release entry to changelog.file on every bump. Turn it on only when the project keeps a CHANGELOG.",
		Examples:    []string{"true — prepends a release entry on every bump", "false — skips the changelog write; tag or versionFile can still run"},
	},
	{
		Name:        "changelog.file",
		Label:       "CHANGELOG file path",
		Type:        "string",
		Options:     nil,
		Default:     "CHANGELOG.md",
		Description: "Path to the changelog file appended when changelog.enabled is true. Default `CHANGELOG.md` matches the conventional location at repo root. Ignored when changelog.enabled is false.",
		Details:     "This path is ignored when changelog.enabled is false. Enter a different path when the changelog does not live at the repo root.",
		Examples:    []string{"\"CHANGELOG.md\" — the conventional location at repo root", "\"docs/CHANGELOG.md\" — a changelog kept under docs/"},
	},
	{
		Name:        "method",
		Label:       "File delivery method",
		Type:        "enum",
		Options:     []string{"push", "pr", "push-with-secret"},
		Default:     "push",
		Description: "Controls how the versionFile and changelog paths deliver their writes when either is enabled. `push` (default) commits and pushes directly to main (simple, but blocked by branch protection/rulesets unless the token chain resolves to a bypass-listed identity). `pr` opens a single release PR carrying both file writes instead of pushing directly (works with branch protection without a bypass identity, though a protected release tag still needs one). `push-with-secret` is a deprecated alias for `push` — release-on-main.cjs and promote-release.cjs normalize it before running. Does not affect the tag path, which always pushes tags/releases directly. See docs/versioning.md#protected-branches-and-rulesets.",
		Details:     "This value controls how the versionFile and changelog paths deliver their writes. The tag path always pushes directly and ignores this setting.",
		Examples:    []string{"\"push\" — commits and pushes directly to main", "\"pr\" — opens a release PR instead of pushing directly"},
	},
	{
		Name:        "pushAuth.secretName",
		Label:       "CI push-auth secret name",
		Type:        "string",
		Options:     nil,
		Default:     "",
		Description: "Name of the repo secret holding the App or PAT token used in place of the default RELEASE_TOKEN fallback for release pushes. When set to a value other than RELEASE_TOKEN, scaffold_ci rewrites the secrets.RELEASE_TOKEN reference in release-on-main.yml and promote-release.yml to this name, for any method value, not only push-with-secret. See docs/versioning.md#protected-branches-and-rulesets.",
		Details:     "scaffold_ci rewrites the secrets.RELEASE_TOKEN reference in the release workflows to this name. Leave it empty to keep the default RELEASE_TOKEN secret.",
		Examples:    []string{"\"\" — keeps the default RELEASE_TOKEN secret", "\"GH_APP_TOKEN\" — uses a GitHub App token instead"},
	},
	{
		Name:        "preRelease",
		Label:       "Default pre-release label",
		Type:        "string",
		Options:     nil,
		Default:     "",
		Description: "When set (e.g., `rc`, `beta`, `alpha`), /pr and /ship default to a pre-release bump (e.g., `1.2.4-rc.1`) on every default invocation until an explicit `major|minor|patch` graduates the release. Must match `^[a-z][a-z0-9]*$`; empty string omits the field and preserves stable-release behavior.",
		Details:     "When set, /pr and /ship default to a pre-release bump until an explicit major, minor, or patch bump graduates the release. The value must match ^[a-z][a-z0-9]*$.",
		Examples:    []string{"\"\" — every default bump is a stable release", "\"rc\" — every default bump produces versions like 1.2.4-rc.1"},
	},
	{
		Name:        "preReleasePolicy",
		Label:       "Release-candidate continuation policy",
		Type:        "enum",
		Options:     []string{"always-rc", "default-rc", "continue-rc", "never"},
		Default:     "continue-rc",
		Description: "Controls whether /pr suggests a release-candidate build instead of a final release. `always-rc` always suggests one; `default-rc` suggests one by default, but an explicit CLI `--bump` overrides it to a final release; `continue-rc` (default) suggests one only when the bump target already has existing RC tags, continuing the RC train; `never` never suggests one.",
		Details:     "This value controls whether /pr suggests a release-candidate build instead of a final release. continue-rc only continues an RC train that already has tags.",
		Examples:    []string{"\"continue-rc\" — suggests an RC only when the bump target already has RC tags", "\"never\" — never suggests a release-candidate build"},
	},
}

var jiraFields = []Field{
	{
		Name:        "defaultProject",
		Label:       "Default Jira project key",
		Type:        "string",
		Options:     nil,
		Default:     "",
		Description: "Project key (2–10 uppercase letters, e.g., `PROJ`) used by /jira when no explicit project is supplied. /commit and /pr also use it when extracting ticket IDs from branch names. Empty string disables Jira integration for the project.",
		Details:     "/jira uses this project key when no explicit project is supplied. /commit and /pr use it only to extract ticket IDs from branch names.",
		Examples:    []string{"\"\" — disables Jira integration for the project", "\"PROJ\" — /jira defaults to the PROJ project"},
	},
}

var reviewFields = []Field{
	{
		Name:        "scope",
		Label:       "Default review scope",
		Type:        "enum",
		Options:     []string{"all", "committed", "staged", "working", "worktree"},
		Default:     "all",
		Description: "Which changes /review reviews; /review has no scope flag, so this key is the only way to set it. `all` (default when the key is missing) and `committed` both review the commits on the current branch vs the base branch; `staged` reviews staged changes only; `working` reviews staged + unstaged changes vs HEAD; `worktree` reviews the working tree (commits plus uncommitted changes to tracked files) vs the base branch. No scope includes untracked files.",
		Details:     "/review has no scope flag, so this key is the only way to set the default. all and committed both review the commits on the branch against the base branch.",
		Examples:    []string{"\"all\" — reviews every commit on the branch against the base branch", "\"working\" — reviews staged and unstaged changes against HEAD"},
	},
	{
		Name:        "maxParallelDimensions",
		Label:       "Max review agents at the same time",
		Type:        "number",
		Options:     nil,
		Default:     8,
		Description: "Maximum number of review agents that /review runs at the same time. Every matching dimension runs, most severe first, in waves of this size. Stored in .sdlc-v2/local.toml under review.maxParallelDimensions.",
		Details:     "A higher value ends a large review sooner and starts more agents at the same time.",
		Examples:    []string{"8 — the default, 8 agents at a time", "4 — fewer agents, more waves"},
		Min:         intPtr(1),
	},
}

var receivedReviewFields = []Field{
	{
		Name:        "alwaysFixSeverities",
		Label:       "Severities to auto-apply without consent",
		Type:        "multi-enum",
		Options:     dimensions.ValidSeverities,
		Default:     []string{},
		Description: "Severities whose \"agree, will fix\" findings /received-review applies with no consent prompt in Step 10 (manual mode), with one `pre-approved` log line each. Stored in .sdlc-v2/local.toml under receivedReview.alwaysFixSeverities — per-developer, never project-wide. Default `[]` asks for consent on every finding. --auto applies every \"will fix\" finding, so the setting adds nothing under --auto. The Step 12 reply prompt does not change.",
		Details:     "In manual mode, /received-review applies an \"agree, will fix\" finding at a listed severity with no consent prompt, and logs one `pre-approved` line for it. Other findings still ask. This value is per-developer, stored in local.toml, never project-wide.",
		Examples:    []string{"[] — every finding asks for consent before it applies", "[\"critical\", \"high\"] — medium, low and info findings still ask for consent"},
	},
}

// intPtr returns a pointer to v. Used for Field.Min / Field.Max.
func intPtr(v int) *int { return &v }

// CanonicalSteps is the ship step list in the fixed pipeline order.
var CanonicalSteps = shipmeta.CanonicalSteps

// ShipFields mirrors SHIP_FIELDS from scripts/lib/ship-fields.js.
// The ship section references this slice directly (Go equivalent of the JS
// identity invariant `_shipEntry.fields === SHIP_FIELDS`).
var ShipFields = []Field{
	{
		Name:        "steps",
		Label:       "Pipeline steps to run",
		Type:        "flag-set",
		Options:     append([]string{}, CanonicalSteps...),
		Default:     append([]string{}, CanonicalSteps...),
		Description: "Steps that /ship runs. The plugin fixes the order: " + strings.Join(CanonicalSteps, ", ") + ". received-review and commit-fixes run when review findings need fixes and are not set here. harden changes review findings into guardrail and dimension edits after archive-openspec. verify-openspec, verify-pipeline and await-remote-review are opt-in.",
		Details:     "Select the steps that /ship runs. The plugin stores the choice as a [ship.steps] table of true/false and fixes the order. received-review and commit-fixes run conditionally and are not set here.",
		Examples:    []string{"execute, commit, review, pr — the minimal pipeline", "add harden and verify-pipeline — hardening and CI checks"},
	},
	{
		Name:        "quick",
		Label:       "Optional --quick profile steps",
		Type:        "flag-set",
		Options:     append([]string{}, CanonicalSteps...),
		Default:     nil,
		Description: "Steps that /ship --quick runs. Same names and order as steps. A step not selected is off. If you leave it unset, --quick has no steps for this project.",
		Details:     "Select the steps that /ship --quick runs. The plugin stores the choice as a [ship.quick] table of true/false. A step not selected is off.",
		Examples:    []string{"no step selected — --quick has no steps", "execute, commit, pr — --quick skips review and verification"},
	},
	{
		Name:        "bump",
		Label:       "Default version bump level",
		Type:        "enum",
		Options:     []string{"patch", "minor", "major"},
		Default:     "patch",
		Description: "Applied by /pr when no explicit bump argument is passed. The runtime value space is wider than this questionnaire presents: ship.bump in .sdlc-v2/local.toml may also be a pre-release label matching `^[a-z][a-z0-9]*$` (e.g., `rc`, `beta`); enter such values via `ship-init.js --bump <label>` or by editing the config file. Schema (schemas/sdlc-local.schema.json) validates the union pattern.",
		Details:     "/pr applies this bump level when no explicit bump argument is passed. A pre-release label such as rc or beta is also valid but not offered here; set it with ship-init.js --bump <label> or by editing local.toml directly.",
		Examples:    []string{"\"patch\" — /pr bumps the patch version by default", "\"minor\" — /pr bumps the minor version by default"},
	},
	{
		Name:        "draft",
		Label:       "Open PRs as drafts?",
		Type:        "boolean",
		Options:     []string{"yes", "no"},
		Default:     false,
		Description: "Default value for the --draft flag on /pr",
		Details:     "This value is the default for the --draft flag on /pr. Pass --draft explicitly on the command line to override it for one run.",
		Examples:    []string{"true — /pr opens every PR as a draft by default", "false — /pr opens every PR ready for review by default"},
	},
	{
		Name:        "auto",
		Label:       "Run pipeline non-interactively?",
		Type:        "boolean",
		Options:     []string{"yes", "no"},
		Default:     false,
		Description: "Skip interactive approval prompts throughout the ship pipeline",
		Details:     "This value skips interactive approval prompts throughout the ship pipeline. Turn it on only when the project trusts the pipeline to run unattended.",
		Examples:    []string{"true — /ship runs every step without asking for approval", "false — /ship asks for approval before each gated step"},
	},
	{
		Name:        "rebase",
		Label:       "Rebase before shipping?",
		Type:        "enum",
		Options:     []string{"auto", "skip", "prompt"},
		Default:     "auto",
		Description: "auto (rebase automatically), skip (never rebase), prompt (ask each time). Runtime values ship.js expects; do NOT write yes/no.",
		Details:     "Ship rebases the branch onto the base branch before it opens the PR. \"prompt\" asks each time.",
		Examples:    []string{"\"auto\" — rebase without a question", "\"prompt\" — ask before each ship"},
	},
	{
		Name:        "reviewThreshold",
		Label:       "Minimum severity that triggers the review fix loop",
		Type:        "enum",
		Options:     []string{"critical", "high", "medium", "low", "info"},
		Default:     "info",
		Description: "Review findings at or above this severity are fixed before the pipeline continues. Findings below it are not dropped — they are deferred to the backlog and listed by /sdlc:deferred. At the default \"info\" every finding, Info included, is fixed in-line; \"low\" defers Info findings.",
		Details:     "Findings at or above this severity are fixed before the pipeline continues. Findings below it are deferred to the backlog and listed by /sdlc:deferred.",
		Examples:    []string{"\"info\" — fixes every finding, Info included, before continuing", "\"high\" — defers Low and Info findings to the backlog"},
	},
	{
		Name:                  "verifyPipelineTimeout",
		Label:                 "verify-pipeline poll timeout (seconds)",
		Type:                  "number",
		Options:               nil,
		Default:               1200,
		Description:           "Maximum seconds verify-pipeline polls before giving up. (R57)",
		Details:               "verify-pipeline polls the CI run for at most this many seconds before it gives up. Raise it for a CI pipeline slower than 20 minutes.",
		Examples:              []string{"1200 — gives up after 20 minutes", "2400 — gives up after 40 minutes"},
		Min:                   intPtr(30),
		WhenStepInActiveSteps: "verify-pipeline",
	},
	{
		Name:                  "verifyPipelineInterval",
		Label:                 "verify-pipeline poll interval (seconds)",
		Type:                  "number",
		Options:               nil,
		Default:               60,
		Description:           "Seconds between verify-pipeline poll attempts. (R57)",
		Details:               "verify-pipeline waits this many seconds between poll attempts. A lower value finds a result sooner but calls the CI API more often.",
		Examples:              []string{"60 — polls once a minute", "30 — polls every 30 seconds"},
		Min:                   intPtr(10),
		WhenStepInActiveSteps: "verify-pipeline",
	},
	{
		Name:                  "verifyPipelineMaxIterations",
		Label:                 "verify-pipeline max analyze-fix iterations",
		Type:                  "number",
		Options:               nil,
		Default:               3,
		Description:           "Maximum analyze-fix-recheck iterations. (R47, R57)",
		Details:               "verify-pipeline retries its analyze-fix-recheck loop at most this many times before it stops and reports the failure. A higher value gives hard failures more attempts to resolve.",
		Examples:              []string{"3 — stops after 3 analyze-fix-recheck attempts", "5 — allows 2 more attempts for flaky failures"},
		Min:                   intPtr(1),
		Max:                   intPtr(10),
		WhenStepInActiveSteps: "verify-pipeline",
	},
	{
		Name:                  "awaitRemoteReviewTimeout",
		Label:                 "await-remote-review poll timeout (seconds)",
		Type:                  "number",
		Options:               nil,
		Default:               600,
		Description:           "Maximum seconds await-remote-review polls. (R57)",
		Details:               "await-remote-review polls for a qualifying review for at most this many seconds. Raise it for a team whose reviewers respond slowly.",
		Examples:              []string{"600 — gives up after 10 minutes", "1800 — gives up after 30 minutes"},
		Min:                   intPtr(30),
		WhenStepInActiveSteps: "await-remote-review",
	},
	{
		Name:                  "awaitRemoteReviewInterval",
		Label:                 "await-remote-review poll interval (seconds)",
		Type:                  "number",
		Options:               nil,
		Default:               60,
		Description:           "Seconds between await-remote-review poll attempts. (R57)",
		Details:               "await-remote-review waits this many seconds between poll attempts. A lower value finds a qualifying review sooner but calls the GitHub API more often.",
		Examples:              []string{"60 — polls once a minute", "30 — polls every 30 seconds"},
		Min:                   intPtr(10),
		WhenStepInActiveSteps: "await-remote-review",
	},
	{
		Name:                  "awaitRemoteReviewers",
		Label:                 "Reviewer logins satisfying await-remote-review",
		Type:                  "list",
		Options:               nil,
		Default:               []string{"copilot"},
		Description:           "Logins (case-insensitive) whose reviews satisfy the gate. (R56, R57)",
		Details:               "A review from one of these logins satisfies the await-remote-review gate. The match ignores letter case.",
		Examples:              []string{"[\"copilot\"] — only a Copilot review satisfies the gate", "[\"copilot\", \"github-actions\"] — either reviewer satisfies the gate"},
		WhenStepInActiveSteps: "await-remote-review",
	},
	{
		Name:                  "executeWaveTimeout",
		Label:                 "execute wave deadline (seconds)",
		Type:                  "number",
		Options:               nil,
		Default:               1800,
		Description:           "Maximum seconds a single wave may run before stalled tasks are terminated. (R57, R-WAVE-DEADLINE)",
		Details:               "A wave that runs longer than this many seconds has its stalled tasks terminated. Raise it for waves whose tasks normally run long.",
		Examples:              []string{"1800 — terminates a stalled wave after 30 minutes", "3600 — terminates a stalled wave after 60 minutes, the maximum"},
		Min:                   intPtr(60),
		Max:                   intPtr(3600), // shipmeta.MaxWaveTimeoutSeconds; kept in sync by test.
		WhenStepInActiveSteps: "execute",
	},
	{
		Name:                  "executeWaveInterval",
		Label:                 "execute wave liveness poll interval (seconds)",
		Type:                  "number",
		Options:               nil,
		Default:               60,
		Description:           "Seconds between wave liveness poll attempts. (R57, R-WAVE-LIVENESS)",
		Details:               "execute polls each running task for a liveness heartbeat every this many seconds. A lower value detects a stalled task sooner but checks more often.",
		Examples:              []string{"60 — polls once a minute", "30 — polls every 30 seconds"},
		Min:                   intPtr(10),
		WhenStepInActiveSteps: "execute",
	},
}

// styleFields holds the 5 keys shared by every sdlc skill (audience,
// writingStandard, tone, language, technicalTerms), stored under [style]
// in .sdlc-v2/local.toml.
// Backs the "communication-style" Section below.
var styleFields = []Field{
	{
		Name:        "audience",
		Label:       "Reader level",
		Type:        "enum",
		Options:     commstyle.Audiences,
		Default:     commstyle.DefaultAudience,
		Description: "Who reads skill explanations and plan narrative sections. technical: mechanism in prose. functional (default): behavior, function, impact; code only in visuals. executive: impact, cost, risk. general: everyday words. beginner: one idea and one example per concept.",
		Details:     "This value controls how skill explanations and plan narrative sections describe the work. functional, the default, states behavior and impact in prose and keeps code in visuals only.",
		Examples:    []string{"\"functional\" — states behavior and impact; code stays in visuals", "\"technical\" — explains the mechanism in prose, code included"},
	},
	{
		Name:        "writingStandard",
		Label:       "Writing standard",
		Type:        "enum",
		Options:     commstyle.WritingStandards,
		Default:     commstyle.DefaultWritingStandard,
		Description: "Sentence rules for narrative and chat text. ste: ASD-STE100. plain-language: US federal plain language. developer-docs: Google developer style. smart-brevity: lede plus why it matters.",
		Details:     "This value picks the sentence rules applied to narrative and chat text. ste enforces ASD-STE100: short sentences, one idea per sentence.",
		Examples:    []string{"\"plain-language\" — follows the US federal plain language guidelines", "\"ste\" — enforces ASD-STE100 short-sentence rules"},
	},
	{
		Name:        "tone",
		Label:       "Tone",
		Type:        "enum",
		Options:     commstyle.Tones,
		Default:     commstyle.DefaultTone,
		Description: "direct: honest, no praise, no hedging, banned filler phrases. neutral: no banned-phrase check.",
		Details:     "direct drops praise and hedging and checks text against a list of banned filler phrases. neutral skips that banned-phrase check.",
		Examples:    []string{"\"direct\" — no praise, no hedging, filler phrases flagged", "\"neutral\" — no banned-phrase check"},
	},
	{
		Name:        "language",
		Label:       "Language",
		Type:        "string",
		Options:     nil,
		Default:     commstyle.DefaultLanguage,
		Description: "Language of skill explanations and plan text. Sentence-length limits apply only to English.",
		Details:     "This value sets the language of skill explanations and plan text. Sentence-length limits from writingStandard apply only when the language is English.",
		Examples:    []string{"\"English\" — sentence-length limits apply", "\"Polish\" — sentence-length limits do not apply"},
	},
	{
		Name:        "technicalTerms",
		Label:       "Technical terms",
		Type:        "list",
		Options:     nil,
		Default:     nil,
		Description: "Code and product names that the strict STE checks must accept (e.g. logging, routing). One term per line. Words in backticks are always accepted.",
		Details:     "The strict STE checks normally reject words outside a short common-word list. Each line added here is accepted too; a word in backticks is always accepted regardless of this list.",
		Examples:    []string{"[] — only the built-in common-word list is accepted", "[\"routing\", \"logging\"] — both words pass the strict STE check"},
	},
}

// planStyleFields holds the 3 keys only the plan skill reads (visualDensity,
// narrativeRules, instructions), stored under [planStyle] in .sdlc-v2/local.toml.
var planStyleFields = []Field{
	{
		Name:        "visualDensity",
		Label:       "Plan visual density",
		Type:        "enum",
		Options:     commstyle.VisualDensities,
		Default:     commstyle.DefaultVisualDensity,
		Description: "Share of tables, lists, diagrams, and code versus prose. high: prose share at most 0.30. balanced: 0.50. low: 0.75.",
		Details:     "This value sets the minimum share of tables, lists, diagrams, and code in a plan, versus prose. high keeps prose to at most 30% of the plan.",
		Examples:    []string{"\"balanced\" — prose stays at or below 50% of the plan", "\"high\" — prose stays at or below 30% of the plan"},
	},
	{
		Name:        "narrativeRules",
		Label:       "Custom narrative rules",
		Type:        "list",
		Options:     nil,
		Default:     nil,
		Description: "Extra writing rules added to the end of the writing guide (<extra_rules>). One rule per line — rules may contain commas, so this field splits on newline, not comma.",
		Details:     "Each line here is added to the end of the writing guide /plan sends to itself and to every subagent. A rule may contain commas; only a newline starts a new rule.",
		Examples:    []string{"[] — no extra narrative rules", "[\"Cite file:line for every claim about existing code\"] — adds one extra rule"},
	},
	{
		Name:        "instructions",
		Label:       "Custom plan instructions",
		Type:        "list",
		Options:     nil,
		Default:     nil,
		Description: "Process instructions /plan shows at start and forwards to every step and subagent (e.g., cite file:line for every claim about existing code). One instruction per line — instructions may contain commas, so this field splits on newline, not comma.",
		Details:     "Each line here is a process instruction /plan shows at the start of a run and forwards to every step and subagent. An instruction may contain commas; only a newline starts a new instruction.",
		Examples:    []string{"[] — no extra process instructions", "[\"Cite file:line for every claim about existing code\"] — adds one extra instruction"},
	},
}

var planTasksFields = []Field{
	{
		Name:        "contractShape",
		Label:       "Task contract shape",
		Type:        "enum",
		Options:     []string{"full", "minimal", "none"},
		Default:     "full",
		Description: "Check that /plan runs on the Contract block of each task that changes a file: `full` (the block has the keys shape, names, mirror, decisions, sync), `minimal` (the block is present), `none` (no check).",
		Details:     "This value sets the check that /plan runs on the Contract block of each task that changes a file. full requires the keys shape, names, mirror, decisions, and sync. minimal requires only the block. none runs no check. An absent value works as full.",
		Examples:    []string{"\"full\" — requires a Contract block with the keys shape, names, mirror, decisions, and sync", "\"minimal\" — requires only that the Contract block is present"},
	},
	{
		Name:        "requiredFields",
		Label:       "Additional required task fields",
		Type:        "list",
		Options:     nil,
		Default:     nil,
		Description: "Extra fields required on every plan task, beyond the five core fields /plan always guarantees (Complexity, Risk, Files, Verify, Depends on). Comma-separated; duplicates of the five core fields are dropped automatically.",
		Details:     "Each entry here adds one more required field to every plan task, beyond the five fields /plan always guarantees. A duplicate of one of the five core fields is dropped automatically.",
		Examples:    []string{"[] — only the five core fields are required", "[\"Rollback\"] — every task must also state a rollback plan"},
	},
}

// githubFields holds the one flat field on the 'github' section. In the
// Node.js source this field has a runtime-computed default
// (parseRemoteOwner). Here the default is zero-valued; the consuming tool
// (Task 26: setup_prepare) computes it at prepare time.
var githubFields = []Field{
	{
		Name:        "expectedAccount",
		Label:       "Expected gh account",
		Type:        "string",
		Options:     nil,
		Default:     "",
		Description: "GitHub login expected to be active when /pr creates a PR. /pr halts hard if the active gh account differs from this value, preventing wrong-account PRs in multi-account setups. Default is the origin remote owner; leave blank to skip the active-account check (fall through to email-mapping or origin-owner cascade).",
		Details:     "/pr halts hard when the active gh account differs from this value, which stops a PR from opening under the wrong account. Leave it blank to skip that check.",
		Examples:    []string{"\"\" — skips the active-account check", "\"octocat\" — /pr halts unless gh is logged in as octocat"},
	},
}

// prReleaseFields holds the one flat field on the 'pr-release' section. The
// section shares the [pr] table with the delegated 'pr' section, so every
// write must keep the other [pr] keys. Options and Default restate
// config.ReleaseIntentModes and config.ReleaseIntentAsk: this package cannot
// import config (config's tests import setupmeta), so
// TestPRReleaseFieldMatchesConfig in internal/config pins the two together.
var prReleaseFields = []Field{
	{
		Name:        "releaseIntent",
		Label:       "Release intent",
		Type:        "enum",
		Options:     []string{"ask", "off"},
		Default:     "ask",
		Description: "Whether /pr and /ship decide a release level for each PR. Set \"off\" when no release pipeline reads release:<level> labels. With the key absent, the value is \"off\" when releases are off (tag.enabled and versionFile.enabled are both false, and changelog.enabled is not true), else \"ask\".",
		Details:     "With the key absent, the default is \"off\" when releases are off and \"ask\" when they are on. A written value always wins. \"ask\": /pr asks for a release level (or an acknowledged skip) and adds a release:<level> label; /ship confirms its bump. \"off\": /pr asks no release question and adds no release label, /pr --auto does not stop, and /ship skips its release-level confirmation.",
		Examples:    []string{"\"ask\" — /pr asks for a release level for each PR; the default when releases are on", "\"off\" — PRs get no release label; the default when releases are off, and for repos that deploy from a branch"},
	},
}

// automationFields mirrors the questionnaire-facing subset of the
// automationSection JSON-schema def (schemas/sdlc-local.schema.json) and
// internal/config.AutomationSection. Field.Type has no dedicated float
// variant (Min/Max are *int), so the two drift rate fields are typed
// "string" with string-literal defaults, matching how DriftConfig's
// MaxErrorRate/MaxWarningRate (float64, range 0-1) are questionnaire-input
// as decimal text rather than a numeric spinner. setup_write_sections and
// the dashboard save store that decimal text as a number from 0 to 1
// (setupRateFields in internal/tools), because config reads only a number.
var automationFields = []Field{
	{
		Name:        "mode",
		Label:       "Automation mode",
		Type:        "enum",
		Options:     []string{"supervised", "unattended"},
		Default:     "supervised",
		Description: "Default automation mode for pipeline steps not listed in automation.steps{}. \"supervised\" requires confirmation before each step; \"unattended\" runs automatically.",
		Details:     "This value is the default automation mode for pipeline steps not listed in automation.steps{}. unattended runs those steps without asking for confirmation.",
		Examples:    []string{"\"supervised\" — asks for confirmation before each step", "\"unattended\" — runs every step without asking"},
	},
	{
		Name:        "report.enabled",
		Label:       "Emit execution report",
		Type:        "boolean",
		Options:     []string{"yes", "no"},
		Default:     true,
		Description: "Whether to emit an execution report at the end of an /execute or /ship run (KD-11).",
		Details:     "This value turns the end-of-run execution report on or off for /execute and /ship. Turn it off for a project that does not read the report.",
		Examples:    []string{"true — writes an execution report at the end of the run", "false — skips the execution report"},
	},
	{
		Name:        "report.format",
		Label:       "Execution report format",
		Type:        "enum",
		Options:     []string{"md", "json"},
		Default:     "md",
		Description: "Output format for the execution report when report.enabled is true.",
		Details:     "This value sets the output format of the execution report, only when report.enabled is true. json suits a report a script parses; md suits one a person reads.",
		Examples:    []string{"\"md\" — writes the report as Markdown", "\"json\" — writes the report as JSON"},
	},
	{
		Name:        "drift.maxErrorRate",
		Label:       "Max error rate before halting",
		Type:        "string",
		Default:     "0.15",
		Description: "Fraction (0-1) of total tasks that may error before an unattended run halts on plan drift. Effective threshold is max(drift.minErrorFloor, ceil(rate * totalTasks)).",
		Details:     "This value is the fraction, from 0 to 1, of total tasks that may error before an unattended run halts on plan drift. The effective threshold is the larger of this rate and drift.minErrorFloor.",
		Examples:    []string{"\"0.15\" — halts once more than 15% of tasks error", "\"0.30\" — halts once more than 30% of tasks error"},
	},
	{
		Name:        "drift.maxWarningRate",
		Label:       "Max warning rate before halting",
		Type:        "string",
		Default:     "0.40",
		Description: "Fraction (0-1) of total tasks that may warn before an unattended run halts on plan drift. Effective threshold is max(drift.minErrorFloor, ceil(rate * totalTasks)).",
		Details:     "This value is the fraction, from 0 to 1, of total tasks that may warn before an unattended run halts on plan drift. The effective threshold is the larger of this rate and drift.minErrorFloor.",
		Examples:    []string{"\"0.40\" — halts once more than 40% of tasks warn", "\"0.60\" — halts once more than 60% of tasks warn"},
	},
	{
		Name:        "drift.minErrorFloor",
		Label:       "Minimum error floor",
		Type:        "number",
		Default:     2,
		Min:         intPtr(0),
		Description: "Minimum absolute error count tolerated regardless of drift.maxErrorRate, so small plans aren't held to an unreachable fractional threshold.",
		Details:     "This value is the minimum absolute error count tolerated regardless of drift.maxErrorRate. It stops a small plan from being held to an unreachable fractional threshold.",
		Examples:    []string{"2 — halts after 2 errors even on a tiny plan", "5 — tolerates up to 5 errors on a tiny plan"},
	},
	{
		Name:        "push.featureBranchAutoApprove",
		Label:       "Auto-approve feature-branch pushes",
		Type:        "boolean",
		Options:     []string{"yes", "no"},
		Default:     true,
		Description: "Auto-approve pushes to feature branches during /ship without a confirmation prompt. Forced true at runtime when automation.mode is \"unattended\"; default-branch pushes are always hard-gated regardless of this setting.",
		Details:     "This value auto-approves pushes to feature branches during /ship without a confirmation prompt. automation.mode \"unattended\" forces this to true at runtime; a default-branch push is always gated regardless of this setting.",
		Examples:    []string{"true — pushes to feature branches without asking", "false — asks for confirmation before every feature-branch push"},
	},
}

// The ids of the two guardrail sections. The dashboard Setup tab edits the
// guardrails of these sections.
const (
	PlanGuardrailsID      = "plan-guardrails"
	ExecutionGuardrailsID = "execution-guardrails"
)

// Sections returns the ordered list of setup section descriptors.
// The order and IDs are frozen and must match the Node.js source
// (scripts/lib/setup-sections.js SETUP_SECTIONS) exactly.
func Sections() []Section {
	return []Section{
		{
			ID:              "version",
			Label:           "version",
			Purpose:         "Tells /pr and /ship where the canonical version string lives (a file, or only git tags) and how releases are tagged. Without this section, version bumps and release tagging fall back to defaults that may not match your project layout.",
			ConfigFile:      ".sdlc-v2/config.toml",
			ConfigPath:      "version",
			ConsumedBy:      []string{"pr", "ship"},
			FilesModified:   []string{".sdlc-v2/config.toml"},
			Optional:        false,
			DelegatedTo:     "",
			ConfirmDetected: true,
			Fields:          versionFields,
		},
		{
			ID:              "ship",
			Label:           "ship",
			Purpose:         "Developer-local pipeline preferences for /ship: which steps run by default, default version bump, draft-PR mode, auto-approve, workspace isolation, rebase policy, and review-failure threshold. Stored in .sdlc-v2/local.toml (gitignored) so each developer can tune the pipeline without affecting teammates.",
			ConfigFile:      ".sdlc-v2/local.toml",
			ConfigPath:      "ship",
			ConsumedBy:      []string{"ship"},
			FilesModified:   []string{".sdlc-v2/local.toml"},
			Optional:        false,
			DelegatedTo:     "",
			ConfirmDetected: false,
			Fields:          ShipFields,
			DefaultTarget:   "project",
		},
		{
			ID:              "jira",
			Label:           "jira",
			Purpose:         "Default Jira project key used by /jira, /commit, and /pr when extracting or assigning ticket IDs. Without it, Jira-aware skills require an explicit project on every invocation; with it, branch names like `feat/PROJ-123-foo` resolve automatically.",
			ConfigFile:      ".sdlc-v2/config.toml",
			ConfigPath:      "jira",
			ConsumedBy:      []string{"jira", "commit", "pr"},
			FilesModified:   []string{".sdlc-v2/config.toml"},
			Optional:        true,
			DelegatedTo:     "",
			ConfirmDetected: false,
			Fields:          jiraFields,
		},
		{
			ID:              "review",
			Label:           "review",
			Purpose:         "Default scope for /review (all/committed/staged/working/worktree) and the number of review agents that run at the same time. Each developer typically prefers a different default — committed for PR-style review, working for in-progress feedback. Stored in .sdlc-v2/local.toml.",
			ConfigFile:      ".sdlc-v2/local.toml",
			ConfigPath:      "review",
			ConsumedBy:      []string{"review"},
			FilesModified:   []string{".sdlc-v2/local.toml"},
			Optional:        true,
			DelegatedTo:     "",
			ConfirmDetected: false,
			Fields:          reviewFields,
			DefaultTarget:   "user",
		},
		{
			ID:              "received-review",
			Label:           "received-review",
			Purpose:         "Per-user severity allowlist for /received-review auto-apply. In manual mode, Step 10 applies the \"agree, will fix\" findings whose severity is in the list with no consent prompt, and logs one `pre-approved (<severity> in alwaysFixSeverities): ...` line for each. Stored in .sdlc-v2/local.toml under receivedReview.alwaysFixSeverities — never in project config. Default `[]` asks for consent on every finding.",
			ConfigFile:      ".sdlc-v2/local.toml",
			ConfigPath:      "receivedReview",
			ConsumedBy:      []string{"received-review"},
			FilesModified:   []string{".sdlc-v2/local.toml"},
			Optional:        true,
			DelegatedTo:     "",
			ConfirmDetected: false,
			Fields:          receivedReviewFields,
			DefaultTarget:   "user",
		},
		{
			ID:              "commit",
			Label:           "commit",
			Purpose:         "Commit message validation rules used by /commit: subject regex, allowed Conventional-Commits types/scopes, types that require a body, required trailer headers. The skill enforces these patterns when generating and validating commit messages.",
			ConfigFile:      ".sdlc-v2/config.toml",
			ConfigPath:      "commit",
			ConsumedBy:      []string{"commit"},
			FilesModified:   []string{".sdlc-v2/config.toml"},
			Optional:        true,
			DelegatedTo:     "inline-commit-builder",
			ConfirmDetected: false,
			Fields:          nil,
		},
		{
			ID:              "pr",
			Label:           "pr",
			Purpose:         "PR title validation rules used by /pr: title regex, allowed Conventional-Commits types/scopes, required trailers. Mirrors commit patterns; can copy the commit config or use a different style.",
			ConfigFile:      ".sdlc-v2/config.toml",
			ConfigPath:      "pr",
			ConsumedBy:      []string{"pr"},
			FilesModified:   []string{".sdlc-v2/config.toml"},
			Optional:        true,
			DelegatedTo:     "inline-pr-builder",
			ConfirmDetected: false,
			Fields:          nil,
		},
		{
			ID:              "pr-release",
			Label:           "pr-release",
			Purpose:         "Release intent of /pr and /ship at .sdlc-v2/config.toml#pr.releaseIntent: \"ask\" decides a release level for each PR; \"off\" is for a repo with no release pipeline: no release question, no release label. With the key absent, the default is \"off\" when releases are off (both version switches false), else \"ask\". Shares the [pr] table with the pr section: every write keeps the other [pr] keys.",
			ConfigFile:      ".sdlc-v2/config.toml",
			ConfigPath:      "pr",
			ConsumedBy:      []string{"pr", "ship"},
			FilesModified:   []string{".sdlc-v2/config.toml"},
			Optional:        true,
			DelegatedTo:     "",
			ConfirmDetected: false,
			Fields:          prReleaseFields,
		},
		{
			ID:              "github",
			Label:           "github",
			Purpose:         "Personal GitHub login that /pr expects to be active (active-account preflight). Stored in the gitignored local.toml because each developer has their own.",
			ConfigFile:      ".sdlc-v2/local.toml",
			ConfigPath:      "github",
			ConsumedBy:      []string{"pr"},
			FilesModified:   []string{".sdlc-v2/local.toml"},
			Optional:        true,
			DelegatedTo:     "",
			ConfirmDetected: false,
			Fields:          githubFields,
			DefaultTarget:   "user",
		},
		{
			ID:              "pr-labels",
			Label:           "pr-labels",
			Purpose:         "PR label assignment policy used by /pr. Mode \"off\" (default) adds no labels except those forced via --label. Mode \"rules\" evaluates user-defined rules — each rule maps one signal (branch prefix, commit type, changed-path glob, JIRA issue type, or diff size) to one repo label. Mode \"llm\" lets the LLM suggest labels using fuzzy matching against repo labels (legacy behavior, opt-in only).",
			ConfigFile:      ".sdlc-v2/config.toml",
			ConfigPath:      "pr.labels",
			ConsumedBy:      []string{"pr"},
			FilesModified:   []string{".sdlc-v2/config.toml"},
			Optional:        true,
			DelegatedTo:     "setup-pr-labels",
			ConfirmDetected: false,
			Fields:          nil,
		},
		{
			ID:              "review-dimensions",
			Label:           "review-dimensions",
			Purpose:         "Review dimensions installed under .sdlc-v2/review-dimensions/*.md. Each dimension is a focused check set (security, performance, type safety, etc.) that /review applies as a pass over the diff. Without dimensions installed, /review has nothing to evaluate.",
			ConfigFile:      "<delegated>",
			ConfigPath:      "",
			ConsumedBy:      []string{"review"},
			FilesModified:   []string{".sdlc-v2/review-dimensions/*.md"},
			Optional:        true,
			DelegatedTo:     "setup-dimensions",
			ConfirmDetected: false,
			Fields:          nil,
		},
		{
			ID:              "pr-template",
			Label:           "pr-template",
			Purpose:         "PR description template at .sdlc-v2/pr-template.md, used by /pr when drafting PRs. The sub-flow scans existing GitHub PR templates, recent PRs, and Jira evidence to propose a tailored template; without it, /pr uses a built-in fallback.",
			ConfigFile:      "<delegated>",
			ConfigPath:      "",
			ConsumedBy:      []string{"pr"},
			FilesModified:   []string{".sdlc-v2/pr-template.md"},
			Optional:        true,
			DelegatedTo:     "setup-pr-template",
			ConfirmDetected: false,
			Fields:          nil,
		},
		{
			ID:              "plan-template",
			Label:           "plan-template",
			Purpose:         "Project-owned plan template at .sdlc-v2/plan-template.md, used by /plan to build the plan skeleton (Required Sections, Discovery Questions, Verification Patterns) and by validate-plan-format.js PF10 to check required-section presence. Without it, /plan falls back to the shipped default template.",
			ConfigFile:      "<delegated>",
			ConfigPath:      "",
			ConsumedBy:      []string{"plan"},
			FilesModified:   []string{".sdlc-v2/plan-template.md"},
			Optional:        true,
			DelegatedTo:     "setup-plan-template",
			ConfirmDetected: false,
			Fields:          nil,
		},
		{
			ID:              "communication-style",
			Label:           "communication-style",
			Purpose:         "Personal communication style for every sdlc skill: reader level, writing standard, tone, language, technical terms. Applies to explanations, status lines, summaries, and questions. Plans also use it for narrative sections. Stored in .sdlc-v2/local.toml (gitignored).",
			ConfigFile:      ".sdlc-v2/local.toml",
			ConfigPath:      "style",
			ConsumedBy:      []string{"plan", "preplan", "execute", "ship", "review", "pr", "commit", "received-review", "harden", "error-report", "jira", "setup", "deferred", "verify-pipeline"},
			FilesModified:   []string{".sdlc-v2/local.toml"},
			Optional:        true,
			DelegatedTo:     "",
			ConfirmDetected: false,
			Fields:          styleFields,
			DefaultTarget:   "user",
		},
		{
			ID:              "plan-style",
			Label:           "plan-style",
			Purpose:         "Personal plan-only preferences for /plan: visual density and custom writing rules enforced on narrative sections (Context, Research Findings, Key Decisions, Final Shape). Reader level, writing standard, tone, language, and technical terms moved to the shared [style] section. Stored in .sdlc-v2/local.toml (gitignored) so each developer can tune plan prose without affecting teammates.",
			ConfigFile:      ".sdlc-v2/local.toml",
			ConfigPath:      "planStyle",
			ConsumedBy:      []string{"plan"},
			FilesModified:   []string{".sdlc-v2/local.toml"},
			Optional:        true,
			DelegatedTo:     "",
			ConfirmDetected: false,
			Fields:          planStyleFields,
			DefaultTarget:   "user",
		},
		{
			ID:              "plan-tasks",
			Label:           "plan-tasks",
			Purpose:         "Team contract for plan task deliverables at .sdlc-v2/config.toml#plan.tasks: which fields every task must carry beyond the five guaranteed core fields, and the overall contract shape /plan enforces. Shares the plan.guardrails top-level key — writes here and in plan-guardrails each read-preserve the other's sibling.",
			ConfigFile:      ".sdlc-v2/config.toml",
			ConfigPath:      "plan.tasks",
			ConsumedBy:      []string{"plan"},
			FilesModified:   []string{".sdlc-v2/config.toml"},
			Optional:        true,
			DelegatedTo:     "",
			ConfirmDetected: false,
			Fields:          planTasksFields,
		},
		{
			ID:              PlanGuardrailsID,
			Label:           PlanGuardrailsID,
			Purpose:         "Custom rules at .sdlc-v2/config.toml#plan.guardrails evaluated by /plan during its critique phases. Each guardrail is a natural-language constraint (e.g., \"no direct DB access from controllers\") that flags drift in plans before execution.",
			ConfigFile:      ".sdlc-v2/config.toml",
			ConfigPath:      "plan.guardrails",
			ConsumedBy:      []string{"plan", "preplan"},
			FilesModified:   []string{".sdlc-v2/config.toml"},
			Optional:        true,
			DelegatedTo:     "setup-guardrails",
			ConfirmDetected: false,
			Fields:          nil,
		},
		{
			ID:              ExecutionGuardrailsID,
			Label:           ExecutionGuardrailsID,
			Purpose:         "Runtime guardrails at .sdlc-v2/config.toml#execute.guardrails evaluated by /execute and /ship before and after each wave. Error-severity violations halt execution; warning-severity violations are reported but non-blocking.",
			ConfigFile:      ".sdlc-v2/config.toml",
			ConfigPath:      "execute.guardrails",
			ConsumedBy:      []string{"execute", "ship"},
			FilesModified:   []string{".sdlc-v2/config.toml"},
			Optional:        true,
			DelegatedTo:     "setup-execution-guardrails",
			ConfirmDetected: false,
			Fields:          nil,
		},
		{
			ID:              "openspec-block",
			Label:           "openspec-block",
			Purpose:         "Managed block injected into openspec/config.yaml that supplies sdlc plugin (sdlc-v2) workflow guidance to OpenSpec-aware skills (/plan, /execute, /ship). Idempotent: re-running at the same plugin version is a no-op; version bumps update the block in place.",
			ConfigFile:      "openspec/config.yaml",
			ConfigPath:      "<managed-block>",
			ConsumedBy:      []string{"plan", "execute", "ship"},
			FilesModified:   []string{"openspec/config.yaml"},
			Optional:        true,
			DelegatedTo:     "setup-openspec",
			ConfirmDetected: false,
			Fields:          nil,
		},
		{
			ID:              "automation",
			Label:           "automation",
			Purpose:         "Per-step pipeline automation mode (supervised/unattended), the end-of-run execution report toggle, plan-drift halting thresholds, and feature-branch push auto-approval for /execute and /ship. Stored in .sdlc-v2/local.toml (gitignored) so each developer can tune unattended-run behavior without affecting teammates.",
			ConfigFile:      ".sdlc-v2/local.toml",
			ConfigPath:      "automation",
			ConsumedBy:      []string{"execute", "ship"},
			FilesModified:   []string{".sdlc-v2/local.toml"},
			Optional:        true,
			DelegatedTo:     "",
			ConfirmDetected: false,
			Fields:          automationFields,
			DefaultTarget:   "user",
		},
	}
}

// KeysOwnedElsewhere returns the keys of the config table at configPath that
// sections other than ownerID own, in Sections() order: the field names of
// each other section with the same ConfigPath (e.g. "releaseIntent" of
// pr-release for "pr"), and the first key below configPath of each section
// whose ConfigPath is nested under it (e.g. "labels" of pr-labels for "pr").
func KeysOwnedElsewhere(ownerID, configPath string) []string {
	var keys []string
	for _, sec := range Sections() {
		if sec.ID == ownerID {
			continue
		}
		if sec.ConfigPath == configPath {
			for _, f := range sec.Fields {
				keys = append(keys, f.Name)
			}
			continue
		}
		if rest, nested := strings.CutPrefix(sec.ConfigPath, configPath+"."); nested {
			key, _, _ := strings.Cut(rest, ".")
			keys = append(keys, key)
		}
	}
	return keys
}
