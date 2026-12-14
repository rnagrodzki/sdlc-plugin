package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	version "github.com/rnagrodzki/sdlc-plugin"
	"github.com/rnagrodzki/sdlc-plugin/internal/config"
	"github.com/rnagrodzki/sdlc-plugin/internal/configmigrate"
	"github.com/rnagrodzki/sdlc-plugin/internal/difftrunc"
	"github.com/rnagrodzki/sdlc-plugin/internal/dimensions"
	"github.com/rnagrodzki/sdlc-plugin/internal/execx"
	"github.com/rnagrodzki/sdlc-plugin/internal/fsx"
	"github.com/rnagrodzki/sdlc-plugin/internal/ghx"
	"github.com/rnagrodzki/sdlc-plugin/internal/gitx"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/state"
	"github.com/rnagrodzki/sdlc-plugin/internal/worktree"
)

// ---------------------------------------------------------------------------
// Constants
// ---------------------------------------------------------------------------

// validScopes mirrors VALID_SCOPES from review.js.
var validScopes = []string{"all", "committed", "staged", "working", "worktree"}

// maxCommitsPerFile caps per-file commit history entries.
const maxCommitsPerFile = 5

// severityRank maps severity levels to priority values for planWaves sorting.
var severityRank = map[string]int{
	"critical": 5,
	"high":     4,
	"medium":   3,
	"low":      2,
	"info":     1,
}

// defaultMaxParallelDimensions is the parallel limit when [review]
// maxParallelDimensions is absent.
const defaultMaxParallelDimensions = 8

// pluginVersion is the plugin version embedded in manifests, read from
// plugins/sdlc/.claude-plugin/plugin.json at compile time.
var pluginVersion = version.Plugin

// ---------------------------------------------------------------------------
// Input / Output types
// ---------------------------------------------------------------------------

// ReviewPrepareIn is the input for the review_prepare tool.
type ReviewPrepareIn struct {
	SkipConfigCheck bool   `json:"skipConfigCheck" jsonschema_description:"Skips the config-version auto-migration gate normally run before preflight checks. Set only when the caller has already verified or migrated the config."`
	Target          string `json:"target" jsonschema_description:"Base branch/ref to diff against, overriding the repo's detected default branch. Ignored when the configured review scope is \"staged\" or \"working\" (local, non-branch scopes)."`
	// SaveReview selects save mode: persist Content to
	// .sdlc-v2/reviews/<branch>-<date>.md under the main worktree root
	// instead of preparing a review manifest. Lets review/SKILL.md's Step 7
	// save a review comment through this tool instead of a bare
	// mkdir/cp to a .sdlc-v2/ path.
	SaveReview bool `json:"saveReview,omitempty" jsonschema_description:"Selects save mode: persist content to .sdlc-v2/reviews/<branch>-<date>.md under the main worktree root instead of preparing a review manifest. When true, content is required and all other fields are ignored."`
	// Content is the review comment body to persist verbatim for save mode.
	// Required when SaveReview is true.
	Content string `json:"content,omitempty" jsonschema_description:"Review comment body to persist verbatim for save mode. Required when saveReview is true."`
	// DryRun marks a review --dry-run: the manifest is built, but no
	// run.meta is written and run_id is empty.
	DryRun bool `json:"dryRun,omitempty" jsonschema_description:"Plain JSON bool. True for review --dry-run: no run.meta is written and run_id is empty. Ignored when saveReview is true. Example: true"`
}

// ReviewPrepareSummary mirrors the summary block of the JS manifest.
type ReviewPrepareSummary struct {
	TotalDimensions     int `json:"total_dimensions"`
	ActiveDimensions    int `json:"active_dimensions"`
	SkippedDimensions   int `json:"skipped_dimensions"`
	WaveCount           int `json:"wave_count"`
	TotalChangedFiles   int `json:"total_changed_files"`
	UncoveredFileCount  int `json:"uncovered_file_count"`
	SuggestedDimensions int `json:"suggested_dimensions"`

	// Precomputed report data (R9). review_prepare runs before review lanes
	// execute, so findings counts/severity breakdowns don't exist yet — those
	// come from post-lane aggregation, not from here. These fields let the
	// skill caller build report headers from server-computed counts instead
	// of re-deriving them.
	DimensionsTotal   int    `json:"dimensionsTotal"`
	DimensionsApplied int    `json:"dimensionsApplied"`
	FilesChanged      int    `json:"filesChanged"`
	CommitCount       int    `json:"commitCount"`
	LinesChanged      int    `json:"linesChanged"`
	Scope             string `json:"scope"`
	HasPR             bool   `json:"hasPR"`
}

// ReviewPrepareOut is the output for the review_prepare tool.
type ReviewPrepareOut struct {
	ManifestPath string               `json:"manifestPath"`
	Summary      ReviewPrepareSummary `json:"summary"`
	// Style carries the plugin-wide communication style (via chatStyleFor)
	// so the review skill renders manifest-derived summaries
	// and questions in chat consistently. Filled on every successful call,
	// including save mode. It never reaches review subagents: the manifest
	// written to disk is built from reviewManifest, a separate struct that
	// has no style field.
	Style ChatStyle `json:"style"`
	// Saved is set in save mode: true once Content has been persisted.
	// Omitted (zero value) in normal manifest mode.
	Saved bool `json:"saved,omitempty"`
	// Warnings repeats the manifest warnings (e.g. a failed PR lookup or a
	// failed branch read). Omitted when empty and in save mode.
	Warnings []string `json:"warnings,omitempty" jsonschema_description:"Manifest mode: non-fatal problems met while preparing the manifest, the same list as the manifest warnings field. Example: the current branch could not be read, so run.meta has an empty branch and the review will not join its ship run. Omitted when empty."`
	// Next carries actionable next-step guidance. Manifest mode: how to
	// start the waves (see reviewWaveNext). Save mode: where the review was
	// saved. Never omitted, since callers must be able to tell "no next
	// step" apart from "field absent" (repo-wide Next-field contract; see
	// execute_wave_await.go's guardrail comment).
	Next string `json:"next" jsonschema_description:"Actionable next-step guidance. Manifest mode: how to start the waves. Save mode: where the review was saved."`
}

// ---------------------------------------------------------------------------
// Internal manifest types (written to JSON file, not returned inline)
// ---------------------------------------------------------------------------

// reviewManifest is the JSON document that review_prepare writes to disk for
// the review skill: scope, git state, dimensions, waves, and the run ID.
type reviewManifest struct {
	Version            int                   `json:"version"`
	Timestamp          string                `json:"timestamp"`
	SubagentModel      string                `json:"subagent_model"`
	PluginVersion      string                `json:"plugin_version"`
	Scope              string                `json:"scope"`
	BaseBranch         *string               `json:"base_branch"`
	CurrentBranch      string                `json:"current_branch"`
	UncommittedChanges bool                  `json:"uncommitted_changes"`
	Git                reviewManifestGit     `json:"git"`
	PR                 reviewManifestPR      `json:"pr"`
	Dimensions         []reviewDimIndexEntry `json:"dimensions"`
	PlanCritique       reviewPlanCritique    `json:"plan_critique"`
	Waves              [][]string            `json:"waves"` // started dimension names by start order, from planWaves; never null
	Summary            ReviewPrepareSummary  `json:"summary"`
	DiffDir            string                `json:"diff_dir"`
	// Warnings lists non-fatal problems met while preparing the manifest
	// (e.g. a failed PR lookup). Always an array, never null.
	Warnings []string `json:"warnings"`
	// RunID is the ledger run id of this review run: "review-" plus the
	// sanitized Timestamp. "" for a dry run or zero waves (no ledger).
	RunID string `json:"run_id"`
}

type reviewManifestGit struct {
	CommitCount       int `json:"commit_count"`
	ChangedFilesCount int `json:"changed_files_count"`
}

type reviewManifestPR struct {
	Exists bool    `json:"exists"`
	Number *int    `json:"number,omitempty"`
	Title  *string `json:"title,omitempty"`
	URL    *string `json:"url,omitempty"`
	State  *string `json:"state,omitempty"`
	Owner  *string `json:"owner,omitempty"`
	Repo   *string `json:"repo,omitempty"`
}

// reviewDimIndexEntry is one dimension row of the manifest: its metadata, its
// match status, and the worker ID that names its ledger entry.
type reviewDimIndexEntry struct {
	Name             string  `json:"name"`
	Description      string  `json:"description"`
	Severity         string  `json:"severity"`
	Model            *string `json:"model"`
	Status           string  `json:"status"`
	RequiresFullDiff bool    `json:"requires_full_diff"`
	Truncated        bool    `json:"truncated"`
	MatchedCount     int     `json:"matched_count"`
	DiffFile         *string `json:"diff_file"`
	SliceFile        *string `json:"slice_file"`
	WorkerID         string  `json:"worker_id"` // ledger worker id, from reviewWorkerID(Name)
}

type reviewPlanCritique struct {
	UncoveredFiles        []string              `json:"uncovered_files"`
	UncoveredSuggestions  []uncoveredSuggestion `json:"uncovered_suggestions"`
	StillUncovered        []string              `json:"still_uncovered"`
	OverBroadDimensions   []string              `json:"over_broad_dimensions"`
	OverlappingPairs      [][]string            `json:"overlapping_pairs"`
	MaxParallelDimensions int                   `json:"max_parallel_dimensions"`
}

type uncoveredSuggestion struct {
	Dimension string   `json:"dimension"`
	Files     []string `json:"files"`
	Reason    string   `json:"reason"`
}

// reviewDimWork is the internal working representation of a loaded dimension.
type reviewDimWork struct {
	name             string
	description      string
	severity         string
	requiresFullDiff bool
	model            *string
	status           string
	matchedFiles     []string
	droppedFiles     []string // matched files cut by the max-files cap
	matchedCount     int
	truncated        bool
	diffFile         *string
	sliceFile        *string
	body             string
	common           string
	fileContext      []fileContextEntry
	warnings         []string
}

type fileContextEntry struct {
	File    string        `json:"file"`
	Commits []commitEntry `json:"commits"`
}

type commitEntry struct {
	Hash    string `json:"hash"`
	Subject string `json:"subject"`
}

type dimSlice struct {
	Body         string             `json:"body"`
	MatchedFiles []string           `json:"matched_files"`
	FileContext  []fileContextEntry `json:"file_context"`
	Warnings     []string           `json:"warnings"`
}

// ---------------------------------------------------------------------------
// Glob matching (port of review.js globToRegex + matchFiles)
// ---------------------------------------------------------------------------

// globToRegex converts a glob pattern to an RE2-compatible regexp string.
func globToRegex(pattern string) string {
	var re strings.Builder
	i := 0
	n := len(pattern)

	for i < n {
		ch := pattern[i]
		switch {
		case ch == '*':
			if i+1 < n && pattern[i+1] == '*' {
				if i+2 < n && pattern[i+2] == '/' {
					re.WriteString("(?:[^/]+/)*")
					i += 3
				} else {
					re.WriteString(".*")
					i += 2
				}
			} else {
				re.WriteString("[^/]*")
				i++
			}
		case ch == '?':
			re.WriteString("[^/]")
			i++
		case ch == '[':
			close := strings.IndexByte(pattern[i+1:], ']')
			if close == -1 {
				re.WriteString("\\[")
				i++
			} else {
				re.WriteString(pattern[i : i+1+close+1])
				i = i + 1 + close + 1
			}
		case strings.ContainsRune(".+^${}()|\\", rune(ch)):
			re.WriteByte('\\')
			re.WriteByte(ch)
			i++
		default:
			re.WriteByte(ch)
			i++
		}
	}
	return "^" + re.String() + "$"
}

// matchFilesResult holds the matched files and whether the list was truncated.
// dropped lists the matched files cut by the max-files cap, in match order.
type matchFilesResult struct {
	matched   []string
	truncated bool
	dropped   []string
}

// matchFiles filters changedFiles against a dimension's trigger/skip-when globs.
func matchFiles(meta map[string]any, changedFiles []string) matchFilesResult {
	triggersRaw, _ := meta["triggers"].([]any)
	skipWhenRaw, _ := meta["skip-when"].([]any)
	maxFiles := 100
	if mf, ok := meta["max-files"].(int); ok && mf > 0 {
		maxFiles = mf
	}

	var triggers []*regexp.Regexp
	for _, t := range triggersRaw {
		if s, ok := t.(string); ok {
			if re, err := regexp.Compile(globToRegex(s)); err == nil {
				triggers = append(triggers, re)
			}
		}
	}

	var skipWhen []*regexp.Regexp
	for _, s := range skipWhenRaw {
		if str, ok := s.(string); ok {
			if re, err := regexp.Compile(globToRegex(str)); err == nil {
				skipWhen = append(skipWhen, re)
			}
		}
	}

	var matched []string
	for _, f := range changedFiles {
		triggerMatch := false
		for _, re := range triggers {
			if re.MatchString(f) {
				triggerMatch = true
				break
			}
		}
		if !triggerMatch {
			continue
		}
		skipMatch := false
		for _, re := range skipWhen {
			if re.MatchString(f) {
				skipMatch = true
				break
			}
		}
		if !skipMatch {
			matched = append(matched, f)
		}
	}

	truncated := len(matched) > maxFiles
	var dropped []string
	if truncated {
		dropped = matched[maxFiles:]
		matched = matched[:maxFiles]
	}

	return matchFilesResult{matched: matched, truncated: truncated, dropped: dropped}
}

// maxFilesFooter returns the footer appended to a dimension's .diff file
// when the max-files cap dropped matched files, so the reviewer agent can
// see its diff is partial. Its first line starts with "# --- Truncated",
// like difftrunc's byte-cap footer.
func maxFilesFooter(kept int, dropped []string) string {
	lines := []string{
		"# --- Truncated (max-files) ---",
		fmt.Sprintf("# The max-files cap kept the first %d matched file(s). The following %d matched file(s) were omitted:", kept, len(dropped)),
	}
	for _, f := range dropped {
		lines = append(lines, "# - "+f)
	}
	return strings.Join(lines, "\n")
}

// ---------------------------------------------------------------------------
// Uncovered-file analysis (port of UNCOVERED_PATTERN_CATALOG)
// ---------------------------------------------------------------------------

type uncoveredPatternEntry struct {
	test      func(string) bool
	dimension string
	label     string
}

var uncoveredPatternCatalog = []uncoveredPatternEntry{
	{test: func(f string) bool {
		return regexp.MustCompile(`\.github/workflows/`).MatchString(f) ||
			(regexp.MustCompile(`\.(ya?ml)$`).MatchString(f) && regexp.MustCompile(`(?i)ci|deploy|pipeline`).MatchString(f))
	}, dimension: "ci-cd-pipeline-review", label: "CI/CD workflow"},
	{test: func(f string) bool {
		return regexp.MustCompile(`(?i)Jenkinsfile|\.circleci/`).MatchString(f)
	}, dimension: "ci-cd-pipeline-review", label: "CI/CD pipeline"},
	{test: func(f string) bool {
		return regexp.MustCompile(`(?i)migrations?/`).MatchString(f) || regexp.MustCompile(`\.sql$`).MatchString(f)
	}, dimension: "database-migrations-review", label: "database migration"},
	{test: func(f string) bool {
		return regexp.MustCompile(`(?i)i18n|locales?|translations?/`).MatchString(f)
	}, dimension: "internationalization-review", label: "internationalization"},
	{test: func(f string) bool {
		return regexp.MustCompile(`\.graphql$`).MatchString(f) ||
			regexp.MustCompile(`(?i)openapi|swagger`).MatchString(f) ||
			regexp.MustCompile(`\.proto$`).MatchString(f)
	}, dimension: "api-contract-review", label: "API contract/schema"},
	{test: func(f string) bool {
		return regexp.MustCompile(`\.md$`).MatchString(f) || regexp.MustCompile(`(?i)docs?/`).MatchString(f)
	}, dimension: "documentation-quality-review", label: "documentation"},
	{test: func(f string) bool {
		return regexp.MustCompile(`\.d\.ts$`).MatchString(f) || regexp.MustCompile(`(?i)(?:^|/)types?/`).MatchString(f)
	}, dimension: "type-safety-review", label: "type definition"},
	{test: func(f string) bool {
		return regexp.MustCompile(`(?i)store|state|redux|zustand|pinia`).MatchString(f)
	}, dimension: "state-management-review", label: "state management"},
	{test: func(f string) bool {
		return regexp.MustCompile(`(?i)Dockerfile|docker-compose|\.dockerfile$`).MatchString(f) ||
			regexp.MustCompile(`(?i)terraform|\.tf$|k8s|kubernetes`).MatchString(f)
	}, dimension: "infrastructure-review", label: "infrastructure"},
	{test: func(f string) bool {
		return regexp.MustCompile(`\.lock$`).MatchString(f) ||
			regexp.MustCompile(`package-lock|yarn\.lock|Gemfile\.lock|poetry\.lock`).MatchString(f)
	}, dimension: "dependency-management-review", label: "dependency lockfile"},
	{test: func(f string) bool {
		return regexp.MustCompile(`(?i)android/|ios/|\.swift$|\.kt$|\.dart$`).MatchString(f)
	}, dimension: "mobile-app-review", label: "mobile platform"},
	{test: func(f string) bool {
		return regexp.MustCompile(`\.env(?:\.|$)`).MatchString(f) || regexp.MustCompile(`(?i)(?:^|/)config/`).MatchString(f)
	}, dimension: "configuration-management-review", label: "configuration"},
}

func analyzeUncoveredFiles(uncoveredFiles []string) (suggestions []uncoveredSuggestion, stillUncovered []string) {
	if len(uncoveredFiles) == 0 {
		return nil, nil
	}

	type group struct {
		label string
		files []string
	}
	byDimension := map[string]*group{}
	var dimOrder []string

	for _, f := range uncoveredFiles {
		matched := false
		for _, entry := range uncoveredPatternCatalog {
			if entry.test(f) {
				g, exists := byDimension[entry.dimension]
				if !exists {
					g = &group{label: entry.label}
					byDimension[entry.dimension] = g
					dimOrder = append(dimOrder, entry.dimension)
				}
				g.files = append(g.files, f)
				matched = true
				break
			}
		}
		if !matched {
			stillUncovered = append(stillUncovered, f)
		}
	}

	for _, dim := range dimOrder {
		g := byDimension[dim]
		count := len(g.files)
		suffix := "s"
		if count == 1 {
			suffix = ""
		}
		suggestions = append(suggestions, uncoveredSuggestion{
			Dimension: dim,
			Files:     g.files,
			Reason:    fmt.Sprintf("%d %s file%s not covered by any dimension", count, g.label, suffix),
		})
	}

	return suggestions, stillUncovered
}

// ---------------------------------------------------------------------------
// Plan critique + refinement
// ---------------------------------------------------------------------------

func critiquePlan(dims []reviewDimWork, changedFiles []string) reviewPlanCritique {
	allMatched := map[string]bool{}
	for _, d := range dims {
		for _, f := range d.matchedFiles {
			allMatched[f] = true
		}
	}

	var uncoveredFiles []string
	for _, f := range changedFiles {
		if !allMatched[f] {
			uncoveredFiles = append(uncoveredFiles, f)
		}
	}

	// Over-broad and overlap checks cover every dispatched dimension
	// (ACTIVE or TRUNCATED): a TRUNCATED dimension gets an agent too.
	totalCount := len(changedFiles)
	var overBroad []string
	var active []reviewDimWork
	for _, d := range dims {
		if isDispatched(d.status) {
			active = append(active, d)
			if totalCount > 0 && float64(len(d.matchedFiles))/float64(totalCount) > 0.8 {
				overBroad = append(overBroad, d.name)
			}
		}
	}

	var overlappingPairs [][]string
	for i := 0; i < len(active); i++ {
		for j := i + 1; j < len(active); j++ {
			a := toStringSet(active[i].matchedFiles)
			b := toStringSet(active[j].matchedFiles)
			if len(a) == len(b) && setsEqual(a, b) {
				overlappingPairs = append(overlappingPairs, []string{active[i].name, active[j].name})
			}
		}
	}

	suggestions, still := analyzeUncoveredFiles(uncoveredFiles)

	return reviewPlanCritique{
		UncoveredFiles:       emptyIfNil(uncoveredFiles),
		UncoveredSuggestions: emptySuggestionsIfNil(suggestions),
		StillUncovered:       emptyIfNil(still),
		OverBroadDimensions:  emptyIfNil(overBroad),
		OverlappingPairs:     emptyPairsIfNil(overlappingPairs),
		// MaxParallelDimensions is set by the caller from the resolved config.
	}
}

// isDispatched reports whether a dimension status gets a reviewer agent.
// Both ACTIVE and TRUNCATED dimensions are dispatched; TRUNCATED only means
// the dimension's diff is partial.
func isDispatched(status string) bool {
	return status == "ACTIVE" || status == "TRUNCATED"
}

// planWaves orders the started dimensions (severity high to low,
// unknown = medium, ties by fewer matched files) and splits the names
// into waves of at most maxParallel. It never changes a status.
// No started dimension returns an empty, non-nil slice.
func planWaves(dims []reviewDimWork, maxParallel int) [][]string {
	// resolveMaxParallelDimensions never returns a value below 1. The guard
	// keeps the split loop finite if a caller passes one anyway.
	if maxParallel < 1 {
		maxParallel = 1
	}

	var active []*reviewDimWork
	for i := range dims {
		if isDispatched(dims[i].status) {
			active = append(active, &dims[i])
		}
	}

	sort.SliceStable(active, func(i, j int) bool {
		ri := severityRank[active[i].severity]
		if ri == 0 {
			ri = 3
		}
		rj := severityRank[active[j].severity]
		if rj == 0 {
			rj = 3
		}
		if ri != rj {
			return ri > rj
		}
		return len(active[i].matchedFiles) < len(active[j].matchedFiles)
	})

	waves := [][]string{}
	for start := 0; start < len(active); start += maxParallel {
		end := start + maxParallel
		if end > len(active) {
			end = len(active)
		}
		wave := make([]string, 0, end-start)
		for _, d := range active[start:end] {
			wave = append(wave, d.name)
		}
		waves = append(waves, wave)
	}
	return waves
}

// reviewWaveNext returns the manifest-mode ReviewPrepareOut.Next text: how
// to start the waves, or, with zero waves or a dry run, that no ledger
// exists. Zero waves wins over a dry run.
func reviewWaveNext(manifestPath string, waveCount int, dryRun bool) string {
	if waveCount == 0 {
		return "No dimension matches the diff. Report zero findings. No ledger exists."
	}
	if dryRun {
		return "Dry run: print the plan from the manifest and stop. No ledger exists."
	}
	return fmt.Sprintf("Read the manifest at %s. Start the agents of waves[0] in one message, poll until the wave ends, then start the next wave. Waves: %d.", manifestPath, waveCount)
}

// resolveMaxParallelDimensions reads [review] maxParallelDimensions.
// It checks for the old maxDimensions key first. That key returns a
// DomainError, also when maxParallelDimensions is set.
//
// It returns defaultMaxParallelDimensions when the section or key is absent.
// A value that is not a finite whole number >= 1 (a string, 0, 2.5, inf, nan)
// returns a *mcpserver.DomainError. A whole number above math.MaxInt32 is
// clamped to math.MaxInt32: there is no upper limit, and the clamp keeps the
// float-to-int conversion defined.
func resolveMaxParallelDimensions(reviewCfg map[string]any) (int, error) {
	if reviewCfg == nil {
		return defaultMaxParallelDimensions, nil
	}
	if _, old := reviewCfg["maxDimensions"]; old {
		return 0, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("[review] maxDimensions in %s was renamed to maxParallelDimensions. It now sets how many review agents run at the same time. Every dimension runs.", config.LocalFilesLabel),
			Suggestion: "Rename the key to maxParallelDimensions (keep the value), then retry review_prepare.",
		}
	}
	raw, present := reviewCfg["maxParallelDimensions"]
	if !present {
		return defaultMaxParallelDimensions, nil
	}
	v, ok := raw.(float64)
	if !ok || math.IsInf(v, 0) || v < 1 || v != math.Trunc(v) {
		return 0, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("[review] maxParallelDimensions in %s must be a whole number >= 1, got %v", config.LocalFilesLabel, raw),
			Suggestion: fmt.Sprintf("Set maxParallelDimensions to a whole number of 1 or more (for example maxParallelDimensions = 12), or delete the key to use the default of %d, then retry review_prepare.", defaultMaxParallelDimensions),
		}
	}
	if v > math.MaxInt32 {
		return math.MaxInt32, nil
	}
	return int(v), nil
}

// ---------------------------------------------------------------------------
// Commit context
// ---------------------------------------------------------------------------

func getCommitFileMap(base, dir string) map[string][]commitEntry {
	raw, err := execx.Run("git", []string{
		"log", "--format=COMMIT:%H %s", "--name-only", base + "..HEAD",
	}, execx.Options{Dir: dir})
	if err != nil || raw == "" {
		return nil
	}

	result := map[string][]commitEntry{}
	var current *commitEntry

	for _, line := range strings.Split(raw, "\n") {
		if strings.HasPrefix(line, "COMMIT:") {
			rest := line[7:]
			hash := rest
			subject := ""
			if idx := strings.IndexByte(rest, ' '); idx >= 0 {
				hash = rest[:8]
				subject = rest[idx+1:]
			} else if len(hash) > 8 {
				hash = hash[:8]
			}
			current = &commitEntry{Hash: hash, Subject: subject}
		} else if trimmed := strings.TrimSpace(line); trimmed != "" && current != nil {
			commits := result[trimmed]
			if len(commits) < maxCommitsPerFile {
				result[trimmed] = append(commits, *current)
			}
		}
	}

	return result
}

// ---------------------------------------------------------------------------
// Diff fetching
// ---------------------------------------------------------------------------

func fetchDiff(base, dir, scope string) string {
	var args []string
	switch scope {
	case "committed":
		args = []string{"diff", base + "...HEAD"}
	case "staged":
		args = []string{"diff", "--cached"}
	case "working":
		args = []string{"diff", "HEAD"}
	case "worktree":
		args = []string{"diff", base}
	default: // "all"
		args = []string{"diff", base + "...HEAD"}
	}
	args = append(args, "--", ":/", paths.ItemsExcludePathspec)
	raw, err := execx.Run("git", args, execx.Options{Dir: dir})
	if err != nil {
		return ""
	}
	return raw
}

// countChangedLines sums added and removed lines across a unified diff,
// excluding the "+++ "/"--- " file header lines emitted per file hunk.
func countChangedLines(diff string) int {
	if diff == "" {
		return 0
	}
	count := 0
	for _, line := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"):
			continue
		case strings.HasPrefix(line, "+"), strings.HasPrefix(line, "-"):
			count++
		}
	}
	return count
}

// ---------------------------------------------------------------------------
// Dimension loading and matching
// ---------------------------------------------------------------------------

// loadAndMatchDimensions loads the dimensions under projectRoot and matches
// them against changedFiles. A missing folder yields no dimensions and no
// error; a folder that exists but cannot be listed returns the read error.
func loadAndMatchDimensions(projectRoot string, changedFiles []string) ([]reviewDimWork, error) {
	dimDir := filepath.Join(projectRoot, paths.DataDir, paths.ReviewDimensionsSubdir)
	loaded, err := dimensions.Load(dimDir)
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", dimDir, err)
	}
	if len(loaded) == 0 {
		return nil, nil
	}

	var result []reviewDimWork
	for _, d := range loaded {
		// Skip dimensions with structural errors.
		if d.Err != nil {
			continue
		}
		if d.Meta == nil {
			continue
		}
		name, _ := d.Meta["name"].(string)
		if name == "" {
			continue
		}
		// Triggers must be present and usable.
		triggersRaw, _ := d.Meta["triggers"].([]any)
		if len(triggersRaw) == 0 {
			continue
		}

		desc, _ := d.Meta["description"].(string)
		sev, _ := d.Meta["severity"].(string)
		if sev == "" {
			sev = "medium"
		}
		rfd, _ := d.Meta["requires-full-diff"].(bool)
		var model *string
		if m, ok := d.Meta["model"].(string); ok && m != "" {
			model = &m
		}

		mf := matchFiles(d.Meta, changedFiles)

		status := "ACTIVE"
		if len(mf.matched) == 0 {
			status = "SKIPPED"
		} else if mf.truncated {
			status = "TRUNCATED"
		}

		result = append(result, reviewDimWork{
			name:             name,
			description:      desc,
			severity:         sev,
			requiresFullDiff: rfd,
			model:            model,
			status:           status,
			matchedFiles:     mf.matched,
			droppedFiles:     mf.dropped,
			matchedCount:     len(mf.matched),
			truncated:        mf.truncated,
			body:             d.Body,
			common:           d.Common,
			warnings:         dimensions.Validate(d),
		})
	}

	return result, nil
}

// ---------------------------------------------------------------------------
// Core logic (separated from handler for testability)
// ---------------------------------------------------------------------------

// reviewBranchUnsafeRe matches any character not safe for a bare filename
// segment, mirroring review/SKILL.md's prior inline shell substitution
// "${branch//[^a-zA-Z0-9_-]/-}" used to sanitize a branch name for a
// .sdlc-v2/reviews/ filename.
var reviewBranchUnsafeRe = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// reviewWorkerRunRe matches each run of characters not allowed in a review
// worker id, after the dimension name is lowercased.
var reviewWorkerRunRe = regexp.MustCompile(`[^a-z0-9_-]+`)

// reviewWorkerID returns the ledger worker id of a review dimension: the
// lowercased name with each run of other characters replaced by one "-".
func reviewWorkerID(name string) string {
	return reviewWorkerRunRe.ReplaceAllString(strings.ToLower(name), "-")
}

// reviewWriteJSON writes the manifest and run.meta. Tests replace it to force
// a write failure.
var reviewWriteJSON = fsx.AtomicWriteJSON

// reviewCurrentBranch reads the branch under review. Tests replace it to
// force a git failure.
var reviewCurrentBranch = gitx.CurrentBranch

// reviewGitStatus reads the working tree status. Tests replace it to force a
// git failure.
var reviewGitStatus = gitx.Status

// writeReviewRunMeta writes runs/ledger/<runID>/run.meta with the run plan:
// branch, startedAt, shipRunId (when the ship review step of branch is
// in_progress), the worker ids by wave, and every planned dimension. It
// creates the ledger run folder and replaces an existing run.meta.
//
// An empty branch (the branch could not be read) gives a run.meta with an
// empty branch and no shipRunId, so the dashboard cannot join the review to
// its ship run.
//
// When the run.meta write fails and this call created the ledger run folder,
// it removes that folder, so no run folder without a run.meta stays behind.
//
// A ship state that cannot be read gives no shipRunId. reviewPrepare calls
// writeReviewRunMetaShip instead, so it can warn about that.
func writeReviewRunMeta(root, branch, runID string, startedAt time.Time, waves [][]string) error {
	shipRunID := ""
	if branch != "" {
		shipRunID, _ = reviewShipRunID(root, branch)
	}
	return writeReviewRunMetaShip(root, branch, shipRunID, runID, startedAt, waves)
}

// reviewShipRunID returns the run id of the ship state of branch when its
// review step is in_progress. It returns "" and no error when there is no
// ship state or its review step has any other status. It returns the error
// of the ship state lookup, so the caller can warn that run.meta has no
// shipRunId.
func reviewShipRunID(root, branch string) (string, error) {
	st, err := state.Find(root, "ship", branch)
	if err != nil {
		return "", err
	}
	if st == nil {
		return "", nil
	}
	step := shipFindStepEntry(st.Data, "review")
	if step == nil {
		return "", nil
	}
	if status, _ := step["status"].(string); status != StepInProgress {
		return "", nil
	}
	return state.RunID(st), nil
}

// writeReviewRunMetaShip is writeReviewRunMeta with a shipRunId that the
// caller resolved. An empty shipRunID writes no shipRunId.
func writeReviewRunMetaShip(root, branch, shipRunID, runID string, startedAt time.Time, waves [][]string) error {
	meta := reviewRunMeta{
		Branch:     branch,
		StartedAt:  startedAt.UTC().Format(time.RFC3339),
		ShipRunID:  shipRunID,
		Waves:      make([][]string, 0, len(waves)),
		Dimensions: []reviewRunMetaDimension{},
	}
	for wi, wave := range waves {
		ids := make([]string, 0, len(wave))
		for _, name := range wave {
			id := reviewWorkerID(name)
			ids = append(ids, id)
			meta.Dimensions = append(meta.Dimensions, reviewRunMetaDimension{
				Name:     name,
				WorkerID: id,
				Wave:     wi + 1,
			})
		}
		meta.Waves = append(meta.Waves, ids)
	}
	dir := ledgerDir(root, runID)
	_, statErr := os.Stat(dir)
	created := errors.Is(statErr, os.ErrNotExist)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := reviewWriteJSON(ledgerRunMetaPath(root, runID), meta); err != nil {
		if created {
			// Best effort: the run.meta write error is the one to return.
			// A folder left behind holds no worker file, so the dashboard
			// shows no review for it.
			_ = os.RemoveAll(dir)
		}
		return err
	}
	return nil
}

// reviewPrepare builds the review manifest for the changed files, writes it
// to a new folder under .sdlc-v2/scratch/ of projectRoot, and (unless this
// is a dry run or no wave matches) writes the run.meta file for the review
// run. In save mode it saves a review report and returns before any of that.
func reviewPrepare(projectRoot, activeRoot string, in ReviewPrepareIn) (ReviewPrepareOut, error) {
	if in.SaveReview {
		return saveReviewComment(projectRoot, activeRoot, in)
	}

	// KD5 gate: config version check.
	if !in.SkipConfigCheck {
		if err := configmigrate.Verify(projectRoot); err != nil {
			return ReviewPrepareOut{}, &mcpserver.DataError{
				Msg:        fmt.Sprintf("config-version: %s", err.Error()),
				Suggestion: "Run the sdlc migrate tool with action \"config\" to bring the project config up to date, then retry review_prepare. Pass skipConfigCheck only when the mismatch is known and intentional.",
				Cause:      err,
			}
		}
	}

	// Resolve scope from config. Target overrides base branch.
	scope := "all"
	reviewCfg, err := config.ReadSection(projectRoot, "review")
	if err != nil && !errors.Is(err, config.ErrNotFound) {
		return ReviewPrepareOut{}, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("read [review] section of %s: %s", config.LocalFilesLabel, err.Error()),
			Suggestion: "Fix the TOML syntax in the file the error names (or delete it to use defaults), then retry review_prepare.",
			Cause:      err,
		}
	}
	maxParallel, err := resolveMaxParallelDimensions(reviewCfg)
	if err != nil {
		return ReviewPrepareOut{}, err
	}
	if reviewCfg != nil {
		if s, ok := reviewCfg["scope"].(string); ok && isValidScope(s) {
			scope = s
		}
	}

	isLocalScope := scope == "staged" || scope == "working"

	// Resolve base branch. The local scopes diff against no base ref, so
	// target is ignored for them and base_branch stays null.
	var base string
	switch {
	case isLocalScope:
		// No base ref.
	case in.Target != "":
		base = in.Target
	default:
		configured := config.GitBaseBranch(projectRoot)
		if configured != "" {
			if err := gitx.FetchBranch(activeRoot, "origin", configured); err != nil {
				return ReviewPrepareOut{}, &mcpserver.DomainError{
					Msg:        fmt.Sprintf("base branch %q not found on origin", configured),
					Suggestion: "Push the branch, fix [git] baseBranch in .sdlc-v2/config.toml, or pass target explicitly.",
					Cause:      err,
				}
			}
		}
		b, err := gitx.BaseBranch(activeRoot, configured)
		if err != nil {
			return ReviewPrepareOut{}, &mcpserver.InfraError{
				Msg:        fmt.Sprintf("detect base branch: %s", err.Error()),
				Suggestion: "Pass target with an explicit base branch/ref, or set review.scope to \"staged\" or \"working\" to skip base-branch detection, then retry review_prepare.",
				Cause:      err,
			}
		}
		base = b
	}

	// Git state.
	// A failed branch read does not stop the review, but run.meta then has
	// an empty branch and no shipRunId: say so in the warnings.
	var gitWarnings []string
	currentBranch, branchErr := reviewCurrentBranch(activeRoot)
	if branchErr != nil {
		currentBranch = ""
		gitWarnings = append(gitWarnings, fmt.Sprintf("the current branch could not be read (%s): current_branch and run.meta branch are empty, so the review will not join its ship run", branchErr.Error()))
	}
	// A failed status read does not stop the review: uncommitted_changes is
	// reported as false and the warning says so.
	statusOut, statusErr := reviewGitStatus(activeRoot)
	if statusErr != nil {
		gitWarnings = append(gitWarnings, fmt.Sprintf("git status could not be read (%s): uncommitted_changes is reported as false", statusErr.Error()))
	}
	uncommittedChanges := statusOut != ""

	// Changed files. A failing git command (e.g. a target ref git cannot
	// resolve) is reported as such, not folded into "No changed files".
	changedFiles, err := getChangedFilesList(base, activeRoot, scope)
	if err != nil {
		if base != "" {
			return ReviewPrepareOut{}, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("git diff against base ref %q failed: %s", base, err.Error()),
				Suggestion: "Check that " + base + " names an existing branch, tag, or commit (git rev-parse --verify " + base + "), fetch it if it exists only on the remote, then retry review_prepare with a valid target.",
				Cause:      err,
			}
		}
		return ReviewPrepareOut{}, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("git diff for scope %s failed: %s", scope, err.Error()),
			Suggestion: "Check that the repository has a valid HEAD commit for the configured scope (" + scope + "), or adjust review.scope, then retry review_prepare.",
			Cause:      err,
		}
	}
	if len(changedFiles) == 0 {
		return ReviewPrepareOut{}, &mcpserver.DomainError{
			Msg:        "No changed files found",
			Suggestion: "Check that there are changes for the configured scope (" + scope + ") relative to the base branch, or adjust review.scope or target, then retry review_prepare.",
		}
	}

	// Load and match dimensions. Dimension files are git-tracked content, so
	// per the root rule they load from the ACTIVE worktree, not projectRoot
	// (MainRoot) -- a branch-local dimension file must be visible even inside
	// a linked worktree.
	dims, err := loadAndMatchDimensions(activeRoot, changedFiles)
	if err != nil {
		return ReviewPrepareOut{}, &mcpserver.InfraError{
			Msg:        err.Error(),
			Suggestion: "Check that " + paths.DataDir + "/review-dimensions is a readable directory (fix its permissions, or remove it if it is a file), then retry review_prepare.",
			Cause:      err,
		}
	}
	if len(dims) == 0 {
		return ReviewPrepareOut{}, &mcpserver.DomainError{
			Msg:        "No review dimensions found in " + paths.DataDir + "/review-dimensions/",
			Suggestion: "Run migrate with action \"import\" to pull review-dimensions from the legacy plugin, or add dimension files to " + paths.DataDir + "/review-dimensions/, then retry review_prepare.",
		}
	}

	// Commit context (branch-based scopes only).
	if !isLocalScope && base != "" {
		commitFileMap := getCommitFileMap(base, activeRoot)
		for i := range dims {
			var fc []fileContextEntry
			for _, f := range dims[i].matchedFiles {
				fc = append(fc, fileContextEntry{
					File:    f,
					Commits: commitFileMap[f],
				})
			}
			dims[i].fileContext = fc
		}
	}

	// Fetch diff and split by file.
	rawDiff := fetchDiff(base, activeRoot, scope)
	fileDiffs := gitx.SplitDiffByFile(rawDiff)
	fileDiffMap := map[string]string{}
	for _, fd := range fileDiffs {
		fileDiffMap[fd.Path] = fd.Content
	}

	// Create the scratch folder for diff and slice files under
	// .sdlc-v2/scratch/ of the main worktree; scratchMkdirTemp also removes
	// old sdlc-review-* folders there.
	tmpDir, err := scratchMkdirTemp(projectRoot, "sdlc-review-")
	if err != nil {
		return ReviewPrepareOut{}, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("create temp dir: %s", err.Error()),
			Suggestion: scratchSuggestion(err, "Check disk space and write permission on .sdlc-v2/scratch/ of the main worktree, then retry review_prepare."),
			Cause:      err,
		}
	}

	// Every started dimension gets files. planWaves sets only the start order.
	waves := planWaves(dims, maxParallel)

	// Write .diff and .slice.json files for every started dimension.
	for i := range dims {
		d := &dims[i]
		if !isDispatched(d.status) {
			continue
		}

		// Build concatenated diff for this dimension's matched files.
		var parts []string
		for _, f := range d.matchedFiles {
			if chunk, ok := fileDiffMap[f]; ok {
				parts = append(parts, chunk)
			}
		}
		dimDiff := strings.Join(parts, "\n")

		// Apply difftrunc.Truncate unless requires-full-diff is set. This is a
		// separate cap from the matched-file-count truncation that set
		// d.truncated above (matchFiles/loadAndMatchDimensions) — a dimension
		// can pass the file-count cap yet still have its concatenated diff
		// exceed DefaultDiffMaxBytes, silently dropping whole files. OR the
		// two together so manifest.dimensions[].truncated reflects either cap,
		// not just the file-count one.
		if !d.requiresFullDiff {
			beforeTrunc := dimDiff
			dimDiff = difftrunc.Truncate(dimDiff, difftrunc.DefaultDiffMaxBytes, gitx.SplitDiffByFile)
			if dimDiff != beforeTrunc {
				d.truncated = true
				if d.status == "ACTIVE" {
					d.status = "TRUNCATED"
				}
			}
		}

		// The max-files cap dropped whole matched files before the diff was
		// built. Say so in the diff itself, after any byte-cap footer, so the
		// reviewer agent knows its diff is partial.
		if len(d.droppedFiles) > 0 {
			dimDiff += "\n" + maxFilesFooter(len(d.matchedFiles), d.droppedFiles)
		}

		// Write .diff file.
		diffPath := filepath.Join(tmpDir, d.name+".diff")
		if err := os.WriteFile(diffPath, []byte(dimDiff), 0644); err != nil {
			return ReviewPrepareOut{}, &mcpserver.InfraError{
				Msg:        fmt.Sprintf("write diff %s: %s", diffPath, err.Error()),
				Suggestion: "Check write permission and free disk space in the temp review directory " + tmpDir + ", then retry review_prepare.",
				Cause:      err,
			}
		}
		dp := diffPath
		d.diffFile = &dp

		// Build slice body with common prompt prepended (KD16 fold).
		sliceBody := d.body
		if d.common != "" {
			sliceBody = "## Common Review Instructions\n\n" + d.common + "\n\n" + d.body
		}

		// Write .slice.json file.
		slicePath := filepath.Join(tmpDir, d.name+".slice.json")
		sliceData := dimSlice{
			Body:         sliceBody,
			MatchedFiles: emptyIfNil(d.matchedFiles),
			FileContext:  emptyFileContextIfNil(d.fileContext),
			Warnings:     emptyIfNil(d.warnings),
		}
		sliceJSON, err := json.Marshal(sliceData)
		if err != nil {
			return ReviewPrepareOut{}, &mcpserver.InfraError{
				Msg:        fmt.Sprintf("marshal slice %s: %s", slicePath, err.Error()),
				Suggestion: "Check dimension " + d.name + "'s body and file-context content for invalid UTF-8 or unsupported values, then retry review_prepare.",
				Cause:      err,
			}
		}
		if err := os.WriteFile(slicePath, sliceJSON, 0644); err != nil {
			return ReviewPrepareOut{}, &mcpserver.InfraError{
				Msg:        fmt.Sprintf("write slice %s: %s", slicePath, err.Error()),
				Suggestion: "Check write permission and free disk space in the temp review directory " + tmpDir + ", then retry review_prepare.",
				Cause:      err,
			}
		}
		sp := slicePath
		d.sliceFile = &sp
	}

	// Plan critique.
	critique := critiquePlan(dims, changedFiles)
	critique.MaxParallelDimensions = maxParallel

	// Commit count (branch-based scopes).
	commitCount := 0
	if !isLocalScope && base != "" {
		if c, err := gitx.CommitCount(activeRoot, base); err == nil {
			commitCount = c
		}
	}

	// PR metadata (best effort: a failed lookup becomes a warning). The
	// local scopes and the worktree scope (git diff <base>, which compares
	// the base to the working tree) review uncommitted changes, which are
	// not part of any PR, so they skip the lookup: the skill must not offer
	// to post such a review to the branch's PR.
	reviewsUncommitted := isLocalScope || scope == "worktree"
	pr := reviewManifestPR{Exists: false}
	var warnings []string
	if !reviewsUncommitted {
		pr, warnings = lookupReviewPR(activeRoot)
	}
	warnings = append(gitWarnings, warnings...)

	// Build index entries.
	var indexEntries []reviewDimIndexEntry
	for _, d := range dims {
		dispatched := d.status == "ACTIVE" || d.status == "TRUNCATED"
		var sliceFile *string
		if dispatched {
			sliceFile = d.sliceFile
		}
		indexEntries = append(indexEntries, reviewDimIndexEntry{
			Name:             d.name,
			Description:      d.description,
			Severity:         d.severity,
			Model:            d.model,
			Status:           d.status,
			RequiresFullDiff: d.requiresFullDiff,
			Truncated:        d.truncated,
			MatchedCount:     d.matchedCount,
			DiffFile:         d.diffFile,
			SliceFile:        sliceFile,
			WorkerID:         reviewWorkerID(d.name),
		})
	}

	// Summary.
	activeDimCount := 0
	skippedDimCount := 0
	for _, d := range dims {
		switch d.status {
		case "ACTIVE", "TRUNCATED":
			activeDimCount++
		case "SKIPPED":
			skippedDimCount++
		}
	}

	summary := ReviewPrepareSummary{
		TotalDimensions:     len(dims),
		ActiveDimensions:    activeDimCount,
		SkippedDimensions:   skippedDimCount,
		WaveCount:           len(waves),
		TotalChangedFiles:   len(changedFiles),
		UncoveredFileCount:  len(critique.UncoveredFiles),
		SuggestedDimensions: len(critique.UncoveredSuggestions),

		DimensionsTotal:   len(dims),
		DimensionsApplied: activeDimCount,
		FilesChanged:      len(changedFiles),
		CommitCount:       commitCount,
		LinesChanged:      countChangedLines(rawDiff),
		Scope:             scope,
		HasPR:             pr.Exists,
	}

	// Build and write manifest.
	var baseBranch *string
	if base != "" {
		baseBranch = &base
	}

	// One instant for the manifest timestamp, the run id, and run.meta's
	// startedAt. A dry run or zero waves has no ledger, so no run id.
	now := time.Now().UTC()
	timestamp := now.Format(time.RFC3339)
	writeRunMeta := len(waves) > 0 && !in.DryRun
	runID := ""
	if writeRunMeta {
		runID = "review-" + reviewBranchUnsafeRe.ReplaceAllString(timestamp, "-")
	}

	// A ship state that cannot be read does not stop the review, but
	// run.meta then has no shipRunId: say so in the warnings.
	shipRunID := ""
	if writeRunMeta && currentBranch != "" {
		id, err := reviewShipRunID(projectRoot, currentBranch)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("the ship state could not be read (%s): run.meta has no shipRunId, so the review will not join its ship run", err.Error()))
		}
		shipRunID = id
	}

	manifest := reviewManifest{
		Version:            1,
		Timestamp:          timestamp,
		SubagentModel:      "sonnet",
		PluginVersion:      pluginVersion,
		Scope:              scope,
		BaseBranch:         baseBranch,
		CurrentBranch:      currentBranch,
		UncommittedChanges: uncommittedChanges,
		Git: reviewManifestGit{
			CommitCount:       commitCount,
			ChangedFilesCount: len(changedFiles),
		},
		PR:           pr,
		Dimensions:   indexEntries,
		PlanCritique: critique,
		Waves:        waves,
		Summary:      summary,
		DiffDir:      tmpDir,
		Warnings:     emptyIfNil(warnings),
		RunID:        runID,
	}

	manifestPath := filepath.Join(tmpDir, "manifest.json")
	if err := reviewWriteJSON(manifestPath, manifest); err != nil {
		return ReviewPrepareOut{}, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("write manifest: %s", err.Error()),
			Suggestion: "Check write permission and free disk space in the temp review directory " + tmpDir + ", then retry review_prepare.",
			Cause:      err,
		}
	}

	// run.meta goes after the manifest: a failed manifest write then leaves
	// no ledger folder for the dashboard to show.
	if writeRunMeta {
		if err := writeReviewRunMetaShip(projectRoot, currentBranch, shipRunID, runID, now, waves); err != nil {
			return ReviewPrepareOut{}, &mcpserver.InfraError{
				Msg:        fmt.Sprintf("write %s: %s", ledgerRunMetaPath(projectRoot, runID), err.Error()),
				Suggestion: "Check write access to " + paths.DataDir + "/" + paths.RunsSubdir + "/ledger/ and call review_prepare again.",
				Cause:      err,
			}
		}
	}

	return ReviewPrepareOut{
		ManifestPath: manifestPath,
		Summary:      summary,
		Style:        chatStyleFor(projectRoot),
		Warnings:     manifest.Warnings,
		Next:         reviewWaveNext(manifestPath, len(waves), in.DryRun),
	}, nil
}

// lookupReviewPR finds the PR of the active worktree's branch. Only an OPEN
// PR counts: with no open PR, gh pr view falls back to the branch's newest
// closed or merged PR, which cannot take a review comment usefully. A failed
// lookup (gh missing, not authenticated, network error) never fails the
// tool: it yields exists:false plus a warning.
func lookupReviewPR(dir string) (reviewManifestPR, []string) {
	meta := ghx.PRForBranch(dir)
	var warnings []string
	if meta.ErrorMessage != "" {
		warnings = append(warnings, "PR lookup failed, so pr.exists is false: "+meta.ErrorMessage)
	}
	if !meta.Exists || meta.State != "OPEN" {
		return reviewManifestPR{Exists: false}, warnings
	}

	owner, repo, err := ghx.ParseRemoteOwner(meta.URL)
	if err != nil {
		warnings = append(warnings, fmt.Sprintf("open PR #%d found, but its owner/repo cannot be read from URL %q, so pr.exists is false: %s", meta.Number, meta.URL, err.Error()))
		return reviewManifestPR{Exists: false}, warnings
	}

	number, title, url, state := meta.Number, meta.Title, meta.URL, meta.State
	return reviewManifestPR{
		Exists: true,
		Number: &number,
		Title:  &title,
		URL:    &url,
		State:  &state,
		Owner:  &owner,
		Repo:   &repo,
	}, warnings
}

// ---------------------------------------------------------------------------
// Git helpers
// ---------------------------------------------------------------------------

// getChangedFilesList returns the changed files for scope. A failing git
// command is returned as an error (its message carries git's stderr), so a
// bad base ref is not mistaken for an empty change set.
func getChangedFilesList(base, dir, scope string) ([]string, error) {
	var args []string
	switch scope {
	case "committed":
		args = []string{"diff", "--name-only", base + "...HEAD"}
	case "staged":
		args = []string{"diff", "--name-only", "--cached"}
	case "working":
		args = []string{"diff", "--name-only", "HEAD"}
	case "worktree":
		args = []string{"diff", "--name-only", base}
	default: // "all"
		args = []string{"diff", "--name-only", base + "...HEAD"}
	}

	args = append(args, "--", ":/", paths.ItemsExcludePathspec)

	raw, err := execx.Run("git", args, execx.Options{Dir: dir})
	if err != nil {
		return nil, err
	}

	var files []string
	for _, line := range strings.Split(raw, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			files = append(files, trimmed)
		}
	}
	return files, nil
}

func isValidScope(s string) bool {
	for _, v := range validScopes {
		if v == s {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Utility helpers
// ---------------------------------------------------------------------------

func toStringSet(ss []string) map[string]bool {
	m := make(map[string]bool, len(ss))
	for _, s := range ss {
		m[s] = true
	}
	return m
}

func setsEqual(a, b map[string]bool) bool {
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

func emptyIfNil(ss []string) []string {
	if ss == nil {
		return []string{}
	}
	return ss
}

func emptySuggestionsIfNil(ss []uncoveredSuggestion) []uncoveredSuggestion {
	if ss == nil {
		return []uncoveredSuggestion{}
	}
	return ss
}

func emptyPairsIfNil(ss [][]string) [][]string {
	if ss == nil {
		return [][]string{}
	}
	return ss
}

func emptyFileContextIfNil(fc []fileContextEntry) []fileContextEntry {
	if fc == nil {
		return []fileContextEntry{}
	}
	return fc
}

// saveReviewComment is save mode's core logic: persist in.Content to
// <projectRoot>/.sdlc-v2/reviews/<branch>-<date>.md, so review/SKILL.md's
// Step 7 can save a review comment through this tool instead of a bare
// mkdir/cp to a .sdlc-v2/ path. Rooted at projectRoot (worktree.MainRoot())
// rather than activeRoot, since .sdlc-v2/ state must land in the main
// worktree regardless of which linked worktree a review runs in; the
// branch name itself is still read from activeRoot (the branch actually
// under review).
func saveReviewComment(projectRoot, activeRoot string, in ReviewPrepareIn) (ReviewPrepareOut, error) {
	if in.Content == "" {
		return ReviewPrepareOut{}, &mcpserver.DomainError{
			Msg:        "review_prepare: content is required when saveReview is true",
			Suggestion: "Pass the review comment body as content when saveReview is true.",
		}
	}

	branch, err := gitx.CurrentBranch(activeRoot)
	if err != nil || branch == "" {
		branch = "detached"
	}
	branchSafe := reviewBranchUnsafeRe.ReplaceAllString(branch, "-")

	dir := filepath.Join(projectRoot, paths.DataDir, paths.ReviewsSubdir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ReviewPrepareOut{}, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("create %s: %s", dir, err.Error()),
			Suggestion: "Create " + paths.DataDir + "/reviews manually with write permission, or free disk space on the project root, then retry review_prepare with saveReview true.",
			Cause:      err,
		}
	}

	outPath := filepath.Join(dir, fmt.Sprintf("%s-%s.md", branchSafe, time.Now().UTC().Format("2006-01-02")))
	if err := os.WriteFile(outPath, []byte(in.Content), 0o644); err != nil {
		return ReviewPrepareOut{}, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("write %s: %s", outPath, err.Error()),
			Suggestion: "Check write permission on " + paths.DataDir + "/reviews and free disk space on the project root, then retry review_prepare with the same content.",
			Cause:      err,
		}
	}

	return ReviewPrepareOut{
		Saved: true,
		Next:  "Review saved to .sdlc-v2/reviews/ — not posted to the PR.",
		Style: chatStyleFor(projectRoot),
	}, nil
}

// ---------------------------------------------------------------------------
// Registration
// ---------------------------------------------------------------------------

// RegisterReviewTools registers review_prepare on the server.
func RegisterReviewTools(s *mcpserver.Server) {
	mcpserver.Register(s, "review_prepare",
		fmt.Sprintf("Pre-compute review manifest: git state, dimension matching, diff slicing, commit context, open-PR lookup via gh. Writes manifest + per-dimension .diff and .slice.json files to a new folder under .sdlc-v2/scratch/ of the main worktree. With saveReview:true, persists content verbatim to .sdlc-v2/reviews/<branch>-<date>.md instead. Also returns style: the plugin-wide communication style; follow style.guide in chat and questions. Reads scope and maxParallelDimensions (review agents that run at the same time, default %d, minimum 1) from the [review] section of .sdlc-v2/local.toml, merged over ~/.sdlc/local.toml. The manifest field waves lists every started dimension name, most severe first, in groups of maxParallelDimensions. Start waves[0] first, wait for it, then start the next wave. An old maxDimensions key returns an error that names the new key. An invalid maxParallelDimensions or an unreadable local.toml returns an error. Each call mints a new manifest run_id (\"review-\" plus the sanitized timestamp) and gives each dimension a worker_id (the lowercased name, each run of other characters replaced by one \"-\"). With at least one wave, it writes .sdlc-v2/runs/ledger/<run_id>/run.meta: branch, startedAt, shipRunId (when the branch's ship review step is in_progress), waves of worker ids, and dimensions [{name, workerId, wave}]. When the current branch cannot be read, run.meta has an empty branch and no shipRunId, so the review will not join its ship run; the result warnings say so. When the ship state cannot be read, run.meta has no shipRunId and the result warnings say so. With dryRun:true or zero waves, it writes no run.meta and run_id is \"\". A failed run.meta write returns an error with no manifest path and leaves no ledger run folder. The changed-file list and the diffs hold no item file under .sdlc-v2/items/. With item changes only, the call returns the error \"No changed files found\".", defaultMaxParallelDimensions),
		mcpserver.Annotations{
			Title:       "Prepare code review payload",
			ReadOnly:    false,
			Destructive: true,
			Idempotent:  false,
			OpenWorld:   true,
		},
		func(ctx mcpserver.Ctx, in ReviewPrepareIn) (ReviewPrepareOut, error) {
			root, err := worktree.MainRoot()
			if err != nil {
				return ReviewPrepareOut{}, &mcpserver.InfraError{
					Msg:        fmt.Sprintf("resolve project root: %s", err.Error()),
					Suggestion: "Run review_prepare from inside a git repository with a working git installation, then retry.",
					Cause:      err,
				}
			}
			activeRoot, err := worktree.ActiveRoot()
			if err != nil {
				activeRoot = root
			}
			return reviewPrepare(root, activeRoot, in)
		},
	)
}
