package tools

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rnagrodzki/sdlc-plugin/internal/config"
	"github.com/rnagrodzki/sdlc-plugin/internal/configmigrate"
	"github.com/rnagrodzki/sdlc-plugin/internal/difftrunc"
	"github.com/rnagrodzki/sdlc-plugin/internal/execx"
	"github.com/rnagrodzki/sdlc-plugin/internal/gitx"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/worktree"
)

// ---------------------------------------------------------------------------
// commit_prepare
// ---------------------------------------------------------------------------

// CommitPrepareIn is the input for the commit_prepare tool.
type CommitPrepareIn struct {
	SkipConfigCheck bool   `json:"skipConfigCheck" jsonschema_description:"Skips the config-version auto-migration gate normally run before gathering commit context. Set only when the caller has already verified or migrated the config."`
	SessionID       string `json:"sessionID" jsonschema_description:"Claude Code session ID. Reserved for future use; not currently read by commit_prepare."`
}

// CommitFlags mirrors the flag object from commit.js.
type CommitFlags struct {
	NoStash            bool    `json:"noStash"`
	Scope              *string `json:"scope"`
	Type               *string `json:"type"`
	Amend              bool    `json:"amend"`
	Auto               bool    `json:"auto"`
	NoSquashWip        bool    `json:"noSquashWip"`
	SkipConfigCheck    bool    `json:"skipConfigCheck"`
	ForceDefaultBranch bool    `json:"forceDefaultBranch"`
}

// CommitStagedInfo holds staged-files information.
type CommitStagedInfo struct {
	Files          []string `json:"files"`
	FileCount      int      `json:"fileCount"`
	Diff           string   `json:"diff"`
	DiffStat       string   `json:"diffStat"`
	DiffTruncated  bool     `json:"diffTruncated"`
	TruncatedFiles []string `json:"truncatedFiles"`
}

// CommitUnstagedInfo holds unstaged-files information.
type CommitUnstagedInfo struct {
	Files      []string `json:"files"`
	FileCount  int      `json:"fileCount"`
	HasChanges bool     `json:"hasChanges"`
}

// CommitUntrackedInfo holds untracked-files information.
type CommitUntrackedInfo struct {
	Files     []string `json:"files"`
	FileCount int      `json:"fileCount"`
}

// CommitWipSquash holds WIP squash detection results.
type CommitWipSquash struct {
	Commits     []string `json:"commits"`
	StagedClean bool     `json:"stagedClean"`
}

// CommitBranchGuard holds branch guard check results.
type CommitBranchGuard struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// CommitPrepareOut is the output for the commit_prepare tool.
type CommitPrepareOut struct {
	Errors            []string            `json:"errors"`
	Warnings          []string            `json:"warnings"`
	CurrentBranch     string              `json:"currentBranch"`
	DefaultBranch     string              `json:"defaultBranch"`
	OnDefaultBranch   bool                `json:"onDefaultBranch"`
	Flags             CommitFlags         `json:"flags"`
	Migration         *string             `json:"migration"`
	CommitConfig      map[string]any      `json:"commitConfig"`
	Staged            CommitStagedInfo    `json:"staged"`
	Unstaged          CommitUnstagedInfo  `json:"unstaged"`
	Untracked         CommitUntrackedInfo `json:"untracked"`
	ItemPaths         []string            `json:"itemPaths" jsonschema_description:"Paths of the item commit: each item file under .sdlc-v2/items/ with a change, and .sdlc-v2/.gitignore when commit_apply adds a missing ignore rule to it. commit_apply commits them in a separate commit after the code. (none) when there is none."`
	RecentCommits     []string            `json:"recentCommits"`
	LastCommitMessage *string             `json:"lastCommitMessage"`
	WipSquash         CommitWipSquash     `json:"wipSquash"`
	BranchGuard       CommitBranchGuard   `json:"branchGuard"`
	Next              string              `json:"next"`
	ManifestPath      string              `json:"manifestPath" jsonschema_description:"Path to a JSON manifest file holding this entire result, written to disk so the caller (e.g. the commit skill dispatching sdlc:commit-orchestrator) can pass the path to a subagent instead of round-tripping the full JSON through its own context."`
	Style             *ChatStyle          `json:"style,omitempty" jsonschema_description:"The plugin-wide communication style; follow style.guide in chat and questions. Tool output only — never written to the manifest, since sdlc:commit-orchestrator (a subagent with no conversation context) must draft the commit message itself, not apply chat style to it."`
}

// commitPrepare is the core logic, separated for testability.
func commitPrepare(cfgRoot, gitRoot string, in CommitPrepareIn) (CommitPrepareOut, error) {
	out := CommitPrepareOut{
		Errors:   []string{},
		Warnings: []string{},
		Flags: CommitFlags{
			SkipConfigCheck: in.SkipConfigCheck,
		},
		Staged: CommitStagedInfo{
			Files:          []string{},
			TruncatedFiles: []string{},
		},
		Unstaged: CommitUnstagedInfo{
			Files: []string{},
		},
		Untracked: CommitUntrackedInfo{
			Files: []string{},
		},
		ItemPaths:     []string{},
		RecentCommits: []string{},
		WipSquash: CommitWipSquash{
			Commits: []string{},
		},
	}

	// Config check (KD5: Verify only, no auto-migrate).
	if !in.SkipConfigCheck {
		if err := configmigrate.Verify(cfgRoot); err != nil {
			out.Errors = append(out.Errors, fmt.Sprintf("config check failed: %s", err.Error()))
		}
	}

	// Current branch.
	currentBranch, err := gitx.CurrentBranch(gitRoot)
	if err != nil {
		out.Warnings = append(out.Warnings, fmt.Sprintf("currentBranch: %s", err.Error()))
	}
	out.CurrentBranch = currentBranch

	// Default branch.
	defaultBranch, err := gitx.DefaultBranch(gitRoot)
	if err != nil {
		out.Warnings = append(out.Warnings, fmt.Sprintf("defaultBranch: %s", err.Error()))
	}
	out.DefaultBranch = defaultBranch

	out.OnDefaultBranch = currentBranch != "" && currentBranch == defaultBranch

	// Commit config section.
	commitCfg, err := config.ReadSection(cfgRoot, "commit")
	if err != nil {
		out.Warnings = append(out.Warnings, fmt.Sprintf("commitConfig: %s", err.Error()))
		// commitConfig stays nil (serializes as null).
	} else {
		out.CommitConfig = commitCfg
	}

	// Staged files (cached diff, name-only).
	stagedFiles, err := diffNames(gitRoot, true)
	if err != nil {
		out.Warnings = append(out.Warnings, fmt.Sprintf("staged files: %s", err.Error()))
	}
	out.Staged.Files = stagedFiles
	out.Staged.FileCount = len(out.Staged.Files)

	// Staged diff (full), with raw non-ASCII names in the file headers.
	stagedDiff, err := stagedDiffRaw(gitRoot)
	if err != nil {
		out.Warnings = append(out.Warnings, fmt.Sprintf("staged diff: %s", err.Error()))
	}

	// Diff truncation.
	truncatedDiff := difftrunc.Truncate(stagedDiff, difftrunc.DefaultDiffMaxBytes, gitx.SplitDiffByFile)
	out.Staged.DiffTruncated = len(stagedDiff) > difftrunc.DefaultDiffMaxBytes
	out.Staged.Diff = truncatedDiff

	// Compute truncated files list.
	if out.Staged.DiffTruncated {
		out.Staged.TruncatedFiles = computeTruncatedFiles(stagedFiles, truncatedDiff)
	}

	// Staged diff stat.
	// The item directory is left out, like the file list and the diff.
	stagedStat, err := execx.Run("git", []string{"diff", "--cached", "--stat", "--", ":/", paths.ItemsExcludePathspec}, execx.Options{Dir: gitRoot})
	if err != nil {
		out.Warnings = append(out.Warnings, fmt.Sprintf("staged diffStat: gitx: diff: %s", err.Error()))
	}
	out.Staged.DiffStat = stagedStat

	// commit_apply adds a missing rule to .sdlc-v2/.gitignore and commits it with
	// the item files. This tool writes nothing: it only reports that route.
	ignoreDue, err := dataGitignoreDue(gitRoot)
	if err != nil {
		out.Warnings = append(out.Warnings, ignoreRuleWarning(err))
	}

	// Unstaged files.
	unstagedFiles, err := diffNames(gitRoot, false)
	if err != nil {
		out.Warnings = append(out.Warnings, fmt.Sprintf("unstaged files: %s", err.Error()))
	}
	if ignoreDue {
		unstagedFiles = withoutPath(unstagedFiles, dataGitignoreRel)
	}
	out.Unstaged.Files = unstagedFiles
	out.Unstaged.FileCount = len(out.Unstaged.Files)
	out.Unstaged.HasChanges = out.Unstaged.FileCount > 0

	// Item files. They are never in the staged diff: commit_apply commits them
	// in a commit of their own, after the code.
	itemPaths, itemWarnings, err := itemChanges(gitRoot)
	if err != nil {
		return CommitPrepareOut{}, itemQueryError("commit_prepare", err)
	}
	out.ItemPaths = itemPaths
	if out.ItemPaths == nil {
		out.ItemPaths = []string{}
	}
	if ignoreDue {
		out.ItemPaths = append(out.ItemPaths, dataGitignoreRel)
	}
	out.Warnings = append(out.Warnings, itemWarnings...)

	// Nothing staged: add error (matches JS behavior). Item files alone are
	// enough, but only when no code change waits for a git add.
	itemsOnly := out.Staged.FileCount == 0 && out.Unstaged.FileCount == 0 && len(out.ItemPaths) > 0
	if out.Staged.FileCount == 0 && !itemsOnly {
		out.Errors = append(out.Errors, "no files staged for commit")
	}

	// Untracked files. The item directory is left out, as in commit_apply.
	untracked, err := untrackedStatus(gitRoot, itemCommitExcludes(ignoreDue)...)
	if err != nil {
		out.Warnings = append(out.Warnings, fmt.Sprintf("status: %s", err.Error()))
	}
	out.Untracked.Files = untracked
	out.Untracked.FileCount = len(out.Untracked.Files)

	// Recent commits (last 15, oneline).
	recentRaw, err := execx.Run("git", []string{"log", "--oneline", "-15"}, execx.Options{Dir: gitRoot})
	if err != nil {
		out.Warnings = append(out.Warnings, fmt.Sprintf("recentCommits: %s", err.Error()))
	}
	if recentRaw != "" {
		out.RecentCommits = nonEmptyLines(recentRaw)
	}

	// Last commit message.
	lastMsg, err := execx.Run("git", []string{"log", "-1", "--format=%s"}, execx.Options{Dir: gitRoot})
	if err == nil && lastMsg != "" {
		trimmed := strings.TrimSpace(lastMsg)
		out.LastCommitMessage = &trimmed
	}

	// WIP squash detection.
	out.WipSquash = detectWipSquash(cfgRoot, gitRoot)

	// Branch guard (soft check, no config enforcement).
	out.BranchGuard = CommitBranchGuard{OK: true}

	// Communication style (tool output only; stripped from the manifest
	// below, since sdlc:commit-orchestrator must draft the commit message
	// itself rather than apply chat style to it — D12).
	style := chatStyleFor(cfgRoot)
	out.Style = &style

	if len(out.Errors) > 0 {
		out.Next = "Fix the errors above, then call commit_prepare again."
	} else if itemsOnly {
		out.Next = "Only item files changed. Call commit_apply with itemsOnly: true and without message."
	} else {
		out.Next = "Call commit_apply with the prepared payload."
	}

	// Write the manifest to disk so callers (e.g. the commit skill, which
	// dispatches sdlc:commit-orchestrator) can hand a file path to a
	// subagent instead of round-tripping this entire JSON payload through
	// their own context. Mirrors the rest of this function's soft-fail
	// style: a write failure becomes a warning, not a hard error, and
	// ManifestPath is left empty.
	// The manifest goes under .sdlc-v2/scratch/ of cfgRoot (the main
	// worktree root); scratchMkdirTemp also sweeps old manifest folders there.
	if manifestPath, err := writeCommitManifest(cfgRoot, out); err != nil {
		out.Warnings = append(out.Warnings, fmt.Sprintf("manifestPath: %s", err.Error()))
	} else {
		out.ManifestPath = manifestPath
	}

	return out, nil
}

// commitManifestPrefix names every commit_prepare manifest directory.
const commitManifestPrefix = "sdlc-commit-manifest-"

// removeStaleTempDirs deletes the directories in tempRoot whose name starts
// with prefix and whose modification time is older than paths.ScratchMaxAge.
// keep is a directory the calling tool just wrote ("" keeps none); it is never
// removed, because the caller hands its manifest to an agent after the tool
// returns. Only direct children of tempRoot are checked. Best effort: a failed
// read of tempRoot stops the sweep, and a failed remove leaves that entry and
// the sweep continues, since a leftover directory is harmless and must not
// fail the calling tool. It reads and removes through the scratchReadDir and
// scratchRemoveAll seams.
func removeStaleTempDirs(tempRoot, prefix, keep string, now time.Time) {
	entries, err := scratchReadDir(tempRoot)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if name == keep || !e.IsDir() || !strings.HasPrefix(name, prefix) {
			continue
		}
		info, err := e.Info()
		if err != nil || now.Sub(info.ModTime()) <= paths.ScratchMaxAge {
			continue
		}
		_ = scratchRemoveAll(filepath.Join(tempRoot, name))
	}
}

// writeCommitManifest marshals out (with ManifestPath already pointed at the
// file it is about to write) to JSON and writes it via the fsseam into a new
// folder under paths.ScratchDir(root), returning the path. root is the main
// worktree root.
func writeCommitManifest(root string, out CommitPrepareOut) (string, error) {
	out.Style = nil // the commit-orchestrator subagent must not apply chat style to the commit message
	return writeTempJSON(root, commitManifestPrefix, "manifest", func(path string) any {
		out.ManifestPath = path
		return out
	})
}

// detectWipSquash detects WIP commits on the current branch since
// divergence from upstream/base. Soft-fails to empty result.
func detectWipSquash(cfgRoot, gitRoot string) CommitWipSquash {
	result := CommitWipSquash{
		Commits: []string{},
	}

	// Find fork point from upstream.
	upstream, err := execx.Run("git", []string{
		"rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}",
	}, execx.Options{Dir: gitRoot})
	if err != nil {
		// No upstream: try the configured base branch (falls back to the
		// repo's default branch when none is configured).
		baseBranch, baseErr := gitx.BaseBranch(gitRoot, config.GitBaseBranch(cfgRoot))
		if baseErr != nil {
			return result
		}
		upstream = baseBranch
	}
	upstream = strings.TrimSpace(upstream)
	if upstream == "" {
		return result
	}

	forkPoint, err := execx.Run("git", []string{"merge-base", upstream, "HEAD"}, execx.Options{Dir: gitRoot})
	if err != nil {
		return result
	}
	forkPoint = strings.TrimSpace(forkPoint)
	if forkPoint == "" {
		return result
	}

	// Log commits since fork point.
	logOut, err := execx.Run("git", []string{
		"log", "--format=%H\t%s", forkPoint + "..HEAD",
	}, execx.Options{Dir: gitRoot})
	if err != nil {
		return result
	}

	for _, line := range nonEmptyLines(logOut) {
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) == 2 {
			subject := parts[1]
			// WIP commits start with "wip(" or "wip:" (case-insensitive).
			lower := strings.ToLower(subject)
			if strings.HasPrefix(lower, "wip(") || strings.HasPrefix(lower, "wip:") {
				result.Commits = append(result.Commits, line)
			}
		}
	}

	// Staged clean: no staged changes means safe for squash rebase.
	stagedNames, err := gitx.Diff(gitRoot, gitx.DiffOpts{Cached: true, NameOnly: true})
	if err == nil {
		result.StagedClean = strings.TrimSpace(stagedNames) == ""
	}

	return result
}

// computeTruncatedFiles returns the staged files whose diff chunk is not in
// the truncated diff. stagedFiles is the raw `git diff --name-only -z` list,
// so names come out as real file names, never C-quoted, even for a name git
// still quotes in diff headers (one holding `"`, `\`, or a control
// character): that chunk cannot be parsed, so it is not in the truncated
// diff and is listed here. Never returns nil.
func computeTruncatedFiles(stagedFiles []string, truncated string) []string {
	included := make(map[string]bool)
	for _, fd := range gitx.SplitDiffByFile(truncated) {
		included[fd.Path] = true
	}

	omitted := []string{}
	for _, name := range stagedFiles {
		if !included[name] {
			omitted = append(omitted, name)
		}
	}
	return omitted
}

// stagedDiffRaw runs `git -c core.quotePath=false diff --cached` in gitRoot,
// without item files.
// With git's default core.quotePath, a non-ASCII name is C-quoted in the
// file header (`diff --git "a/\303\251.txt" "b/\303\251.txt"`), which
// gitx.SplitDiffByFile does not parse, so truncation would drop that file's
// chunk without listing it.
func stagedDiffRaw(gitRoot string) (string, error) {
	out, err := execx.Run("git", []string{"-c", "core.quotePath=false", "diff", "--cached", "--", ":/", paths.ItemsExcludePathspec}, execx.Options{Dir: gitRoot})
	if err != nil {
		return "", fmt.Errorf("gitx: diff: %w", err)
	}
	return out, nil
}

// diffNames runs `git diff --name-only -z` in gitRoot (with --cached when
// cached is true) and returns the changed paths, without item files. -z keeps names with spaces,
// quotes, or non-ASCII bytes raw; without it git C-quotes them
// ("\303\251.txt"). Never returns nil.
func diffNames(gitRoot string, cached bool) ([]string, error) {
	args := []string{"diff", "--name-only", "-z"}
	if cached {
		args = append(args, "--cached")
	}
	args = append(args, "--", ":/", paths.ItemsExcludePathspec)
	out, err := execx.Run("git", args, execx.Options{Dir: gitRoot})
	if err != nil {
		return []string{}, fmt.Errorf("gitx: diff: %w", err)
	}
	files := []string{}
	for _, p := range strings.Split(out, "\x00") {
		if p != "" {
			files = append(files, p)
		}
	}
	return files, nil
}

// untrackedStatus runs `git status --porcelain -z` in gitRoot and returns its
// untracked entries. -z keeps names with spaces, quotes, or non-ASCII bytes
// raw; without it git C-quotes them ("\303\251.txt"), and the quoted form is
// useless in a git add hint. With pathspecs, git reports only what they match.
func untrackedStatus(gitRoot string, pathspecs ...string) ([]string, error) {
	args := []string{"status", "--porcelain", "-z"}
	if len(pathspecs) > 0 {
		args = append(append(args, "--"), pathspecs...)
	}
	out, err := execx.Run("git", args, execx.Options{Dir: gitRoot})
	if err != nil {
		return []string{}, fmt.Errorf("gitx: status: %w", err)
	}
	return untrackedPaths(out), nil
}

// untrackedPaths returns the untracked entries ("?? <path>") from
// `git status --porcelain -z` output. A wholly untracked directory is one
// entry with a trailing slash, as git prints it. Never returns nil.
//
// Records are NUL-terminated. A rename or copy record (R or C in either
// status column) is followed by one extra record holding the original path;
// that record is skipped so it is never read as a status line.
func untrackedPaths(statusOut string) []string {
	files := []string{}
	records := strings.Split(statusOut, "\x00")
	for i := 0; i < len(records); i++ {
		rec := records[i]
		if len(rec) < 3 {
			continue
		}
		if strings.HasPrefix(rec, "?? ") {
			files = append(files, rec[3:])
			continue
		}
		if strings.ContainsAny(rec[:2], "RC") {
			i++ // skip the original-path record
		}
	}
	return files
}

// nonEmptyLines splits s by newline and returns non-empty lines.
func nonEmptyLines(s string) []string {
	raw := strings.Split(strings.TrimSpace(s), "\n")
	var result []string
	for _, line := range raw {
		if line != "" {
			result = append(result, line)
		}
	}
	if result == nil {
		result = []string{}
	}
	return result
}

// ---------------------------------------------------------------------------
// commit_apply
// ---------------------------------------------------------------------------

// CommitApplyIn is the input for the commit_apply tool.
type CommitApplyIn struct {
	Message         string `json:"message,omitempty" jsonschema_description:"Plain text. Message of the code commit. Required, unless itemsOnly is true. Example: fix(tools): stop the retry"`
	ItemsMessage    string `json:"itemsMessage,omitempty" jsonschema_description:"Plain text, at most 2000 characters. Message of the item commit. Absent or blank: chore(sdlc): update items. Example: chore(sdlc): add 1 deferred item"`
	ItemsOnly       bool   `json:"itemsOnly,omitempty" jsonschema_description:"Boolean, default false. true commits the item files only, and message must be absent. Example: true"`
	SkipConfigCheck bool   `json:"skipConfigCheck,omitempty" jsonschema_description:"Skips the config-version auto-migration gate normally run before staging and committing. Set only when the caller has already verified or migrated the config."`
	SessionID       string `json:"sessionID,omitempty" jsonschema_description:"Claude Code session ID. Reserved for future use; not currently read by commit_apply."`
	Push            bool   `json:"push,omitempty" jsonschema_description:"Optional. Plain JSON bool. true pushes the branch one time after the commits, best effort. With no commit, no push runs. Omitted: no push. Example: true"`
}

// CommitApplyOut is the output for the commit_apply tool.
type CommitApplyOut struct {
	SHA                   string   `json:"sha" jsonschema_description:"Full SHA of the code commit. (none) when no code commit was made."`
	ItemsSHA              string   `json:"itemsSha" jsonschema_description:"Full SHA of the item commit. (none) when no item commit was made."`
	ItemPaths             []string `json:"itemPaths" jsonschema_description:"Each path that the item commit adds, changes or deletes: item files under .sdlc-v2/items/, and .sdlc-v2/.gitignore when this version added a missing ignore rule. (none) when no item commit was made."`
	Summary               string   `json:"summary" jsonschema_description:"Plain-language result: the short SHA of each commit, how many files it holds, and which untracked and tracked paths were left out. Quote this instead of assuming everything in the working tree was committed. The follow-up step is in next, not here."`
	SkippedUntrackedPaths []string `json:"skippedUntrackedPaths" jsonschema_description:"Untracked paths that commit_apply did NOT stage or commit; a wholly untracked directory is listed as dir/. The code commit holds only tracked files that have changes, plus files already staged, and nothing that is untracked or changed under .sdlc-v2/. Item files under .sdlc-v2/items/ are never in this list. Renders as (none) when nothing was skipped. Never report these paths as committed: run git add on any that belong in the change, then commit again."`
	SkippedTrackedPaths   []string `json:"skippedTrackedPaths" jsonschema_description:"Tracked paths with working-tree changes that commit_apply did NOT stage or commit because they live under .sdlc-v2/ (the runtime state directory, e.g. .sdlc-v2/config.toml). Item files under .sdlc-v2/items/ are never in this list, and .sdlc-v2/.gitignore is in it only when it holds an edit that this tool did not make. The paths are still modified in the working tree. Renders as (none) when nothing was skipped. Never report these paths as committed: run git add on any that belong in the change, then commit again."`
	Next                  string   `json:"next" jsonschema_description:"The exact follow-up step: a confirmation that the commits hold everything, the git add plus commit_apply retry needed for the paths named in skippedUntrackedPaths and skippedTrackedPaths, or the retry with itemsOnly: true after a failed item commit."`
	Pushed                bool     `json:"pushed" jsonschema_description:"true when the push worked. false when push was not requested, no commit was made, or the push was skipped or failed."`
	Warnings              []string `json:"warnings,omitempty" jsonschema_description:"Item files that cannot be read and were not committed, an ignored item directory, a failed update of .sdlc-v2/.gitignore, an itemsMessage that was not used, a failed item commit, or a push that was skipped or failed. Each commit that was made stays. Absent when there is no warning."`
}

// commitScope is what the code commit of commit_apply stages and leaves out. Each
// list is non-nil.
type commitScope struct {
	stage            []string // tracked files with changes: commit_apply stages them
	skippedUntracked []string // see CommitApplyOut.SkippedUntrackedPaths
	skippedTracked   []string // see CommitApplyOut.SkippedTrackedPaths
}

// commitScopeOf reads the scope of the code commit. Its git queries are
// read-only, so an error leaves the repository exactly as it was. ignoreDue is
// true when the item commit holds .sdlc-v2/.gitignore, so no list names it.
func commitScopeOf(gitRoot string, ignoreDue bool) (commitScope, error) {
	var s commitScope
	var err error
	s.stage, s.skippedTracked, err = scopedStagePaths(gitRoot)
	if err != nil {
		return commitScope{}, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("git diff --name-only: %s", err.Error()),
			Suggestion: "Inspect the repository with git status — the index may be locked or corrupt. Resolve it, then retry commit_apply.",
			Cause:      err,
		}
	}
	if ignoreDue {
		s.skippedTracked = withoutPath(s.skippedTracked, dataGitignoreRel)
	}
	s.skippedUntracked, err = untrackedStatus(gitRoot, itemCommitExcludes(ignoreDue)...)
	if err != nil {
		return commitScope{}, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("git status: %s", err.Error()),
			Suggestion: "Inspect the repository with git status — the index may be locked or corrupt. Resolve it, then retry commit_apply.",
			Cause:      err,
		}
	}
	return s, nil
}

// scopedStagePaths returns the explicit path list commit_apply stages: tracked
// files whose working-tree state differs from the index (modified or deleted).
// That is the tracked half of what commit_prepare lists, minus what is already
// staged. Files already in the index are left out on purpose: they need no
// staging, and git add fails with "pathspec did not match" on a path that is
// staged as deleted or renamed away. Untracked files are never in scope, and
// everything under paths.DataDir is dropped whatever git reports.
//
// The second return value holds the tracked paths that the paths.DataDir filter
// dropped, so the caller can report what it left uncommitted instead of
// silently swallowing it. Item files are in neither list: the item commit
// handles them. Both slices are non-nil.
//
// -z keeps names with spaces, quotes, or non-ASCII bytes intact. Without it git
// wraps them in quotes, and the later git add would not match the file.
func scopedStagePaths(gitRoot string) (scoped, skippedTracked []string, err error) {
	out, err := execx.Run("git", []string{"diff", "--name-only", "-z"}, execx.Options{Dir: gitRoot})
	if err != nil {
		return nil, nil, err
	}
	scoped = []string{}
	skippedTracked = []string{}
	for _, p := range strings.Split(out, "\x00") {
		if p == "" || isItemPath(p) {
			continue
		}
		if p == paths.DataDir || strings.HasPrefix(p, paths.DataDir+"/") {
			skippedTracked = append(skippedTracked, p)
			continue
		}
		scoped = append(scoped, p)
	}
	return scoped, skippedTracked, nil
}

// maxListedPaths caps how many paths a message names inline. The full lists
// always stay in SkippedUntrackedPaths and SkippedTrackedPaths.
const maxListedPaths = 10

// listPaths joins up to maxListedPaths entries for use inside a message, and
// returns "(none)" for an empty list.
func listPaths(list []string) string {
	if len(list) == 0 {
		return "(none)"
	}
	if len(list) <= maxListedPaths {
		return strings.Join(list, ", ")
	}
	return fmt.Sprintf("%s, and %d more", strings.Join(list[:maxListedPaths], ", "), len(list)-maxListedPaths)
}

// commitApplySummary builds the part of Summary for the code commit and the
// paths that were left out. An empty sha means that no code commit was made. It
// describes the outcome only; the follow-up step lives in Next.
func commitApplySummary(sha string, fileCount int, scope commitScope) string {
	skippedUntracked, skippedTracked := scope.skippedUntracked, scope.skippedTracked
	summary := "No code commit was made."
	if sha != "" {
		summary = fmt.Sprintf("Committed %s with %d file(s).", shortSHA(sha), fileCount)
	}
	if len(skippedUntracked) == 0 {
		summary += " No untracked paths were left out."
	} else {
		summary += fmt.Sprintf(
			" %d untracked path(s) were NOT committed and are still untracked: %s.",
			len(skippedUntracked), listPaths(skippedUntracked))
	}
	if len(skippedTracked) > 0 {
		summary += fmt.Sprintf(
			" %d tracked path(s) under %s/ were NOT committed and are still modified in the working tree: %s.",
			len(skippedTracked), paths.DataDir, listPaths(skippedTracked))
	}
	return summary
}

// commitApplyNext builds the Next line for CommitApplyOut: one fixed
// confirmation when the commit holds everything, and an explicit git add plus
// retry instruction naming the paths that were left out otherwise.
func commitApplyNext(scope commitScope) string {
	skippedUntracked, skippedTracked := scope.skippedUntracked, scope.skippedTracked
	if len(skippedUntracked) == 0 && len(skippedTracked) == 0 {
		return "Commit created and nothing was left out. Report the sha above as the committed change."
	}
	parts := []string{}
	if len(skippedUntracked) > 0 {
		parts = append(parts, fmt.Sprintf(
			"These untracked paths were left out and are still untracked: %s. Run git add on the ones that belong in this change, then call commit_apply again. Do not report them as committed.",
			listPaths(skippedUntracked)))
	}
	if len(skippedTracked) > 0 {
		parts = append(parts, fmt.Sprintf(
			"These tracked paths under %s/ were left out and are still uncommitted: %s. Run git add on the ones that belong in this change, then call commit_apply again. Do not report them as committed.",
			paths.DataDir, listPaths(skippedTracked)))
	}
	return strings.Join(parts, " ")
}

// itemsResult is what the item part of commit_apply did.
type itemsResult struct {
	what     string   // what the item commit holds, see itemsText
	sha      string   // "" when there is no item commit
	paths    []string // the paths of the item commit, never nil
	failed   bool     // the item commit was due and did not work
	unknown  bool     // the commit command worked, and the id cannot be read
	warnings []string // warnings about item files, the failed commit included
	unused   string   // the warning about an itemsMessage with no item change, or ""
}

// itemsSummary builds the part of Summary for the item commit, "" when no item
// file changed.
func itemsSummary(r itemsResult) string {
	switch {
	case r.sha != "":
		return fmt.Sprintf(" Committed %s in a separate commit %s.", r.what, shortSHA(r.sha))
	case r.failed:
		return fmt.Sprintf(" NOT committed: %s.", r.what)
	case r.unknown:
		return fmt.Sprintf(" The commit of %s may already have landed: its id cannot be read.", r.what)
	}
	return ""
}

// itemsFailedNext is the follow-up step after a failed item commit.
const itemsFailedNext = "The item files are NOT committed, and warnings names the cause. Correct the cause, then call commit_apply with itemsOnly: true."

// itemsUnknownNext is the follow-up step when the id of the item commit cannot be
// read.
const itemsUnknownNext = "The item commit may already have landed. Run git log -1 to check, then call commit_apply with itemsOnly: true: it commits only the item files that are still not committed."

// commitApplyNextAll builds the Next line from the results of both commits.
// With a code commit and nothing to say about item files, it is the text of
// commitApplyNext.
func commitApplyNextAll(itemsOnly bool, sha string, r itemsResult, scope commitScope) string {
	if itemsOnly {
		switch {
		case r.failed:
			return itemsFailedNext
		case r.unknown:
			return itemsUnknownNext
		case r.sha == "":
			return "No item file changed. Continue."
		}
		return "Item commit created. Report the itemsSha above as the committed change. Code changes stay as they were."
	}

	parts := []string{}
	leftOut := len(scope.skippedUntracked)+len(scope.skippedTracked) > 0
	if sha == "" {
		parts = append(parts, "No code commit was made and message was not used: no code change was staged or tracked.")
	}
	switch {
	case leftOut:
		parts = append(parts, commitApplyNext(scope))
	case sha != "" && len(r.warnings) == 0:
		parts = append(parts, commitApplyNext(commitScope{}))
	case sha != "":
		parts = append(parts, "Commit created. Report the sha above as the committed change.")
	}
	switch {
	case r.failed:
		parts = append(parts, itemsFailedNext)
	case r.unknown:
		parts = append(parts, itemsUnknownNext)
	case r.sha != "":
		parts = append(parts, "Item commit created. Report the itemsSha above too.")
	}
	if !r.failed && !r.unknown && len(r.warnings) > 0 {
		parts = append(parts, "Read warnings: they are about the item files.")
	}
	return strings.Join(parts, " ")
}

// commitCode stages scope.stage and commits it together with whatever is already
// staged. The skipped lists go into the error text only. With nothing to commit
// it returns an empty sha and no error when itemsDue is true,
// because the item commit still follows.
func commitCode(gitRoot, message string, scope commitScope, itemsDue bool) (sha string, fileCount int, err error) {
	// Stage the explicit path list, never the whole tree. --literal-pathspecs
	// stops a file name with glob characters or a leading ':' from being read as
	// a pattern that matches more than that one file. An empty list skips the
	// call: git add with no pathspec stages nothing. Paths outside scope.stage
	// stay untracked and are reported in SkippedUntrackedPaths.
	if len(scope.stage) > 0 {
		args := append([]string{"--literal-pathspecs", "add", "--"}, scope.stage...)
		if _, err := execx.Run("git", args, execx.Options{Dir: gitRoot}); err != nil {
			return "", 0, &mcpserver.InfraError{
				Msg:        fmt.Sprintf("git add: %s", err.Error()),
				Suggestion: "Inspect the working tree with git status: an unresolved merge conflict, a lock file, or a permission problem blocks staging. Resolve it, then retry commit_apply.",
				Cause:      err,
			}
		}
	}

	// Check something is staged.
	stagedNames, err := execx.Run("git", []string{"diff", "--cached", "--name-only"}, execx.Options{Dir: gitRoot})
	if err != nil {
		return "", 0, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("git diff --cached: %s", err.Error()),
			Suggestion: "Inspect the repository with git status — the index may be locked or corrupt. Resolve it, then retry commit_apply.",
			Cause:      err,
		}
	}
	if strings.TrimSpace(stagedNames) == "" {
		if itemsDue {
			return "", 0, nil
		}
		return "", 0, &mcpserver.DataError{
			Msg: fmt.Sprintf("nothing to commit: pathspec %s produced no staged changes and nothing was staged before; untracked paths left out: %s; tracked paths under %s/ left out: %s",
				listPaths(scope.stage), listPaths(scope.skippedUntracked), paths.DataDir, listPaths(scope.skippedTracked)),
			Suggestion: "commit_apply stages only tracked files that have changes, plus files already staged. It never stages untracked files or anything under .sdlc-v2/, except the item files in .sdlc-v2/items/. If the change you want is in the untracked or the tracked paths named above, run git add on them and call commit_apply again. Otherwise modify or add files first, then call commit_prepare again to build a fresh payload before retrying commit_apply.",
		}
	}

	// Commit.
	_, err = execx.Run("git", []string{"commit", "-m", message}, execx.Options{Dir: gitRoot})
	if err != nil {
		return "", 0, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("git commit: %s", err.Error()),
			Suggestion: "Read the git output above: a failing commit hook or a missing user.name/user.email is the usual cause. Fix it, then retry commit_apply with the same message.",
			Cause:      err,
		}
	}

	// Read SHA.
	sha, err = execx.Run("git", []string{"rev-parse", "HEAD"}, execx.Options{Dir: gitRoot})
	if err != nil {
		return "", 0, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("git rev-parse HEAD: %s", err.Error()),
			Suggestion: "The commit may already have landed — run git log -1 to check before retrying commit_apply, so the same change is not committed twice.",
			Cause:      err,
		}
	}

	return strings.TrimSpace(sha), len(nonEmptyLines(stagedNames)), nil
}

// checkCommitApplyInput checks the inputs that need no git call.
func checkCommitApplyInput(in CommitApplyIn) error {
	hasMessage := strings.TrimSpace(in.Message) != ""
	if in.ItemsOnly && hasMessage {
		return &mcpserver.DomainError{
			Msg:        "message and itemsOnly: true cannot be used together",
			Suggestion: "Send message for a code commit, or itemsOnly: true for item files only.",
		}
	}
	// An itemsMessage with blanks only counts as absent, whatever its length.
	if n := utf8.RuneCountInString(in.ItemsMessage); n > itemsMessageMax && strings.TrimSpace(in.ItemsMessage) != "" {
		return &mcpserver.DomainError{
			Msg:        "itemsMessage is too long",
			Suggestion: fmt.Sprintf("itemsMessage has %d characters, the limit is %d. Shorten it, then call commit_apply again.", n, itemsMessageMax),
		}
	}
	if !in.ItemsOnly && !hasMessage {
		return &mcpserver.DataError{
			Msg:        "commit message must not be empty",
			Suggestion: "Draft the commit message from the commit_prepare payload (or its manifest file) and call commit_apply again with a non-empty message, or send itemsOnly: true to commit the item files only.",
		}
	}
	return nil
}

// commitApply is the core logic, separated for testability.
//
// It first adds a missing rule to .sdlc-v2/.gitignore (gitignore_sync.go). It makes
// at most two commits: the code first, then the item files of paths.ItemsDir
// (commit_items.go) together with that ignore file. Item files that were staged before the call
// leave the index before the code commit. They go back into it when the code
// commit fails. A failed item commit is a warning, because the code commit stays.
//
// Staging is scoped, never tree-wide: it stages the explicit path list from
// scopedStagePaths and commits together with whatever is already staged.
// Untracked files are left alone and returned in SkippedUntrackedPaths, and
// tracked changes under paths.DataDir are left alone and returned in
// SkippedTrackedPaths. Next names the follow-up step for both.
func commitApply(cfgRoot, gitRoot string, in CommitApplyIn) (CommitApplyOut, error) {
	if err := checkCommitApplyInput(in); err != nil {
		return CommitApplyOut{}, err
	}

	// Config check.
	if !in.SkipConfigCheck {
		if err := configmigrate.Verify(cfgRoot); err != nil {
			return CommitApplyOut{}, &mcpserver.DataError{
				Msg:        fmt.Sprintf("config check failed: %s", err.Error()),
				Suggestion: "The " + paths.DataDir + " directory has no config.toml and migrate cannot convert a JSON-era config; run /setup to write it, then retry commit_apply. Pass skipConfigCheck only when the mismatch is known and intentional.",
				Cause:      err,
			}
		}
	}

	// A missing ignore rule hides new item files from git, so the update comes
	// first. It never blocks a commit: a failure is a warning.
	var ignoreWarnings []string
	_, err := SyncDataGitignore(gitRoot)
	ignoreDue := false
	if err == nil {
		ignoreDue, err = dataGitignoreDue(gitRoot)
	}
	if err != nil {
		ignoreWarnings = append(ignoreWarnings, ignoreRuleWarning(err))
	}

	// Resolve the scope before touching the index.
	scope, err := commitScopeOf(gitRoot, ignoreDue)
	if err != nil {
		return CommitApplyOut{}, err
	}
	restore, err := unstageItems(gitRoot)
	if err != nil {
		return CommitApplyOut{}, itemQueryError("commit_apply", err)
	}
	// The list comes after the reset, so it names only what git can commit now.
	changed, itemWarnings, err := itemChangesFunc(gitRoot)
	if err != nil {
		return CommitApplyOut{}, restoreItems(gitRoot, restore, itemQueryError("commit_apply", err))
	}
	itemWarnings = append(ignoreWarnings, itemWarnings...)
	if ignoreDue {
		changed = append(changed, dataGitignoreRel)
	}

	var sha string
	var fileCount int
	if !in.ItemsOnly {
		sha, fileCount, err = commitCode(gitRoot, in.Message, scope, len(changed) > 0)
		if err != nil {
			// With nothing to commit, a skipped item file is the likely cause.
			var dataErr *mcpserver.DataError
			if errors.As(err, &dataErr) && len(itemWarnings) > 0 {
				dataErr.Msg += "; item files: " + strings.Join(itemWarnings, " ")
			}
			return CommitApplyOut{}, restoreItems(gitRoot, restore, err)
		}
	}
	result := commitItemFiles(gitRoot, in.ItemsMessage, changed, itemWarnings, sha != "")

	out := commitApplyOut(in.ItemsOnly, sha, fileCount, result, scope)
	// One push after both commits. Each SHA is set when the push fails.
	if in.Push && (sha != "" || result.sha != "") {
		pushed, warning := pushBestEffort(gitRoot)
		out.Pushed = pushed
		if warning != "" {
			out.Warnings = append(out.Warnings, warning)
		}
	}
	return out, nil
}

// commitApplyOut builds the result of commit_apply from what both commits did. It
// leaves out the push.
func commitApplyOut(itemsOnly bool, sha string, fileCount int, r itemsResult, scope commitScope) CommitApplyOut {
	out := CommitApplyOut{
		SHA:                   sha,
		ItemsSHA:              r.sha,
		ItemPaths:             r.paths,
		Summary:               commitApplySummary(sha, fileCount, scope) + itemsSummary(r),
		SkippedUntrackedPaths: scope.skippedUntracked,
		SkippedTrackedPaths:   scope.skippedTracked,
		Next:                  commitApplyNextAll(itemsOnly, sha, r, scope),
		Warnings:              r.warnings,
	}
	if r.unused != "" {
		out.Warnings = append(out.Warnings, r.unused)
	}
	return out
}

// ---------------------------------------------------------------------------
// Registration
// ---------------------------------------------------------------------------

// RegisterCommitTools registers commit_prepare and commit_apply on the server.
func RegisterCommitTools(s *mcpserver.Server) {
	mcpserver.Register(s, "commit_prepare",
		"Gather commit context: staged/unstaged/untracked files, diffs, recent commits, commit config, and branch information. Also returns style: the plugin-wide communication style; follow style.guide in chat and questions. style is not written to the manifest. Also writes the full result as a JSON manifest into a new folder under .sdlc-v2/scratch/ of the main worktree and returns its path as manifestPath (hand that path to sdlc:commit-orchestrator instead of the payload); if the write fails, manifestPath is empty and the reason is appended to warnings. Each call also removes older sdlc-commit-manifest-* folders there last modified more than 24 hours ago.\n"+
			"Returns itemPaths: the new, changed and deleted item files under .sdlc-v2/items/, and .sdlc-v2/.gitignore when commit_apply adds a missing ignore rule to it. They are never in the staged diff. With these changes only, the call returns ok and next names commit_apply with itemsOnly: true. A file in the item directory with an invalid name, a header that does not parse, a size over the limit or an open merge conflict is named in warnings, and so is a symlink or a directory. With no code change and no item change, the call returns ok: false and errors holds \"no files staged for commit\".\n"+
			"Errors: InfraError when the repository cannot be found or git cannot list the item files.",
		mcpserver.Annotations{
			Title:      "Prepare commit context",
			ReadOnly:   true,
			Idempotent: true,
			OpenWorld:  false,
		},
		func(ctx mcpserver.Ctx, in CommitPrepareIn) (CommitPrepareOut, error) {
			cfgRoot, err := worktree.MainRoot()
			if err != nil {
				return CommitPrepareOut{}, &mcpserver.InfraError{
					Msg:        fmt.Sprintf("resolve main root: %s", err.Error()),
					Suggestion: "Run commit_prepare from inside a git repository (or one of its worktrees) so the main root can be resolved, then retry.",
					Cause:      err,
				}
			}
			gitRoot, err := worktree.ActiveRoot()
			if err != nil {
				return CommitPrepareOut{}, &mcpserver.InfraError{
					Msg:        fmt.Sprintf("resolve active root: %s", err.Error()),
					Suggestion: "Run commit_prepare from inside a git working tree — the current directory is not one. Change into the repository, then retry.",
					Cause:      err,
				}
			}
			return commitPrepare(cfgRoot, gitRoot, in)
		},
	)

	mcpserver.Register(s, "commit_apply",
		"Create a git commit with the given message from the tracked changes in the working tree plus anything already staged, and return the commit SHA. Files are staged by an explicit path list, never by sweeping the whole tree: untracked files are not staged or deleted and are named in skippedUntrackedPaths, and tracked changes under .sdlc-v2/ are not staged either and are named in skippedTrackedPaths. git add any file from either list that belongs in the commit before calling.\n"+
			"Makes at most two commits. The first holds the code changes. The second holds the item files under .sdlc-v2/items/ (new, changed, deleted), staged by exact path.\n"+
			"Before the commits, the call adds each ignore rule of this version that is missing in the sdlc block of .sdlc-v2/.gitignore, and the second commit holds that file too. It removes no line. An edit of the user in that file is never committed: skippedTrackedPaths names the file then. A failed update is a warning.\n"+
			"Requires: message, or itemsOnly: true. Optional: itemsMessage (default \""+defaultItemsMessage+"\"), itemsOnly, push, skipConfigCheck, sessionID.\n"+
			"Errors: DomainError for message together with itemsOnly or an itemsMessage over "+fmt.Sprint(itemsMessageMax)+" characters; DataError for an empty message or nothing to commit; InfraError when git fails before or in the code commit.\n"+
			"Returns sha, itemsSha and itemPaths; each is (none) when that commit was not made. When the item commit fails, the code commit stays, warnings names the cause and the call returns ok. A file in the item directory with an invalid name, a header that does not parse, a size over the limit or an open merge conflict is not committed and is named in warnings, and so is a symlink or a directory.\n"+
			"push true pushes the branch to origin one time after the commits, best effort: it skips the default branch and a repository with no origin remote. A push failure never fails the call: the commit SHA stays set, pushed is false, and warnings names the cause (auth, network, rejected, no remote, other). push omitted or false: no push. Not terminal: read next, which states whether the commit holds everything or a git add plus a second commit_apply call is still needed.",
		mcpserver.Annotations{
			Title:       "Create a git commit",
			ReadOnly:    false,
			Destructive: true,
			Idempotent:  false,
			OpenWorld:   true,
		},
		func(ctx mcpserver.Ctx, in CommitApplyIn) (CommitApplyOut, error) {
			cfgRoot, err := worktree.MainRoot()
			if err != nil {
				return CommitApplyOut{}, &mcpserver.InfraError{
					Msg:        fmt.Sprintf("resolve main root: %s", err.Error()),
					Suggestion: "Run commit_apply from inside a git repository (or one of its worktrees) so the main root can be resolved, then retry.",
					Cause:      err,
				}
			}
			gitRoot, err := worktree.ActiveRoot()
			if err != nil {
				return CommitApplyOut{}, &mcpserver.InfraError{
					Msg:        fmt.Sprintf("resolve active root: %s", err.Error()),
					Suggestion: "Run commit_apply from inside a git working tree — the current directory is not one. Change into the repository, then retry.",
					Cause:      err,
				}
			}
			return commitApply(cfgRoot, gitRoot, in)
		},
	)
}
