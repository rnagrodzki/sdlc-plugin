// Package config reads and writes the sdlc plugin's two configuration files
// — .sdlc-v2/config.toml (project-level, committed) and .sdlc-v2/local.toml
// (user-local, gitignored) — anchored at the main worktree root. Local
// sections are additionally merged with an optional user-level file (see
// UserConfigPath) shared across every project on the machine — the project
// file wins on any key both files set.
//
// This is a clean v5-only implementation: pre-v5 config layouts (individual
// per-section files, schemaVersion-stamped configs) are refused with an
// error naming the "migrate" tool. No legacy fallback readers exist here;
// legacy-to-v5 migration is the migrate engine's responsibility (see
// internal/configmigrate).
//
// Section routing follows the JS precedent (scripts/lib/config.js):
// ProjectSections (version, jira, commit, pr, git, plan, execute, harden) live in
// config.toml; all other sections (ship, review, receivedReview, workspace,
// automation, …) live in local.toml. One exception: [instructions] is in
// LocalSections and AllowedProjectKeys, so it is valid in both files, and
// ReadInstructions (instructions.go) reads and merges it from config.toml,
// local.toml and the user-level file. A write of the section through
// WriteSection still goes to local.toml.
package config

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"

	version "github.com/rnagrodzki/sdlc-plugin"
	"github.com/rnagrodzki/sdlc-plugin/internal/fsx"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// ErrNotFound is returned when no config file exists at the expected path.
var ErrNotFound = errors.New("config: not found")

// ErrLegacyLayout matches (errors.Is) the refusal that a project read returns
// when it finds a legacy config layout: a legacy marker file, or a
// config.toml with a schemaVersion field. The refusal text says to run /setup.
var ErrLegacyLayout = errors.New("config: legacy config layout")

// legacyLayoutError is a legacy-layout refusal. Its text is msg; errors.Is
// matches it to ErrLegacyLayout.
type legacyLayoutError struct{ msg string }

func (e *legacyLayoutError) Error() string        { return e.msg }
func (e *legacyLayoutError) Is(target error) bool { return target == ErrLegacyLayout }

// ProjectSections is the set of section names that live in the project
// config (.sdlc-v2/config.toml). All other sections live in the local config
// (.sdlc-v2/local.toml).
var ProjectSections = map[string]bool{
	"version": true,
	"jira":    true,
	"commit":  true,
	"pr":      true,
	"git":     true,
	"plan":    true,
	"execute": true,
	"harden":  true,
}

// LocalSections is the set of section names that live in the local config
// (.sdlc-v2/local.toml), taken from the top-level properties of
// plugins/sdlc/schemas/sdlc-local.schema.json. The schema's integer
// "version" property is left out: it is the file's schema version, not a
// section, and the "version" section routes to config.toml.
// TestLocalSchemaSync keeps this set in sync with the schema file.
var LocalSections = map[string]bool{
	"review":         true,
	"planStyle":      true,
	"style":          true,
	"ship":           true,
	"receivedReview": true,
	"github":         true,
	"executePrefs":   true,
	"workspace":      true,
	"automation":     true,
	"dashboard":      true,
	"research":       true,
	// instructions is also in AllowedProjectKeys, never in ProjectSections:
	// ReadInstructions reads and merges it from all three config files.
	"instructions": true,
}

// Quiet suppresses config-read tracing to stderr when set to true.
// Safe to set before the first Read/ReadSection call. Tracing never
// writes to stdout — this binary is an MCP stdio server, and one stray
// stdout byte corrupts the protocol.
var Quiet bool

// traced tracks absolute paths that have already been traced this process
// to avoid duplicate log lines.
var traced = make(map[string]bool)

// resetTrace clears the per-path deduplication set. Used by tests.
func resetTrace() {
	traced = make(map[string]bool)
}

// traceRead emits a single-line trace to stderr for a config file access.
// Deduplicates per absolute path. Suppressed when Quiet is true.
func traceRead(absPath string, status string) {
	if Quiet {
		return
	}
	if traced[absPath] {
		return
	}
	traced[absPath] = true
	fmt.Fprintf(os.Stderr, "[sdlc:config] %s %s\n", status, absPath)
}

// legacyMarkers are relative paths (from main worktree root) whose
// existence signals a pre-v5 config layout.
var legacyMarkers = []string{
	filepath.Join(".claude", "sdlc.json"),
	filepath.Join(".claude", "version.json"),
	filepath.Join(paths.LegacyDataDir, "jira-config.json"),
	filepath.Join(paths.LegacyDataDir, "ship-config.json"),
	filepath.Join(paths.LegacyDataDir, "review.json"),
	filepath.Join(".claude", "review.json"),
	// .sdlc-v2/config.json itself: a v0 (JSON-era) project's config file,
	// left behind in the CURRENT data dir by the pre-TOML layout. Without
	// this marker, a project stuck on config.json (config.toml absent) is
	// indistinguishable from a fresh project with no config at all.
	filepath.Join(paths.DataDir, paths.LegacyConfigJSONFile),
}

// detectLegacy checks for pre-v5 config files. Returns an error naming
// the migrate tool when any legacy marker is found, nil otherwise.
func detectLegacy(mainRoot string) error {
	for _, marker := range legacyMarkers {
		p := filepath.Join(mainRoot, marker)
		if _, err := os.Stat(p); err == nil {
			return &legacyLayoutError{msg: fmt.Sprintf(
				"config: legacy config layout detected (%s exists); run /setup to initialize TOML config",
				marker,
			)}
		}
	}
	return nil
}

// AutomationSection controls per-step automation behavior and review-fix
// loop settings.
//
// Mode determines the default for steps not listed in Steps:
//   - "supervised" (default): unlisted steps require confirmation ("confirm")
//   - "unattended": unlisted steps run automatically ("auto")
//
// ReviewFixIterations is the maximum number of review-fix iterations
// (default 3, matching verifyPipelineMaxIterations).
//
// ReviewFixSeverityThreshold is the minimum severity that triggers a fix
// attempt (default "high").
//
// Steps maps individual step names to "auto" or "confirm", overriding
// the Mode default for that step.
//
// Drift configures the rate-based thresholds execute_state uses to decide
// when a wave's error/warning rate is severe enough to halt an unattended
// run (KD-3). Report configures the end-of-run execution report
// (KD-11). Push configures whether a feature-branch git push is
// auto-approved without a manual confirmation pause (KD-1); a default-branch
// (main/master) push is never auto-approved regardless of this setting — see
// PushConfig. All three are optional; nil means "use documented defaults"
// and is filled in by applyAutomationDefaults.
type AutomationSection struct {
	Mode                       string            `json:"mode" toml:"mode"`
	ReviewFixIterations        int               `json:"reviewFixIterations" toml:"reviewFixIterations"`
	ReviewFixSeverityThreshold string            `json:"reviewFixSeverityThreshold" toml:"reviewFixSeverityThreshold"`
	Steps                      map[string]string `json:"steps,omitempty" toml:"steps,omitempty"`
	Drift                      *DriftConfig      `json:"drift,omitempty" toml:"drift,omitempty"`
	Report                     *ReportConfig     `json:"report,omitempty" toml:"report,omitempty"`
	Push                       *PushConfig       `json:"push,omitempty" toml:"push,omitempty"`
}

// DriftConfig controls the rate-based thresholds used to decide when a
// wave's error or warning rate is severe enough to halt an unattended run.
//
// MaxErrorRate and MaxWarningRate are fractions of total tasks in the run
// (0.0-1.0). MinErrorFloor is a minimum absolute error count that always
// applies regardless of MaxErrorRate, so a small plan isn't held to an
// unreachable fractional threshold — e.g. with MinErrorFloor 2, a 4-task
// plan tolerates up to 2 errors even though 0.15*4 rounds down to 0.
//
// The threshold a caller compares actual error/warning counts against is
// computed as max(MinErrorFloor, ceil(MaxErrorRate * totalTasks)) — see
// KD-3; that computation is not implemented in this package.
//
// Known limitation: these are plain value types, so applyAutomationDefaults
// cannot distinguish an explicit zero from an absent key — an explicit
// maxErrorRate:0 or maxWarningRate:0 in local.json is silently replaced by
// the compiled default (0.15 / 0.40 respectively). Same caveat as
// PushConfig.FeatureBranchAutoApprove.
type DriftConfig struct {
	MaxErrorRate   float64 `json:"maxErrorRate" toml:"maxErrorRate"`
	MaxWarningRate float64 `json:"maxWarningRate" toml:"maxWarningRate"`
	MinErrorFloor  int     `json:"minErrorFloor" toml:"minErrorFloor"`
}

// ReportConfig controls whether and how an execution report is emitted at
// the end of a run (KD-11). Format is "md" or "json"; any other value is
// clamped to "md" by applyAutomationDefaults.
type ReportConfig struct {
	Enabled bool   `json:"enabled" toml:"enabled"`
	Format  string `json:"format" toml:"format"`
}

// PushConfig controls whether a feature-branch git push during ship is
// auto-approved without a manual confirmation pause (KD-1). A default-branch
// (main/master) or [git] baseBranch push is never auto-approved by this
// setting — ship.go's push gate rejects it server-side; only the base branch
// name comes from config.
//
// Known limitation shared with DriftConfig.MaxWarningRate: FeatureBranchAutoApprove
// is a plain bool, so its zero value can't distinguish an explicit "false"
// from an absent key. applyAutomationDefaults forces it true whenever Mode
// is "unattended", even if the config explicitly set it to false.
type PushConfig struct {
	FeatureBranchAutoApprove bool `json:"featureBranchAutoApprove" toml:"featureBranchAutoApprove"`
}

// StepMode returns the effective automation mode for the given step:
// the value from Steps if present, otherwise the default derived from Mode
// (supervised → "confirm", unattended → "auto").
func (a *AutomationSection) StepMode(step string) string {
	if a.Steps != nil {
		if m, ok := a.Steps[step]; ok {
			return m
		}
	}
	if a.Mode == "unattended" {
		return "auto"
	}
	return "confirm"
}

// VersionSection controls the version skill's behaviour via three
// independently toggleable release paths — tag, versionFile, changelog —
// that share only bump policy (PreRelease, PreReleasePolicy) and delivery
// Method. Each path is enabled or disabled explicitly; a missing
// sub-object means that path is disabled ({Enabled: false}), never an
// ambiguous default.
//
// Method controls how the versionFile and changelog paths deliver their
// writes when enabled. One of:
//   - "push" (default): commit and push directly to main.
//   - "pr": open a release PR instead of pushing directly to main.
//   - "push-with-secret": deprecated alias for "push". release-on-main.cjs
//     and promote-release.cjs (the scripts that read Method) normalize it
//     to "push" before running; it no longer selects distinct behavior.
//     See PushAuth for the secret-name rewrite it used to gate, which is
//     now independent of Method (R10).
//
// PreRelease is the default pre-release label applied when no explicit
// base bump or --pre is given.
//
// PreReleasePolicy controls whether pr_prepare suggests a
// release-candidate build instead of a final release, when the caller
// hasn't said otherwise (e.g. under --auto). One of:
//   - "always-rc": always suggest an RC, regardless of whether the bump
//     target already has RC tags.
//   - "default-rc": suggest an RC by default, like "always-rc", but an
//     explicit CLI --bump overrides it to a final release when /ship runs.
//   - "continue-rc" (default): suggest an RC only when the bump target
//     already has one or more existing RC tags — i.e. once a version has
//     an RC out, staying in RC mode is the safer default until something
//     explicitly asks for the final release.
//   - "never": never suggest an RC.
//
// This is a breaking config shape: the old flat shape (top-level "mode",
// string "versionFile", "changelogMethod"/"changelog" boolean,
// "rcAutoContinue" boolean) is rejected outright by parseVersionSection —
// there is no backward-compat reader. Run /setup --only version to
// migrate.
type VersionSection struct {
	PreRelease       string                 `json:"preRelease" toml:"preRelease"`
	PreReleasePolicy string                 `json:"preReleasePolicy" toml:"preReleasePolicy"`
	Method           string                 `json:"method" toml:"method"`
	Tag              VersionTagConfig       `json:"tag" toml:"tag"`
	VersionFile      VersionFileConfig      `json:"versionFile" toml:"versionFile"`
	Changelog        VersionChangelogConfig `json:"changelog" toml:"changelog"`
	PushAuth         PushAuth               `json:"pushAuth" toml:"pushAuth"`

	// ReleasesOff is derived by parseVersionSection through VersionReleasesOff.
	// It is never read from the file, so it has no TOML key.
	ReleasesOff bool `json:"-" toml:"-"`
}

// VersionTagConfig is the tag release path: creating a git tag (and GitHub
// Release) on version bump. Prefix is prepended to the tag name (e.g. "v").
type VersionTagConfig struct {
	Enabled bool   `json:"enabled" toml:"enabled"`
	Prefix  string `json:"prefix" toml:"prefix"`
}

// VersionFileConfig is the version-file release path: writing the bumped
// version into a tracked file. Path is relative to the main worktree root.
// FileType names its format (package.json, cargo.toml, pyproject.toml,
// pubspec.yaml, plugin.json, version-file).
type VersionFileConfig struct {
	Enabled  bool   `json:"enabled" toml:"enabled"`
	Path     string `json:"path" toml:"path"`
	FileType string `json:"fileType" toml:"fileType"`
	// ReleaseCommit makes the version file at each release tag name the tag
	// version: a tag goes on a release commit off main, except a final tag of
	// the "push" method, which stays on the bump commit. Needs Enabled and
	// Tag.Enabled (see ReleaseCommitPairRule).
	ReleaseCommit bool `json:"releaseCommit" toml:"releaseCommit"`
}

// VersionChangelogConfig is the changelog release path: prepending a
// release entry to a changelog file. When Enabled is true and File is
// unset, File defaults to "CHANGELOG.md".
type VersionChangelogConfig struct {
	Enabled bool   `json:"enabled" toml:"enabled"`
	File    string `json:"file" toml:"file"`
}

// PushAuth configures an alternate CI push-authentication secret (R10).
// SecretName names the repo secret — holding a GitHub App-issued token (or
// PAT) with Contents, Pull requests and Actions read/write permissions and
// bypass privileges on the repo's
// branch-protection rulesets — that scaffold_ci substitutes for the default
// RELEASE_TOKEN fallback in release-on-main.yml and promote-release.yml.
// The rewrite fires whenever SecretName is set to
// anything other than the default "RELEASE_TOKEN", for any Method value —
// it is not gated on Method being "push-with-secret".
type PushAuth struct {
	SecretName string `json:"secretName" toml:"secretName"`
}

// errOldVersionShape is returned by parseVersionSection when the raw
// version section still uses the pre-redesign flat shape.
var errOldVersionShape = errors.New(
	"config: version section uses the old flat shape (mode/versionFile string/changelogMethod/changelog/rcAutoContinue); " +
		"run /setup --only version to migrate to the new nested tag/versionFile/changelog shape",
)

// detectOldVersionShape reports whether raw carries any marker of the old
// flat VersionSection shape. mode, changelogMethod, and rcAutoContinue no
// longer exist in the new shape at all, so their mere presence is
// conclusive. versionFile and changelog exist in both shapes but with
// different value types — a string versionFile or boolean changelog is
// the old shape's signature; the new shape always uses nested objects.
func detectOldVersionShape(raw map[string]any) bool {
	if _, ok := raw["mode"]; ok {
		return true
	}
	if _, ok := raw["changelogMethod"]; ok {
		return true
	}
	if _, ok := raw["rcAutoContinue"]; ok {
		return true
	}
	if vf, ok := raw["versionFile"]; ok {
		if _, isString := vf.(string); isString {
			return true
		}
	}
	if cl, ok := raw["changelog"]; ok {
		if _, isBool := cl.(bool); isBool {
			return true
		}
	}
	return false
}

// VersionReleasesOff reports whether the raw [version] section turns releases
// off: tag.enabled and versionFile.enabled are both written as the boolean
// false, and changelog.enabled is not the boolean true. An absent key, a text
// value or a non-table sub-object never counts as false. A nil raw gives false.
//
// Copies of this rule live in release-on-main.cjs, promote-release.cjs and
// the Setup page. All copies read internal/config/testdata/releases-off-cases.json.
func VersionReleasesOff(raw map[string]any) bool {
	if raw == nil {
		return false
	}
	if !explicitFalse(raw, "tag") || !explicitFalse(raw, "versionFile") {
		return false
	}
	if cl, ok := raw["changelog"].(map[string]any); ok {
		if b, ok := cl["enabled"].(bool); ok && b {
			return false
		}
	}
	return true
}

// explicitFalse reports whether raw[table] is a table whose "enabled" key is
// the boolean false.
func explicitFalse(raw map[string]any, table string) bool {
	sub, ok := raw[table].(map[string]any)
	if !ok {
		return false
	}
	b, ok := sub["enabled"].(bool)
	return ok && !b
}

// ReleaseCommitPairRule is the text of the rule that ties releaseCommit to the
// two switches. The setup write check shows it too. release-on-main.cjs and
// promote-release.cjs hold a copy.
const ReleaseCommitPairRule = "needs version.versionFile.enabled = true and version.tag.enabled = true. " +
	"Set both to true, or set releaseCommit to false"

// parseVersionSection converts a raw JSON map into a VersionSection,
// applying documented defaults. Returns (nil, nil) when raw is nil
// (section absent from config.json), mirroring extractSection's
// absent-section semantics so callers can distinguish "no version section
// configured" from "version section configured with defaults". Returns an
// error when raw still uses the old flat shape, when releaseCommit is true and
// the tag or versionFile path is off, or when neither the tag
// nor versionFile path is enabled and releases are not explicitly off (see
// VersionReleasesOff).
func parseVersionSection(raw map[string]any) (*VersionSection, error) {
	if raw == nil {
		return nil, nil
	}
	if detectOldVersionShape(raw) {
		return nil, errOldVersionShape
	}

	v := &VersionSection{}
	if s, ok := raw["preRelease"].(string); ok {
		v.PreRelease = s
	}
	if s, ok := raw["preReleasePolicy"].(string); ok {
		v.PreReleasePolicy = s
	}
	if s, ok := raw["method"].(string); ok {
		v.Method = s
	}
	if tagRaw, ok := raw["tag"].(map[string]any); ok {
		if b, ok := tagRaw["enabled"].(bool); ok {
			v.Tag.Enabled = b
		}
		if s, ok := tagRaw["prefix"].(string); ok {
			v.Tag.Prefix = s
		}
	}
	if vfRaw, ok := raw["versionFile"].(map[string]any); ok {
		if b, ok := vfRaw["enabled"].(bool); ok {
			v.VersionFile.Enabled = b
		}
		if s, ok := vfRaw["path"].(string); ok {
			v.VersionFile.Path = s
		}
		if s, ok := vfRaw["fileType"].(string); ok {
			v.VersionFile.FileType = s
		}
		if b, ok := vfRaw["releaseCommit"].(bool); ok {
			v.VersionFile.ReleaseCommit = b
		}
	}
	if clRaw, ok := raw["changelog"].(map[string]any); ok {
		if b, ok := clRaw["enabled"].(bool); ok {
			v.Changelog.Enabled = b
		}
		if s, ok := clRaw["file"].(string); ok {
			v.Changelog.File = s
		}
	}
	if paRaw, ok := raw["pushAuth"].(map[string]any); ok {
		if s, ok := paRaw["secretName"].(string); ok {
			v.PushAuth.SecretName = s
		}
	}

	applyVersionDefaults(v)
	v.ReleasesOff = VersionReleasesOff(raw)

	if v.VersionFile.ReleaseCommit && (!v.VersionFile.Enabled || !v.Tag.Enabled) {
		return nil, errors.New("config: version.versionFile.releaseCommit = true " + ReleaseCommitPairRule)
	}
	if !v.Tag.Enabled && !v.VersionFile.Enabled && !v.ReleasesOff {
		return nil, fmt.Errorf(
			"config: version section requires at least one of tag.enabled or versionFile.enabled to be true. " +
				"To make no releases, write both as false and do not set changelog.enabled to true",
		)
	}

	return v, nil
}

// applyVersionDefaults fills in zero-value fields with documented
// defaults: preReleasePolicy "continue-rc", method "push", and
// changelog.file "CHANGELOG.md" when changelog.enabled is true but no
// explicit file was given.
func applyVersionDefaults(v *VersionSection) {
	if v.PreReleasePolicy == "" {
		v.PreReleasePolicy = "continue-rc"
	}
	if v.Method == "" {
		v.Method = "push"
	}
	if v.Changelog.Enabled && v.Changelog.File == "" {
		v.Changelog.File = "CHANGELOG.md"
	}
}

// Config is the merged view of .sdlc-v2/config.toml (project-level sections)
// and .sdlc-v2/local.toml (user-local sections).
type Config struct {
	// Project-level sections (from .sdlc-v2/config.toml).
	Version *VersionSection
	Jira    map[string]any
	Commit  map[string]any
	PR      map[string]any
	Git     map[string]any
	Plan    map[string]any
	Execute map[string]any

	// Local sections (from .sdlc-v2/local.toml).
	Ship           map[string]any
	Review         map[string]any
	ReceivedReview map[string]any
	Workspace      map[string]any
	Automation     *AutomationSection
}

// extractSection retrieves a named key from a parsed JSON map and returns
// it as map[string]any. Returns nil if the key is absent or the value is
// not a JSON object.
func extractSection(raw map[string]any, name string) map[string]any {
	if raw == nil {
		return nil
	}
	v, ok := raw[name]
	if !ok {
		return nil
	}
	section, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	return section
}

// validateSectionName rejects a dotted section name with an empty segment
// (e.g. "plan.", ".guardrails", "a..b"), which would otherwise create or read
// a table keyed by the empty string.
func validateSectionName(name string) error {
	if name == "" {
		return fmt.Errorf("config: invalid section name %q", name)
	}
	for _, part := range strings.Split(name, ".") {
		if part == "" {
			return fmt.Errorf("config: invalid section name %q", name)
		}
	}
	return nil
}

// extractSectionPath walks a dotted section path (e.g. "plan.guardrails")
// through raw and returns the table at the leaf. Returns nil when any segment
// is absent or is not a table. A name without a "." behaves exactly like
// extractSection.
func extractSectionPath(raw map[string]any, name string) map[string]any {
	cur := raw
	parts := strings.Split(name, ".")
	for i, part := range parts {
		next := extractSection(cur, part)
		if next == nil {
			return nil
		}
		if i == len(parts)-1 {
			return next
		}
		cur = next
	}
	return nil
}

// setSectionPath assigns v at the dotted section path within raw, creating
// intermediate tables as needed and replacing any intermediate value that is
// not a table. Assignment at the leaf is wholesale, so siblings of the leaf
// survive but the leaf's own previous contents do not. A name without a "."
// degenerates to raw[name] = v.
func setSectionPath(raw map[string]any, name string, v map[string]any) {
	parts := strings.Split(name, ".")
	cur := raw
	for _, part := range parts[:len(parts)-1] {
		next, ok := cur[part].(map[string]any)
		if !ok {
			next = make(map[string]any)
			cur[part] = next
		}
		cur = next
	}
	cur[parts[len(parts)-1]] = v
}

// parseAutomation converts a raw JSON map into an AutomationSection.
func parseAutomation(raw map[string]any) *AutomationSection {
	a := &AutomationSection{}
	if v, ok := raw["mode"].(string); ok {
		a.Mode = v
	}
	if v, ok := raw["reviewFixIterations"].(float64); ok {
		a.ReviewFixIterations = int(v)
	}
	if v, ok := raw["reviewFixSeverityThreshold"].(string); ok {
		a.ReviewFixSeverityThreshold = v
	}
	if steps, ok := raw["steps"].(map[string]any); ok {
		a.Steps = make(map[string]string, len(steps))
		for k, v := range steps {
			if s, ok := v.(string); ok {
				a.Steps[k] = s
			}
		}
	}
	if driftRaw, ok := raw["drift"].(map[string]any); ok {
		d := &DriftConfig{}
		if v, ok := driftRaw["maxErrorRate"].(float64); ok {
			d.MaxErrorRate = v
		}
		if v, ok := driftRaw["maxWarningRate"].(float64); ok {
			d.MaxWarningRate = v
		}
		if v, ok := driftRaw["minErrorFloor"].(float64); ok {
			d.MinErrorFloor = int(v)
		}
		a.Drift = d
	}
	if reportRaw, ok := raw["report"].(map[string]any); ok {
		// Enabled starts true so that a partial override (e.g. only
		// "format" set) doesn't silently disable reporting — only an
		// explicit "enabled": false in raw turns it off. See
		// applyAutomationDefaults for the "report" key absent entirely
		// case.
		r := &ReportConfig{Enabled: true}
		if v, ok := reportRaw["enabled"].(bool); ok {
			r.Enabled = v
		}
		if v, ok := reportRaw["format"].(string); ok {
			r.Format = v
		}
		a.Report = r
	}
	if pushRaw, ok := raw["push"].(map[string]any); ok {
		p := &PushConfig{}
		if v, ok := pushRaw["featureBranchAutoApprove"].(bool); ok {
			p.FeatureBranchAutoApprove = v
		}
		a.Push = p
	}
	return a
}

// applyAutomationDefaults fills in zero-value fields with documented
// defaults: mode "supervised", reviewFixIterations 3,
// reviewFixSeverityThreshold "high", drift.maxErrorRate 0.15,
// drift.maxWarningRate 0.40, drift.minErrorFloor 2, report.enabled true,
// report.format "md", push.featureBranchAutoApprove true when mode is
// "unattended" (false otherwise).
func applyAutomationDefaults(a *AutomationSection) {
	if a.Mode == "" {
		a.Mode = "supervised"
	}
	if a.ReviewFixIterations == 0 {
		a.ReviewFixIterations = 3
	}
	if a.ReviewFixSeverityThreshold == "" {
		a.ReviewFixSeverityThreshold = "high"
	}
	if a.Drift == nil {
		a.Drift = &DriftConfig{}
	}
	if a.Drift.MaxErrorRate == 0 {
		a.Drift.MaxErrorRate = 0.15
	}
	if a.Drift.MaxWarningRate == 0 {
		a.Drift.MaxWarningRate = 0.40
	}
	if a.Drift.MinErrorFloor == 0 {
		a.Drift.MinErrorFloor = 2
	}
	if a.Report == nil {
		a.Report = &ReportConfig{Enabled: true}
	}
	if a.Report.Format == "" || (a.Report.Format != "md" && a.Report.Format != "json") {
		a.Report.Format = "md"
	}
	if a.Push == nil {
		a.Push = &PushConfig{}
	}
	if a.Mode == "unattended" && !a.Push.FeatureBranchAutoApprove {
		a.Push.FeatureBranchAutoApprove = true
	}
}

// readProjectRaw reads .sdlc-v2/config.toml and returns its contents as a
// raw map. When config.toml is missing, checks for legacy layout markers
// and returns either a legacy-refusal error (naming "migrate") or
// ErrNotFound. When config.toml exists with a schemaVersion field (the v4
// marker), returns a legacy-refusal error.
func readProjectRaw(mainRoot string) (map[string]any, error) {
	projectPath := filepath.Join(mainRoot, paths.DataDir, paths.ConfigFile)
	var raw map[string]any
	err := fsx.ReadTOML(projectPath, &raw)
	if err != nil {
		if errors.Is(err, fsx.ErrNotFound) {
			if legacyErr := detectLegacy(mainRoot); legacyErr != nil {
				return nil, legacyErr
			}
			return nil, fmt.Errorf("config: %s: %w", projectPath, ErrNotFound)
		}
		return nil, fmt.Errorf("config: %w", err)
	}

	// config.toml exists — check for v4 marker.
	if _, hasSchemaVersion := raw["schemaVersion"]; hasSchemaVersion {
		return nil, &legacyLayoutError{msg: fmt.Sprintf(
			"config: %s has schemaVersion field (pre-v5 format); run /setup to initialize TOML config",
			projectPath,
		)}
	}

	normalizeGuardrailTables(raw)

	traceRead(projectPath, "read")
	return raw, nil
}

// readLocalRaw reads .sdlc-v2/local.toml and returns its contents as a raw
// map. Returns (nil, nil) when the file does not exist — missing local
// config is not an error.
func readLocalRaw(mainRoot string) (map[string]any, error) {
	localPath := filepath.Join(mainRoot, paths.DataDir, paths.LocalConfigFile)
	var raw map[string]any
	err := fsx.ReadTOML(localPath, &raw)
	if err != nil {
		if errors.Is(err, fsx.ErrNotFound) {
			traceRead(localPath, "read-miss")
			return nil, nil
		}
		return nil, fmt.Errorf("config: %w", err)
	}
	traceRead(localPath, "read")
	return raw, nil
}

// UserConfigPathEnv overrides the user-level local config path (see
// UserConfigPath) when set to a non-empty value.
const UserConfigPathEnv = "SDLC_USER_CONFIG"

// LocalFilesLabel names the two files a local-section setting may live in,
// for use in messages shown to a user choosing where to save one.
const LocalFilesLabel = ".sdlc-v2/local.toml (or ~/.sdlc/local.toml)"

// UserConfigPath returns the path to the user-level local config file: the
// value of $SDLC_USER_CONFIG when set and non-empty, otherwise
// ~/.sdlc/local.toml. ok is false only when neither is available — no
// SDLC_USER_CONFIG override and no resolvable home directory — in which
// case callers use no user layer at all rather than failing.
func UserConfigPath() (path string, ok bool) {
	if p := os.Getenv(UserConfigPathEnv); p != "" {
		return p, true
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", false
	}
	return filepath.Join(home, ".sdlc", paths.LocalConfigFile), true
}

// readUserRaw reads the user-level local config file at userPath and
// returns its contents as a raw map. A missing file returns an empty map
// and no error. A path that names a directory, or a file with invalid
// TOML, returns an error carrying a suggestion naming userPath and
// UserConfigPathEnv (see this package's Task 10 failure table).
func readUserRaw(userPath string) (map[string]any, error) {
	info, statErr := os.Stat(userPath)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			traceRead(userPath, "read-miss")
			return map[string]any{}, nil
		}
		return nil, fmt.Errorf("config: %s: %w", userPath, statErr)
	}
	if info.IsDir() {
		return nil, fmt.Errorf(
			"config: %s: is a directory. Point %s to a file.",
			userPath, UserConfigPathEnv,
		)
	}

	data, err := os.ReadFile(userPath)
	if err != nil {
		return nil, fmt.Errorf("config: %s: %w", userPath, err)
	}
	var raw map[string]any
	if err := fsx.DecodeTOML(data, &raw); err != nil {
		return nil, fmt.Errorf(
			"config: %s: %w. Fix the TOML syntax in %s, or unset %s.",
			userPath, err, userPath, UserConfigPathEnv,
		)
	}
	if raw == nil {
		raw = map[string]any{}
	}
	traceRead(userPath, "read")
	return raw, nil
}

// ReadLocalLayers reads the user-level local config file (see
// UserConfigPath) and the project's .sdlc-v2/local.toml, returning each as
// a raw map. A missing file produces an empty map for that layer, never
// nil, so callers can merge both unconditionally with mergeLocal. A parse
// error in either file is returned immediately; the user file's error text
// includes a fix-it suggestion, the project file's does not (unchanged from
// before this function existed).
func ReadLocalLayers(mainRoot string) (user, project map[string]any, err error) {
	user = map[string]any{}
	if userPath, ok := UserConfigPath(); ok {
		user, err = readUserRaw(userPath)
		if err != nil {
			return nil, nil, err
		}
	}

	project, err = readLocalRaw(mainRoot)
	if err != nil {
		return nil, nil, err
	}
	if project == nil {
		project = map[string]any{}
	}
	return user, project, nil
}

// mergeLocal deep-merges two parsed local-config maps and returns a new map;
// base and over are left unmodified. For a key present in both where both
// values are tables (map[string]any), the tables merge recursively. For
// every other key, over's value replaces base's whole — this includes a
// list, a scalar, or a table on one side paired with a non-table on the
// other. A key present only in base or only in over passes through
// unchanged. over wins on every conflict.
func mergeLocal(base, over map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(over))
	for k, v := range base {
		out[k] = v
	}
	for k, overVal := range over {
		if baseVal, exists := out[k]; exists {
			if baseTable, ok := baseVal.(map[string]any); ok {
				if overTable, ok := overVal.(map[string]any); ok {
					out[k] = mergeLocal(baseTable, overTable)
					continue
				}
			}
		}
		out[k] = overVal
	}
	return out
}

// GuardrailSections lists the config.toml sections that hold a guardrails
// table, in the order the guardrail checks run them.
var GuardrailSections = []string{"plan", "execute"}

// normalizeGuardrailTables converts TOML named tables under
// plan.guardrails and execute.guardrails from map[string]any (the TOML
// named-table form [plan.guardrails.<id>]) into []any with each element's
// "id" field injected from the table key. This boundary conversion keeps
// downstream consumers that expect an array of guardrail objects working
// unchanged. The array-of-tables form [[plan.guardrails]] already decodes
// to []any (each entry carries its own "id") and passes through as is.
func normalizeGuardrailTables(raw map[string]any) {
	for _, section := range GuardrailSections {
		sec, ok := raw[section].(map[string]any)
		if !ok {
			continue
		}
		if gm, ok := sec["guardrails"].(map[string]any); ok {
			sec["guardrails"] = guardrailsTableToSlice(gm)
		}
	}
}

// guardrailsTableToSlice converts a map of named guardrail tables into a
// deterministically ordered slice, injecting each map key as the "id"
// field of the corresponding entry.
func guardrailsTableToSlice(m map[string]any) []any {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make([]any, 0, len(keys))
	for _, k := range keys {
		entry, ok := m[k].(map[string]any)
		if !ok {
			continue
		}
		entry["id"] = k
		out = append(out, entry)
	}
	return out
}

// Read loads the full merged configuration from .sdlc-v2/config.toml (project
// sections) and .sdlc-v2/local.toml (local sections) anchored at mainRoot.
// Local sections are themselves a merge of the user-level config file (see
// ReadLocalLayers, UserConfigPath) and .sdlc-v2/local.toml, with the project
// file winning on any key both set.
//
// The mainRoot parameter should be the main worktree root, typically
// obtained via worktree.MainRoot(). This ensures that config reads anchor
// at the main worktree even when called from a linked worktree.
//
// Returns ErrNotFound when .sdlc-v2/config.toml does not exist and no legacy
// layout is detected. Returns an error naming the "migrate" tool when a
// pre-v5 config layout is detected. Validates the project config's
// top-level keys against the v5 schema.
func Read(mainRoot string) (*Config, error) {
	projectRaw, err := readProjectRaw(mainRoot)
	if err != nil {
		return nil, err
	}

	if err := validateProjectKeys(projectRaw); err != nil {
		return nil, err
	}

	userRaw, projectLocalRaw, err := ReadLocalLayers(mainRoot)
	if err != nil {
		return nil, err
	}
	localRaw := mergeLocal(userRaw, projectLocalRaw)

	versionSection, err := parseVersionSection(extractSection(projectRaw, "version"))
	if err != nil {
		return nil, err
	}

	cfg := &Config{
		Version: versionSection,
		Jira:    extractSection(projectRaw, "jira"),
		Commit:  extractSection(projectRaw, "commit"),
		PR:      extractSection(projectRaw, "pr"),
		Git:     extractSection(projectRaw, "git"),
		Plan:    extractSection(projectRaw, "plan"),
		Execute: extractSection(projectRaw, "execute"),

		Ship:           extractSection(localRaw, "ship"),
		Review:         extractSection(localRaw, "review"),
		ReceivedReview: extractSection(localRaw, "receivedReview"),
		Workspace:      extractSection(localRaw, "workspace"),
	}

	if autoRaw := extractSection(localRaw, "automation"); autoRaw != nil {
		cfg.Automation = parseAutomation(autoRaw)
	}
	if cfg.Automation == nil {
		cfg.Automation = &AutomationSection{}
	}
	applyAutomationDefaults(cfg.Automation)

	return cfg, nil
}

// GitBaseBranch returns the trimmed [git] baseBranch from .sdlc-v2/config.toml,
// or "" when the section or key is absent, empty, or the config cannot be
// read. Callers that need a usable branch name should fall back to
// gitx.DefaultBranch (e.g. via gitx.BaseBranch) when this returns "".
func GitBaseBranch(mainRoot string) string {
	cfg, err := Read(mainRoot)
	if err != nil {
		return ""
	}
	s, ok := cfg.Git["baseBranch"].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

// ReadSection reads a single config section by name, routing to the
// appropriate file based on ProjectSections membership.
//
// For project sections (version, jira, commit, pr, git, plan, execute, harden), reads
// .sdlc-v2/config.toml. For all other sections, reads the same merged view
// of the user-level config file and .sdlc-v2/local.toml that Read uses (see
// ReadLocalLayers) — the project file wins on any key both set.
//
// name accepts either a top-level section name ("plan") or a dotted path to
// a nested table ("pr.labels"), in which case the table at the leaf is
// returned. Routing uses the FIRST segment, so a dotted project-section path
// still reads .sdlc-v2/config.toml.
//
// Exception: readProjectRaw normalizes plan.guardrails and execute.guardrails
// into a []any list (see normalizeGuardrailTables), so those two leaves are no
// longer tables by the time the dotted walk reaches them and a dotted read of
// exactly those paths returns ErrNotFound. Read the parent section and index
// ["guardrails"] instead. WriteSection is unaffected: it merges through
// fsx.ReadTOML, not readProjectRaw, so writing at plan.guardrails works.
//
// Returns ErrNotFound when the file or section does not exist. Returns a
// legacy refusal error (naming "migrate") when the project config layout
// is pre-v5 and a project section is requested.
func ReadSection(mainRoot, name string) (map[string]any, error) {
	if err := validateSectionName(name); err != nil {
		return nil, err
	}
	top, _, _ := strings.Cut(name, ".")

	if ProjectSections[top] {
		projectRaw, err := readProjectRaw(mainRoot)
		if err != nil {
			return nil, err
		}
		section := extractSectionPath(projectRaw, name)
		if section == nil {
			return nil, fmt.Errorf("config: section %q: %w", name, ErrNotFound)
		}
		return section, nil
	}

	// Local section: merge the user-level file with the project file, then
	// read the section from the merged result — same merged view as Read.
	userRaw, projectLocalRaw, err := ReadLocalLayers(mainRoot)
	if err != nil {
		return nil, err
	}
	localRaw := mergeLocal(userRaw, projectLocalRaw)

	section := extractSectionPath(localRaw, name)
	if section == nil {
		return nil, fmt.Errorf("config: section %q: %w", name, ErrNotFound)
	}
	return section, nil
}

// WriteSection writes a single config section, routing to the appropriate
// file based on ProjectSections membership. Uses read-merge-write to avoid
// clobbering other sections. Creates the .sdlc-v2 directory if needed.
//
// WriteSection accepts either a top-level section name ("plan") or a dotted
// path to a nested table ("plan.guardrails"). A dotted path merges at the
// LEAF: siblings under the same top-level key are preserved automatically.
// Leaf semantics remain wholesale, so clearing a leaf still works. Routing
// uses the FIRST segment, so a dotted project-section path still lands in
// .sdlc-v2/config.toml, never local.toml.
//
// For project sections, validates the merged result against the v5 schema
// before writing. Writes are atomic (fsx.AtomicWriteBytes) for crash safety.
//
// The write edits the file text in place (see splice.go): only the lines of
// changed keys in the named section change, so comments and every other
// section stay byte-for-byte. When the file's layout cannot be spliced, or
// the spliced text would not decode to the intended data, WriteSection
// returns ErrWouldDropComments when the file has a comment line and writes
// nothing. A missing file, or a file with no comment line, is rewritten
// whole from parsed data instead.
func WriteSection(mainRoot, name string, v map[string]any) error {
	_, err := WriteSectionReport(mainRoot, name, v)
	return err
}

// WriteSectionReport is WriteSection that also reports rewrote=true when it
// had to fall back to rewriting the whole file from parsed data. That
// happens only when the file is missing or has no comment line.
func WriteSectionReport(mainRoot, name string, v map[string]any) (rewrote bool, err error) {
	if err := validateSectionName(name); err != nil {
		return false, err
	}
	top, _, _ := strings.Cut(name, ".")

	sdlcDir := filepath.Join(mainRoot, paths.DataDir)
	if err := os.MkdirAll(sdlcDir, 0o755); err != nil {
		return false, fmt.Errorf("config: create .sdlc-v2 dir: %w", err)
	}

	if ProjectSections[top] {
		return writeSectionFile(filepath.Join(sdlcDir, paths.ConfigFile), name, v, validateProjectKeys)
	}
	return writeSectionFile(filepath.Join(sdlcDir, paths.LocalConfigFile), name, v, nil)
}

// DeleteReport is the result of DeleteSectionReport.
type DeleteReport struct {
	// Deleted is true when the table was removed from the file.
	Deleted bool
	// Rewrote is true when the in-place edit failed and the file, which had
	// no comment line, was rewritten whole from parsed data.
	Rewrote bool
	// Table is the data of the removed table (whole numbers as int64). It is
	// nil when nothing was deleted.
	Table map[string]any
}

// DeleteSectionReport deletes the table at the dotted path name. It routes
// like WriteSectionReport: a project section's file is config.toml, any other
// is local.toml. It reads the file, calls deleteTable, and writes the result
// with fsx.AtomicWriteBytes, so a failed write keeps the old file. A missing
// file returns a zero DeleteReport and err=nil, and writes nothing.
//
// The in-place edit removes the lines of the table and one blank line next
// to it (see deleteTable). Every other byte of the file stays. A table that
// is not in a file deleteTable can edit returns a zero DeleteReport and
// err=nil, and writes nothing. A comment line in the table returns
// ErrWouldDropComments and writes nothing.
//
// When deleteTable cannot edit the file in place (an inline table, a dotted
// key, or an array of tables at, above or below the path), or its result
// fails the safety check, the parsed data decides. When it has no such key,
// the result is a zero DeleteReport and err=nil, and nothing is written, also
// in a file with a comment line (e.g. "# c\n[[plan.guardrails]]\nk = 1\n"
// with name plan.guardrails.zzz). Otherwise a file with a comment line is
// refused with ErrWouldDropComments. A file with no comment line is
// rewritten whole from parsed data with the template tips added back, as
// WriteSectionReport does, and Rewrote is true.
func DeleteSectionReport(mainRoot, name string) (DeleteReport, error) {
	if err := validateSectionName(name); err != nil {
		return DeleteReport{}, err
	}
	top, _, _ := strings.Cut(name, ".")
	file := paths.LocalConfigFile
	if ProjectSections[top] {
		file = paths.ConfigFile
	}
	path := filepath.Join(mainRoot, paths.DataDir, file)

	orig, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return DeleteReport{}, nil
	}
	if err != nil {
		return DeleteReport{}, fmt.Errorf("config: read %s: %w", path, err)
	}
	existing := make(map[string]any)
	if err := fsx.DecodeTOML(orig, &existing); err != nil {
		return DeleteReport{}, fmt.Errorf("config: %s: %w", path, err)
	}
	traceRead(path, "write")

	// Copy the table's data before deleteSectionPath changes existing.
	var table map[string]any
	if t := extractSectionPath(existing, name); t != nil {
		table = WholeNumbersToInt(t).(map[string]any)
	}

	parts := strings.Split(name, ".")
	out, found, spliceErr := deleteTable(orig, parts)
	if spliceErr == nil {
		if !found {
			return DeleteReport{}, nil
		}
		if err := fsx.AtomicWriteBytes(path, out); err != nil {
			return DeleteReport{}, err
		}
		return DeleteReport{Deleted: true, Table: table}, nil
	}
	if errors.Is(spliceErr, errBlockHasComment) {
		return DeleteReport{}, refuseCommentDrop(name, path, spliceErr)
	}
	// A key the parsed data does not hold changes nothing, so there is no
	// comment to drop: check it before the comment refusal.
	if !hasSectionPath(existing, parts) {
		return DeleteReport{}, nil
	}
	if hasCommentLine(orig) {
		return DeleteReport{}, refuseCommentDrop(name, path, spliceErr)
	}
	deleteSectionPath(existing, parts)
	// fsx.DecodeTOML decodes every number as float64: see writeSectionFile.
	full, err := toml.Marshal(WholeNumbersToInt(existing))
	if err != nil {
		return DeleteReport{}, fmt.Errorf("config: marshal %s: %w", path, err)
	}
	// nil section: the rewrite dropped the tips of the whole file.
	if err := fsx.AtomicWriteBytes(path, restoreSectionTips(full, sectionTemplate(path), nil)); err != nil {
		return DeleteReport{}, err
	}
	return DeleteReport{Deleted: true, Rewrote: true, Table: table}, nil
}

// WriteFileSection writes section name into the TOML file at path, which is
// created with its directory if needed. It works like WriteSectionReport but
// does not route by section name and does not validate top-level keys, so a
// caller can write into a file it chose itself (e.g. a local.toml key that
// shares its name with a project section). The same in-place splice,
// ErrWouldDropComments refusal and full-rewrite fallback apply; rewrote
// reports the fallback.
func WriteFileSection(path, name string, v map[string]any) (rewrote bool, err error) {
	if err := validateSectionName(name); err != nil {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, fmt.Errorf("config: create %s: %w", filepath.Dir(path), err)
	}
	return writeSectionFile(path, name, v, nil)
}

// writeSectionFile is the shared read-merge-write for config.toml and
// local.toml. validate (optional) checks the merged document before any
// write.
//
// After the splice or the full write produces the bytes to save, a restore
// step (see tips.go) re-adds each shipped-template comment block that is
// missing from directly above its key or table header. Both the splice path
// and the full-rewrite fallback scope the restore to the whole file (an
// empty section; see RestoreTips, D5): a write to one section also repairs
// any other section whose tips version 0.3.2 stripped, and a section
// untouched by this call does not permanently lose its tips the moment any
// other section hits the fallback. The restore is skipped outright for a
// file other than config.toml/local.toml (sectionTemplate returns nil), and
// its result is discarded — keeping the pre-restore bytes — whenever
// restoreTips errors or its output does not decode to the same data as the
// pre-restore bytes. Either way, the write itself never fails because of the
// restore.
func writeSectionFile(path, name string, v map[string]any, validate func(map[string]any) error) (bool, error) {
	// Read the file once: the splice, the comment check and the decode all
	// use these bytes, so they cannot disagree about the file's contents.
	orig, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("config: read %s: %w", path, err)
	}
	existing := make(map[string]any)
	if err == nil {
		if err := fsx.DecodeTOML(orig, &existing); err != nil {
			return false, fmt.Errorf("config: %s: %w", path, err)
		}
	}
	setSectionPath(existing, name, v)
	if validate != nil {
		if err := validate(existing); err != nil {
			return false, err
		}
	}
	traceRead(path, "write")
	section := []string{} // D5: restore tips in the whole file
	tmpl := sectionTemplate(path)
	out, spliceErr := spliceFile(orig, name, v, existing)
	if spliceErr == nil {
		return false, fsx.AtomicWriteBytes(path, restoreSectionTips(out, tmpl, section))
	}
	if hasCommentLine(orig) {
		return false, refuseCommentDrop(name, path, spliceErr)
	}
	// fsx.DecodeTOML decodes every number as float64, so a plain rewrite would
	// turn every integer in the other sections into a float ("60" -> "60.0").
	full, err := toml.Marshal(WholeNumbersToInt(existing))
	if err != nil {
		return false, fmt.Errorf("config: marshal %s: %w", path, err)
	}
	// nil, not section: the rewrite just dropped every comment in the whole
	// file, not only in the section being written.
	return true, fsx.AtomicWriteBytes(path, restoreSectionTips(full, tmpl, nil))
}

// sectionTemplate returns the shipped setup template that matches path's
// file name, or nil when path is neither config.toml nor local.toml (e.g. a
// WriteFileSection caller writing into a file of its own choosing).
func sectionTemplate(path string) []byte {
	switch filepath.Base(path) {
	case paths.ConfigFile:
		return []byte(version.ConfigTemplate)
	case paths.LocalConfigFile:
		return []byte(version.LocalTemplate)
	default:
		return nil
	}
}

// restoreSectionTips calls restoreTips(out, tmpl, section) and returns its
// result only when it decodes to the same data as out. tmpl == nil skips
// the call. section scopes the restore; a nil section (see writeSectionFile)
// restores tips anywhere in the file, not just under one section. An error
// from restoreTips, or a decode mismatch, returns out unchanged — see
// writeSectionFile's doc comment for the full outcome table.
func restoreSectionTips(out, tmpl []byte, section []string) []byte {
	if tmpl == nil {
		return out
	}
	restored, _, err := restoreTips(out, tmpl, section)
	if err != nil {
		return out
	}
	var want, got map[string]any
	if fsx.DecodeTOML(out, &want) != nil || fsx.DecodeTOML(restored, &got) != nil {
		return out
	}
	if !reflect.DeepEqual(want, got) {
		return out
	}
	return restored
}

// WholeNumbersToInt returns v with every float64 that holds a whole number
// replaced by an int64, recursing into maps and slices (maps and slices are
// changed in place). JSON decoding and fsx.ReadTOML both produce float64 for
// every number, and go-toml writes a float64 such as 60 as "60.0", while
// hand-written config files use "60" for integers. A number with a fraction
// (e.g. 0.5) stays a float64. A whole-number float such as "1.0" becomes
// "1"; readers decode both to the same float64.
func WholeNumbersToInt(v any) any {
	switch val := v.(type) {
	case float64:
		if val == math.Trunc(val) && val >= math.MinInt64 && val < math.MaxInt64 {
			return int64(val)
		}
	case map[string]any:
		for k, e := range val {
			val[k] = WholeNumbersToInt(e)
		}
	case []any:
		for i, e := range val {
			val[i] = WholeNumbersToInt(e)
		}
	}
	return v
}
