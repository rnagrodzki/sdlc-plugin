package tools

import (
	stderrors "errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/config"
	"github.com/rnagrodzki/sdlc-plugin/internal/configmigrate"
	"github.com/rnagrodzki/sdlc-plugin/internal/dimensions"
	"github.com/rnagrodzki/sdlc-plugin/internal/execx"
	"github.com/rnagrodzki/sdlc-plugin/internal/ghx"
	"github.com/rnagrodzki/sdlc-plugin/internal/gitx"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/openspec"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/pipeline"
	"github.com/rnagrodzki/sdlc-plugin/internal/shipmeta"
	"github.com/rnagrodzki/sdlc-plugin/internal/state"
	"github.com/rnagrodzki/sdlc-plugin/internal/t3"
	"github.com/rnagrodzki/sdlc-plugin/internal/worktree"

	version "github.com/rnagrodzki/sdlc-plugin"
)

// ---------------------------------------------------------------------------
// Constants
// ---------------------------------------------------------------------------

// validQuality mirrors the accepted values for ship.js's --quality flag.
var validQuality = []string{"full", "balanced", "minimal"}

// preReleaseLabelRe mirrors PRE_RELEASE_LABEL_RE in scripts/lib/version.js.
// Used to validate a configured version.preRelease label before letting it
// override the resolved --bump value.
var preReleaseLabelRe = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

// shipStepSideEffects mirrors STEP_SIDE_EFFECTS in scripts/skill/ship.js: the
// map of pipeline step name to the side-effect kind that proves it landed.
// Covers "pr" (an open PR for the branch) and "commit" (HEAD has advanced to
// a known sha) — the universal side-effect journal (sideEffects in ship
// state) covers both kinds uniformly; see shipVerifySideEffect below. Kind
// values here must stay in sync with ship-state.schema.json's
// sideEffects.*.kind enum.
//
// A step with no entry here (e.g. "version": its release diagnostics now
// run inside the pr step's pr_prepare call, not as a standalone step) has
// no side effect to verify — shipVerifySideEffect reports it landed with
// reason "no-side-effect".
var shipStepSideEffects = map[string]string{
	"pr":     "pr",
	"commit": "sha",
}

// ---------------------------------------------------------------------------
// Input / Output types
// ---------------------------------------------------------------------------

// ShipPrepareIn is the input for the ship_prepare tool. Field names follow
// parseArgs's return shape in scripts/skill/ship.js, minus flags that were
// hard-removed there (--preset, --skip, --workspace/--branch/--tree,
// --verify-pipeline, --await-review — these are rejected by the CLI parser
// and have no corresponding data field to port).
type ShipPrepareIn struct {
	SkipConfigCheck bool `json:"skipConfigCheck" jsonschema_description:"Skips the config-version gate normally run before preflight checks. The gate migrates nothing: a missing or pre-TOML config fails it with a config-version error pointing at /setup. Set only when the caller has already verified the config."`

	HasPlan            bool     `json:"hasPlan" jsonschema_description:"Whether a plan already exists for this pipeline run. When true and planFile is empty while the execute step will run, this is a validation error — a plan file must be supplied."`
	Auto               bool     `json:"auto" sdlcconfig:"ship.auto" jsonschema_description:"Run the pipeline unattended (no human available to confirm anything right now). Optional. Defaults to config ship.auto. Pass only to override."`
	Steps              []string `json:"steps" sdlcconfig:"ship.steps" jsonschema_description:"Plain JSON array of pipeline step names to run, for example [\"execute\",\"review\",\"pr\"]. The order does not matter: ship_prepare sorts the names into the fixed pipeline order. A duplicate name is an error. Supplying a non-empty steps together with quick is an error. Optional. Defaults to config ship.steps. Pass only to override."`
	Quick              bool     `json:"quick" jsonschema_description:"Run the steps set to true in the [ship.quick] table instead of the full pipeline, when steps is not supplied. A step not in the table is off."`
	Quality            string   `json:"quality" jsonschema:"enum=full,enum=balanced,enum=minimal" jsonschema_description:"Quality gate level to merge into the resolved pipeline config."`
	Bump               string   `json:"bump" sdlcconfig:"ship.bump" jsonschema_description:"Version bump level (e.g. \"patch\"/\"minor\"/\"major\") to merge into the resolved pipeline config. Under the release intent \"off\" the run has no release level: a bump with the pr step in steps is an error; a local ship.bump is ignored with a warning; flags.bump is dropped. Optional. Defaults to config ship.bump. Pass only to override."`
	Draft              bool     `json:"draft" sdlcconfig:"ship.draft" jsonschema_description:"Create the PR as a draft. Optional. Defaults to config ship.draft. Pass only to override."`
	DryRun             bool     `json:"dryRun" jsonschema_description:"Validate and initialize state without performing any side-effecting pipeline actions."`
	Resume             bool     `json:"resume" jsonschema_description:"Resume a previously initialized ship run from its persisted state instead of starting a new one."`
	Rebase             string   `json:"rebase" sdlcconfig:"ship.rebase" jsonschema_description:"Rebase strategy/target branch to merge into the resolved pipeline config. Optional. Defaults to config ship.rebase. Pass only to override."`
	OpenspecChange     string   `json:"openspecChange" jsonschema_description:"Name of the openspec change this ship run is associated with, when applicable."`
	HookActivePipeline bool     `json:"hookActivePipeline" jsonschema_description:"Whether a hook reported an already-active pipeline for this session, recorded into the initialized state."`
	PlanModeBlocked    bool     `json:"planModeBlocked" jsonschema_description:"Whether plan mode was blocked for this session, recorded into the initialized state."`
	PlanFile           string   `json:"planFile" jsonschema_description:"Path to the implementation plan for this run. Required whenever hasPlan is true and the execute step is part of the resolved pipeline. A preplan topic file and a file with no \"### Task N: <title>\" heading are refused in errors. A relative path resolves against the active worktree."`

	// Gc, when true, short-circuits shipPrepare into the --gc on-demand
	// pruning branch (ship.js's R39 `if (cli.gc)` block): normal flag-merge/
	// step-validation/state-init is skipped entirely. TtlDays mirrors
	// --ttl-days; nil means "not supplied on the CLI" (0 is a legal explicit
	// value, so this cannot be a plain int with a zero-means-unset
	// convention).
	Gc      bool `json:"gc" jsonschema_description:"Short-circuits into the --gc on-demand pruning branch: normal flag-merge/step-validation/state-init is skipped entirely and stale state files and old .sdlc-v2/scratch/ entries are pruned instead."`
	TtlDays *int `json:"ttlDays,omitempty" jsonschema_description:"Time-to-live in days for gc pruning, mirroring --ttl-days. Omit to use the default TTL; 0 is a legal explicit value meaning no grace period."`

	// SessionID is stamped into the initialized state's sessionId field
	// (matching lib/state.js's initState CLAUDE_CODE_SESSION_ID stamp).
	SessionID string `json:"sessionId" jsonschema_description:"Session identifier stamped into the initialized ship state's sessionId field, for correlating this run with the calling session. It also decides which older ship runs of the branch the state write keeps: a run that is not a dry-run and whose non-empty sessionId differs from this non-empty value is kept. When either value is empty, a sibling run that is not completed is deleted."`
}

// ShipGCBucket holds the deleted/kept paths for one state-file prefix (or
// the exploreTempdirs sweep), matching state.GCReport's flat path-list
// convention. This is less rich than ship.js's gcStateFiles/gcTempdirs,
// which annotate every entry with a prune reason ("ttl-fresh",
// "branch-exists", "stale+branch-gone", "unparseable-name") — state.GC (Task
// 9/10) does not track per-file reasons, so this is a deliberate, already
// existing constraint on any Go caller, not something introduced here.
// Separately, ship.js's gcStateFiles also puts unparseable-name files
// (including dot-prefixed sidecars like .compact-recovery-*.json) into
// "kept" for every prefix bucket before filtering; state.GC skips them
// entirely (see gc.go), so they never appear in any bucket here. Neither
// side ever deletes them — only the reporting differs.
type ShipGCBucket struct {
	Deleted []string `json:"deleted"`
	Kept    []string `json:"kept"`
}

// ShipGCReport mirrors the report shape ship.js's --gc branch assembles:
// {ttlDays, ship, execute, plan, commit, exploreTempdirs}.
type ShipGCReport struct {
	TtlDays         int          `json:"ttlDays"`
	Ship            ShipGCBucket `json:"ship"`
	Execute         ShipGCBucket `json:"execute"`
	Plan            ShipGCBucket `json:"plan"`
	Commit          ShipGCBucket `json:"commit"`
	ExploreTempdirs ShipGCBucket `json:"exploreTempdirs"`
}

// Source labels: the precedence tier that won for one flag key, as stored in
// ship_prepare's sources map and in execute_state resolve-config's sources
// map. The values are a contract: the ship and execute skills compare them as
// strings, so never change a value.
const (
	sourceCLI      = "cli"
	sourceQuick    = "quick"
	sourceLocal    = "local"    // a value from the merged local files (config.LocalFilesLabel)
	sourceDefault  = "default"  // the built-in default
	sourcePipeline = "pipeline" // execute: flags.auto of this branch's ship state
	sourcePlan     = "plan"     // ship: openspecChange from the plan's **Source:** header
	sourceConfig   = "config"   // execute: execute.commitWaves in .sdlc-v2/config.toml

	sourceConfigPreRelease       = "config (version.preRelease)"
	sourceConfigPreReleasePolicy = "config (version.preReleasePolicy)"
	sourceConfigPolicyOverCLI    = "config (version.preReleasePolicy enforced over cli)"
)

// ShipPrepareOut is the output for the ship_prepare tool.
type ShipPrepareOut struct {
	Errors   []string `json:"errors" jsonschema_description:"Problems that stop the run; no state file is written when any is present. Includes a [pr] releaseIntent read error or bad value, a [version] read error, and a --bump with the pr step under releaseIntent \"off\". A planFile that is not an implementation plan, or that names an OpenSpec change that is not authored, gives two entries next to each other: the message, then the fix."`
	Warnings []string `json:"warnings" jsonschema_description:"Problems that do not stop the run. Includes a local ship.bump that the release intent \"off\" ignored."`

	// Action and Report are populated only on the --gc short-circuit path
	// (Action == "gc"), mirroring ship.js's {action:"gc", report, errors,
	// warnings} output. Report is nil when gc failed before producing one
	// (arg errors or an exception during the sweep itself).
	Action string        `json:"action,omitempty"`
	Report *ShipGCReport `json:"report,omitempty"`

	// Flags is the fully merged (cli > config > default) flag set, matching
	// the shape written into the initialized state's `flags` field.
	Flags map[string]any `json:"flags" jsonschema_description:"The merged flag set (cli > config > default), as stored in the state file. Has no bump key when releaseIntentMode is \"off\"."`
	// Sources records, per flag key, which precedence tier won ("cli",
	// "local" (a [ship] value from .sdlc-v2/local.toml or ~/.sdlc/local.toml),
	// "config (version.preRelease)",
	// "config (version.preReleasePolicy)",
	// "config (version.preReleasePolicy enforced over cli)",
	// "quick", "plan" (openspecChange from the plan's **Source:** header),
	// or "default").
	Sources map[string]string `json:"sources"`
	// ReleaseIntentMode comes from readReleaseIntent, the reader that
	// pr_prepare and pr_apply share.
	ReleaseIntentMode string `json:"releaseIntentMode,omitempty" jsonschema_description:"Release intent setting from [pr] releaseIntent in .sdlc-v2/config.toml, or from [version] when that key is absent: \"ask\" (default) or \"off\" (set, or [version] turns releases off; skip step 6b; dispatch pr with no release fields; flags.bump is dropped). Also stored as releaseIntentMode in the ship state file for --resume. Empty when the read failed (see errors), on the --gc path, and when the config-version gate failed."`
	// VersionCfg is the raw [version] config section as read at resolve
	// time (config.ReadSection), snapshotted for diagnosability (R6).
	VersionCfg map[string]any `json:"versionCfg"`
	// BinaryVersion is the sdlc binary's build metadata (version.GetBuildInfo),
	// recorded so a state file can be traced back to the binary that produced it.
	BinaryVersion version.BuildInfo `json:"binaryVersion"`

	Branch    string `json:"branch"`
	Worktree  string `json:"worktree"`
	StateFile string `json:"stateFile,omitempty"`

	// T3ThreadID is t3.ThreadID() read when the call runs. The skills cannot
	// read the environment, so this field is how ship learns it runs in T3 Code.
	T3ThreadID string `json:"t3ThreadId,omitempty" jsonschema_description:"T3 Code thread id of this server process (T3CODE_THREAD_ID). Absent outside T3 Code. The ship skill opens the run panel only when it is set."`

	// PrunedOrphans lists the pre-existing ship-<slug>-*.json state files that
	// the new run's state write deleted (state.PruneTargets, filtered by
	// state.Removed, so a failed delete is not listed). The keep rule is
	// state.keepSibling: a dry-run run is deleted; a completed run, and a run
	// whose non-empty sessionId differs from the caller's non-empty sessionId,
	// are kept; every other sibling is deleted.
	PrunedOrphans []string `json:"prunedOrphans"`

	// PipelineDisplay is a pipeline.PipelineTable render of the seeded step
	// scaffold (state.Data["steps"]): the configured steps in pipeline
	// order, plus the received-review row that shipSeedReceivedReview adds
	// after review when review is configured. Populated only once state init
	// actually happens (empty on the --gc or errors path).
	PipelineDisplay string `json:"pipelineDisplay,omitempty"`

	// Openspec reports the plan's staged OpenSpec change, materialized into
	// openspec/changes/<change>/ before state init. Nil (field omitted) when
	// the plan has no **OpenSpec-Staging:** header, mirroring execute_state
	// init's "openspec" result field.
	Openspec *ShipOpenspecOut `json:"openspec,omitempty"`

	Next string `json:"next"`
}

// ShipOpenspecOut is ShipPrepareOut.Openspec: the staged change's name and
// how ship_prepare handled it. Materialized is "created" or "already" (see
// openspec.MaterializeResult), or "dry-run" when dryRun skipped Materialize.
type ShipOpenspecOut struct {
	Change       string `json:"change"`
	Materialized string `json:"materialized"` // created | already | dry-run
}

// MigrationReport describes an inline config auto-migration reported in
// execute_state's "init" output. configmigrate.MigrateWithBackup no longer
// migrates anything (it never returns a backup path), so execute_state
// never populates it today. ship_prepare dropped its own migration field
// for the same reason.
type MigrationReport struct {
	// Changes lists the migration step labels applied, combining
	// configmigrate.Report's StepsApplied and LegacyIngested.
	Changes []string `json:"changes"`
	// BackupPath is the .bak file written before migrating config.json in
	// place.
	BackupPath string `json:"backupPath"`
}

// shipPrepareNext derives next-step guidance for a ShipPrepareOut, mirroring
// prPrepareNext's pattern. Keyed on outcome: errors (fix and retry), gc
// (complete, no follow-on), or success (proceed to ship_state).
func shipPrepareNext(out ShipPrepareOut) string {
	if out.Action == "gc" {
		if len(out.Errors) > 0 {
			return "GC failed. Fix the errors above and retry ship_prepare with gc:true."
		}
		return "GC complete. No further action needed."
	}
	if len(out.Errors) > 0 {
		return "Fix the errors above, then call ship_prepare again."
	}
	if out.ReleaseIntentMode == config.ReleaseIntentOff {
		return "The release intent is off: skip step 6b and send no release fields to pr. Call ship_state with action:\"begin-step\" for the first step in flags.steps."
	}
	return "Confirm release level, then call ship_state with action:\"begin-step\" for the first step in flags.steps."
}

// ShipVerifySideEffectIn is the input for the ship_verify_side_effect tool.
type ShipVerifySideEffectIn struct {
	Step     string `json:"step" jsonschema_description:"Pipeline step name to verify the side effect for."`
	Expected string `json:"expected" jsonschema_description:"Expected side-effect value (PR number or commit sha) to check landed, matching the step."`
}

// ShipVerifySideEffectOut is the output for the ship_verify_side_effect tool.
//
// Expected has no omitempty on purpose. The renderer drops an omitempty field
// whose value is empty (rule 14 in docs/internal/mcp-output-contract.md), so a
// has-side-effect check with no caller-supplied Expected would hide the
// "expected" line. Without omitempty it renders `- expected: (none)`.
type ShipVerifySideEffectOut struct {
	Step       string  `json:"step"`
	SideEffect string  `json:"sideEffect,omitempty"`
	Landed     bool    `json:"landed"`
	Expected   *string `json:"expected"`
	Reason     string  `json:"reason,omitempty"`
	Next       string  `json:"next"`
}

// ---------------------------------------------------------------------------
// ship_prepare
// ---------------------------------------------------------------------------

// shipPrepare mirrors the pure, git/config-only subset of ship.js's main():
// flag merge (mergeFlags), pure validation (runValidation, minus gh-auth and
// openspec-aware computeSteps checks), and ship-state initialization
// (scripts/state/ship.js's cmdInit).
//
// Deliberate deviations from source (documented for Task 35/40 follow-up):
//   - KD5 config-version failure returns a nil Go error with a minimal
//     {errors, warnings:[], flags:{}, sources:{}, prunedOrphans:[]} payload,
//     matching plan.go's early-return-with-minimal-payload soft-gate style
//     rather than ship.js's own bespoke {errors, warnings,
//     flags:{skipConfigCheck}, migration} partial shape (ship_prepare has no
//     migration field at all: the gate migrates nothing). commit.go's KD5 gate
//     takes a different control-flow shape (it appends to Errors and falls
//     through to compute every other field rather than returning early), so
//     it is not a second instance of this same convention — it shares only
//     the "nil Go error" part, not the early-return structure.
//   - gh-auth/account-mismatch checks are not ported: internal/ghx.AuthStatus
//     and ParseRemoteOwner already exist, but wiring gh-auth/account-mismatch
//     validation into ship_prepare is not covered by this task's Contract/
//     ACs (which name the flag-merge, validation, and state-init surface,
//     not gh-auth) — not a missing dependency, just out of this task's scope.
//   - The openspec-aware computeSteps() is not ported: internal/openspec.Detect
//     already exists, but this task's ACs steer the step-list surface toward
//     shipmeta (CanonicalSteps/ValidSteps/ReservedSteps), not an
//     openspec-aware "will run" recomputation — out of this task's scope,
//     not blocked on unfinished work.
//   - missingPlanFile's structured {id, message} error is flattened to a
//     plain string, matching the codebase-wide []string convention.
//   - --gc/--ttl-days IS ported (see shipGC below), but its report entries
//     are flat deleted/kept path lists rather than ship.js's per-entry
//     {file/dir, branch, reason} records, since state.GC (Task 9/10) does
//     not track per-file prune reasons — a pre-existing constraint of the
//     underlying primitive, not something this task introduces.
//   - state.GC's file-retention semantics differ from ship.js's gcStateFiles
//     at two edges (both pre-existing, Task 9/10 design choices, not touched
//     here): state.GC deletes a live branch's non-newest files once past TTL
//     (source keeps every file of a live branch regardless of age), and
//     deletes ALL of a dead branch's files including TTL-fresh ones (source
//     keeps a dead branch's TTL-fresh files too, deleting only
//     stale+branch-gone ones). Flagged for Task 35/40 follow-up.
//   - State is only initialized when validation produces zero errors; ship.js
//     itself never initializes state on its normal path (only the
//     plan-mode-blocked branch does) — SKILL.md orchestrates a separate init
//     call after a clean ship-prepare. This tool consolidates both steps.
//   - Flags (not Sources) additionally carries "hookActivePipeline" and
//     "skipConfigCheck" (mirroring the corresponding ShipPrepareIn fields),
//     which ship.js's mergeFlags does not include in its merged return
//     value at all. Neither key gets a Sources entry: both are pure
//     passthrough inputs with no config/default tier. Additive only — every
//     key JS's mergeFlags does produce is still present with the same value
//     and source — so this is not a contract break, just a previously-
//     undisclosed extra pair of keys any strict-shape consumer should
//     tolerate.
func shipPrepare(cfgRoot, activeRoot string, in ShipPrepareIn) (ShipPrepareOut, error) {
	// KD5 gate: config version check. It migrates nothing:
	// configmigrate.MigrateWithBackup only classifies the config. A missing
	// config (project never ran /setup) or a stale JSON-era config fails
	// with an error pointing at /setup; a current config passes untouched,
	// with no backup written. A failure short-circuits in the soft style
	// (matches plan.go's early-return convention specifically, not
	// commit.go's continue-past-append one — see the deviations note
	// above): nil Go error, minimal errors-only payload, no further
	// processing.
	if !in.SkipConfigCheck {
		if _, _, err := configmigrate.MigrateWithBackup(cfgRoot); err != nil {
			out := ShipPrepareOut{
				Errors:        []string{fmt.Sprintf("config-version: %s", err.Error())},
				Warnings:      []string{},
				Flags:         map[string]any{},
				Sources:       map[string]string{},
				PrunedOrphans: []string{},
			}
			out.Next = shipPrepareNext(out)
			return out, nil
		}
	}

	// --gc short-circuit (R39): matches ship.js's main(), which checks
	// cli.gc only after the KD5 gate above has already passed — gc mode does
	// NOT bypass config-staleness gating. Skips all normal flag-merge/
	// step-validation/state-init below.
	if in.Gc {
		return shipGC(cfgRoot, activeRoot, in), nil
	}

	shipCfg, _ := config.ReadSection(cfgRoot, "ship")
	if shipCfg == nil {
		shipCfg = map[string]any{}
	}
	versionCfg, versionCfgErr := config.ReadSection(cfgRoot, "version")
	if versionCfg == nil {
		versionCfg = map[string]any{}
	}

	merged, sources, stepProblems := mergeShipFlags(in, shipCfg, versionCfg)

	errors := []string{}
	warnings := []string{}

	// Step-table problems (non-bool values, unknown keys), then old list
	// shapes, scalar step values and duplicate --steps names. The step-name
	// checks below run on the resolved flags.steps.
	errors = append(errors, stepProblems...)
	errors = append(errors, shipStepConfigErrors(shipCfg, in.Steps)...)

	// Read the plan once: its **Source:** header can supply openspecChange,
	// and its **OpenSpec-Staging:** header drives Materialize below. An
	// unreadable plan is a warning, matching execute_state init: both uses
	// are then skipped.
	// planPath is the absolute path of the file that was checked.
	var planContent, planPath string
	if in.PlanFile != "" {
		src := classifyPlanSource(cfgRoot, activeRoot, in.PlanFile)
		planPath = src.Path
		switch {
		case src.refusal() != nil:
			// planContent stays empty: one refusal, no second OpenSpec error.
			f := src.finding()
			errors = append(errors, f.Message, f.Fix)
		case src.ReadErr != nil:
			warnings = append(warnings, "plan unreadable, openspec change detection and materialize skipped: "+src.unreadableText())
		default:
			planContent = src.Content
		}
	}
	// A plan that names an OpenSpec change whose artifacts are not authored
	// is refused here, before any write. An unreadable plan leaves
	// planContent empty, so the check is skipped.
	for _, p := range openspec.CheckPlanHeaders(planContent) {
		errors = append(errors, shipOpenspecHeaderMessage(in.PlanFile, p), shipOpenspecHeaderSuggestion(p))
	}
	warnings = append(warnings, resolveShipOpenspecChange(merged, sources, in.OpenspecChange, planContent)...)

	// Surface non-benign version config read errors (corrupted file, I/O).
	// A missing section is expected and already handled by the nil default above.
	if versionCfgErr != nil && !stderrors.Is(versionCfgErr, config.ErrNotFound) {
		errors = append(errors, fmt.Sprintf("version config: %v", versionCfgErr))
	}

	// Warn when always-rc enforcement overrode an explicit CLI --bump.
	if sources["bump"] == sourceConfigPolicyOverCLI {
		warnings = append(warnings, fmt.Sprintf(
			"preReleasePolicy %q overrode explicit CLI --bump %q to %q",
			"always-rc", in.Bump, merged["bump"]))
	}

	stepsList, _ := merged["steps"].([]string)

	// Step-name validity (RESERVED_STEPS and the conditional steps always
	// error, whatever the source; other unrecognized names error when the
	// CLI supplied --steps, warn when they came from config). A conditional
	// step accepted from config would be seeded as a tracked state entry
	// that nothing ever dispatches.
	for _, st := range stepsList {
		if sliceContainsStr(shipmeta.ReservedSteps, st) {
			errors = append(errors, fmt.Sprintf(
				"%q is a reserved terminal step appended automatically by the pipeline. Remove it from --steps and ship.steps.", st))
			continue
		}
		if shipmeta.IsConditionalShipStep(st) {
			errors = append(errors, fmt.Sprintf(
				"%q in %s is a conditional step the pipeline dispatches itself when review findings need fixing — remove it. Valid values: %s",
				st, stepsFieldLabel(sources["steps"]), strings.Join(shipmeta.ValidSteps, ", ")))
			continue
		}
		if !sliceContainsStr(shipmeta.ValidSteps, st) {
			msg := fmt.Sprintf("Unrecognized step %q in %s. Valid values: %s",
				st, stepsFieldLabel(sources["steps"]), strings.Join(shipmeta.ValidSteps, ", "))
			if sources["steps"] == sourceCLI {
				errors = append(errors, msg)
			} else {
				warnings = append(warnings, msg)
			}
		}
	}

	// --quality validity.
	if q, ok := merged["quality"].(string); ok && q != "" {
		if !sliceContainsStr(validQuality, q) {
			errors = append(errors, fmt.Sprintf(
				"Invalid --quality %q. Valid values: %s", q, strings.Join(validQuality, ", ")))
		}
	}

	// reviewThreshold validity. The accepted set is the review severity
	// vocabulary itself (dimensions.ValidSeverities), not a restated list.
	if t, _ := merged["reviewThreshold"].(string); !slices.Contains(dimensions.ValidSeverities, t) {
		errors = append(errors, fmt.Sprintf(
			"invalid reviewThreshold %q: use one of %s in [ship] of "+config.LocalFilesLabel,
			t, strings.Join(dimensions.ValidSeverities, ", ")))
	}

	// The [instructions] section of the 3 config files. A problem stops the
	// run before any state write, like the other config errors above.
	instrByKey, instrErrText := shipPrepareInstructions(cfgRoot)
	if instrErrText != "" {
		errors = append(errors, instrErrText)
	}

	// At least one step must run.
	if len(stepsList) == 0 {
		errors = append(errors, "All steps are skipped. At least one step must run.")
	}

	// execute-without-plan. Keyed on the RESOLVED step list containing an
	// execute step that will actually run (hasPlan AND "execute" in
	// stepsList) — not on the raw --has-plan flag alone — matching
	// ship.js's R72/C19 (#505) rationale. This mirrors computeSteps' will_run
	// gating for "execute" specifically (`!flags.hasPlan || !isIn('execute')`
	// => skipped); it does not require porting the rest of computeSteps,
	// since "execute" is not openspec-gated.
	executeWillRun := in.HasPlan && sliceContainsStr(stepsList, "execute")
	if in.PlanFile == "" && executeWillRun {
		errors = append(errors, "ship cannot run the \"execute\" step without a plan document. "+
			"Fix: re-run with --plan <path-to-plan.md>. Why: plan autodiscovery was removed (#505). "+
			"It picked the most recently modified *.md in ~/.claude/plans/, which is shared across "+
			"repositories — it could hand this repo a plan written for a different one and implement "+
			"it here. If you did not mean to run execute, drop --has-plan (or omit execute from "+
			"--steps) and the pipeline will skip it.")
	}

	// --bump without a pr step (version diagnostics now run inside pr_prepare).
	if bumpVal, _ := merged["bump"].(string); bumpVal != "" && sources["bump"] == sourceCLI && !sliceContainsStr(stepsList, "pr") {
		errors = append(errors, fmt.Sprintf(
			"--bump %q specified but pr step is skipped — resolve by removing --bump or adding \"pr\" to ship.steps.", bumpVal))
	}

	// [pr] releaseIntent, through the reader that pr_prepare and pr_apply
	// share. "off": no release level for this run.
	releaseIntentMode, errors := releaseIntentForList(config.ReadSection, cfgRoot, "ship_prepare", errors)
	localBump, _ := shipCfg["bump"].(string)
	errors, warnings = shipApplyReleaseIntent(releaseIntentMode, in.Bump, localBump, stepsList, merged, sources, errors, warnings)

	// --quick + --steps conflict.
	if in.Quick && sources["steps"] == sourceCLI {
		errors = append(errors, "--quick + --steps not allowed: use --quick or --steps, not both")
	}

	// --quick with no configured profile.
	if in.Quick && sources["steps"] == sourceQuick && len(stepsList) == 0 {
		errors = append(errors, "No quick profile defined. Run `ship --init-config` to set one.")
	}

	// execute.commitWaves configured with a non-boolean value.
	if invalid, _ := merged["commitWavesInvalidType"].(bool); invalid {
		warnings = append(warnings, "execute.commitWaves in ship config is not a boolean — value ignored, "+
			"defaulting to true. Set it to true or false explicitly.")
	}

	// Unconditional review-pause notice.
	warnings = append(warnings, "If review finds critical/high issues, pipeline will pause for fix approval")

	// Not-on-default-branch notice (pure git, no gh needed).
	currentBranch, _ := gitx.CurrentBranch(activeRoot)
	defaultBranch, _ := gitx.DefaultBranch(activeRoot)
	if defaultBranch != "" && currentBranch != "" && currentBranch == defaultBranch {
		warnings = append(warnings, fmt.Sprintf(
			"You are on the default branch %q. Ship pipelines should run on feature branches.", defaultBranch))
	}

	// KD-1 hard gate: pushing to a default branch (main/master) or the
	// configured [git] baseBranch is never allowed, regardless of
	// automation.push config. Unlike the warning above (informational, fires
	// for any step config, driven by actual git config via
	// gitx.DefaultBranch), this blocks outright — but only when the resolved
	// steps actually include "pr" (the step that pushes the branch); a run
	// with no "pr" step never pushes, so there is nothing to gate.
	// isDefaultBranch is intentionally independent of git config (hardcoded
	// main/master), per the task contract; base extends the gate to cover a
	// configured baseBranch (e.g. "develop") that isn't main/master.
	base, _ := gitx.BaseBranch(activeRoot, config.GitBaseBranch(cfgRoot))
	if (isDefaultBranch(currentBranch) || (base != "" && currentBranch == base)) && sliceContainsStr(stepsList, "pr") {
		return ShipPrepareOut{}, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("ship cannot run the \"pr\" step on default branch %q — pushing to main/master is never auto-approved", currentBranch),
			Suggestion: "Switch to a feature branch, or remove \"pr\" from --steps/ship.steps if you don't intend to push.",
		}
	}

	binaryVersion := version.GetBuildInfo()

	if w := t3.ThreadIDWarning(); w != "" {
		warnings = append(warnings, w)
	}

	out := ShipPrepareOut{
		Errors:            errors,
		Warnings:          warnings,
		Flags:             merged,
		Sources:           sources,
		ReleaseIntentMode: releaseIntentMode,
		VersionCfg:        versionCfg,
		BinaryVersion:     binaryVersion,
		Branch:            currentBranch,
		Worktree:          activeRoot,
		T3ThreadID:        t3.ThreadID(),
		PrunedOrphans:     []string{},
	}

	if len(errors) > 0 {
		out.Next = shipPrepareNext(out)
		return out, nil
	}

	// Materialize the plan's staged OpenSpec change before state.Init, so a
	// failure leaves no ship-state file behind. dryRun never touches disk
	// here: it only reports which change would be materialized.
	if change, ok := openspec.StagedChangeFromPlan(planContent); ok {
		if in.DryRun {
			out.Openspec = &ShipOpenspecOut{Change: change, Materialized: "dry-run"}
		} else {
			res, mErr := openspec.Materialize(activeRoot, cfgRoot, planContent, planPath)
			if mErr != nil {
				// mapMaterializeError is shared with execute_state init, whose
				// messages carry an "init: " prefix; drop it here. The owner
				// case adds its Suggestion as the next element of the errors
				// list, never spliced into the message.
				out.Errors = append(out.Errors, strings.TrimPrefix(mapMaterializeError(mErr).Error(), "init: "))
				var owner *openspec.StagingOwnerError
				if stderrors.As(mErr, &owner) {
					out.Errors = append(out.Errors, materializeOwnerSuggestion(owner))
				}
				out.Next = shipPrepareNext(out)
				return out, nil
			}
			out.Openspec = &ShipOpenspecOut{Change: res.Change, Materialized: res.Materialized}
		}
	}

	// Any named change (staged, **Source:** or --openspec-change) gets the
	// overlap warnings and the stored start commit. A dry run touches nothing.
	var baseHead string
	if name, _ := merged["openspecChange"].(string); name != "" && !in.DryRun {
		overlaps, skipped := openspec.CapabilityOverlaps(activeRoot, cfgRoot, name)
		out.Warnings = append(out.Warnings, shipOverlapWarnings(name, overlaps, skipped)...)
		if h, hErr := shipPrepareRevParse(activeRoot); hErr != nil {
			out.Warnings = append(out.Warnings, "openspecBaseHead not stored: git rev-parse HEAD: "+hErr.Error()+". ship_state openspec-check will report no overlaps.")
		} else {
			baseHead = h
		}
	}

	branchSlug := state.SlugifyBranch(currentBranch)
	pruned, err := state.PruneTargets(state.PruneQuery{Root: cfgRoot, Prefix: "ship", BranchSlug: branchSlug, SessionID: in.SessionID})
	if err != nil {
		return ShipPrepareOut{}, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("scan existing ship state files: %s", err.Error()),
			Suggestion: "Check read permission on " + paths.DataDir + "/runs/ and that ship-<branch-slug>-*.json files are not corrupted, then retry ship_prepare.",
			Cause:      err,
		}
	}

	st, err := state.Init(cfgRoot, "ship", currentBranch, in.SessionID)
	if err != nil {
		return ShipPrepareOut{}, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("init ship state: %s", err.Error()),
			Suggestion: "Check write permission on " + paths.DataDir + "/runs/ and available disk space on the project root, then retry ship_prepare.",
			Cause:      err,
		}
	}
	st.Data["version"] = 1
	st.Data["startedAt"] = time.Now().UTC().Format(time.RFC3339)
	st.Data["branch"] = currentBranch
	st.Data["worktree"] = activeRoot
	st.Data["flags"] = merged
	st.Data["sources"] = sources
	st.Data["releaseIntentMode"] = releaseIntentMode
	st.Data["versionCfg"] = versionCfg
	st.Data["binaryVersion"] = binaryVersion
	scaffold := shipmeta.InitialShipStepsFromConfig(stepsList)
	scaffold = shipSeedReceivedReview(scaffold)
	st.Data["steps"] = scaffold
	st.Data["decisions"] = []any{}
	st.Data["deferredFindings"] = []any{}
	instrSeed(st.Data, shipRunInstructions(instrByKey, stepsList))
	if baseHead != "" {
		st.Data["openspecBaseHead"] = baseHead
	}

	if err := state.Write(st); err != nil {
		return ShipPrepareOut{}, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("write ship state: %s", err.Error()),
			Suggestion: "Check write permission on the already-initialized state file under " + paths.DataDir + "/runs/ and free disk space on the project root, then retry ship_prepare.",
			Cause:      err,
		}
	}

	out.StateFile = st.Path
	out.PrunedOrphans = state.Removed(pruned)
	out.PipelineDisplay = pipeline.PipelineTable(configStepsFromScaffold(scaffold))
	out.Next = shipPrepareNext(out)
	return out, nil
}

// shipPrepareInstructions reads the [instructions] section of the 3 config
// files under cfgRoot. errText is "" when every file is valid. Else errText is
// the errors entry of ship_prepare: a data-kind error is a config error, and
// an infra-kind error is a file that cannot be read.
func shipPrepareInstructions(cfgRoot string) (map[string][]config.Instruction, string) {
	byKey, err := config.ReadInstructions(cfgRoot)
	if err == nil {
		return byKey, ""
	}
	var ie *config.InstructionsError
	if stderrors.As(err, &ie) && ie.Kind == config.InstructionsErrorInfra {
		return nil, "ship: a config file cannot be read, no step started.\n" + err.Error()
	}
	return nil, "ship: config error, no step started.\n" + err.Error()
}

// shipRunInstructions returns the instructions of the keys that the run
// executes, in the canonical key order: the resolved steps, received-review
// and commit-fixes when review is a step, and "ship". A key that is not in the
// run is dropped, so it never runs. An instruction of a step that is off is
// valid in the config and is dropped here.
func shipRunInstructions(byKey map[string][]config.Instruction, steps []string) []config.Instruction {
	runKeys := map[string]bool{config.InstructionKeyShip: true}
	for _, st := range steps {
		runKeys[st] = true
		if st == config.InstructionKeyReview {
			runKeys[config.InstructionKeyReceivedReview] = true
			runKeys[config.InstructionKeyCommitFixes] = true
		}
	}
	list := []config.Instruction{}
	for _, key := range config.InstructionKeys {
		if runKeys[key] {
			list = append(list, byKey[key]...)
		}
	}
	return list
}

// shipStepDescriptions gives each known ship pipeline step name a one-line
// description for ShipPrepareOut.PipelineDisplay. A config-sourced name
// outside this map (config validity is a warning, not an error — see
// shipPrepare's step-name validation above) falls back to its bare name.
var shipStepDescriptions = map[string]string{
	"execute":                    "Run the plan's execution waves",
	"commit":                     "Commit the executed changes",
	"review":                     "Run automated code review",
	"harden":                     "Harden guardrails/dimensions from review findings and commit them",
	"received-review":            "Fix or defer review findings at or above reviewThreshold",
	"commit-fixes":               "Commit review-fix changes",
	shipmeta.StepVerifyOpenspec:  "Verify OpenSpec change docs are in sync",
	shipmeta.StepArchiveOpenspec: "Archive completed OpenSpec change docs",
	"pr":                         "Open the pull request",
	"verify-pipeline":            "Wait for CI/pipeline checks to pass",
	"await-remote-review":        "Wait for remote reviewer approval",
	"learnings-commit":           "Write the failure log entry of the run",
}

// shipReceivedReviewCondition is the trigger text of the seeded
// received-review entry. The condition key keeps a pending entry from
// blocking later steps (shipStepBlocksProceed, shipValidatePipelineContract).
const shipReceivedReviewCondition = "if review findings at or above the threshold"

// shipSeedReceivedReview returns steps with a received-review entry right
// after review. With no review entry, it returns steps unchanged.
//
// received-review is a conditional step: the config rejects it (see
// shipmeta.IsConditionalShipStep), so it never comes from the step list. The
// seed gives the ship skill an entry to run begin-step and complete-step on,
// which records startedAt and completedAt for the dashboard.
func shipSeedReceivedReview(steps []shipmeta.ShipStateStep) []shipmeta.ShipStateStep {
	for i, s := range steps {
		if s.Name != "review" {
			continue
		}
		seeded := make([]shipmeta.ShipStateStep, 0, len(steps)+1)
		seeded = append(seeded, steps[:i+1]...)
		seeded = append(seeded, shipmeta.ShipStateStep{
			Name:      "received-review",
			Status:    "pending",
			Condition: shipReceivedReviewCondition,
			Kind:      "tracked",
		})
		return append(seeded, steps[i+1:]...)
	}
	return steps
}

// configStepsFromScaffold converts a seeded step scaffold into the
// []pipeline.ConfigStep shape PipelineTable renders. Steps are never
// model-driven (Model is always "—" via PipelineTable's own fallback) and
// never individually optional post-#505 (--skip was hard-removed — a step
// either is or isn't in the configured list).
func configStepsFromScaffold(scaffold []shipmeta.ShipStateStep) []pipeline.ConfigStep {
	out := make([]pipeline.ConfigStep, 0, len(scaffold))
	for _, s := range scaffold {
		desc := shipStepDescriptions[s.Name]
		if desc == "" {
			desc = s.Name
		}
		out = append(out, pipeline.ConfigStep{Name: s.Name, Description: desc})
	}
	return out
}

// isDefaultBranch reports whether branch is a conventional default branch
// name (main/master). KD-1 hard gate: intentionally independent of git
// config (gitx.DefaultBranch, which reads origin/HEAD or init.defaultBranch)
// — a repo whose default branch happens to be named something else is not
// exempted, and a repo whose git config disagrees is not fooled either.
func isDefaultBranch(branch string) bool {
	return branch == "main" || branch == "master"
}

// stepsFieldLabel renders the source-appropriate name of the steps field for
// error/warning messages ("--steps" for CLI-sourced values, "ship.quick" for
// the quick table, "ship.steps" otherwise).
func stepsFieldLabel(source string) string {
	switch source {
	case sourceCLI:
		return "--steps"
	case sourceQuick:
		return "ship.quick"
	default:
		return "ship.steps"
	}
}

// shipStepConfigErrors reports old list shapes, scalar step values
// and duplicate --steps names.
func shipStepConfigErrors(shipCfg map[string]any, cliSteps []string) []string {
	var errs []string
	for _, key := range []string{"steps", "quick"} {
		v, present := shipCfg[key]
		if !present {
			continue
		}
		switch v.(type) {
		case map[string]any:
			// The table shape: ResolveStepTable reports its problems.
		case []any:
			errs = append(errs, fmt.Sprintf(
				"ship.%[1]s in .sdlc-v2/local.toml (or ~/.sdlc/local.toml) uses the old list shape (%[1]s = [...]). "+
					"The plugin now fixes the step order, so each step is an on/off flag. "+
					"Replace the list with a [ship.%[1]s] table, for example: [ship.%[1]s] harden = true. "+
					"Run /setup --only ship to rewrite it.", key))
		default:
			errs = append(errs, fmt.Sprintf(
				"ship.%[1]s must be a [ship.%[1]s] table of true/false values, got %[2]s. "+
					"Run /setup --only ship to rewrite it.", key, tomlTypeName(v)))
		}
	}

	seen := map[string]int{}
	for _, name := range cliSteps {
		seen[name]++
		if seen[name] == 2 {
			errs = append(errs, fmt.Sprintf(
				"--steps lists %q more than once. List each step once. The order does not matter.", name))
		}
	}
	return errs
}

// tomlTypeName names the TOML type of a decoded config value for error
// messages.
func tomlTypeName(v any) string {
	switch v.(type) {
	case string:
		return "string"
	case bool:
		return "boolean"
	case int, int64:
		return "integer"
	case float64:
		return "float"
	default:
		return fmt.Sprintf("%T", v)
	}
}

// shipOpenspecHeaderMessage returns the error text for a plan whose OpenSpec
// header lines show that its artifacts are not authored. The fix is
// shipOpenspecHeaderSuggestion: ship_prepare appends it to its errors list as
// the next element, and execute_state init sets it as the DomainError
// Suggestion.
func shipOpenspecHeaderMessage(planFile string, p openspec.PlanHeaderProblem) string {
	if p.Kind == openspec.PlanHeaderAppendixTBD {
		return fmt.Sprintf("plan %s names OpenSpec change %q, but its OpenSpec Appendix starts with [TBD: the OpenSpec authoring did not finish", planFile, p.Change)
	}
	return fmt.Sprintf("plan %s names OpenSpec change %q (**OpenSpec-Create:**), but its artifacts are not authored: the plan has no **OpenSpec-Staging:** or **OpenSpec-Saved:** line", planFile, p.Change)
}

// shipOpenspecHeaderSuggestion returns the fix for a plan header problem.
func shipOpenspecHeaderSuggestion(p openspec.PlanHeaderProblem) string {
	if p.Kind == openspec.PlanHeaderAppendixTBD {
		return "Run /sdlc:plan on the plan again to finish the OpenSpec authoring."
	}
	return "Run /sdlc:plan on the plan again to finish the OpenSpec authoring, or remove the **OpenSpec-Create:** and **Source:** lines to ship without OpenSpec."
}

// resolveShipOpenspecChange sets merged["openspecChange"] and
// sources["openspecChange"]: an explicit input wins ("cli"), else the plan's
// **Source:** openspec/changes/<name>/ header ("plan"), else nil with no
// source entry. A plan-derived name that is not a safe change name is
// ignored, since the ship skill interpolates flags.openspecChange into
// shell commands. Returns warnings for a cli/plan mismatch or an ignored
// plan name.
func resolveShipOpenspecChange(merged map[string]any, sources map[string]string, input, planContent string) []string {
	var warnings []string
	planChange := openspecSourceChangeFromPlan(planContent)
	if planChange != "" && !isSafeChangeName(planChange) {
		warnings = append(warnings, fmt.Sprintf("plan Source names an invalid openspec change %q; ignored", planChange))
		planChange = ""
	}
	switch {
	case input != "":
		merged["openspecChange"], sources["openspecChange"] = input, sourceCLI
		if planChange != "" && planChange != input {
			warnings = append(warnings, fmt.Sprintf("openspecChange %q differs from plan Source %q; using %q", input, planChange, input))
		}
	case planChange != "":
		merged["openspecChange"], sources["openspecChange"] = planChange, sourcePlan
	default:
		merged["openspecChange"] = nil
	}
	return warnings
}

// shipPrepareRevParse returns the HEAD sha of the repository at dir. Tests
// replace it to make git rev-parse fail without a broken repository.
var shipPrepareRevParse = func(dir string) (string, error) {
	out, err := execx.Run("git", []string{"rev-parse", "HEAD"}, execx.Options{Dir: dir})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// shipOverlapWarnings turns the result of openspec.CapabilityOverlaps into
// ship_prepare warnings: one per pair of capability and other change, and one
// per other change that could not be read.
func shipOverlapWarnings(change string, overlaps []openspec.CapabilityOverlap, skipped []string) []string {
	var warnings []string
	for _, o := range overlaps {
		warnings = append(warnings, fmt.Sprintf(
			"OpenSpec change %q and %s change %q both edit specs/%s/. Merge order decides which delta must be rebased.",
			change, o.Source, o.OtherChange, o.Capability))
	}
	for _, s := range skipped {
		warnings = append(warnings, "OpenSpec overlap check skipped change "+s+
			". Shared specs with that change are not reported. No action is needed to ship; to get the check, fix read access to that change folder and call ship_prepare again.")
	}
	return warnings
}

// mergeShipFlags ports mergeFlags(cli, config) from scripts/skill/ship.js:
// CLI flags win when explicitly set, otherwise config, otherwise
// shipmeta.ShipBuiltInDefaults — except for bump under
// preReleasePolicy: "always-rc", which unconditionally enforces an RC
// bump regardless of source (including CLI), and preReleasePolicy:
// "default-rc", which enforces an RC bump only when no explicit CLI
// --bump was supplied (an explicit CLI --bump always wins).
// Returns the merged flag map, per key which precedence tier supplied the
// value, and the problems found in the ship.steps / ship.quick tables (the
// caller adds them to its errors list).
func mergeShipFlags(in ShipPrepareIn, cfg map[string]any, versionCfg map[string]any) (map[string]any, map[string]string, []string) {
	merged := map[string]any{}
	sources := map[string]string{}

	// Resolve each step table once. stepProblems goes to the errors list.
	var stepProblems []string
	stepsTbl, hasStepsTbl := cfg["steps"].(map[string]any)
	var cfgSteps []string
	if hasStepsTbl {
		var p []string
		cfgSteps, p = shipmeta.ResolveStepTable(stepsTbl, shipmeta.ShipBuiltInDefaults.Steps, "ship.steps")
		stepProblems = append(stepProblems, p...)
	}
	quickSteps := []string{}
	if quickTbl, ok := cfg["quick"].(map[string]any); ok {
		var p []string
		quickSteps, p = shipmeta.ResolveStepTable(quickTbl, nil, "ship.quick")
		stepProblems = append(stepProblems, p...)
	}

	// steps: cli (non-empty) > quick table > ship.steps table > default.
	// Every source is sorted into the fixed pipeline order.
	switch {
	case len(in.Steps) > 0:
		merged["steps"] = shipmeta.OrderSteps(in.Steps)
		sources["steps"] = sourceCLI
	case in.Quick:
		merged["steps"] = quickSteps
		sources["steps"] = sourceQuick
	default:
		if hasStepsTbl {
			merged["steps"] = cfgSteps
			sources["steps"] = sourceLocal
		} else {
			merged["steps"] = append([]string{}, shipmeta.ShipBuiltInDefaults.Steps...)
			sources["steps"] = sourceDefault
		}
	}

	// auto, draft: cli (true) > config bool > default.
	mergeShipBool(merged, sources, "auto", in.Auto, cfg, shipmeta.ShipBuiltInDefaults.Auto)
	mergeShipBool(merged, sources, "draft", in.Draft, cfg, shipmeta.ShipBuiltInDefaults.Draft)

	// quality: cli only, else omitted entirely (matches source's intentional
	// omission rather than falling back to a built-in default).
	if in.Quality != "" {
		merged["quality"] = in.Quality
		sources["quality"] = sourceCLI
	}

	// bump: cli > config string > default.
	if in.Bump != "" {
		merged["bump"] = in.Bump
		sources["bump"] = sourceCLI
	} else if v, ok := cfg["bump"].(string); ok && v != "" {
		merged["bump"] = v
		sources["bump"] = sourceLocal
	} else {
		merged["bump"] = shipmeta.ShipBuiltInDefaults.Bump
		sources["bump"] = sourceDefault
	}

	// version.preRelease overrides a non-cli bump when it is a valid label.
	if sources["bump"] != sourceCLI {
		if pr, ok := versionCfg["preRelease"].(string); ok && preReleaseLabelRe.MatchString(pr) {
			merged["bump"] = pr
			sources["bump"] = sourceConfigPreRelease
		}
	}

	// Enforce preReleasePolicy: "always-rc" / "default-rc" at ship time.
	// "always-rc" unconditionally forces the final bump to an RC, even
	// overriding an explicit CLI --bump. "default-rc" forces an RC only
	// when no explicit CLI --bump was supplied; an explicit CLI --bump
	// always wins under "default-rc".
	if policy, _ := versionCfg["preReleasePolicy"].(string); policy == "always-rc" || policy == "default-rc" {
		bump, _ := merged["bump"].(string)
		// Valid RC results: "rc" or a valid preRelease label (which implies RC)
		isRC := bump == "rc" || (preReleaseLabelRe.MatchString(bump) && bump != "major" && bump != "minor" && bump != "patch")
		if !isRC && !(policy == "default-rc" && sources["bump"] == sourceCLI) {
			// Enforce by overriding to "rc" to ensure preReleasePolicy is not merely informational.
			// default-rc with an explicit CLI --bump is the one exception: the CLI wins.
			merged["bump"] = "rc"
			if sources["bump"] == sourceCLI {
				sources["bump"] = sourceConfigPolicyOverCLI
			} else {
				sources["bump"] = sourceConfigPreReleasePolicy
			}
		}
	}

	// reviewThreshold: config string > default (no cli flag).
	if v, ok := cfg["reviewThreshold"].(string); ok && v != "" {
		merged["reviewThreshold"] = v
		sources["reviewThreshold"] = sourceLocal
	} else {
		merged["reviewThreshold"] = shipmeta.ShipBuiltInDefaults.ReviewThreshold
		sources["reviewThreshold"] = sourceDefault
	}

	// rebase: cli string > config (bool coerced to "auto"/"skip", string
	// verbatim, or — matching ship.js's unconditional `merged.rebase =
	// cfg.rebase` fallback for any other type — passed through as-is) >
	// default "auto".
	if in.Rebase != "" {
		merged["rebase"] = in.Rebase
		sources["rebase"] = sourceCLI
	} else if v, exists := cfg["rebase"]; exists {
		switch vv := v.(type) {
		case bool:
			if vv {
				merged["rebase"] = "auto"
			} else {
				merged["rebase"] = "skip"
			}
		case string:
			merged["rebase"] = vv
		default:
			// Malformed config (number, object, array, null, ...): JS passes
			// it through verbatim rather than gating on type, so merged and
			// sources must agree that a value was set even when it's not a
			// usable one.
			merged["rebase"] = vv
		}
		sources["rebase"] = sourceLocal
	} else {
		merged["rebase"] = "auto"
		sources["rebase"] = sourceDefault
	}

	// Numeric timing/iteration knobs: config int > default.
	mergeShipInt(merged, sources, "verifyPipelineTimeout", cfg, shipmeta.ShipBuiltInDefaults.VerifyPipelineTimeout)
	mergeShipInt(merged, sources, "verifyPipelineInterval", cfg, shipmeta.ShipBuiltInDefaults.VerifyPipelineInterval)
	mergeShipInt(merged, sources, "verifyPipelineMaxIterations", cfg, shipmeta.ShipBuiltInDefaults.VerifyPipelineMaxIterations)
	mergeShipInt(merged, sources, "awaitRemoteReviewTimeout", cfg, shipmeta.ShipBuiltInDefaults.AwaitRemoteReviewTimeout)
	mergeShipInt(merged, sources, "awaitRemoteReviewInterval", cfg, shipmeta.ShipBuiltInDefaults.AwaitRemoteReviewInterval)
	mergeShipInt(merged, sources, "executeWaveTimeout", cfg, shipmeta.ShipBuiltInDefaults.ExecuteWaveTimeout)
	mergeShipInt(merged, sources, "executeWaveInterval", cfg, shipmeta.ShipBuiltInDefaults.ExecuteWaveInterval)

	// awaitRemoteReviewers: config non-empty array > default.
	if arr, ok := cfg["awaitRemoteReviewers"].([]any); ok && len(arr) > 0 {
		merged["awaitRemoteReviewers"] = anyToStringSlice(arr)
		sources["awaitRemoteReviewers"] = sourceLocal
	} else {
		merged["awaitRemoteReviewers"] = append([]string{}, shipmeta.ShipBuiltInDefaults.AwaitRemoteReviewers...)
		sources["awaitRemoteReviewers"] = sourceDefault
	}

	// execute.commitWaves: config bool > default true, with an
	// invalid-type marker warning consumed by validation.
	merged["executeCommitWaves"] = true
	sources["executeCommitWaves"] = sourceDefault
	if execCfg, ok := cfg["execute"].(map[string]any); ok {
		if v, exists := execCfg["commitWaves"]; exists {
			if b, ok := v.(bool); ok {
				merged["executeCommitWaves"] = b
				sources["executeCommitWaves"] = sourceLocal
			} else {
				merged["commitWavesInvalidType"] = true
			}
		}
	}

	// Pure passthrough flags (no config/default tier in source).
	merged["hasPlan"] = in.HasPlan
	merged["dryRun"] = in.DryRun
	merged["resume"] = in.Resume
	merged["quick"] = in.Quick
	merged["planModeBlocked"] = in.PlanModeBlocked
	merged["hookActivePipeline"] = in.HookActivePipeline
	merged["skipConfigCheck"] = in.SkipConfigCheck
	// openspecChange is not set here: it also depends on the plan's
	// **Source:** header, so shipPrepare resolves it after reading the plan
	// (see resolveShipOpenspecChange).

	// executeDispatchArgs: the CLI argument string the ship skill passes to
	// the execute dispatch (Agent → execute), computed once here so the
	// SKILL.md never has to conditionally interpolate --quality itself.
	// --quality is only included when quality was actually set (see the
	// "quality: cli only" block above, which intentionally omits the key
	// rather than defaulting it) — an unconditional `--quality {flags.quality}`
	// in SKILL.md would otherwise pass a literal empty string to execute.
	var argParts []string
	if q, ok := merged["quality"].(string); ok && q != "" {
		argParts = append(argParts, "--quality", q)
	}
	argParts = append(argParts, "--wave-timeout", fmt.Sprint(merged["executeWaveTimeout"]))
	argParts = append(argParts, "--wave-interval", fmt.Sprint(merged["executeWaveInterval"]))
	// --commit-waves is only forwarded when ship.execute.commitWaves was
	// explicitly configured: cfg here is the [ship] section, so this key is
	// ship.execute.commitWaves, a different TOML path from the top-level
	// [execute] commitWaves that execute itself resolves against. Forwarding
	// the default unconditionally would silently override a user's own
	// top-level execute.commitWaves on every ship run.
	if sources["executeCommitWaves"] == sourceLocal {
		argParts = append(argParts, "--commit-waves", fmt.Sprint(merged["executeCommitWaves"]))
	}
	merged["executeDispatchArgs"] = strings.Join(argParts, " ")

	return merged, sources, stepProblems
}

// mergeShipBool merges a boolean flag using cli(true) > config > default
// precedence, matching mergeFlags' handling of `auto`/`draft`.
func mergeShipBool(merged map[string]any, sources map[string]string, key string, cliVal bool, cfg map[string]any, def bool) {
	if cliVal {
		merged[key] = true
		sources[key] = sourceCLI
		return
	}
	if v, ok := cfg[key].(bool); ok {
		merged[key] = v
		sources[key] = sourceLocal
		return
	}
	merged[key] = def
	sources[key] = sourceDefault
}

// mergeShipInt merges an integer config knob using config > default
// precedence (none of these have a CLI flag in source).
func mergeShipInt(merged map[string]any, sources map[string]string, key string, cfg map[string]any, def int) {
	if v, ok := cfgInt(cfg, key); ok {
		merged[key] = v
		sources[key] = sourceLocal
		return
	}
	merged[key] = def
	sources[key] = sourceDefault
}

// cfgInt reads an integer-valued config field. Config is decoded from JSON,
// so numbers surface as float64; this also accepts a literal int for
// robustness against non-JSON-sourced maps (e.g. test fixtures).
func cfgInt(cfg map[string]any, key string) (int, bool) {
	switch v := cfg[key].(type) {
	case float64:
		return int(v), true
	case int:
		return v, true
	default:
		return 0, false
	}
}

// shipApplyReleaseIntent applies the release intent mode to the resolved
// flags and returns errs and warns with its entries added. Only "off" changes
// anything: the run has no release level, so it removes flags.bump and
// sources.bump. cliBump is the --bump value of the call; localBump is the
// local ship.bump string ("" when unset or not a string). A CLI --bump with
// the pr step in steps is an error. A local ship.bump with no CLI --bump gets
// a warning, also when a version rule replaced it: it is a user value that
// would else go unseen. The built-in default and a version.preRelease or
// version.preReleasePolicy rule are dropped with no message: they are repo
// release settings, and pr_apply ignores them too under "off". A CLI --bump
// with no pr step gets no entry here: the --bump-without-pr check already
// reports it.
func shipApplyReleaseIntent(mode, cliBump, localBump string, steps []string, merged map[string]any, sources map[string]string, errs, warns []string) ([]string, []string) {
	if mode != config.ReleaseIntentOff {
		return errs, warns
	}
	switch {
	case cliBump != "" && slices.Contains(steps, "pr"):
		errs = append(errs, fmt.Sprintf("--bump %q specified but the release intent is %q (%s) — remove --bump, or set [pr] releaseIntent to %q.%s",
			cliBump, config.ReleaseIntentOff, releaseIntentOffCause, config.ReleaseIntentAsk, releaseIntentOffFix))
	case cliBump == "" && localBump != "":
		warns = append(warns, fmt.Sprintf("ship.bump %q is ignored: the release intent is %q (%s).", localBump, config.ReleaseIntentOff, releaseIntentOffCause))
	}
	delete(merged, "bump")
	delete(sources, "bump")
	return errs, warns
}

// sliceContainsStr reports whether ss contains s.
func sliceContainsStr(ss []string, s string) bool {
	for _, v := range ss {
		if v == s {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// --gc short-circuit
// ---------------------------------------------------------------------------

// shipGC implements ship.js's --gc short-circuit (R39): on-demand pruning of
// stale ship/execute/plan/commit state files and sdlc-explore-* tempdirs.
// The caller (shipPrepare) invokes this only after the KD5 gate has already
// passed, matching source order.
//
// ship.js also has an `if (errors.length > 0) { ...write and return... }`
// guard here for CLI arg-parse errors (invalid --ttl-days, rejected
// --preset/--skip/--workspace). That guard has no analogue in this Go tool:
// ShipPrepareIn is already-parsed JSON, not raw argv — TtlDays is a typed
// *int (cannot be a NaN-like value), and --preset/--skip/--workspace have no
// corresponding input fields at all (consistent with this file's existing
// hard-removed-flags convention). So there is nothing for this branch to
// guard against; it is intentionally not ported, not a gap.
func shipGC(cfgRoot, activeRoot string, in ShipPrepareIn) ShipPrepareOut {
	ttlDays := resolveGCTTLDays(cfgRoot, in.TtlDays)

	branchExists := gcBranchExistsFunc(activeRoot)

	rpt, err := state.GC(cfgRoot, state.GCOptions{
		TTL:          time.Duration(ttlDays) * 24 * time.Hour,
		BranchExists: branchExists,
		TempDir:      os.Getenv("SDLC_EXPLORE_TMPDIR_OVERRIDE"),
	})
	if err != nil {
		out := ShipPrepareOut{
			Action:   "gc",
			Errors:   []string{fmt.Sprintf("gc failed: %s", err.Error())},
			Warnings: []string{},
		}
		out.Next = shipPrepareNext(out)
		return out
	}

	report := &ShipGCReport{
		TtlDays:         ttlDays,
		Ship:            bucketGCByPrefix(rpt, "ship"),
		Execute:         bucketGCByPrefix(rpt, "execute"),
		Plan:            bucketGCByPrefix(rpt, "plan"),
		Commit:          bucketGCByPrefix(rpt, "commit"),
		ExploreTempdirs: ShipGCBucket{Deleted: nonNilStrings(rpt.TempdirsDeleted), Kept: nonNilStrings(rpt.TempdirsKept)},
	}

	out := ShipPrepareOut{
		Action:   "gc",
		Report:   report,
		Errors:   []string{},
		Warnings: []string{},
	}
	out.Next = shipPrepareNext(out)
	return out
}

// resolveGCTTLDays resolves --ttl-days per ship.js: CLI value > config
// state.gc.ttlDays (only if a finite number >= 0) > default 7. "state" is
// not a config.ProjectSections entry, so it lives in local.json (same as
// "ship"). A CLI value of 0 is a deliberate "prune immediately" request and
// must be returned verbatim (the nil check below, not a `cliTTL != 0` or
// falsy check, is what makes that possible) — matching ship.js's `typeof
// cli.ttlDays === 'number'` gate, which likewise treats 0 as present, not
// absent.
func resolveGCTTLDays(cfgRoot string, cliTTL *int) int {
	if cliTTL != nil {
		return *cliTTL
	}
	if stateCfg, _ := config.ReadSection(cfgRoot, "state"); stateCfg != nil {
		if gcCfg, ok := stateCfg["gc"].(map[string]any); ok {
			if v, ok := cfgInt(gcCfg, "ttlDays"); ok && v >= 0 {
				return v
			}
		}
	}
	return 7
}

// gcBranchExistsFunc builds a state.GCOptions.BranchExists closure over the
// repo's current local branches (`git branch --list
// --format='%(refname:short)'`), compared by slug.
//
// When no branch list is available — the shell-out fails, or it lists no
// branch at all (an unborn HEAD) — every branch is treated as live. GC then
// deletes nothing for branch reasons; TTL pruning of older files for a live
// branch still applies. Treating unknown liveness as "gone" would delete
// every state file on a single git failure. The returned func is never nil,
// because the dry-run callers read a nil func as "branch gone".
func gcBranchExistsFunc(activeRoot string) func(slug string) bool {
	out, err := execx.Run("git", []string{"branch", "--list", "--format=%(refname:short)"}, execx.Options{Dir: activeRoot})
	live := map[string]bool{}
	if err == nil {
		for _, line := range strings.Split(out, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			live[state.SlugifyBranch(line)] = true
		}
	}
	if len(live) == 0 {
		return func(string) bool { return true }
	}
	return func(slug string) bool {
		return live[slug]
	}
}

// bucketGCByPrefix filters a state.GCReport's flat Deleted/Kept path lists
// down to the entries whose basename starts with "<prefix>-", matching
// ship.js's per-prefix gcStateFiles({prefix: ...}) calls.
func bucketGCByPrefix(rpt *state.GCReport, prefix string) ShipGCBucket {
	return ShipGCBucket{
		Deleted: filterPathsByPrefix(rpt.Deleted, prefix),
		Kept:    filterPathsByPrefix(rpt.Kept, prefix),
	}
}

func filterPathsByPrefix(paths []string, prefix string) []string {
	out := []string{}
	needle := prefix + "-"
	for _, p := range paths {
		if strings.HasPrefix(filepath.Base(p), needle) {
			out = append(out, p)
		}
	}
	return out
}

// nonNilStrings coalesces a nil slice to an empty one so JSON marshaling
// emits [] instead of null. gcTempdirs (unlike GC's own Deleted/Kept, which
// it always initializes) returns nil, nil on a ReadDir error and builds its
// results by append from nil otherwise, so a zero-match sweep would
// otherwise serialize as null — ship.js's gcTempdirs always emits {deleted:
// [], kept: []}.
func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// ---------------------------------------------------------------------------
// ship_verify_side_effect
// ---------------------------------------------------------------------------

// shipPRForBranch is a seam over ghx.PRForBranch so tests can stub PR
// lookups without a real gh binary or a live PR.
var shipPRForBranch = ghx.PRForBranch

// shipHeadSHA returns the current HEAD commit sha, matching the `git
// rev-parse HEAD` pattern already used by commit.go's commitApply. gitx has
// no equivalent helper (and is out of this task's edit scope), so this
// shells out directly via execx, the same chokepoint gitx itself uses.
func shipHeadSHA(dir string) (string, error) {
	out, err := execx.Run("git", []string{"rev-parse", "HEAD"}, execx.Options{Dir: dir})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// shipSideEffectEntry returns the sideEffects journal entry for step, if
// data["sideEffects"] holds one.
func shipSideEffectEntry(data map[string]any, step string) (map[string]any, bool) {
	journal, _ := data["sideEffects"].(map[string]any)
	if journal == nil {
		return nil, false
	}
	entry, ok := journal[step].(map[string]any)
	return entry, ok
}

// shipSideEffectRef returns the ref recorded in step's journal entry, if
// any.
func shipSideEffectRef(data map[string]any, step string) (string, bool) {
	entry, ok := shipSideEffectEntry(data, step)
	if !ok {
		return "", false
	}
	ref, _ := entry["ref"].(string)
	return ref, ref != ""
}

// shipRecordSideEffect writes a {kind, ref, verifiedAt} entry into
// data["sideEffects"][step], creating the journal map on first use. step is
// the journal key from shipSideEffectKey ("commit", "commit#2"). Callers
// must only call this when the side effect is confirmed landed: an entry's
// mere presence is the "verified" signal shipStateBeginStep's alreadyDone
// check (ship_state.go) relies on — recording an unverified observation
// here would make that check lie.
func shipRecordSideEffect(data map[string]any, step, kind, ref string, verifiedAt time.Time) {
	journal, _ := data["sideEffects"].(map[string]any)
	if journal == nil {
		journal = map[string]any{}
	}
	journal[step] = map[string]any{
		"kind":       kind,
		"ref":        ref,
		"verifiedAt": verifiedAt.UTC().Format(time.RFC3339),
	}
	data["sideEffects"] = journal
}

// shipSoftFindState resolves the ship state for activeRoot's current branch,
// for sideEffects journal read/write. Unlike shipFindState (ship_state.go),
// an unresolvable branch or a missing state file is not an error here: it
// returns nil, and the caller treats that as "nothing to persist against."
// ship_verify_side_effect must stay usable standalone (e.g. right after
// commit_apply/pr_apply, before any ship_state init has run for this
// branch) — the 4 pre-existing tests for the "tag" kind rely on exactly
// this soft-fail behavior, since none of them set up a ship state fixture.
func shipSoftFindState(root, activeRoot string) *state.State {
	branch, err := gitx.CurrentBranch(activeRoot)
	if err != nil || branch == "" {
		return nil
	}
	st, err := state.Find(root, "ship", branch)
	if err != nil || st == nil {
		return nil
	}
	return st
}

// shipVerifySideEffect ports and generalizes verifySideEffect from
// scripts/skill/ship.js. It deliberately performs no KD5 config-version
// check, matching source (the verify-side-effect subcommand short-circuits
// main() before any config/gh setup).
//
// Beyond the original single "version"->tag check, this also verifies "pr"
// (does an open PR exist for the branch) and "commit" (has HEAD advanced to
// a known sha), and persists every landed observation into the ship state's
// sideEffects journal (root/activeRoot both resolve via RegisterShipTools,
// mirroring ship_prepare's dual-root pattern) so a resumed pipeline can
// tell, via ship_state's begin-step alreadyDone flag, that a step's side
// effect already landed before a crash/restart. A step with no entry in
// shipStepSideEffects (e.g. "version", now folded into the pr step's
// diagnostics) is reported as landed with reason "no-side-effect" via the
// hasSideEffect check below.
//
// "commit" (kind "sha") has no natural caller-supplied comparison value the
// way "tag" does in ship.js — ship.js's tag check always takes an explicit
// --expected tag computed by the version step itself. Two modes are
// supported, chosen by whether Expected is supplied:
//   - Expected given: landed = (HEAD sha == Expected) — the write path,
//     called right after a commit with the sha the caller just produced,
//     mirroring the tag kind exactly.
//   - Expected omitted: landed = (HEAD sha == the previously journaled
//     ref for this step), the literal "checks HEAD sha vs the previously
//     recorded sha" resume-path check. With no journal entry either,
//     there is nothing to confirm against, so landed is false — recording
//     an ambient HEAD sha as "verified" on a bare bootstrap call would let
//     a resumed pipeline believe a commit step landed when it may never
//     have run at all.
//
// A journal entry is written (or refreshed) only when landed is true, for
// both kinds: an entry's presence is meant to mean "verified", and only
// writing on success keeps that invariant, and keeps repeated resume-time
// checks stable once a step is confirmed (no flip-flopping).
func shipVerifySideEffect(root, activeRoot string, in ShipVerifySideEffectIn, now func() time.Time) (ShipVerifySideEffectOut, error) {
	kind, hasSideEffect := shipStepSideEffects[in.Step]
	if !hasSideEffect {
		return ShipVerifySideEffectOut{
			Step:   in.Step,
			Landed: true,
			Reason: "no-side-effect",
			Next:   "No side effect to verify. Proceed to the next pipeline step.",
		}, nil
	}

	st := shipSoftFindState(root, activeRoot)
	// The journal key names the steps[] entry being verified, so the two
	// commit steps of the default pipeline get separate entries.
	key := in.Step
	if st != nil {
		key = shipSideEffectKey(st.Data, in.Step)
	}

	var landed bool
	var ref string

	switch kind {
	case "pr":
		// Only an open PR counts. With no open PR, gh pr view falls back to
		// the branch's newest closed or merged PR, which an earlier run on a
		// reused branch may have left behind.
		meta := shipPRForBranch(activeRoot)
		if meta.Exists && meta.State == "OPEN" {
			landed = true
			ref = fmt.Sprintf("#%d", meta.Number)
		}

	case "sha":
		headSHA, err := shipHeadSHA(activeRoot)
		if err != nil {
			return ShipVerifySideEffectOut{}, &mcpserver.InfraError{
				Msg:        fmt.Sprintf("git rev-parse HEAD: %s", err.Error()),
				Suggestion: "Inspect the worktree at the resolved active root with git status — HEAD may be unborn or the git directory corrupt. Resolve it, then retry ship_verify_side_effect.",
				Cause:      err,
			}
		}
		switch {
		case in.Expected != "":
			landed = headSHA == in.Expected
		case st != nil:
			if prevRef, ok := shipSideEffectRef(st.Data, key); ok {
				landed = headSHA == prevRef
			}
		}
		if landed {
			ref = headSHA
		}
	}

	if landed && st != nil {
		shipRecordSideEffect(st.Data, key, kind, ref, now())
		if err := state.Write(st); err != nil {
			return ShipVerifySideEffectOut{}, &mcpserver.InfraError{
				Msg:        fmt.Sprintf("write ship state: %s", err.Error()),
				Suggestion: "Check write permission on the ship state file for this branch under " + paths.DataDir + "/runs/ and free disk space on the project root, then retry ship_verify_side_effect.",
				Cause:      err,
			}
		}
	}

	var expected *string
	if in.Expected != "" {
		expected = &in.Expected
	}

	next := "Side effect not yet landed. Retry or investigate."
	if landed {
		next = "Side effect verified. Proceed to the next pipeline step."
	}

	return ShipVerifySideEffectOut{
		Step:       in.Step,
		SideEffect: kind,
		Landed:     landed,
		Expected:   expected,
		Next:       next,
	}, nil
}

// ---------------------------------------------------------------------------
// Report data (R9)
// ---------------------------------------------------------------------------

// ShipReportData is a report-ready aggregate of a ship state's raw Data map,
// computed server-side so the calling LLM can render the final ship report
// without re-deriving step counts, duration, decisions, or bump provenance
// from raw state. Attached by ship_state's "read" action (ship_state.go)
// under the "reportData" key.
type ShipReportData struct {
	// Version is the resolved release version. Ship state never records
	// one: the "version" step's release diagnostics are folded into the pr
	// step and not written back here (see shipStepSideEffects' comment
	// above), so this is always "" today. Left for a future task to
	// populate once/if a resolved release version is persisted to state.
	Version          string            `json:"version"`
	Bump             string            `json:"bump"`
	BumpSource       string            `json:"bumpSource"`
	PreRelease       string            `json:"preRelease,omitempty"`
	PreReleasePolicy string            `json:"preReleasePolicy,omitempty"`
	StepsTotal       int               `json:"stepsTotal"`
	StepsCompleted   int               `json:"stepsCompleted"`
	StepsPending     int               `json:"stepsPending"`
	StepsSkipped     int               `json:"stepsSkipped"`
	StepsFailed      int               `json:"stepsFailed"`
	Duration         string            `json:"duration,omitempty"`
	Decisions        []string          `json:"decisions"`
	DeferredFindings int               `json:"deferredFindings"`
	BinaryVersion    map[string]string `json:"binaryVersion"`
	// ReviewLedger accounts for every review finding: total is the review's
	// own count, and each finding should be either fixed or deferred. It is
	// nil (JSON null) when no review total was recorded, or when data.healing
	// is not an object; ReviewLedgerNote then says why, and a healing value
	// that is not an object also adds one entry in Warnings.
	ReviewLedger     *ShipReviewLedger `json:"reviewLedger"`
	ReviewLedgerNote string            `json:"reviewLedgerNote,omitempty"`
	// Healing is data.healing verbatim, or an empty map when absent or not
	// an object.
	Healing map[string]any `json:"healing"`
	// InstructionSummary counts the instruction records of the run. Its lines
	// are [] when no record failed, did not run or was decided. A damaged
	// instructions key gives a zero summary and one entry in Warnings.
	InstructionSummary instrSummaryOut `json:"instructionSummary"`
	Warnings           []string        `json:"warnings,omitempty"`
}

// ShipReviewLedger is the review-finding account built from data.healing
// and data.deferredFindings. Fixed counts only data.healing.fixed records
// with origin "local-review", because PR-comment fixes are not part of the
// review's total. Deferred counts every data.deferredFindings entry that
// deferredFixedInRun does not skip, grouped by reason. Unaccounted is
// Total - Fixed - deferred and is never clamped: a negative value is
// reported as is, since it means records disagree.
type ShipReviewLedger struct {
	Total            int            `json:"total"`
	Fixed            int            `json:"fixed"`
	DeferredByReason map[string]int `json:"deferredByReason"`
	Unaccounted      int            `json:"unaccounted"`
}

// shipReviewLedgerNote explains a null reviewLedger in reportData.
const shipReviewLedgerNote = "review did not run or its total was not recorded"

// deferredFixedInRun reports whether a data.deferredFindings entry carries
// fixedInRun:true, which healing_record sets when the fix pass fixed the
// finding. The fix is counted under data.healing.fixed, so the review ledger,
// the report count, the ship report list and the execute report list skip
// such an entry (through this function and openDeferred). The read response
// array and the dashboard review queue do not use it. A missing or non-bool
// fixedInRun is false.
func deferredFixedInRun(m map[string]any) bool {
	fixed, _ := m["fixedInRun"].(bool)
	return fixed
}

// openDeferred returns the entries of a data.deferredFindings list that
// deferredFixedInRun does not skip, in their original order. An entry that is
// not an object is kept, because only an object can carry fixedInRun. The
// result is never nil.
func openDeferred(raw []any) []any {
	open := make([]any, 0, len(raw))
	for _, entry := range raw {
		if m, ok := entry.(map[string]any); ok && deferredFixedInRun(m) {
			continue
		}
		open = append(open, entry)
	}
	return open
}

// shipBuildReviewLedger computes the review ledger from a ship state's Data
// map. It returns nil when data.healing.reviewTotal holds no integer total.
// A deferredFindings entry without a reason predates the reason field; such
// entries were all below-threshold deferrals, so they are counted there.
func shipBuildReviewLedger(healing map[string]any, deferredFindings []any) *ShipReviewLedger {
	reviewTotal, _ := healing["reviewTotal"].(map[string]any)
	total, ok := healingInt(reviewTotal["total"])
	if !ok {
		return nil
	}
	fixedRecords, _ := healing["fixed"].([]any)
	fixed := 0
	for _, f := range fixedRecords {
		if m, ok := f.(map[string]any); ok && m["origin"] == healingOriginLocal {
			fixed++
		}
	}
	byReason := map[string]int{}
	deferred := 0
	for _, entry := range deferredFindings {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if deferredFixedInRun(m) {
			continue // counted under fixed by its healing_record
		}
		byReason[deferredReason(m)]++
		deferred++
	}
	return &ShipReviewLedger{
		Total:            total,
		Fixed:            fixed,
		DeferredByReason: byReason,
		Unaccounted:      total - fixed - deferred,
	}
}

// shipBuildReportData computes ShipReportData from a ship state's raw Data
// map (as written by shipPrepare/shipStateInit and mutated by shipState's
// action handlers). data has always round-tripped through JSON by the time
// a "read" happens (state.Find unmarshals the state file), so nested values
// are map[string]any/[]any rather than the concrete Go types they started
// as (map[string]string, version.BuildInfo, ...) — every lookup below type-
// asserts defensively and falls back to the zero value instead of panicking
// when a key is absent (e.g. state created via the "init" action, which
// never sets sources/versionCfg/binaryVersion — only shipPrepare does).
func shipBuildReportData(data map[string]any, now time.Time) ShipReportData {
	flags, _ := data["flags"].(map[string]any)
	sources, _ := data["sources"].(map[string]any)
	versionCfg, _ := data["versionCfg"].(map[string]any)

	bump, _ := flags["bump"].(string)
	bumpSource, _ := sources["bump"].(string)
	preRelease, _ := versionCfg["preRelease"].(string)
	preReleasePolicy, _ := versionCfg["preReleasePolicy"].(string)

	var total, completed, pending, skipped, failed int
	for _, s := range shipStepsSlice(data) {
		sm, ok := s.(map[string]any)
		if !ok {
			continue
		}
		total++
		switch sm["status"] {
		case "completed":
			completed++
		case "skipped":
			skipped++
		case "failed":
			failed++
		default: // "pending", "in_progress", or any unrecognized status
			pending++
		}
	}

	duration := ""
	if startedAt, ok := data["startedAt"].(string); ok && startedAt != "" {
		end := now.UTC().Format(time.RFC3339)
		if completedAt, ok := data["pipelineCompletedAt"].(string); ok && completedAt != "" {
			end = completedAt
		}
		if d, ok := pipeline.Duration(startedAt, end); ok {
			duration = pipeline.Humanize(d)
		}
	}

	decisionsRaw, _ := data["decisions"].([]any)
	decisions := make([]string, 0, len(decisionsRaw))
	for _, entry := range decisionsRaw {
		dm, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		step, _ := dm["step"].(string)
		text, _ := dm["decision"].(string)
		decisions = append(decisions, fmt.Sprintf("%s: %s", step, text))
	}

	deferredFindings, _ := data["deferredFindings"].([]any)

	binaryVersion := map[string]string{}
	if bv, ok := data["binaryVersion"].(map[string]any); ok {
		for k, v := range bv {
			if s, ok := v.(string); ok {
				binaryVersion[k] = s
			}
		}
	}

	instrSum, warnings := instrSummary(data)

	healing, healingErr := shipDataHealing(data)
	var ledger *ShipReviewLedger
	ledgerNote := ""
	if healingErr != nil {
		healing = map[string]any{}
		ledgerNote = healingErr.Error()
		warnings = append(warnings, "Review ledger not built: "+healingErr.Error()+".")
	} else if ledger = shipBuildReviewLedger(healing, deferredFindings); ledger == nil {
		ledgerNote = shipReviewLedgerNote
	}

	return ShipReportData{
		InstructionSummary: instrSum,
		Warnings:           warnings,
		Bump:               bump,
		BumpSource:         bumpSource,
		PreRelease:         preRelease,
		PreReleasePolicy:   preReleasePolicy,
		StepsTotal:         total,
		StepsCompleted:     completed,
		StepsPending:       pending,
		StepsSkipped:       skipped,
		StepsFailed:        failed,
		Duration:           duration,
		Decisions:          decisions,
		DeferredFindings:   len(openDeferred(deferredFindings)),
		BinaryVersion:      binaryVersion,
		ReviewLedger:       ledger,
		ReviewLedgerNote:   ledgerNote,
		Healing:            healing,
	}
}

// ---------------------------------------------------------------------------
// Registration
// ---------------------------------------------------------------------------

// RegisterShipTools registers the ship_prepare and ship_verify_side_effect
// tools.
func RegisterShipTools(s *mcpserver.Server) {
	mcpserver.Register(s, "ship_prepare",
		"Merge ship CLI flags with ship config, validate the resolved pipeline (pure checks only — no gh-auth or openspec-aware step computation), and initialize ship execution state. The state file's steps[] holds one entry per configured step; when review is a configured step, it also holds a pending received-review entry with a condition key right after review. pipelineDisplay shows the same rows; flags.steps does not list received-review. ship.steps and ship.quick are tables of true/false per step; the plugin fixes the step order. An old list shape, a non-boolean value or a duplicate --steps name is reported in errors with the fix. Each state write deletes every older ship-<branch-slug>-*.json file of the branch that is not kept; prunedOrphans lists the files that this call deleted (a failed delete is not listed). Kept: a completed run that is not a dry-run, and a run that is not a dry-run whose sessionId differs from the sessionId of this call when both are non-empty. GC (state.gc.ttlDays) deletes a kept file later. When the planFile has an **OpenSpec-Staging:** header, it first creates and git-adds openspec/changes/<name>/ of the active worktree, before the state file is written; a failure is reported in errors and no state file is written. A plan with an **OpenSpec-Create:** line and no **OpenSpec-Staging:** or **OpenSpec-Saved:** line, or with such a line and an OpenSpec Appendix that starts with [TBD, is refused in errors before any write. A planFile that is a preplan topic file, or that has no \"### Task N: <title>\" heading outside a code fence, gives two entries in the errors field (the message, then the fix), and the call writes nothing. A planFile that cannot be read, that is not a regular file, or that is over "+maxPlanFileText+", gives one entry in the warnings field (the path, the cause and the next step), and the call continues: a wrong path must not stop a real plan, and execute_state wave-compute, which needs the plan text, returns an error later. A relative planFile resolves against the active worktree. A staging folder whose stage.json names another plan is refused in errors, and no file changes. When an OpenSpec change is named, it warns about each capability spec that another active or staged change also edits, and stores HEAD as openspecBaseHead in the state file (not on dryRun); a failed git rev-parse HEAD adds a warning and stores no key. "+materializeReadText("<name>")+" With dryRun it only reports the change in openspec with materialized \"dry-run\" and changes nothing. Reads the [instructions] section of the team, project local and user-level config. A config problem adds one errors entry. Seeds one pending record for each instruction of the run. Returns t3ThreadId (the T3 Code thread id of the server process) only in a T3 Code thread; the ship skill opens the run panel only when it is present. Reads [pr] releaseIntent of .sdlc-v2/config.toml, and [version] when that key is absent. Returns releaseIntentMode (\"ask\" when neither turns releases off). With \"off\": a CLI --bump with the pr step is refused in errors; a local ship.bump is ignored with a warning; flags.bump is dropped; the state file stores releaseIntentMode for --resume. A read error or a value other than \"ask\"/\"off\" adds one errors entry.",
		mcpserver.Annotations{
			Title:       "Prepare ship pipeline run",
			ReadOnly:    false,
			Destructive: true,
			Idempotent:  false,
			OpenWorld:   true,
		},
		func(ctx mcpserver.Ctx, in ShipPrepareIn) (ShipPrepareOut, error) {
			root, err := worktree.MainRoot()
			if err != nil {
				return ShipPrepareOut{}, &mcpserver.InfraError{
					Msg:        fmt.Sprintf("resolve project root: %s", err.Error()),
					Suggestion: "Run ship_prepare from inside a git repository (or one of its worktrees) so the main root can be resolved, then retry.",
					Cause:      err,
				}
			}
			activeRoot, err := worktree.ActiveRoot()
			if err != nil {
				activeRoot = root
			}
			return shipPrepare(root, activeRoot, in)
		},
	)

	mcpserver.Register(s, "ship_verify_side_effect",
		"Verify that a ship pipeline step's expected side effect (a PR or commit sha) actually landed, and record it in the ship state's sideEffects journal for idempotent resume.",
		mcpserver.Annotations{
			Title:      "Verify ship step side effect",
			ReadOnly:   true,
			Idempotent: true,
			OpenWorld:  true,
		},
		func(ctx mcpserver.Ctx, in ShipVerifySideEffectIn) (ShipVerifySideEffectOut, error) {
			root, err := worktree.MainRoot()
			if err != nil {
				return ShipVerifySideEffectOut{}, &mcpserver.InfraError{
					Msg:        fmt.Sprintf("resolve project root: %s", err.Error()),
					Suggestion: "Run ship_verify_side_effect from inside a git repository (or one of its worktrees) so the main root can be resolved, then retry.",
					Cause:      err,
				}
			}
			activeRoot, err := worktree.ActiveRoot()
			if err != nil {
				activeRoot = root
			}
			return shipVerifySideEffect(root, activeRoot, in, time.Now)
		},
	)
}
