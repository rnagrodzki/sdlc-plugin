package tools

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/rnagrodzki/sdlc-plugin/internal/items"
)

// Codes of ItemError. The dashboard server sends each code in the error body.
const (
	// ItemCodeInvalid — the input breaks a rule, or the file is refused.
	ItemCodeInvalid = "ITEM_INVALID"
	// ItemCodeGone — the item has no file.
	ItemCodeGone = "ITEM_GONE"
	// ItemCodeChanged — the file changed after the page read it.
	ItemCodeChanged = "ITEM_CHANGED"
	// ItemCodeWriteFailed — a read or a write of the item directory failed.
	ItemCodeWriteFailed = "ITEM_WRITE_FAILED"
)

// Suggestion texts of the item errors, one for each condition. A file name or a
// limit that a text needs is added where the error is made.
const (
	itemGoneSuggestion        = "Close this view. The item is closed."
	itemChangedSuggestion     = "Read the new text, then apply your edit again."
	itemWriteFailedSuggestion = itemsAccessRecovery
)

// itemIDForm is the rule for an item id, for a message.
const itemIDForm = "An item id is 8 digits, T, 6 digits, Z, a dash and 6 lower-case hex characters, for example 20261213T101500Z-3f9a1c."

// ItemError is the error of DashboardItemGet, DashboardItemSave and
// DashboardItemDelete. Code is one of the ItemCode constants and Status is the
// HTTP status for it. Message and Suggestion are sentences that the page shows
// to the person. Cause is the error that made this one, or nil.
type ItemError struct {
	Code       string
	Status     int
	Message    string
	Suggestion string
	Cause      error
}

// Error returns the code and the message of the item error.
func (e *ItemError) Error() string { return e.Code + ": " + e.Message }

// Unwrap returns the cause, so errors.Is and errors.As reach it.
func (e *ItemError) Unwrap() error { return e.Cause }

// DashboardItemOut is the 200 body of GET /api/item.
type DashboardItemOut struct {
	ID      string              `json:"id"`
	Version string              `json:"version"` // hash of the file, for the save
	Fields  DashboardItemFields `json:"fields"`
	Body    string              `json:"body"`
}

// DashboardItemFields holds the header fields of one item. The page shows them
// and cannot change them, except the priority.
type DashboardItemFields struct {
	Kind     string `json:"kind"`
	Key      string `json:"key"`
	Parent   string `json:"parent"`
	Created  string `json:"created"`
	Source   string `json:"source"`
	Priority string `json:"priority"`
	Severity string `json:"severity"`
	File     string `json:"file"`
	Line     int    `json:"line"`
	Reason   string `json:"reason"`
	Run      string `json:"run"`
	Branch   string `json:"branch"`
}

// DashboardItemSaveOut is the 200 body of POST /api/item-save.
type DashboardItemSaveOut struct {
	Saved   bool   `json:"saved"`
	Version string `json:"version"`
	Body    string `json:"body"` // the text as stored, after the mask
	Message string `json:"message"`
}

// DashboardItemDeleteOut is the 200 body of POST /api/item-delete, also when
// some ids failed.
type DashboardItemDeleteOut struct {
	Deleted     int                         `json:"deleted"`     // requested ids with a deleted group
	AlreadyGone int                         `json:"alreadyGone"` // requested ids with no file
	Failed      []DashboardItemDeleteFailed `json:"failed"`      // [] when empty, never null
	Message     string                      `json:"message"`
}

// DashboardItemDeleteFailed is one id that the delete could not close.
type DashboardItemDeleteFailed struct {
	ID    string `json:"id"`
	Error string `json:"error"`
}

// DashboardItemGet returns the item with the id id of the worktree at root, with
// the version of its file.
//
// Errors are *ItemError: ITEM_INVALID for a bad id or a refused file, ITEM_GONE
// for an item with no file, ITEM_CHANGED when the file changes during the read,
// and ITEM_WRITE_FAILED for a failed read.
func DashboardItemGet(root, id string) (DashboardItemOut, error) {
	if !items.ValidID(id) {
		return DashboardItemOut{}, itemBadID(id)
	}
	v, err := items.Get(root, id)
	if err != nil {
		return DashboardItemOut{}, itemStoreError(id, err)
	}
	it := v.Item
	return DashboardItemOut{
		ID:      it.ID,
		Version: v.Version,
		Fields: DashboardItemFields{
			Kind:     it.Kind,
			Key:      it.Key,
			Parent:   it.Parent,
			Created:  it.Created,
			Source:   it.Source,
			Priority: it.Priority,
			Severity: it.Severity,
			File:     it.File,
			Line:     it.Line,
			Reason:   it.Reason,
			Run:      it.Run,
			Branch:   it.Branch,
		},
		Body: it.Body,
	}, nil
}

// DashboardItemSave replaces the body of the item id with *body, and its
// priority with *priority when priority is not nil. version is the Version that
// DashboardItemGet returned. The store masks the text, and the result holds the
// masked text. A nil body is an error: the save needs the full text.
//
// Errors are *ItemError, as for DashboardItemGet. ITEM_CHANGED means that the
// file differs from version, and the file keeps its bytes.
func DashboardItemSave(root, id, version string, body, priority *string) (DashboardItemSaveOut, error) {
	switch {
	case !items.ValidID(id):
		return DashboardItemSaveOut{}, itemBadID(id)
	case version == "":
		return DashboardItemSaveOut{}, itemInvalid("The version is absent.", "Send the version that the read of the item returned.")
	case body == nil:
		return DashboardItemSaveOut{}, itemInvalid("The body is absent.", "Send the full text of the item.")
	case strings.TrimSpace(*body) == "":
		return DashboardItemSaveOut{}, itemInvalid("The body is empty.", "Send a text that is not empty, or delete the item.")
	case len(*body) > items.BodyMaxBytes:
		return DashboardItemSaveOut{}, itemInvalid(
			fmt.Sprintf("The body has %d bytes. The limit is %d bytes.", len(*body), items.BodyMaxBytes), "Send a shorter text.")
	case priority != nil && !items.ValidPriority(*priority):
		return DashboardItemSaveOut{}, itemInvalid(
			fmt.Sprintf("The priority %q is not allowed.", items.MaskLine(*priority)),
			"Use one of these priorities: "+strings.Join(items.Priorities(), ", ")+".")
	}

	v, err := items.Save(root, id, version, *body, priority)
	if err != nil {
		return DashboardItemSaveOut{}, itemStoreError(id, err)
	}

	msg := "Saved. The edit is not committed. The next item commit takes it."
	if v.Item.Body != strings.ReplaceAll(*body, "\r\n", "\n") {
		msg += " The mask changed the text before it was stored: it replaced private data. The text below is the stored text."
	}
	return DashboardItemSaveOut{Saved: true, Version: v.Version, Body: v.Item.Body, Message: msg}, nil
}

// DashboardItemDelete closes the group of each id in ids, whatever the kind of
// the item. Deleted counts the requested ids with a deleted group, not the
// files. An id with no file counts in AlreadyGone. An id with a file that the
// store cannot close goes to Failed, and the other ids are still deleted. A
// repeated id counts one time.
//
// A bad id, an empty list and a list over items.MaxIDs give ITEM_INVALID, and
// no file changes. A failed read of the item directory gives ITEM_WRITE_FAILED.
func DashboardItemDelete(root string, ids []string) (DashboardItemDeleteOut, error) {
	unique := items.UniqueIDs(ids)
	switch {
	case len(unique) == 0:
		return DashboardItemDeleteOut{}, itemInvalid("The list of ids is empty.", fmt.Sprintf("Send 1 to %d item ids.", items.MaxIDs))
	case len(unique) > items.MaxIDs:
		return DashboardItemDeleteOut{}, itemInvalid(
			fmt.Sprintf("The list has %d ids. The limit is %d ids.", len(unique), items.MaxIDs), "Send the ids in more than one request.")
	}
	for _, id := range unique {
		if !items.ValidID(id) {
			return DashboardItemDeleteOut{}, itemBadID(id)
		}
	}

	// The kind is "": the page shows both kinds.
	res, err := items.Delete(root, "", unique)
	if err != nil {
		return DashboardItemDeleteOut{}, itemStoreError("", err)
	}

	out := DashboardItemDeleteOut{
		Deleted:     res.Groups,
		AlreadyGone: len(res.AlreadyGone),
		Failed:      make([]DashboardItemDeleteFailed, 0, len(res.Failed)),
	}
	for _, f := range res.Failed {
		out.Failed = append(out.Failed, DashboardItemDeleteFailed{ID: f.ID, Error: items.MaskLine(f.Error)})
	}
	out.Message = itemDeleteMessage(out, len(unique))
	return out, nil
}

// itemDeleteMessage is the one sentence for the page: what the delete did, then
// what it did not do.
func itemDeleteMessage(out DashboardItemDeleteOut, requested int) string {
	var msg string
	if len(out.Failed) == 0 && out.AlreadyGone == 0 {
		msg = fmt.Sprintf("Deleted %d %s.", out.Deleted, itemNoun(out.Deleted))
	} else {
		msg = fmt.Sprintf("Deleted %d of %d %s.", out.Deleted, requested, itemNoun(requested))
	}
	if out.AlreadyGone > 0 {
		msg += fmt.Sprintf(" %d already gone.", out.AlreadyGone)
	}
	if len(out.Failed) > 0 {
		msg += fmt.Sprintf(" %d could not be deleted.", len(out.Failed))
	}
	return msg
}

func itemNoun(n int) string {
	if n == 1 {
		return "item"
	}
	return "items"
}

// itemInvalid is the ITEM_INVALID error for an input that breaks a rule. rule is
// the Message: it names the field, the limit and the sent size. recovery is the
// Suggestion: it names the input that passes.
func itemInvalid(rule, recovery string) *ItemError {
	return &ItemError{
		Code:       ItemCodeInvalid,
		Status:     http.StatusBadRequest,
		Message:    rule,
		Suggestion: recovery,
	}
}

// itemBadID is the ITEM_INVALID error for an id of a wrong form. The message
// names the sent size, not the text, because the text can hold private data.
func itemBadID(id string) *ItemError {
	return itemInvalid(fmt.Sprintf("The id has %d bytes and is not an item id.", len(id)), itemIDForm)
}

// itemStoreError maps an error of the item store to an ItemError. id is the item
// of a file error.
func itemStoreError(id string, err error) *ItemError {
	text := items.MaskLine(err.Error())
	var input *items.InputError
	switch {
	case errors.Is(err, items.ErrGone):
		return &ItemError{Code: ItemCodeGone, Status: http.StatusNotFound,
			Message: "The item has no file.", Suggestion: itemGoneSuggestion, Cause: err}
	case errors.Is(err, items.ErrChanged):
		return &ItemError{Code: ItemCodeChanged, Status: http.StatusConflict,
			Message: "The item changed after the page read it.", Suggestion: itemChangedSuggestion, Cause: err}
	case errors.Is(err, items.ErrRefused):
		return &ItemError{Code: ItemCodeInvalid, Status: http.StatusBadRequest,
			Message:    "The item file cannot be used: " + text,
			Suggestion: "Correct the header of " + itemRelPath(id) + ", or delete the file.", Cause: err}
	case errors.As(err, &input):
		e := itemInvalid(itemSentence(input.Rule), "Correct the input that the message names, then try again.")
		e.Cause = err
		return e
	}
	return &ItemError{Code: ItemCodeWriteFailed, Status: http.StatusInternalServerError,
		Message: "The item store failed: " + text, Suggestion: itemWriteFailedSuggestion, Cause: err}
}

// itemSentence makes text a sentence: a capital letter and a full stop.
func itemSentence(text string) string {
	if text == "" {
		return text
	}
	text = strings.ToUpper(text[:1]) + text[1:]
	if !strings.HasSuffix(text, ".") {
		text += "."
	}
	return text
}
