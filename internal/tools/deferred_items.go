// This file connects the deferred actions of the tools to the item store
// (internal/items). Each deferred item is one file of kind deferred in
// .sdlc-v2/items/ of the active worktree, so every function takes the root of
// that worktree and not the root of the main worktree.

package tools

import (
	"errors"
	"fmt"
	"strings"

	"github.com/rnagrodzki/sdlc-plugin/internal/history"
	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// itemsRelDir is the item directory as the texts of the tools name it: the
// path from the root of the active worktree.
const itemsRelDir = paths.ItemsRelDir

// Recovery texts of the item store errors (itemsRecovery).
const (
	itemsFullRecovery   = "Close deferred items with /sdlc:deferred or failure log entries with /sdlc:harden --from-learnings, then try again."
	itemsAccessRecovery = "Make sure that " + itemsRelDir + " is a directory and that the disk has free space. Check the access rights of " + itemsRelDir + ", then try again."
)

// errUnknownDeferredKey is the Cause of the DomainError that
// resolveDeferredItem returns for a key that no open item has. healing_record
// reads it as "already resolved".
var errUnknownDeferredKey = errors.New("no open deferred item has this key")

// itemRelPath returns the path of the item file of id from the root of the
// active worktree.
func itemRelPath(id string) string {
	return itemsRelDir + "/" + items.FileName(id)
}

// groupRows returns each group as a row, in the order of groups. It never
// returns nil, so an output shows an empty list and not null.
func groupRows(groups []items.Group) []history.DeferredIssue {
	rows := make([]history.DeferredIssue, 0, len(groups))
	for _, g := range groups {
		rows = append(rows, g.Row())
	}
	return rows
}

// deferredRows lists the open groups of kind deferred as rows, oldest first.
// warnings names each file that the store skips. rows is never nil when err is
// nil. err is the error of the store: map it with itemsError.
func deferredRows(worktreeRoot string) (rows []history.DeferredIssue, warnings []string, err error) {
	groups, warnings, err := items.List(worktreeRoot, items.KindDeferred)
	if err != nil {
		return nil, nil, err
	}
	return groupRows(groups), warnings, nil
}

// deferredItem returns the item of kind deferred that row describes. row.Key is
// the key of the item. row.ID and row.Status are not used: the store makes the
// item id, and a file that exists is open. The store gives an empty row.Created
// the time of the call.
func deferredItem(row history.DeferredIssue) items.Item {
	return items.Item{
		Kind:     items.KindDeferred,
		Key:      row.Key,
		Created:  row.Created,
		Source:   row.Source,
		Priority: row.Priority,
		Severity: row.Severity,
		File:     row.File,
		Line:     row.Line,
		Reason:   row.Reason,
		Body:     row.Description,
	}
}

// resolvedDeferred is the result of resolveDeferredItem.
type resolvedDeferred struct {
	ID            string   // the root item. The input when AlreadyClosed is true
	Key           string   // the key of the root item. "" when AlreadyClosed is true
	Files         int      // deleted files
	AlreadyClosed bool     // the input is an item id with no file
	Warnings      []string // one text for each file that the store skips
}

// resolveDeferredItem deletes the one group that idOrKey names: an item id (of
// the root item or of a repeat) or a key. Every error is ready for the caller of
// the tool:
//
//   - DomainError: an unknown key (Cause errUnknownDeferredKey), a key that two
//     groups have, or the id of a failure log entry;
//   - DataError: the file of the id cannot be read, or the store refuses it;
//   - InfraError: the item directory cannot be read, or a file of the group
//     cannot be deleted. The root item goes last, so the group stays open.
func resolveDeferredItem(worktreeRoot, idOrKey string) (resolvedDeferred, error) {
	const what = "delete the deferred item"
	// The list comes first, so a directory that cannot be read is told from one
	// file that cannot be read.
	groups, warnings, err := items.List(worktreeRoot, items.KindDeferred)
	if err != nil {
		return resolvedDeferred{}, itemsError(what, err)
	}

	id := idOrKey
	found := items.Find(groups, idOrKey)
	if !items.ValidID(idOrKey) {
		switch len(found) {
		case 0:
			return resolvedDeferred{}, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("no open deferred item in %s has the key %q", itemsRelDir, items.MaskLine(idOrKey)),
				Suggestion: "Call deferred_list and use an id from its result.",
				Cause:      errUnknownDeferredKey,
			}
		case 1:
			id = found[0].Root.ID
		default:
			ids := make([]string, 0, len(found))
			for _, g := range found {
				ids = append(ids, g.Root.ID)
			}
			return resolvedDeferred{}, &mcpserver.DomainError{
				Msg:        fmt.Sprintf("%d open deferred items have the key %q. Nothing was deleted", len(found), items.MaskLine(idOrKey)),
				Suggestion: "Call deferred_resolve with one of these item ids: " + strings.Join(ids, ", ") + ".",
			}
		}
	}

	out := resolvedDeferred{ID: id, Warnings: warnings}
	it, err := items.Get(worktreeRoot, id)
	switch {
	case errors.Is(err, items.ErrGone):
		out.AlreadyClosed = true
		return out, nil
	case errors.Is(err, items.ErrRefused), errors.Is(err, items.ErrRead):
		return resolvedDeferred{}, &mcpserver.DataError{
			Msg:        fmt.Sprintf("the item file %s cannot be used, and it stays: %s", itemRelPath(id), items.MaskLine(err.Error())),
			Suggestion: "Correct the header of " + itemRelPath(id) + ", or delete the file.",
			Cause:      err,
		}
	case err != nil:
		return resolvedDeferred{}, itemsError(what, err)
	case it.Item.Kind != items.KindDeferred:
		return resolvedDeferred{}, &mcpserver.DomainError{
			Msg:        fmt.Sprintf("the item %s is not a deferred item. Nothing was deleted", id),
			Suggestion: "This id is a failure log entry. Use learnings_log with action remove.",
		}
	}

	res, err := items.Delete(worktreeRoot, items.KindDeferred, []string{id})
	if err != nil {
		return resolvedDeferred{}, itemsError(what, err)
	}
	if len(res.Failed) > 0 {
		f := res.Failed[0]
		return resolvedDeferred{}, &mcpserver.InfraError{
			Msg:        what + ": " + f.Error,
			Suggestion: itemsAccessRecovery,
			Cause:      f.Err,
		}
	}
	if len(res.AlreadyGone) > 0 {
		out.AlreadyClosed = true
		return out, nil
	}
	out.Files = res.Files
	out.ID, out.Key = it.Item.ID, it.Item.Key
	if len(found) > 0 {
		// The id can name a repeat. The group has the id and the key of its root.
		out.ID, out.Key = found[0].Root.ID, found[0].Root.Key
	}
	return out, nil
}

// itemsRecovery returns the recovery text for an error of the item store.
func itemsRecovery(err error) string {
	switch {
	case errors.Is(err, items.ErrFull):
		return itemsFullRecovery
	case errors.Is(err, items.ErrInvalid):
		return fmt.Sprintf("Correct the input that the message names, then try again. "+
			"An item needs a key and a text that is not empty. A priority is one of: %s. "+
			"The item file holds at most %d bytes.", strings.Join(items.Priorities(), ", "), items.FileMaxBytes)
	}
	return itemsAccessRecovery
}

// itemsError maps an error of the item store to the error class and the
// recovery: ErrInvalid is a DomainError, ErrFull is a DataError, and each other
// error is an InfraError. what names the operation that failed. The store masks
// no system error text, so the message goes through items.MaskLine.
func itemsError(what string, err error) error {
	msg := what + ": " + items.MaskLine(err.Error())
	switch {
	case errors.Is(err, items.ErrInvalid):
		return &mcpserver.DomainError{Msg: msg, Suggestion: itemsRecovery(err), Cause: err}
	case errors.Is(err, items.ErrFull):
		return &mcpserver.DataError{Msg: msg, Suggestion: itemsFullRecovery, Cause: err}
	}
	return &mcpserver.InfraError{Msg: msg, Suggestion: itemsAccessRecovery, Cause: err}
}

// itemNotWritten gives the warning and the next text after a failed item write
// of defer and issue-draft. err is the error of the store. row holds the input of
// the deferred_add call that writes the item: key, description, source and
// priority. inRunState says that a run state holds the item.
func itemNotWritten(err error, row history.DeferredIssue, inRunState bool) (warning, next string) {
	warning = "Item file not written: " + strings.TrimRight(items.MaskLine(err.Error()), ".") + "."
	if inRunState {
		warning += " The run state holds the item until the cleanup of the run."
	} else {
		warning += " Nothing stores this item."
	}
	next = fmt.Sprintf("Call ship_state with action deferred_add and these values, each a JSON string: detail.id %q, detail.source %q, detail.priority %q, detail.description %q. Then continue. Do not repeat the first call.",
		items.MaskLine(row.Key), items.MaskLine(row.Source), row.Priority, items.MaskText(row.Description))
	if errors.Is(err, items.ErrFull) {
		// deferred_add fails too while the directory is full.
		next = itemsFullRecovery + " " + next
	}
	return warning, next
}
