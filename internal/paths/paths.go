// Package paths centralizes the SDLC data-directory constant so every
// internal package references a single definition instead of scattering
// ".sdlc-v2" literals across the tree.
package paths

import (
	"os"
	"path/filepath"
	"time"
)

// DataDir is the project-level directory name that holds SDLC configuration,
// state, and execution artifacts.  All runtime path construction must use this
// constant (or ProjectDir) rather than a bare string literal.
const DataDir = ".sdlc-v2"

// LegacyDataDir is the directory name used by the previous plugin version.
// It exists so that migration / import logic can reference the old location
// without re-introducing a scattered literal.
const LegacyDataDir = ".sdlc"

// RunsSubdir is the subdirectory (under DataDir) that holds execution-state
// run files. It replaces the older "execution" subdirectory name; see
// internal/state for the legacy fallback that still reads the old location.
const RunsSubdir = "runs"

// HistorySubdir is the subdirectory (under DataDir) that holds the durable
// cross-run history store: the run log and the deferred-issue backlog. It
// outlives state-file GC, so several packages read and write it; they must
// join it through HistoryDir rather than repeating the literal.
const HistorySubdir = "history"

// ItemsSubdir is the subdirectory (under DataDir) that holds the open items,
// one Markdown file for each deferred item and each failure log entry. Git
// tracks it, and each worktree holds the items of its own branch, so it is
// never linked. Several packages read it; they must join it through ItemsDir.
const ItemsSubdir = "items"

// ItemsRelDir is the item directory as a path from the root of a worktree, with
// forward slashes. Texts and git pathspecs use it. ItemsDir gives the path on disk.
const ItemsRelDir = DataDir + "/" + ItemsSubdir

// ItemsExcludePathspec leaves item files out of a git diff or a git status.
const ItemsExcludePathspec = ":(exclude,top)" + ItemsRelDir

// DataDirExcludePathspec leaves the whole data directory out of a git diff or a
// git status.
const DataDirExcludePathspec = ":(exclude,top)" + DataDir

// Remaining DataDir entries. Each constant names one file or subdirectory
// directly under DataDir. Every entry the MCP server or hooks write to
// DataDir must appear in exactly one of LinkedStateEntries or
// UnlinkedStateEntries below — see TestStateEntryListsCoverEveryEntry.
const (
	ReportsSubdir          = "reports"
	EvidenceSubdir         = "evidence"
	LearningsSubdir        = "learnings"
	ReviewsSubdir          = "reviews"
	StateArtifactsSubdir   = "state"
	TimingsFile            = "timings.json"
	ConfigFile             = "config.toml"
	GitignoreFile          = ".gitignore"
	ReviewDimensionsSubdir = "review-dimensions"
	LocalConfigFile        = "local.toml"
	LegacyLocalJSONFile    = "local.json"
	LegacyConfigJSONFile   = "config.json"
	JiraTemplatesSubdir    = "jira-templates"
	LegacyExecutionSubdir  = "execution"
	OpenspecStagingSubdir  = "openspec-staging"
	PlanTemplateFile       = "plan-template.md"
	PRTemplateFile         = "pr-template.md"
	ScratchSubdir          = "scratch"
	BackupsSubdir          = "backups"
	// PreplanSubdir is the subdirectory (under DataDir) that holds the preplan
	// files, one YYYY-MM-DD-<slug>.md file for each topic (or <slug>.md from
	// before dated names). A linked worktree links it to
	// the main worktree through LinkedStateEntries.
	PreplanSubdir = "preplan"
	// ResearchSubdir is the subdirectory (under DataDir) that holds the research
	// files and their notes folders. A linked worktree links it to the main
	// worktree through LinkedStateEntries.
	ResearchSubdir = "research"
	// RunArchiveSubdir is the subdirectory (under DataDir) that holds archived
	// runs, one <runId> folder for each run. A linked worktree links it to the
	// main worktree through LinkedStateEntries.
	RunArchiveSubdir = "run-archive"
	// BakSuffix is a suffix pattern (matches "*.bak"), not a named entry, so
	// it is never a list member — see UnlinkedStateEntries.
	BakSuffix = ".bak"
)

// LinkedStateEntries are the run-generated DataDir entries that a linked
// worktree symlinks to the same entry under the main worktree's DataDir.
var LinkedStateEntries = []string{
	RunsSubdir, ReportsSubdir, HistorySubdir, EvidenceSubdir,
	LearningsSubdir, ReviewsSubdir, StateArtifactsSubdir, TimingsFile,
	PreplanSubdir, RunArchiveSubdir, OpenspecStagingSubdir, ResearchSubdir,
}

// UnlinkedStateEntries are the DataDir entries that are never linked: tracked
// config, tracked items, user-written templates, legacy locations, and
// branch-local state.
var UnlinkedStateEntries = []string{
	ConfigFile, GitignoreFile, ReviewDimensionsSubdir, LocalConfigFile,
	LegacyLocalJSONFile, LegacyConfigJSONFile, JiraTemplatesSubdir, LegacyExecutionSubdir,
	PlanTemplateFile, PRTemplateFile, ScratchSubdir, BackupsSubdir,
	ItemsSubdir,
}

// ProjectDir returns the absolute path to the SDLC data directory for a
// given project root.
func ProjectDir(root string) string {
	return filepath.Join(root, DataDir)
}

// HistoryDir returns the absolute path to the durable history directory for a
// given project root. It is what internal/history.NewFileWriter expects; the
// file name inside it (runs.jsonl) belongs to that package and is reached
// through FileWriter.RunsPath. Deferred items are not stored here: they are
// item files (see ItemsDir).
func HistoryDir(root string) string {
	return filepath.Join(root, DataDir, HistorySubdir)
}

// ItemsDir returns the path of the item directory for a given worktree root.
// root is the worktree of the current branch, not the main worktree: a branch
// commits its own items.
func ItemsDir(root string) string {
	return filepath.Join(root, DataDir, ItemsSubdir)
}

// ScratchDir is the folder for scratch files that a tool hands to the
// model by path: <root>/.sdlc-v2/scratch. root is the main worktree root.
// The folder is never linked between worktrees (see UnlinkedStateEntries),
// so callers pass the main worktree root to keep one scratch folder per repo.
func ScratchDir(root string) string {
	return filepath.Join(root, DataDir, ScratchSubdir)
}

// ScratchMaxAge is how old a scratch entry must be before the tool that
// creates that kind of entry removes it. One age for every scratch sweep: a
// day is far longer than any flow that still needs to read a file from it.
const ScratchMaxAge = 24 * time.Hour

// CacheDir returns the user cache root shared with sdlc-launcher.sh:
// $SDLC_CACHE_DIR when set, else <home>/.sdlc-cache, else ./.sdlc-cache.
// Callers join a subdirectory (e.g. "jira") onto the result themselves;
// this function only resolves the shared root.
func CacheDir() string {
	if dir := os.Getenv("SDLC_CACHE_DIR"); dir != "" {
		return dir
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".sdlc-cache")
	}
	return filepath.Join(".", ".sdlc-cache")
}
