package tools

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// The dashboard actions on a research file: change the Status line and delete.
// POST /api/research-status and POST /api/research-delete call them. They
// mirror DashboardSetPreplanStatus and DashboardDeletePreplan, and they share
// the status writer of the research file store (researchSetStatus).

// ResearchMenuStatuses are the statuses that the dashboard menu sets. The status
// complete is set only by the research check action. The list is separate from
// ResearchStatuses and from PreplanStatuses; a parity test pins both.
var ResearchMenuStatuses = []string{"in progress", "paused"}

// researchSlugMaxBytes is the longest slug that the dashboard routes accept:
// the file name limit is 255 bytes, less ".notes" and ".md".
const researchSlugMaxBytes = 240

// Seams of the delete route. Tests replace them to force a remove error.
var (
	researchDeleteRemove    = os.Remove    // research file delete seam
	researchDeleteRemoveAll = os.RemoveAll // notes folder delete seam

	researchEvalSymlinks = filepath.EvalSymlinks // notes folder location check seam
)

// Suggestion texts of the research dashboard errors.
const (
	researchActionGoneSuggestion     = "Reload the page. The research file is gone."
	researchActionLinkSuggestion     = "Change the status by hand in the target file."
	researchActionFolderSuggestion   = "Remove the folder by hand."
	researchActionStatusSuggestion   = "Pick in progress or paused."
	researchActionSlugSuggestion     = "Send the slug of a research file of the list."
	researchActionPermSuggestion     = "Check the permissions of .sdlc-v2/research/, then delete again."
	researchActionNotesOutSuggestion = "Remove the notes folder by hand."
)

// researchActionSlugError returns the DomainError for a slug that is not a
// research file name without the ".md" suffix, or nil for a good slug. The
// shared rules match dashboardPreplanSlugError; the length limit is for
// research files only.
func researchActionSlugError(slug string) error {
	var msg, suggestion string
	switch {
	case slug == "":
		msg = "The slug field is required"
	case slug == "." || slug == "..":
		msg = fmt.Sprintf("The slug %q is not a file name", slug)
	case slug != filepath.Base(slug) || strings.ContainsAny(slug, `/\`):
		msg = fmt.Sprintf("The slug %q has a path separator. A slug is a file name in .sdlc-v2/research/", slug)
	case strings.HasSuffix(slug, ".md"):
		msg = fmt.Sprintf("The slug %q ends in .md. Send the file name without .md", slug)
	case len(slug) > researchSlugMaxBytes:
		msg = fmt.Sprintf("The slug field is longer than %d bytes", researchSlugMaxBytes)
		suggestion = researchActionSlugSuggestion
	default:
		return nil
	}
	if suggestion == "" {
		suggestion = dashboardDeleteReloadSuggestion
	}
	return &mcpserver.DomainError{Msg: msg, Suggestion: suggestion}
}

// researchStatusError returns the DomainError for a status that the dashboard
// does not set, or nil for a status of ResearchMenuStatuses.
func researchStatusError(status string) error {
	if slices.Contains(ResearchMenuStatuses, status) {
		return nil
	}
	msg := fmt.Sprintf("Status %s is not a status that the dashboard sets", status)
	if status == "complete" {
		msg = "Status complete is set only by the research check action"
	}
	return &mcpserver.DomainError{Msg: msg, Suggestion: researchActionStatusSuggestion}
}

// researchCurrentStatus returns the value of the Status line of a research
// file, or false when the file has none.
func researchCurrentStatus(data []byte) (string, bool) {
	start, end, found := researchStatusSpan(data)
	if !found {
		return "", false
	}
	line := strings.TrimRight(string(data[start:end]), "\r")
	return strings.TrimSpace(strings.TrimPrefix(line, researchStatusPrefix)), true
}

// DashboardSetResearchStatus sets the Status line of the research file
// <slug>.md in the research folder of root to status, one of
// ResearchMenuStatuses. The slug is a file name without the ".md" suffix. Every
// other byte of the file stays the same: the write goes through the shared
// status writer researchSetStatus. The same status as the file has gives
// Changed false and no write.
//
// Errors: a bad slug, a status outside ResearchMenuStatuses, a missing file, and
// a file that is a symlink, a folder or another non-regular file give a
// DomainError. A file over researchMaxFileBytes and a file with no Status line
// give a DataError. A failed Lstat, read or write gives an InfraError.
func DashboardSetResearchStatus(root, slug, status string) (DashboardPreplanStatusOut, error) {
	if err := researchActionSlugError(slug); err != nil {
		return DashboardPreplanStatusOut{}, err
	}
	if err := researchStatusError(status); err != nil {
		return DashboardPreplanStatusOut{}, err
	}

	rel := filepath.ToSlash(filepath.Join(paths.DataDir, paths.ResearchSubdir, slug+".md"))
	path := filepath.Join(root, paths.DataDir, paths.ResearchSubdir, slug+".md")
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return DashboardPreplanStatusOut{}, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("The research file %s is gone", rel),
				Suggestion: researchActionGoneSuggestion,
			}
		}
		return DashboardPreplanStatusOut{}, researchInfra("Could not read the research file", rel, err,
			"Check the permissions of .sdlc-v2/research/, then retry.")
	}
	if !info.Mode().IsRegular() {
		return DashboardPreplanStatusOut{}, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("The path %s is %s, not a research file that the dashboard can rewrite", rel, preplanFileKind(info.Mode())),
			Suggestion: researchActionLinkSuggestion,
		}
	}

	// A read error or a file that is too big is left to researchSetStatus, which
	// reports it with its own text.
	changed := true
	if data, _, tooBig, rerr := researchReadLimited(path, researchMaxFileBytes); rerr == nil && !tooBig {
		if current, ok := researchCurrentStatus(data); ok && current == status {
			changed = false
		}
	}
	if err := researchSetStatus(path, status); err != nil {
		return DashboardPreplanStatusOut{}, err
	}
	if !changed {
		return DashboardPreplanStatusOut{
			Status:  status,
			Message: fmt.Sprintf("The research file %s already has the status %s.", slug, status),
		}, nil
	}
	return DashboardPreplanStatusOut{
		Changed: true,
		Status:  status,
		Message: fmt.Sprintf("Set the research file %s to %s.", slug, status),
	}, nil
}

// DashboardDeleteResearch deletes the research file <slug>.md in the research
// folder of root and its notes folder <slug>.notes. The notes folder goes
// first, so a failure never leaves a folder with no file; a second delete
// finishes the work. A file that is already gone gives AlreadyGone and no
// error; a notes folder that is still there is removed first. A symlink, as the
// file or as the notes folder, is removed as a link: its target stays. A notes
// folder that resolves outside the research folder is not removed.
//
// Errors: a bad slug, a folder in the place of the file and a notes folder that
// resolves outside the research folder give a DomainError. A failed Lstat or
// remove gives an InfraError.
func DashboardDeleteResearch(root, slug string) (DashboardDeleteOut, error) {
	if err := researchActionSlugError(slug); err != nil {
		return DashboardDeleteOut{}, err
	}

	dir := filepath.Join(root, paths.DataDir, paths.ResearchSubdir)
	rel := filepath.ToSlash(filepath.Join(paths.DataDir, paths.ResearchSubdir, slug+".md"))
	path := filepath.Join(dir, slug+".md")
	notesName := slug + ".notes"

	fileGone := false
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		fileGone = true
	case err != nil:
		return DashboardDeleteOut{}, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("Research file %s.md not removed: %s", slug, items.MaskLine(err.Error())),
			Suggestion: researchActionPermSuggestion,
			Cause:      err,
		}
	case info.IsDir():
		return DashboardDeleteOut{}, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("The path %s is a folder, not a research file", rel),
			Suggestion: researchActionFolderSuggestion,
		}
	}

	notesRemoved, err := researchRemoveNotes(dir, notesName)
	if err != nil {
		return DashboardDeleteOut{}, err
	}

	if fileGone {
		return DashboardDeleteOut{AlreadyGone: true, Message: fmt.Sprintf("The research file %s is already gone.", slug)}, nil
	}
	if err := researchDeleteRemove(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return DashboardDeleteOut{AlreadyGone: true, Message: fmt.Sprintf("The research file %s is already gone.", slug)}, nil
		}
		msg := fmt.Sprintf("Research file %s.md not removed: %s", slug, items.MaskLine(err.Error()))
		if notesRemoved {
			msg = fmt.Sprintf("Removed %s. %s", notesName, msg)
		}
		return DashboardDeleteOut{}, &mcpserver.InfraError{Msg: msg, Suggestion: researchActionPermSuggestion, Cause: err}
	}
	if notesRemoved {
		return DashboardDeleteOut{Deleted: true, Message: fmt.Sprintf("Deleted the research file %s and its notes folder.", slug)}, nil
	}
	return DashboardDeleteOut{Deleted: true, Message: fmt.Sprintf("Deleted the research file %s.", slug)}, nil
}

// researchRemoveNotes removes the notes folder named notesName in the research
// folder dir. A missing notes folder is not an error (removed false). A symlink
// is removed through researchDeleteRemove and its target stays. A folder is
// removed through researchDeleteRemoveAll, after researchEvalSymlinks shows
// that it lies inside dir; else nothing is removed and the result is a
// DomainError. Any other kind of entry is left alone.
func researchRemoveNotes(dir, notesName string) (removed bool, err error) {
	notes := filepath.Join(dir, notesName)
	failed := func(cause error) error {
		return &mcpserver.InfraError{
			Msg:        fmt.Sprintf("Notes folder %s not removed: %s", notesName, items.MaskLine(cause.Error())),
			Suggestion: researchActionPermSuggestion,
			Cause:      cause,
		}
	}
	info, err := os.Lstat(notes)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, failed(err)
	}
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		if err := researchDeleteRemove(notes); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, failed(err)
		}
		return true, nil
	case info.IsDir():
		outside := &mcpserver.DomainError{
			Msg:        fmt.Sprintf("Notes folder %s resolves outside .sdlc-v2/research/", notesName),
			Suggestion: researchActionNotesOutSuggestion,
		}
		realDir, derr := researchEvalSymlinks(dir)
		realNotes, nerr := researchEvalSymlinks(notes)
		if errors.Is(nerr, fs.ErrNotExist) {
			return false, nil
		}
		if derr != nil || nerr != nil {
			return false, outside
		}
		if relPath, rerr := filepath.Rel(realDir, realNotes); rerr != nil || relPath == ".." ||
			strings.HasPrefix(relPath, ".."+string(filepath.Separator)) || filepath.IsAbs(relPath) {
			return false, outside
		}
		if err := researchDeleteRemoveAll(notes); err != nil {
			return false, failed(err)
		}
		return true, nil
	}
	return false, nil
}
