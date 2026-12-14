package tools

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/rnagrodzki/sdlc-plugin/internal/fsx"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// DashboardDeleteOut is the 200 body of each delete request.
type DashboardDeleteOut struct {
	Deleted     bool   `json:"deleted"`     // true when this call removed the item
	AlreadyGone bool   `json:"alreadyGone"` // true when no item matched
	Message     string `json:"message"`     // one sentence for the dialog
}

// Seams for injected read and write failures. Tests replace them to force a
// remove error, a read error or a write error without a broken filesystem.
var (
	dashboardDeleteRemove     = os.Remove
	dashboardDeleteReadFile   = os.ReadFile
	dashboardDeleteWriteBytes = fsx.AtomicWriteBytes
)

// dashboardDeleteReadMax is the size limit, in bytes, of a file that a
// dashboard delete reads. A bigger file is refused before it is read.
const dashboardDeleteReadMax = 8 << 20

// dashboardDeleteReadMaxText is dashboardDeleteReadMax for a message.
const dashboardDeleteReadMaxText = "8 MiB"

// dashboardDeleteBugSuggestion is the Suggestion of a request that the page
// never sends, so a reload cannot fix it.
const dashboardDeleteBugSuggestion = "The page sent a malformed request. Report this as a bug of the sdlc dashboard."

// Suggestion texts of the delete errors, one for each condition.
const (
	dashboardDeleteReloadSuggestion        = "Reload the page and try again."
	dashboardDeletePreplanFolderSuggestion = "Remove the folder by hand."
	dashboardDeletePreplanReadSuggestion   = "Check read permission on .sdlc-v2/preplan/ and retry."
	dashboardDeletePreplanWriteSuggestion  = "Check write permission on .sdlc-v2/preplan/ and retry."
)

// dashboardReadCapped reads the store file at path for a dashboard delete.
// name names the file in a message, in lowercase, for example "the
// learnings log". missing is true when the file does not
// exist, also when it goes away between the size check and the read. A file
// of more than dashboardDeleteReadMax bytes gives a DataError that names the
// size and the limit, and the file is not read. Any other Stat or read
// failure gives an InfraError with readSuggestion.
func dashboardReadCapped(path, name, largeSuggestion, readSuggestion string) (data []byte, missing bool, err error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, true, nil
		}
		return nil, false, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("Could not read %s: %s", name, err),
			Suggestion: readSuggestion,
			Cause:      err,
		}
	}
	if info.Size() > dashboardDeleteReadMax {
		return nil, false, &mcpserver.DataError{
			Msg: fmt.Sprintf("%s is %d bytes, more than the %d bytes (%s) that a dashboard delete reads",
				strings.ToUpper(name[:1])+name[1:], info.Size(), dashboardDeleteReadMax, dashboardDeleteReadMaxText),
			Suggestion: largeSuggestion,
		}
	}
	data, err = dashboardDeleteReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, true, nil
		}
		return nil, false, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("Could not read %s: %s", name, err),
			Suggestion: readSuggestion,
			Cause:      err,
		}
	}
	return data, false, nil
}

// dashboardPreplanSlugError returns the DomainError for a slug that is not a
// preplan file name without the ".md" suffix, or nil for a good slug. The
// message names the slug and the rule that it breaks.
func dashboardPreplanSlugError(slug string) error {
	var msg string
	switch {
	case slug == "":
		msg = "The slug field is required"
	case slug == "." || slug == "..":
		msg = fmt.Sprintf("The slug %q is not a file name", slug)
	case slug != filepath.Base(slug) || strings.ContainsAny(slug, `/\`):
		msg = fmt.Sprintf("The slug %q has a path separator. A slug is a file name in .sdlc-v2/preplan/", slug)
	case strings.HasSuffix(slug, ".md"):
		msg = fmt.Sprintf("The slug %q ends in .md. Send the file name without .md", slug)
	default:
		return nil
	}
	return &mcpserver.DomainError{Msg: msg, Suggestion: dashboardDeleteReloadSuggestion}
}

// DashboardDeletePreplan deletes the topic file <slug>.md in the preplan folder
// of root. Any status can be deleted. The slug is a file name without the
// ".md" suffix: it is not empty, has no path separator, is not "." or "..",
// and does not end in ".md". A topic file that is already gone gives
// AlreadyGone and no error. A symlink is removed as a link: its target stays.
//
// Errors: a bad slug and a folder in the place of the topic file give a
// DomainError. A failed Lstat or remove gives an InfraError.
func DashboardDeletePreplan(root, slug string) (DashboardDeleteOut, error) {
	if err := dashboardPreplanSlugError(slug); err != nil {
		return DashboardDeleteOut{}, err
	}

	rel := filepath.ToSlash(filepath.Join(paths.DataDir, paths.PreplanSubdir, slug+".md"))
	path := filepath.Join(root, paths.DataDir, paths.PreplanSubdir, slug+".md")
	gone := DashboardDeleteOut{AlreadyGone: true, Message: fmt.Sprintf("The preplan topic %s is already gone.", slug)}

	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return gone, nil
		}
		return DashboardDeleteOut{}, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("Could not read the preplan topic %s: %s", rel, err),
			Suggestion: dashboardDeletePreplanReadSuggestion,
			Cause:      err,
		}
	}
	if info.IsDir() {
		return DashboardDeleteOut{}, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("The path %s is a folder, not a topic file", rel),
			Suggestion: dashboardDeletePreplanFolderSuggestion,
		}
	}

	if err := dashboardDeleteRemove(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return gone, nil
		}
		return DashboardDeleteOut{}, &mcpserver.InfraError{
			Msg:        fmt.Sprintf("Could not delete the preplan topic %s: %s", rel, err),
			Suggestion: dashboardDeletePreplanWriteSuggestion,
			Cause:      err,
		}
	}
	return DashboardDeleteOut{Deleted: true, Message: fmt.Sprintf("Deleted the preplan topic %s.", slug)}, nil
}
