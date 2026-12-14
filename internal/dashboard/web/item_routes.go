package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/tools"
)

const (
	// maxItemSaveBody is the largest body of POST /api/item-save. A save carries
	// the full text of an item (items.BodyMaxBytes at most), and JSON escapes can
	// grow it.
	maxItemSaveBody = 256 << 10
	// maxItemDeleteBody is the largest body of POST /api/item-delete. A list of
	// items.MaxIDs ids needs about a quarter of it.
	maxItemDeleteBody = 64 << 10
)

// itemSaveRequest is the body of POST /api/item-save. Body and Priority are
// pointers, so an absent field differs from an empty one.
type itemSaveRequest struct {
	Repo     string  `json:"repo"`
	ID       string  `json:"id"`
	Version  string  `json:"version"`
	Body     *string `json:"body"`
	Priority *string `json:"priority"`
}

// itemDeleteRequest is the body of POST /api/item-delete.
type itemDeleteRequest struct {
	Repo string   `json:"repo"`
	IDs  []string `json:"ids"`
}

// serveItem returns one item of a registered repo (serveDetail rules for the
// query: id and repo). It only reads, so it needs no token, like the other
// read routes. The error of the tools function goes through writeItemError.
func (h *handler) serveItem(w http.ResponseWriter, r *http.Request) {
	if h.o.ItemGet == nil {
		writeNotConfigured(w, "Item")
		return
	}
	root, id, ok := h.detailQuery(w, r, now())
	if !ok {
		return
	}
	out, err := h.o.ItemGet(root, id)
	if err != nil {
		writeItemError(w, "item", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// serveItemSave saves the body and the priority of one item of a registered
// repo (serveItemWrite with maxItemSaveBody).
func (h *handler) serveItemSave(w http.ResponseWriter, r *http.Request) {
	serveItemWrite(h, w, r, itemWrite[itemSaveRequest]{
		name:       "Item save",
		maxBody:    maxItemSaveBody,
		configured: h.o.ItemSave != nil,
		repo:       func(req itemSaveRequest) string { return req.Repo },
		call: func(root string, req itemSaveRequest) (any, error) {
			return h.o.ItemSave(root, req.ID, req.Version, req.Body, req.Priority)
		},
	})
}

// serveItemDelete deletes the items of a list of ids in a registered repo
// (serveItemWrite with maxItemDeleteBody). Some ids can fail: the answer is
// still 200, with the failed list filled.
func (h *handler) serveItemDelete(w http.ResponseWriter, r *http.Request) {
	serveItemWrite(h, w, r, itemWrite[itemDeleteRequest]{
		name:       "Item delete",
		maxBody:    maxItemDeleteBody,
		configured: h.o.ItemDelete != nil,
		repo:       func(req itemDeleteRequest) string { return req.Repo },
		call: func(root string, req itemDeleteRequest) (any, error) {
			return h.o.ItemDelete(root, req.IDs)
		},
	})
}

// itemWrite describes one write route of the items to serveItemWrite.
type itemWrite[Req any] struct {
	name       string // the route in an error text, for example "Item save"
	maxBody    int64  // the largest request body, in bytes
	configured bool   // false when the server has no function for the route
	repo       func(Req) string
	call       func(root string, req Req) (any, error)
}

// serveItemWrite is serveWriteLimit for the item routes. It differs in two
// ways: the body decoder refuses a field that the request type does not name,
// and the error goes through writeItemError.
func serveItemWrite[Req any](h *handler, w http.ResponseWriter, r *http.Request, route itemWrite[Req]) {
	if !h.guardMutationLimit(w, r, true, route.maxBody) {
		return
	}
	if !route.configured {
		writeNotConfigured(w, route.name)
		return
	}
	var req Req
	if !decodeStrictBody(w, r, &req) {
		return
	}
	repo := route.repo(req)
	if repoTooLong(w, repo) {
		return
	}
	root, ok := h.displayRoot(w, now(), repo)
	if !ok {
		return
	}
	out, err := route.call(root, req)
	if err != nil {
		writeItemError(w, route.name, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// decodeStrictBody is decodeBody that refuses a field that dst does not name,
// and any text after the JSON value.
func decodeStrictBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	body, err := io.ReadAll(r.Body)
	if err == nil {
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.DisallowUnknownFields()
		if err = dec.Decode(dst); err == nil && dec.More() {
			err = errors.New("text after the JSON value")
		}
	}
	if err != nil {
		writeBadRequest(w, "Request body is not a JSON object with the fields of the route")
		return false
	}
	return true
}

// writeItemError maps an error of an item function to a status and a code.
//   - *tools.ItemError: its Status and Code, with its Message and Suggestion.
//     A 500 is also written to the server log.
//   - DomainError: 400 BAD_REQUEST.
//   - any other error: 500 ITEM_WRITE_FAILED, written to the server log.
func writeItemError(w http.ResponseWriter, what string, err error) {
	var ie *tools.ItemError
	if errors.As(err, &ie) {
		if ie.Status >= http.StatusInternalServerError {
			fmt.Fprintf(stderr, "sdlc dashboard: %s: %v\n", what, err)
		}
		writeAPIError(w, ie.Status, ie.Code, ie.Message, ie.Suggestion)
		return
	}
	var de *mcpserver.DomainError
	if errors.As(err, &de) {
		suggestion := de.Suggestion
		if suggestion == "" {
			suggestion = suggestBadRequest
		}
		writeAPIError(w, http.StatusBadRequest, codeBadRequest, de.Msg, suggestion)
		return
	}
	message, suggestion := apiErrorText(err)
	fmt.Fprintf(stderr, "sdlc dashboard: %s: %v\n", what, err)
	writeAPIError(w, http.StatusInternalServerError, tools.ItemCodeWriteFailed, message, suggestion)
}
