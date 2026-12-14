//go:build integration

package tools

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/rnagrodzki/sdlc-plugin/internal/state"
)

// shipStateDeferredEntries reads data.deferredFindings of the ship state of
// branch under dir straight from disk.
func shipStateDeferredEntries(t *testing.T, dir, branch string) []map[string]any {
	t.Helper()
	st, err := state.Find(dir, "ship", branch)
	if err != nil || st == nil {
		t.Fatalf("state.Find = %v, %v — want the ship state", st, err)
	}
	raw, _ := st.Data["deferredFindings"].([]any)
	entries := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		m, ok := r.(map[string]any)
		if !ok {
			t.Fatalf("deferredFindings entry = %#v, want an object", r)
		}
		entries = append(entries, m)
	}
	return entries
}

// TestIntegration_ShipStateDeferThenFixedResolvesRow calls the registered
// ship_state tool for defer and then for healing_record kind fixed with the
// deferredId that defer stored on the run entry. The run entry must name the
// item file, the fixed call must delete that item with its repeat and set
// fixedInRun:true, and a repeat call must report the item as already resolved.
func TestIntegration_ShipStateDeferThenFixedResolvesRow(t *testing.T) {
	const branch = "feat/fixed-int"
	dir := shipStateIntegrationRepo(t, branch)
	if res, text := callRegisteredShipStateText(t, map[string]any{"action": "init"}); res.IsError {
		t.Fatalf("init: %s", text)
	}
	res, text := callRegisteredShipStateText(t, map[string]any{
		"action": "defer",
		"detail": map[string]any{"severity": "low", "file": "a.go", "line": 12, "title": "t"},
	})
	if res.IsError {
		t.Fatalf("defer returned a tool error:\n%s", text)
	}
	rows := storedDeferred(t, dir)
	if len(rows) != 1 {
		t.Fatalf("rows = %+v, want one open item", rows)
	}
	id := rows[0].ID
	for _, want := range []string{"(id " + id + ")", "Item file written. Continue the step."} {
		if !strings.Contains(text, want) {
			t.Errorf("defer output missing %q:\n%s", want, text)
		}
	}
	entries := shipStateDeferredEntries(t, dir, branch)
	if len(entries) != 1 || entries[0]["deferredId"] != id {
		t.Fatalf("deferredFindings = %v, want one entry with deferredId %q", entries, id)
	}

	// A repeat of the item: the fix closes the whole group.
	shipStateCall(t, "deferred_add", map[string]any{"id": rows[0].Key, "description": "more"})
	if files := itemFileNames(t, dir); len(files) != 2 {
		t.Fatalf("item files = %v, want the item and its repeat", files)
	}

	fixed := func() string {
		t.Helper()
		res, text := callRegisteredShipStateText(t, map[string]any{
			"action": "healing_record",
			"step":   "received-review",
			"detail": map[string]any{
				"kind": "fixed", "origin": "local-review", "file": "a.go", "line": 12,
				"title": "t", "severity": "low", "deferredId": id,
			},
		})
		if res.IsError {
			t.Fatalf("healing_record returned a tool error:\n%s", text)
		}
		return text
	}

	first := fixed()
	if want := "deferred item " + id + " resolved. Continue the fix pass."; !strings.Contains(first, want) {
		t.Errorf("first output missing %q:\n%s", want, first)
	}
	if files := itemFileNames(t, dir); len(files) != 0 {
		t.Errorf("item files after the fix = %v, want none", files)
	}
	if entries := shipStateDeferredEntries(t, dir, branch); entries[0]["fixedInRun"] != true {
		t.Errorf("deferredFindings[0] = %v, want fixedInRun true", entries[0])
	}

	second := fixed()
	if want := "deferred item " + id + " was already resolved. Continue the fix pass."; !strings.Contains(second, want) {
		t.Errorf("repeat output missing %q:\n%s", want, second)
	}
}

// TestIntegration_ShipStateFixedUnknownDeferredID calls the registered
// healing_record with a deferredId that the run entry does not carry. The call
// must return a tool error that names the id and the recovery, and must leave
// the ship state file and the item files as they were. A call without
// deferredId, the recovery in the suggestion, must then succeed.
func TestIntegration_ShipStateFixedUnknownDeferredID(t *testing.T) {
	const branch = "feat/fixed-int-ghost"
	dir := shipStateIntegrationRepo(t, branch)
	shipStateCall(t, "init", nil)
	shipStateCall(t, "defer", map[string]any{"severity": "low", "file": "a.go", "line": 12, "title": "t"})
	st, err := state.Find(dir, "ship", branch)
	if err != nil || st == nil {
		t.Fatalf("state.Find = %v, %v — want the ship state", st, err)
	}
	stateBefore := shipErrReadFile(t, st.Path)
	itemsBefore := itemFileContents(t, dir)

	detail := map[string]any{
		"kind": "fixed", "origin": "local-review", "file": "a.go", "line": 12,
		"title": "t", "severity": "low", "deferredId": "review-deferred-ghost-9",
	}
	res, text := callRegisteredShipStateText(t, map[string]any{"action": "healing_record", "detail": detail})
	if !res.IsError {
		t.Fatalf("healing_record with an unknown deferredId: want a tool error, got:\n%s", text)
	}
	wantTexts(t, text, `deferredId "review-deferred-ghost-9" is not in deferredFindings`,
		"Pass a deferredId from ship_state read deferredFindings",
		"omit detail.deferredId to record the fix without resolving a deferred item")
	if after := shipErrReadFile(t, st.Path); !bytes.Equal(after, stateBefore) {
		t.Error("ship state changed by a rejected call")
	}

	delete(detail, "deferredId")
	shipStateCall(t, "healing_record", detail)
	if after := itemFileContents(t, dir); len(after) != 1 || !reflect.DeepEqual(after, itemsBefore) {
		t.Errorf("item files = %v, want them unchanged: %v", after, itemsBefore)
	}
}

// TestIntegration_ShipStateFixedRejectsNonStringDeferredID calls the
// registered healing_record with a deferredId that is not a string. The tool
// must return an error with the pinned text and its recovery.
func TestIntegration_ShipStateFixedRejectsNonStringDeferredID(t *testing.T) {
	shipStateIntegrationRepo(t, "feat/fixed-int-type")
	if res, text := callRegisteredShipStateText(t, map[string]any{"action": "init"}); res.IsError {
		t.Fatalf("init: %s", text)
	}
	res, text := callRegisteredShipStateText(t, map[string]any{
		"action": "healing_record",
		"detail": map[string]any{
			"kind": "fixed", "origin": "local-review", "file": "a.go",
			"title": "t", "severity": "low", "deferredId": 5,
		},
	})
	if !res.IsError {
		t.Fatalf("healing_record with deferredId 5: want a tool error, got:\n%s", text)
	}
	for _, want := range []string{
		"healing_record: detail.deferredId must be a string",
		"pass the deferredId string from the finding's **Deferred-id:** line, or omit it",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("output missing %q:\n%s", want, text)
		}
	}
}
