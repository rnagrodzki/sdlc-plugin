package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/dashboard"
	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/tools"
)

const (
	itemTestID  = "20261213T101500Z-3f9a1c"
	itemTestID2 = "20261213T101501Z-b07e42"
)

// fakeItems is the three item functions of Options. Each one records its
// arguments and returns the output and error that the test sets.
type fakeItems struct {
	err error // returned by the three functions

	getRoots, getIDs []string
	saveRoots        []string
	saveIDs          []string
	saveVersions     []string
	saveBodies       []*string
	savePriorities   []*string
	deleteRoots      []string
	deleteIDs        [][]string

	getOut    tools.DashboardItemOut
	saveOut   tools.DashboardItemSaveOut
	deleteOut tools.DashboardItemDeleteOut
}

func (f *fakeItems) get(root, id string) (tools.DashboardItemOut, error) {
	f.getRoots = append(f.getRoots, root)
	f.getIDs = append(f.getIDs, id)
	return f.getOut, f.err
}

func (f *fakeItems) save(root, id, version string, body, priority *string) (tools.DashboardItemSaveOut, error) {
	f.saveRoots = append(f.saveRoots, root)
	f.saveIDs = append(f.saveIDs, id)
	f.saveVersions = append(f.saveVersions, version)
	f.saveBodies = append(f.saveBodies, body)
	f.savePriorities = append(f.savePriorities, priority)
	return f.saveOut, f.err
}

func (f *fakeItems) del(root string, ids []string) (tools.DashboardItemDeleteOut, error) {
	f.deleteRoots = append(f.deleteRoots, root)
	f.deleteIDs = append(f.deleteIDs, ids)
	return f.deleteOut, f.err
}

// calls returns the number of calls to the three functions.
func (f *fakeItems) calls() int {
	return len(f.getRoots) + len(f.saveRoots) + len(f.deleteRoots)
}

// newItemHandler builds a request handler whose item functions are the ones of
// f. The only registered repo is /repo/a.
func newItemHandler(t *testing.T, f *fakeItems) *handler {
	t.Helper()
	o := testOptions(t, &fakeCollector{repo: "a"})
	o.ItemGet, o.ItemSave, o.ItemDelete = f.get, f.save, f.del
	return newHandler(context.Background(), o, testToken, 4242, time.Unix(1000, 0).UTC(), func() {})
}

func itemGetURL(repo, id string) string {
	return "/api/item?repo=" + url.QueryEscape(repo) + "&id=" + url.QueryEscape(id)
}

// itemErr returns an ItemError of the tools package with the given code and
// status.
func itemErr(code string, status int) *tools.ItemError {
	return &tools.ItemError{Code: code, Status: status, Message: code + " message", Suggestion: code + " suggestion"}
}

// TestHandler_ItemRoutes pins one answer of the contract of each item route,
// through the HTTP handler.
func TestHandler_ItemRoutes(t *testing.T) {
	t.Run("get 200", func(t *testing.T) {
		f := &fakeItems{getOut: tools.DashboardItemOut{ID: itemTestID, Version: "v1", Body: "text",
			Fields: tools.DashboardItemFields{Kind: "deferred", Priority: "medium", Line: 120}}}
		rec := do(newItemHandler(t, f), "GET", itemGetURL("/repo/a/", itemTestID), testHost, nil)
		if rec.Code != 200 {
			t.Fatalf("status = %d (body %q); want 200", rec.Code, rec.Body.String())
		}
		var got tools.DashboardItemOut
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, f.getOut) {
			t.Errorf("body = %+v; want %+v", got, f.getOut)
		}
		if !reflect.DeepEqual(f.getRoots, []string{"/repo/a"}) || !reflect.DeepEqual(f.getIDs, []string{itemTestID}) {
			t.Errorf("call = %v %v; want the display root and the id", f.getRoots, f.getIDs)
		}
		if !strings.Contains(rec.Body.String(), `"fields":{"kind":"deferred"`) {
			t.Errorf("body = %q; want a fields object", rec.Body.String())
		}
	})

	t.Run("save 200", func(t *testing.T) {
		f := &fakeItems{saveOut: tools.DashboardItemSaveOut{Saved: true, Version: "v2", Body: "New text", Message: "Saved."}}
		body := `{"repo":"/repo/a","id":"` + itemTestID + `","version":"v1","body":"New text","priority":"high"}`
		rec := postJSON(newItemHandler(t, f), "/api/item-save", body, mutationHeader())
		if rec.Code != 200 {
			t.Fatalf("status = %d (body %q); want 200", rec.Code, rec.Body.String())
		}
		var got tools.DashboardItemSaveOut
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got != f.saveOut {
			t.Errorf("body = %+v; want %+v", got, f.saveOut)
		}
		if len(f.saveRoots) != 1 || f.saveRoots[0] != "/repo/a" || f.saveIDs[0] != itemTestID || f.saveVersions[0] != "v1" {
			t.Errorf("call = %v %v %v; want root, id and version of the body", f.saveRoots, f.saveIDs, f.saveVersions)
		}
		if f.saveBodies[0] == nil || *f.saveBodies[0] != "New text" || f.savePriorities[0] == nil || *f.savePriorities[0] != "high" {
			t.Errorf("body and priority = %v %v; want New text and high", f.saveBodies[0], f.savePriorities[0])
		}
	})

	t.Run("save 200 with an absent priority", func(t *testing.T) {
		f := &fakeItems{saveOut: tools.DashboardItemSaveOut{Saved: true}}
		rec := postJSON(newItemHandler(t, f), "/api/item-save",
			`{"repo":"/repo/a","id":"`+itemTestID+`","version":"v1","body":"x"}`, mutationHeader())
		if rec.Code != 200 || f.savePriorities[0] != nil {
			t.Errorf("status = %d, priority = %v; want 200 and a nil priority", rec.Code, f.savePriorities[0])
		}
	})

	t.Run("delete 200", func(t *testing.T) {
		f := &fakeItems{deleteOut: tools.DashboardItemDeleteOut{Deleted: 2, Failed: []tools.DashboardItemDeleteFailed{}, Message: "Deleted 2 items."}}
		body := `{"repo":"/repo/a","ids":["` + itemTestID + `","` + itemTestID2 + `"]}`
		rec := postJSON(newItemHandler(t, f), "/api/item-delete", body, mutationHeader())
		if rec.Code != 200 {
			t.Fatalf("status = %d (body %q); want 200", rec.Code, rec.Body.String())
		}
		if want := `{"deleted":2,"alreadyGone":0,"failed":[],"message":"Deleted 2 items."}`; strings.TrimSpace(rec.Body.String()) != want {
			t.Errorf("body = %q; want %q", rec.Body.String(), want)
		}
		if !reflect.DeepEqual(f.deleteIDs, [][]string{{itemTestID, itemTestID2}}) {
			t.Errorf("ids = %v; want both ids", f.deleteIDs)
		}
	})

	t.Run("delete 200 with a filled failed list", func(t *testing.T) {
		f := &fakeItems{deleteOut: tools.DashboardItemDeleteOut{Deleted: 1,
			Failed:  []tools.DashboardItemDeleteFailed{{ID: itemTestID2, Error: "disk"}},
			Message: "Deleted 1 of 2 items. 1 could not be deleted."}}
		rec := postJSON(newItemHandler(t, f), "/api/item-delete",
			`{"repo":"/repo/a","ids":["`+itemTestID+`","`+itemTestID2+`"]}`, mutationHeader())
		if rec.Code != 200 {
			t.Fatalf("status = %d (body %q); want 200", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"failed":[{"id":"`+itemTestID2+`","error":"disk"}]`) {
			t.Errorf("body = %q; want the failed row", rec.Body.String())
		}
	})
}

// TestHandler_ItemRouteErrors pins the status and the code of each error row of
// the contract, and that the error text of an ItemError reaches the page.
func TestHandler_ItemRouteErrors(t *testing.T) {
	saveBody := `{"repo":"/repo/a","id":"` + itemTestID + `","version":"v1","body":"x"}`
	deleteBody := `{"repo":"/repo/a","ids":["` + itemTestID + `"]}`
	cases := []struct {
		name   string
		err    error
		method string
		path   string
		body   string
		status int
		code   string
	}{
		{"get 400", itemErr(tools.ItemCodeInvalid, 400), "GET", itemGetURL("/repo/a", "bad"), "", 400, tools.ItemCodeInvalid},
		{"get 404", itemErr(tools.ItemCodeGone, 404), "GET", itemGetURL("/repo/a", itemTestID), "", 404, tools.ItemCodeGone},
		{"get 500", itemErr(tools.ItemCodeWriteFailed, 500), "GET", itemGetURL("/repo/a", itemTestID), "", 500, tools.ItemCodeWriteFailed},
		{"get plain error", errors.New("disk on fire"), "GET", itemGetURL("/repo/a", itemTestID), "", 500, tools.ItemCodeWriteFailed},
		{"get domain error", &mcpserver.DomainError{Msg: "domain", Suggestion: "fix it"}, "GET", itemGetURL("/repo/a", itemTestID), "", 400, codeBadRequest},
		{"get domain error with no suggestion", &mcpserver.DomainError{Msg: "domain"}, "GET", itemGetURL("/repo/a", itemTestID), "", 400, codeBadRequest},
		{"save 400", itemErr(tools.ItemCodeInvalid, 400), "POST", "/api/item-save", saveBody, 400, tools.ItemCodeInvalid},
		{"save 404", itemErr(tools.ItemCodeGone, 404), "POST", "/api/item-save", saveBody, 404, tools.ItemCodeGone},
		{"save 409", itemErr(tools.ItemCodeChanged, 409), "POST", "/api/item-save", saveBody, 409, tools.ItemCodeChanged},
		{"save 500", itemErr(tools.ItemCodeWriteFailed, 500), "POST", "/api/item-save", saveBody, 500, tools.ItemCodeWriteFailed},
		{"save plain error", errors.New("disk on fire"), "POST", "/api/item-save", saveBody, 500, tools.ItemCodeWriteFailed},
		{"save domain error", &mcpserver.DomainError{Msg: "domain", Suggestion: "fix it"}, "POST", "/api/item-save", saveBody, 400, codeBadRequest},
		{"delete domain error", &mcpserver.DomainError{Msg: "domain"}, "POST", "/api/item-delete", deleteBody, 400, codeBadRequest},
		{"delete 400", itemErr(tools.ItemCodeInvalid, 400), "POST", "/api/item-delete", deleteBody, 400, tools.ItemCodeInvalid},
		{"delete 500", itemErr(tools.ItemCodeWriteFailed, 500), "POST", "/api/item-delete", deleteBody, 500, tools.ItemCodeWriteFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logged := captureStderr(t)
			h := newItemHandler(t, &fakeItems{err: tc.err})
			var rec *httptest.ResponseRecorder
			if tc.method == "GET" {
				rec = do(h, "GET", tc.path, testHost, nil)
			} else {
				rec = postJSON(h, tc.path, tc.body, mutationHeader())
			}
			got := wantAPIError(t, rec, tc.status, tc.code)
			var ie *tools.ItemError
			if errors.As(tc.err, &ie) && (got.Error.Message != ie.Message || got.Error.Suggestion != ie.Suggestion) {
				t.Errorf("error = %+v; want the message and suggestion of the ItemError", got.Error)
			}
			var de *mcpserver.DomainError
			if errors.As(tc.err, &de) {
				suggestion := de.Suggestion
				if suggestion == "" {
					suggestion = suggestBadRequest
				}
				if got.Error.Message != de.Msg || got.Error.Suggestion != suggestion {
					t.Errorf("error = %+v; want the message %q and the suggestion %q", got.Error, de.Msg, suggestion)
				}
			}
			if tc.status == 500 && !strings.Contains(logged.String(), "sdlc dashboard: ") {
				t.Errorf("server log = %q; want the 500 error written to it", logged.String())
			}
			if tc.status != 500 && logged.Len() != 0 {
				t.Errorf("server log = %q; want no log line for a %d", logged.String(), tc.status)
			}
		})
	}
}

// TestHandler_ItemRoutesGuard pins that the two write routes refuse a request
// with no token or a foreign origin, as the other write routes do, and call
// nothing. The read route needs no token.
func TestHandler_ItemRoutesGuard(t *testing.T) {
	bodies := map[string]string{
		"/api/item-save":   `{"repo":"/repo/a","id":"` + itemTestID + `","version":"v","body":"x"}`,
		"/api/item-delete": `{"repo":"/repo/a","ids":["` + itemTestID + `"]}`,
	}
	for path, body := range bodies {
		t.Run(path, func(t *testing.T) {
			f := &fakeItems{}
			h := newItemHandler(t, f)

			noToken := mutationHeader()
			delete(noToken, tokenHeader)
			wantAPIError(t, postJSON(h, path, body, noToken), 403, "FORBIDDEN_TOKEN")

			wrongToken := mutationHeader()
			wrongToken[tokenHeader] = strings.Repeat("0", len(testToken))
			wantAPIError(t, postJSON(h, path, body, wrongToken), 403, "FORBIDDEN_TOKEN")

			foreign := mutationHeader()
			foreign["Origin"] = "http://evil.example"
			wantAPIError(t, postJSON(h, path, body, foreign), 403, "FORBIDDEN_ORIGIN")

			noOrigin := mutationHeader()
			delete(noOrigin, "Origin")
			wantAPIError(t, postJSON(h, path, body, noOrigin), 403, "FORBIDDEN_ORIGIN")

			wrongType := mutationHeader()
			wrongType["Content-Type"] = "text/plain"
			wantAPIError(t, postJSON(h, path, body, wrongType), 415, "BAD_CONTENT_TYPE")

			if f.calls() != 0 {
				t.Errorf("a refused request called an item function %d times; want 0", f.calls())
			}
		})
	}

	f := &fakeItems{}
	if rec := do(newItemHandler(t, f), "GET", itemGetURL("/repo/a", itemTestID), testHost, nil); rec.Code != 200 || len(f.getRoots) != 1 {
		t.Errorf("GET /api/item with no token = %d, calls %d; want 200 and 1 call", rec.Code, len(f.getRoots))
	}
}

// TestHandler_ItemRoutesRepoErrors pins that the item routes give the same
// errors as the other routes for a missing repo, a repo that is too long, and a
// repo that the dashboard does not show.
func TestHandler_ItemRoutesRepoErrors(t *testing.T) {
	long := strings.Repeat("a", maxDetailRepo+1)
	cases := []struct {
		name, method, path, body string
		status                   int
		code                     string
	}{
		{"get: repo absent", "GET", "/api/item?id=" + itemTestID, "", 400, codeBadRequest},
		{"get: id absent", "GET", "/api/item?repo=%2Frepo%2Fa", "", 400, codeBadRequest},
		{"get: repo too long", "GET", itemGetURL(long, itemTestID), "", 400, codeBadRequest},
		{"get: repo not shown", "GET", itemGetURL("/repo/other", itemTestID), "", 404, codeRepoNotFound},
		{"save: repo absent", "POST", "/api/item-save", `{"id":"x","version":"v","body":"b"}`, 400, codeBadRequest},
		{"save: repo too long", "POST", "/api/item-save", `{"repo":"` + long + `","id":"x","version":"v","body":"b"}`, 400, codeBadRequest},
		{"save: repo not shown", "POST", "/api/item-save", `{"repo":"/repo/other","id":"x","version":"v","body":"b"}`, 404, codeRepoNotFound},
		{"save: body not JSON", "POST", "/api/item-save", `{"repo"`, 400, codeBadRequest},
		{"delete: repo absent", "POST", "/api/item-delete", `{"ids":["x"]}`, 400, codeBadRequest},
		{"delete: repo too long", "POST", "/api/item-delete", `{"repo":"` + long + `","ids":["x"]}`, 400, codeBadRequest},
		{"delete: repo not shown", "POST", "/api/item-delete", `{"repo":"/repo/other","ids":["x"]}`, 404, codeRepoNotFound},
		{"delete: body not JSON", "POST", "/api/item-delete", `[`, 400, codeBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeItems{}
			h := newItemHandler(t, f)
			var rec *httptest.ResponseRecorder
			if tc.method == "GET" {
				rec = do(h, "GET", tc.path, testHost, nil)
			} else {
				rec = postJSON(h, tc.path, tc.body, mutationHeader())
			}
			got := wantAPIError(t, rec, tc.status, tc.code)
			if tc.code == codeRepoNotFound && got.Error.Message != repoNotFoundMessage("/repo/other") {
				t.Errorf("message = %q; want %q", got.Error.Message, repoNotFoundMessage("/repo/other"))
			}
			if f.calls() != 0 {
				t.Errorf("an item function ran %d times; want 0", f.calls())
			}
		})
	}
}

// TestHandler_ItemRoutesStrictBody pins that an unknown JSON field and text
// after the JSON value give 400, and call nothing.
func TestHandler_ItemRoutesStrictBody(t *testing.T) {
	cases := []struct{ name, path, body string }{
		{"save: unknown field", "/api/item-save", `{"repo":"/repo/a","id":"x","version":"v","body":"b","extra":1}`},
		{"save: text after the value", "/api/item-save", `{"repo":"/repo/a","id":"x","version":"v","body":"b"} {}`},
		{"save: body is a number", "/api/item-save", `{"repo":"/repo/a","id":"x","version":"v","body":5}`},
		{"delete: unknown field", "/api/item-delete", `{"repo":"/repo/a","ids":["x"],"kind":"deferred"}`},
		{"delete: text after the value", "/api/item-delete", `{"repo":"/repo/a","ids":["x"]} x`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeItems{}
			wantAPIError(t, postJSON(newItemHandler(t, f), tc.path, tc.body, mutationHeader()), 400, codeBadRequest)
			if f.calls() != 0 {
				t.Errorf("an item function ran %d times; want 0", f.calls())
			}
		})
	}
}

// TestHandler_ItemRoutesBodyLimits pins the body limit of each write route: a
// body at the limit reaches the function, and a body over it is a 413.
func TestHandler_ItemRoutesBodyLimits(t *testing.T) {
	// pad returns a body of exactly size bytes: head, a filler text, tail.
	pad := func(head, tail string, size int) string {
		return head + strings.Repeat("x", size-len(head)-len(tail)) + tail
	}
	t.Run("save at the limit", func(t *testing.T) {
		f := &fakeItems{}
		body := pad(`{"repo":"/repo/a","id":"x","version":"v","body":"`, `"}`, maxItemSaveBody)
		if rec := postJSON(newItemHandler(t, f), "/api/item-save", body, mutationHeader()); rec.Code != 200 || len(f.saveRoots) != 1 {
			t.Errorf("status = %d, calls = %d (body %.200q); want 200 and 1 call", rec.Code, len(f.saveRoots), rec.Body.String())
		}
	})
	t.Run("save over the limit", func(t *testing.T) {
		f := &fakeItems{}
		body := pad(`{"repo":"/repo/a","id":"x","version":"v","body":"`, `"}`, maxItemSaveBody+1)
		wantBodyTooLarge(t, postJSON(newItemHandler(t, f), "/api/item-save", body, mutationHeader()), maxItemSaveBody)
		if f.calls() != 0 {
			t.Errorf("calls = %d; want 0", f.calls())
		}
	})
	t.Run("delete at the limit", func(t *testing.T) {
		f := &fakeItems{}
		body := pad(`{"repo":"/repo/a","ids":["`, `"]}`, maxItemDeleteBody)
		if rec := postJSON(newItemHandler(t, f), "/api/item-delete", body, mutationHeader()); rec.Code != 200 || len(f.deleteRoots) != 1 {
			t.Errorf("status = %d, calls = %d (body %.200q); want 200 and 1 call", rec.Code, len(f.deleteRoots), rec.Body.String())
		}
	})
	t.Run("delete over the limit", func(t *testing.T) {
		f := &fakeItems{}
		body := pad(`{"repo":"/repo/a","ids":["`, `"]}`, maxItemDeleteBody+1)
		wantBodyTooLarge(t, postJSON(newItemHandler(t, f), "/api/item-delete", body, mutationHeader()), maxItemDeleteBody)
		if f.calls() != 0 {
			t.Errorf("calls = %d; want 0", f.calls())
		}
	})
}

// e2eItemHandler builds a handler with the real item functions of
// internal/tools and one registered repo, root.
func e2eItemHandler(t *testing.T, root string) *handler {
	t.Helper()
	o := testOptions(t, &fakeCollector{})
	o.Roots = func(time.Time) ([]dashboard.Root, error) {
		return []dashboard.Root{{Root: root, LastSeen: e2eFixedNow}}, nil
	}
	o.ItemGet, o.ItemSave, o.ItemDelete = tools.DashboardItemGet, tools.DashboardItemSave, tools.DashboardItemDelete
	return newHandler(context.Background(), o, testToken, 4242, e2eFixedNow, func() {})
}

// e2eItemSeed writes a deferred item file to root and returns its path.
func e2eItemSeed(t *testing.T, root, id, body string) string {
	t.Helper()
	path := filepath.Join(items.Dir(root), id+".md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	text := "---\nkind: deferred\nkey: k-" + id[len(id)-6:] + "\ncreated: \"2026-12-13T10:15:00Z\"\npriority: medium\nsource: received-review\n---\n" + body + "\n"
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func e2eItemBytes(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// e2eItemGet reads GET /api/item of root.
func e2eItemGet(t *testing.T, h *handler, root, id string) tools.DashboardItemOut {
	t.Helper()
	rec := do(h, "GET", itemGetURL(root, id), testHost, nil)
	if rec.Code != 200 {
		t.Fatalf("GET item = %d (body %q)", rec.Code, rec.Body.String())
	}
	var out tools.DashboardItemOut
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("item body %q: %v", rec.Body.String(), err)
	}
	return out
}

// e2eSaveBody returns the JSON body of a save. A nil body leaves the field out.
func e2eSaveBody(t *testing.T, root, id, version string, body *string) string {
	t.Helper()
	m := map[string]any{"repo": root, "id": id, "version": version}
	if body != nil {
		m["body"] = *body
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// e2eItemIDs returns n valid item ids, the first n of a counter.
func e2eItemIDs(n int) []string {
	ids := make([]string, n)
	for i := range ids {
		ids[i] = fmt.Sprintf("20261213T120000Z-%06x", i+1)
	}
	return ids
}

func e2eDeleteBody(t *testing.T, root string, ids []string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"repo": root, "ids": ids})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestE2E_ItemRoutes runs the item routes with the real functions of
// internal/tools on real item files.
func TestE2E_ItemRoutes(t *testing.T) {
	t.Run("get and save", func(t *testing.T) {
		root := t.TempDir()
		path := e2eItemSeed(t, root, itemTestID, "The retry does not stop.")
		h := e2eItemHandler(t, root)

		got := e2eItemGet(t, h, root, itemTestID)
		if got.ID != itemTestID || got.Body != "The retry does not stop." || got.Version == "" || got.Fields.Kind != "deferred" || got.Fields.Priority != "medium" {
			t.Fatalf("item = %+v; want the seeded item", got)
		}

		newBody := "New text"
		rec := postJSON(h, "/api/item-save", e2eSaveBody(t, root, itemTestID, got.Version, &newBody), mutationHeader())
		if rec.Code != 200 {
			t.Fatalf("save = %d (body %q); want 200", rec.Code, rec.Body.String())
		}
		var saved tools.DashboardItemSaveOut
		if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil {
			t.Fatal(err)
		}
		if !saved.Saved || saved.Body != newBody || saved.Version == "" || saved.Version == got.Version {
			t.Errorf("save out = %+v; want saved, the new text and a new version", saved)
		}
		if after := e2eItemGet(t, h, root, itemTestID); after.Body != newBody || after.Version != saved.Version {
			t.Errorf("item after save = %+v; want the new text and version %q", after, saved.Version)
		}
		if !strings.Contains(e2eItemBytes(t, path), "\nNew text\n") {
			t.Errorf("file = %q; want the new text", e2eItemBytes(t, path))
		}

		// The old version is stale now: 409, and the file keeps its bytes.
		before := e2eItemBytes(t, path)
		other := "Other text"
		wantAPIError(t, postJSON(h, "/api/item-save", e2eSaveBody(t, root, itemTestID, got.Version, &other), mutationHeader()), 409, tools.ItemCodeChanged)
		if e2eItemBytes(t, path) != before {
			t.Error("a refused save changed the file")
		}
	})

	t.Run("get answers", func(t *testing.T) {
		root := t.TempDir()
		e2eItemSeed(t, root, itemTestID, "text")
		h := e2eItemHandler(t, root)
		wantAPIError(t, do(h, "GET", itemGetURL(root, itemTestID2), testHost, nil), 404, tools.ItemCodeGone)
		wantAPIError(t, do(h, "GET", itemGetURL(root, "not-an-id"), testHost, nil), 400, tools.ItemCodeInvalid)
	})

	t.Run("save with no body keeps the file", func(t *testing.T) {
		root := t.TempDir()
		path := e2eItemSeed(t, root, itemTestID, "text")
		h := e2eItemHandler(t, root)
		version := e2eItemGet(t, h, root, itemTestID).Version
		before := e2eItemBytes(t, path)

		wantAPIError(t, postJSON(h, "/api/item-save", e2eSaveBody(t, root, itemTestID, version, nil), mutationHeader()), 400, tools.ItemCodeInvalid)
		empty := ""
		wantAPIError(t, postJSON(h, "/api/item-save", e2eSaveBody(t, root, itemTestID, version, &empty), mutationHeader()), 400, tools.ItemCodeInvalid)
		wantAPIError(t, postJSON(h, "/api/item-save",
			`{"repo":`+strconvQuote(root)+`,"id":"`+itemTestID+`","version":"`+version+`","body":"x","extra":true}`, mutationHeader()), 400, codeBadRequest)
		if e2eItemBytes(t, path) != before {
			t.Error("a refused save changed the file")
		}
	})

	t.Run("save of 32 KiB passes and 32 KiB plus one is refused", func(t *testing.T) {
		root := t.TempDir()
		path := e2eItemSeed(t, root, itemTestID, "text")
		h := e2eItemHandler(t, root)
		version := e2eItemGet(t, h, root, itemTestID).Version

		over := strings.Repeat("x", items.BodyMaxBytes+1)
		before := e2eItemBytes(t, path)
		wantAPIError(t, postJSON(h, "/api/item-save", e2eSaveBody(t, root, itemTestID, version, &over), mutationHeader()), 400, tools.ItemCodeInvalid)
		if e2eItemBytes(t, path) != before {
			t.Error("a refused save changed the file")
		}

		exact := strings.Repeat("x", items.BodyMaxBytes)
		rec := postJSON(h, "/api/item-save", e2eSaveBody(t, root, itemTestID, version, &exact), mutationHeader())
		if rec.Code != 200 {
			t.Fatalf("save of %d bytes = %d (body %.200q); want 200", len(exact), rec.Code, rec.Body.String())
		}
		if got := e2eItemGet(t, h, root, itemTestID); got.Body != exact {
			t.Errorf("stored body has %d bytes; want %d", len(got.Body), len(exact))
		}
	})

	t.Run("save over 256 KiB is a 413", func(t *testing.T) {
		root := t.TempDir()
		path := e2eItemSeed(t, root, itemTestID, "text")
		h := e2eItemHandler(t, root)
		version := e2eItemGet(t, h, root, itemTestID).Version
		before := e2eItemBytes(t, path)

		huge := strings.Repeat("x", maxItemSaveBody)
		wantBodyTooLarge(t, postJSON(h, "/api/item-save", e2eSaveBody(t, root, itemTestID, version, &huge), mutationHeader()), maxItemSaveBody)
		if e2eItemBytes(t, path) != before {
			t.Error("a refused save changed the file")
		}
	})

	t.Run("delete of 500 ids passes", func(t *testing.T) {
		root := t.TempDir()
		paths := []string{e2eItemSeed(t, root, itemTestID, "one"), e2eItemSeed(t, root, itemTestID2, "two")}
		ids := append(e2eItemIDs(items.MaxIDs-2), itemTestID, itemTestID2)
		h := e2eItemHandler(t, root)

		rec := postJSON(h, "/api/item-delete", e2eDeleteBody(t, root, ids), mutationHeader())
		if rec.Code != 200 {
			t.Fatalf("delete of %d ids = %d (body %.200q); want 200", len(ids), rec.Code, rec.Body.String())
		}
		var out tools.DashboardItemDeleteOut
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.Deleted != 2 || out.AlreadyGone != items.MaxIDs-2 || len(out.Failed) != 0 {
			t.Errorf("out = %+v; want 2 deleted, %d already gone, none failed", out, items.MaxIDs-2)
		}
		for _, p := range paths {
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Errorf("%s still exists after the delete (err %v)", p, err)
			}
		}
	})

	t.Run("delete of 501 ids is a 400 and deletes nothing", func(t *testing.T) {
		root := t.TempDir()
		paths := []string{e2eItemSeed(t, root, itemTestID, "one"), e2eItemSeed(t, root, itemTestID2, "two")}
		ids := append(e2eItemIDs(items.MaxIDs-1), itemTestID, itemTestID2)
		if len(ids) != items.MaxIDs+1 {
			t.Fatalf("test sets %d ids; want %d", len(ids), items.MaxIDs+1)
		}
		h := e2eItemHandler(t, root)

		wantAPIError(t, postJSON(h, "/api/item-delete", e2eDeleteBody(t, root, ids), mutationHeader()), 400, tools.ItemCodeInvalid)
		for _, p := range paths {
			if _, err := os.Stat(p); err != nil {
				t.Errorf("%s is gone after a refused delete: %v", p, err)
			}
		}
	})

	t.Run("delete with a bad id or an empty list deletes nothing", func(t *testing.T) {
		root := t.TempDir()
		path := e2eItemSeed(t, root, itemTestID, "one")
		h := e2eItemHandler(t, root)

		wantAPIError(t, postJSON(h, "/api/item-delete", e2eDeleteBody(t, root, []string{itemTestID, "bad"}), mutationHeader()), 400, tools.ItemCodeInvalid)
		wantAPIError(t, postJSON(h, "/api/item-delete", e2eDeleteBody(t, root, []string{}), mutationHeader()), 400, tools.ItemCodeInvalid)
		wantAPIError(t, postJSON(h, "/api/item-delete", `{"repo":`+strconvQuote(root)+`}`, mutationHeader()), 400, tools.ItemCodeInvalid)
		if _, err := os.Stat(path); err != nil {
			t.Errorf("the item is gone after refused deletes: %v", err)
		}
	})

	t.Run("unknown repo", func(t *testing.T) {
		root := t.TempDir()
		e2eItemSeed(t, root, itemTestID, "one")
		h := e2eItemHandler(t, root)
		other := t.TempDir()

		got := wantAPIError(t, do(h, "GET", itemGetURL(other, itemTestID), testHost, nil), 404, codeRepoNotFound)
		if got.Error.Message != repoNotFoundMessage(other) {
			t.Errorf("message = %q; want %q", got.Error.Message, repoNotFoundMessage(other))
		}
		wantAPIError(t, postJSON(h, "/api/item-delete", e2eDeleteBody(t, other, []string{itemTestID}), mutationHeader()), 404, codeRepoNotFound)
	})
}

// strconvQuote returns s as a JSON string.
func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
