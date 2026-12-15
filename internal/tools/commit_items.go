// This file holds the item commit of commit_apply: the item files under
// .sdlc-v2/items/ go into a commit of their own, after the code commit. Each
// git call names exact paths, so no other change of the user is in that commit.

package tools

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/rnagrodzki/sdlc-plugin/internal/execx"
	"github.com/rnagrodzki/sdlc-plugin/internal/gitx"
	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/telemetry"
)

const (
	defaultItemsMessage = "chore(sdlc): update items"
	ignoreRuleMessage   = "chore(sdlc): update the ignore rules" // default when only .sdlc-v2/.gitignore changed
	itemsMessageMax     = 2000                                   // characters
	gitCauseMax         = 400                                    // characters of git output in an error of gitWithPaths
)

// errItemCommitID is the error of commitItems when the commit command worked and
// its id cannot be read, so the commit can be in the branch already.
var errItemCommitID = errors.New("the id of the item commit cannot be read")

// gitQueryMaxBytes is the output limit of each git query on item files. 0 is the limit of
// execx.Run, 50 MiB. Seam for tests: a test sets it to 1 and calls no t.Parallel.
var gitQueryMaxBytes int64

// itemsIgnoredFunc is the ignore check of itemChanges. Seam for tests: a test
// that replaces it calls no t.Parallel.
var itemsIgnoredFunc = gitx.ItemsIgnored

// itemChangesFunc is the item query of commitApply after unstageItems. Seam for
// tests: a test that replaces it calls no t.Parallel.
var itemChangesFunc = itemChanges

// statusEntry is one record of git status --porcelain -z. Index and Worktree
// are the two status characters. Path is the raw file name.
type statusEntry struct {
	Index, Worktree byte
	Path            string
}

// staged reports whether the index holds a change of the path. An unmerged path
// is not staged: a reset of it would drop the conflict.
func (e statusEntry) staged() bool {
	return e.Index != ' ' && e.Index != '?' && !e.unmerged()
}

// unmerged reports whether the path has an open merge conflict.
func (e statusEntry) unmerged() bool {
	if e.Index == 'U' || e.Worktree == 'U' {
		return true
	}
	return e.Index == e.Worktree && (e.Index == 'A' || e.Index == 'D')
}

// parseStatusZ reads the output of git status --porcelain -z. The caller keeps
// the leading space of the output (execx.Options.KeepLeadingSpace), because a
// space is a status character. A rename or copy record is followed by one
// record with the old path, which is skipped.
func parseStatusZ(out string) []statusEntry {
	var entries []statusEntry
	records := strings.Split(out, "\x00")
	for i := 0; i < len(records); i++ {
		rec := records[i]
		if len(rec) < 4 {
			continue
		}
		entries = append(entries, statusEntry{Index: rec[0], Worktree: rec[1], Path: rec[3:]})
		if strings.ContainsAny(rec[:2], "RC") {
			i++
		}
	}
	return entries
}

// isItemPath reports whether the path p, from the root of the worktree, is the
// item directory or is in it.
func isItemPath(p string) bool {
	return p == itemsRelDir || strings.HasPrefix(p, itemsRelDir+"/")
}

// itemStatus returns the git status of each path in the item directory.
func itemStatus(gitRoot string) ([]statusEntry, error) {
	out, err := execx.Run("git", []string{
		"--literal-pathspecs", "status", "--porcelain", "-z", "--no-renames", "--untracked-files=all", "--", itemsRelDir,
	}, execx.Options{Dir: gitRoot, MaxBytes: gitQueryMaxBytes, KeepLeadingSpace: true})
	if err != nil {
		return nil, fmt.Errorf("git status: %w", err)
	}
	return parseStatusZ(out), nil
}

// itemChanges lists new, changed and deleted item files of the worktree.
// warnings names each file that items.CheckFile refuses. When item files exist and
// gitx.ItemsIgnored is true, warnings also says how to find the ignore rule.
//
// A file with an open merge conflict is not in changed and has a warning too. A
// failed ignore check is a warning, not an error.
func itemChanges(gitRoot string) (changed, warnings []string, err error) {
	entries, err := itemStatus(gitRoot)
	if err != nil {
		return nil, nil, err
	}
	seen := map[string]bool{}   // path in changed
	warned := map[string]bool{} // name in warnings
	for _, e := range entries {
		// items.List sees the entries of the directory only. The first part of
		// the path gives the same name, and so the same warning, for a file in
		// a subdirectory.
		name, _, _ := strings.Cut(strings.TrimPrefix(e.Path, itemsRelDir+"/"), "/")
		if warned[name] || seen[e.Path] {
			continue
		}
		if e.unmerged() {
			warned[name] = true
			warnings = append(warnings, items.MaskLine("items: "+name+": the file has an open merge conflict"))
			continue
		}

		// The delete of any file is fine to commit, also of one that the check refuses.
		_, statErr := os.Lstat(filepath.Join(gitRoot, filepath.FromSlash(e.Path)))
		gone := errors.Is(statErr, fs.ErrNotExist)
		if !gone {
			_, checkErr := items.CheckFile(gitRoot, name)
			gone = errors.Is(checkErr, fs.ErrNotExist)
			if checkErr != nil && !gone {
				warned[name] = true
				warnings = append(warnings, items.MaskLine(checkErr.Error()))
				continue
			}
		}
		if gone && (e.Index == '?' || e.Index == 'A') {
			continue // the last commit does not hold the file, so there is no delete to commit
		}
		seen[e.Path] = true
		changed = append(changed, e.Path)
	}

	if w := itemsIgnoredWarning(gitRoot); w != "" {
		warnings = append(warnings, w)
	}
	return changed, warnings, nil
}

// itemsIgnoredWarning returns a warning when the worktree has item files and git
// ignores the item directory. Before SyncDataGitignore runs, the cause can be a
// missing rule, and commit_apply adds it. After that, the cause is another rule,
// and only a person can decide on it. It also returns a warning when the item
// directory cannot be read or the ignore check fails, and "" in each other case.
func itemsIgnoredWarning(gitRoot string) string {
	has, err := hasItemFiles(gitRoot)
	if err != nil {
		return fmt.Sprintf("The item directory %s cannot be read: %s. %s",
			itemsRelDir, items.MaskLine(err.Error()), itemsAccessRecovery)
	}
	if !has {
		return ""
	}
	ignored, err := itemsIgnoredFunc(gitRoot)
	switch {
	case err != nil:
		return fmt.Sprintf("The ignore check of %s failed: %s. Run git status, then correct the cause.",
			itemsRelDir, items.MaskLine(err.Error()))
	case ignored:
		if current, want, _, planErr := planDataGitignore(gitRoot); planErr == nil && current != want {
			return fmt.Sprintf("Git ignores %s now. commit_apply adds the missing rule to %s and then commits the new item files too.", itemsRelDir, dataGitignoreRel)
		}
		return fmt.Sprintf("Git ignores %s, so new item files are not committed. To correct this, %s.", itemsRelDir, IgnoredItemsAdvice(gitRoot))
	}
	return ""
}

// ignoreRuleWarning is the warning of commit_prepare and commit_apply when the
// ignore file of the data directory cannot be read, checked or updated.
func ignoreRuleWarning(err error) string {
	return fmt.Sprintf("%s was not updated: %s. Correct the cause, then call the tool again.", dataGitignoreRel, items.MaskLine(err.Error()))
}

// itemCommitExcludes is the pathspec list of the untracked query: the whole
// worktree without the paths of the item commit.
func itemCommitExcludes(ignoreDue bool) []string {
	list := []string{":/", paths.ItemsExcludePathspec}
	if ignoreDue {
		list = append(list, ":(exclude,top)"+dataGitignoreRel)
	}
	return list
}

// withoutPath returns list without path. It is never nil.
func withoutPath(list []string, path string) []string {
	out := []string{}
	for _, p := range list {
		if p != path {
			out = append(out, p)
		}
	}
	return out
}

// itemsText names the content of an item commit: the number of item files, the
// ignore file, or both.
func itemsText(changed []string) string {
	n := len(changed)
	if !slices.Contains(changed, dataGitignoreRel) {
		return fmt.Sprintf("%d item file(s)", n)
	}
	if n == 1 {
		return dataGitignoreRel
	}
	return fmt.Sprintf("%d item file(s) and %s", n-1, dataGitignoreRel)
}

// hasItemFiles reports whether the item directory holds an entry with the name
// of an item file. git status cannot answer this: it does not list ignored files.
// A missing directory holds none.
func hasItemFiles(gitRoot string) (bool, error) {
	entries, err := os.ReadDir(items.Dir(gitRoot))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	for _, e := range entries {
		if _, ok := items.IDFromName(e.Name()); ok {
			return true, nil
		}
	}
	return false, nil
}

// gitWithPaths runs a git command on exactly the paths of list. It sends the
// list through stdin, so no path is read as a pattern and no list is too long.
// The error text names the subcommand and at most gitCauseMax characters of the
// git output. It leaves out the arguments: they can hold the commit message.
func gitWithPaths(gitRoot string, list []string, args ...string) error {
	full := append([]string{"--literal-pathspecs"}, args...)
	full = append(full, "--pathspec-from-file=-", "--pathspec-file-nul")
	stdout, stderrText, code, err := execx.RunAllowExit("git", full, execx.Options{
		Dir:   gitRoot,
		Stdin: strings.NewReader(strings.Join(list, "\x00")),
	})
	if err != nil {
		// The text of execx holds each argument.
		return fmt.Errorf("git %s: %s", args[0], strings.ReplaceAll(err.Error(), strings.Join(full, " "), args[0]))
	}
	if code != 0 {
		cause := stderrText
		if cause == "" {
			cause = stdout
		}
		return fmt.Errorf("git %s: exit %d: %s", args[0], code, telemetry.TruncateRunes(strings.TrimSpace(cause), gitCauseMax))
	}
	return nil
}

// changedPaths lists each path with a change that is not in the index yet: new,
// changed, deleted and unmerged files. It leaves out item files, except an
// unmerged one, because git refuses the merge commit while a conflict is open.
// Command: git status --porcelain -z --no-renames --untracked-files=all
// It skips an entry whose second status character is a space: the index holds it.
// The query uses gitQueryMaxBytes as its output limit.
func changedPaths(gitRoot string) ([]string, error) {
	out, err := execx.Run("git", []string{
		"status", "--porcelain", "-z", "--no-renames", "--untracked-files=all",
	}, execx.Options{Dir: gitRoot, MaxBytes: gitQueryMaxBytes, KeepLeadingSpace: true})
	if err != nil {
		return nil, fmt.Errorf("git status: %w", err)
	}
	var list []string
	for _, e := range parseStatusZ(out) {
		if e.Worktree == ' ' {
			continue
		}
		if isItemPath(e.Path) && !e.unmerged() {
			continue
		}
		list = append(list, e.Path)
	}
	return list, nil
}

// stagePaths stages exactly the given paths, deleted files included. It sends
// the list through stdin, so no path is read as a pattern and no list is too long:
// git --literal-pathspecs add --pathspec-from-file=- --pathspec-file-nul
//
// An empty list runs no git command.
func stagePaths(gitRoot string, changed []string) error {
	if len(changed) == 0 {
		return nil
	}
	return gitWithPaths(gitRoot, changed, "add")
}

// unstageItems takes each staged path of the item directory out of the index, so
// the code commit does not hold it. Files that items.CheckFile refuses are
// included. The files on disk do not change.
//
// restore lists the paths that stagePaths can stage again. A file that was
// staged as new and then deleted is not in it: git no longer knows the path.
func unstageItems(gitRoot string) (restore []string, err error) {
	entries, err := itemStatus(gitRoot)
	if err != nil {
		return nil, err
	}
	var staged []string
	for _, e := range entries {
		if !e.staged() {
			continue
		}
		staged = append(staged, e.Path)
		if e.Index != 'A' || e.Worktree != 'D' {
			restore = append(restore, e.Path)
		}
	}
	if len(staged) == 0 {
		return nil, nil
	}
	if err := gitWithPaths(gitRoot, staged, "reset", "-q"); err != nil {
		return nil, err
	}
	return restore, nil
}

// commitItems commits exactly the given paths and returns the commit id. An error
// that matches errItemCommitID means that the commit command worked.
// It stages them first, because git commits a new file only when the index
// knows it. Code files that are staged stay staged.
func commitItems(gitRoot, message string, changed []string) (sha string, err error) {
	if err := stagePaths(gitRoot, changed); err != nil {
		return "", err
	}
	if err := gitWithPaths(gitRoot, changed, "commit", "-m", message); err != nil {
		return "", err
	}
	sha, err = execx.Run("git", []string{"rev-parse", "HEAD"}, execx.Options{Dir: gitRoot})
	if err != nil {
		return "", fmt.Errorf("%w: git rev-parse HEAD: %w", errItemCommitID, err)
	}
	return strings.TrimSpace(sha), nil
}

// commitItemFiles makes the item commit of commit_apply for the paths of
// changed, which can also hold .sdlc-v2/.gitignore. A failed commit is a warning in the result and not an error, because
// the code commit before it stays. itemsMessage is the input of the caller, and
// a blank one gives defaultItemsMessage, or ignoreRuleMessage when only the ignore
// file changed.
func commitItemFiles(gitRoot, itemsMessage string, changed, warnings []string, codeCommitted bool) itemsResult {
	r := itemsResult{what: itemsText(changed), paths: []string{}, warnings: warnings}
	ownMessage := strings.TrimSpace(itemsMessage) != ""
	if len(changed) == 0 {
		if ownMessage {
			r.unused = "itemsMessage was not used: no item file changed."
		}
		return r
	}
	message := defaultItemsMessage
	if len(changed) == 1 && changed[0] == dataGitignoreRel {
		message = ignoreRuleMessage
	}
	retry := "call commit_apply with itemsOnly: true"
	if ownMessage {
		message = itemsMessage
		retry += " and the same itemsMessage"
	}
	sha, err := commitItems(gitRoot, message, changed)
	switch {
	case err == nil:
		r.sha, r.paths = sha, changed
	case errors.Is(err, errItemCommitID):
		r.unknown = true
		r.warnings = append(r.warnings, fmt.Sprintf("The item commit may already have landed: %s. Run git log -1 to check, then %s: it commits only the item files that are still not committed.",
			items.MaskLine(err.Error()), retry))
	default:
		r.failed = true
		if slices.Contains(changed, dataGitignoreRel) {
			// commitItems staged the file, and a staged file belongs to the code
			// commit. Best effort: with a failed reset, the next code commit holds it.
			_ = gitWithPaths(gitRoot, []string{dataGitignoreRel}, "reset", "-q")
		}
		stays := ""
		if codeCommitted {
			stays = "The code commit stays. "
		}
		r.warnings = append(r.warnings, fmt.Sprintf("The item commit failed: %s. %sCorrect the cause, then %s.",
			items.MaskLine(err.Error()), stays, retry))
	}
	return r
}

// gitCapCause is the cause text when a git query gives more output than
// execx.Run accepts.
const gitCapCause = "Git lists more paths than one call can read. "

// itemQueryError is the error of commit_prepare and commit_apply when git cannot
// list or unstage the item files. Nothing is committed at that point. tool names
// the call to repeat.
func itemQueryError(tool string, err error) error {
	suggestion := "Run git status, correct the named cause, then call " + tool + " again."
	if errors.Is(err, execx.ErrOutputCap) {
		suggestion = gitCapCause + "Remove each file that is not an item file from " + itemsRelDir + ", then call " + tool + " again."
	}
	return &mcpserver.InfraError{
		Msg:        fmt.Sprintf("item files in %s: %s", itemsRelDir, items.MaskLine(err.Error())),
		Suggestion: suggestion,
		Cause:      err,
	}
}

// restoreItems stages the item paths of unstageItems again after a failed code
// commit and returns applyErr. When the stage fails too, the error also names
// the paths that are not staged now, and the way to stage them.
func restoreItems(gitRoot string, restore []string, applyErr error) error {
	err := stagePaths(gitRoot, restore)
	if err == nil {
		return applyErr
	}
	list := listPaths(restore)
	note := fmt.Sprintf(". These item files were staged before the call and are not staged now: %s. Cause: %s",
		list, items.MaskLine(err.Error()))
	recovery := fmt.Sprintf(" Run git add on these item files: %s.", list)

	var dataErr *mcpserver.DataError
	var infraErr *mcpserver.InfraError
	switch {
	case errors.As(applyErr, &dataErr):
		dataErr.Msg += note
		dataErr.Suggestion += recovery
	case errors.As(applyErr, &infraErr):
		infraErr.Msg += note
		infraErr.Suggestion += recovery
	default:
		return &mcpserver.InfraError{
			Msg:        applyErr.Error() + note,
			Suggestion: "Run git status and correct the named cause." + recovery + " Then call commit_apply again.",
			Cause:      applyErr,
		}
	}
	return applyErr
}
