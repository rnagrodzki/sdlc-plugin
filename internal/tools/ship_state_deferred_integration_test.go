//go:build integration

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rnagrodzki/sdlc-plugin/internal/history"
	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
	"github.com/rnagrodzki/sdlc-plugin/internal/state"
)

// callRegisteredShipStateText calls the registered ship_state tool over an
// in-memory MCP session and returns the result with the whole text of its
// first content block, which is the Markdown a caller reads.
func callRegisteredShipStateText(t *testing.T, args map[string]any) (*mcp.CallToolResult, string) {
	t.Helper()
	s := mcpserver.New("test", "0.0.0-test")
	RegisterShipStateTools(s)

	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	if _, err := s.MCPServer().Connect(ctx, serverTransport, nil); err != nil {
		t.Fatalf("server Connect: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0.0.0"}, nil)
	c, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client Connect: %v", err)
	}
	t.Cleanup(func() { c.Close() })

	res, err := c.CallTool(ctx, &mcp.CallToolParams{Name: "ship_state", Arguments: args})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if len(res.Content) == 0 {
		t.Fatal("CallTool: no content")
	}
	text, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content[0] is %T, want *mcp.TextContent", res.Content[0])
	}
	return res, text.Text
}

// shipStateIntegrationRepo makes a git repository with one commit on branch
// under t.TempDir, makes it the working directory, and returns its path. The
// registered ship_state handler resolves its project root from that directory.
func shipStateIntegrationRepo(t *testing.T, branch string) string {
	t.Helper()
	dir := t.TempDir()
	initGitFixture(t, dir)
	gitCommit(t, dir, "initial")
	checkoutBranch(t, dir, branch)
	t.Chdir(dir)
	return dir
}

// readDeferredFile reads .sdlc-v2/history/deferred.json under root straight
// from disk, so a test sees the persisted rows and not a store's view of them.
// Only execute_state issue-draft still writes that file.
func readDeferredFile(t *testing.T, root string) []history.DeferredIssue {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, ".sdlc-v2", "history", "deferred.json"))
	if err != nil {
		t.Fatalf("read deferred.json: %v", err)
	}
	var rows []history.DeferredIssue
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatalf("decode deferred.json %q: %v", raw, err)
	}
	return rows
}

// shipStateCall calls the registered ship_state tool and returns its text. A
// tool error ends the test.
func shipStateCall(t *testing.T, action string, detail map[string]any) string {
	t.Helper()
	args := map[string]any{"action": action}
	if detail != nil {
		args["detail"] = detail
	}
	res, text := callRegisteredShipStateText(t, args)
	if res.IsError {
		t.Fatalf("%s %v returned a tool error:\n%s", action, detail, text)
	}
	return text
}

// wantTexts fails the test for each part that text does not contain.
func wantTexts(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("output missing %q:\n%s", want, text)
		}
	}
}

// TestIntegration_ShipStateDefer_NeedsDirectionRepeats calls the registered
// ship_state defer action three times on one file with the needs-direction
// reason. The first call writes an item file, the second writes a repeat file
// with its line, and the third finds its text already there and writes nothing.
func TestIntegration_ShipStateDefer_NeedsDirectionRepeats(t *testing.T) {
	dir := shipStateIntegrationRepo(t, "feat/defer-int")
	shipStateCall(t, "init", nil)
	call := func(title string) string {
		t.Helper()
		return shipStateCall(t, "defer", map[string]any{
			"severity": "medium", "file": "internal/a.go", "title": title, "reason": history.ReasonNeedsDirection,
		})
	}

	first := call("choose A or B")
	rows := storedDeferred(t, dir)
	if len(rows) != 1 {
		t.Fatalf("rows after the first defer = %+v, want 1", rows)
	}
	id := rows[0].ID
	wantTexts(t, first, "Deferred finding recorded: choose A or B (id "+id+"). Written to .sdlc-v2/items/"+id+".md.", "Item file written. Continue the step.")

	second := call("also choose C or D")
	rows = storedDeferred(t, dir)
	if len(rows) != 1 || rows[0].ID != id || rows[0].Repeats != 1 || rows[0].Description != "choose A or B\n\nalso choose C or D" {
		t.Fatalf("rows after the second defer = %+v, want %s with both texts and 1 repeat", rows, id)
	}
	if rows[0].File != "internal/a.go" || rows[0].Reason != history.ReasonNeedsDirection {
		t.Errorf("row = %+v, want a needs-direction row for internal/a.go", rows[0])
	}
	wantTexts(t, second, "Added to deferred item "+id+" as a repeat.", "Item file written. Continue the step.")

	before := itemFileContents(t, dir)
	third := call("also choose C or D")
	if after := itemFileContents(t, dir); len(after) != 2 || !reflect.DeepEqual(after, before) {
		t.Errorf("item files after the repeated text = %v, want them unchanged: %v", after, before)
	}
	wantTexts(t, third, "Deferred item "+id+" already holds this text. No item file written.", "No new text, no file. Continue.")
}

// TestIntegration_ShipStateDeferredActions_NeverUseDeferredJSON calls each of
// the six deferred actions through the registered tool while deferred.json does
// not parse. No action reads the file, so each call succeeds, and no action
// writes it.
func TestIntegration_ShipStateDeferredActions_NeverUseDeferredJSON(t *testing.T) {
	const branch = "feat/no-json-int"
	dir := shipStateIntegrationRepo(t, branch)
	historyPath := historyDir(dir)
	writeFile(t, filepath.Join(historyPath, "deferred.json"), "{garbage")
	shipStateCall(t, "init", nil)

	finding := map[string]any{"severity": "medium", "file": "internal/a.go", "title": "unchecked error"}
	shipStateCall(t, "defer", finding)
	deferID := storedDeferred(t, dir)[0].ID
	if got := shipStateDeferredEntries(t, dir, branch)[0]["deferredId"]; got != deferID {
		t.Errorf("deferredFindings[0].deferredId = %v, want %s", got, deferID)
	}

	out := shipStateCall(t, "deferred_add", map[string]any{"id": "harden-pending-plan", "description": "plan A is pending"})
	wantTexts(t, out, "Item file written. The next commit_apply commits it.", "changed: true")
	out = shipStateCall(t, "deferred_list", nil)
	wantTexts(t, out, deferID, "harden-pending-plan", "openCount: 2")
	out = shipStateCall(t, "deferred_propose_followups", nil)
	wantTexts(t, out, deferID, "openCount: 2")

	out = shipStateCall(t, "healing_record", map[string]any{
		"kind": "fixed", "origin": "local-review", "file": "internal/a.go", "title": "unchecked error",
		"severity": "medium", "deferredId": deferID,
	})
	wantTexts(t, out, "deferred item "+deferID+" resolved. Continue the fix pass.")
	out = shipStateCall(t, "deferred_resolve", map[string]any{"id": "harden-pending-plan"})
	wantTexts(t, out, "Item files deleted. The next commit_apply commits the delete.")
	out = shipStateCall(t, "deferred_list", nil)
	wantTexts(t, out, "openCount: 0", "(none)", "No open deferred items.")

	if files := itemFileNames(t, dir); len(files) != 0 {
		t.Errorf("item files = %v, want none", files)
	}
	if got := string(shipErrReadFile(t, filepath.Join(historyPath, "deferred.json"))); got != "{garbage" {
		t.Errorf("deferred.json = %q, want it unchanged", got)
	}
	entries, err := os.ReadDir(historyPath)
	if err != nil || len(entries) != 1 {
		t.Errorf("history directory = %v, %v, want deferred.json only", entries, err)
	}
}

// TestIntegration_ShipStateDeferredActions_LinkedWorktree calls each of the six
// deferred actions from a linked worktree. The item files are in that worktree,
// the ship state is in the main worktree, and the item of the main worktree is
// neither read nor changed.
func TestIntegration_ShipStateDeferredActions_LinkedWorktree(t *testing.T) {
	const branch = "feat/linked-int"
	mainDir := shipStateIntegrationRepo(t, "feat/main-int")
	shipStateCall(t, "deferred_add", map[string]any{"id": "shared-key", "description": "text of the main worktree"})
	mainFiles := itemFileContents(t, mainDir)
	if len(mainFiles) != 1 {
		t.Fatalf("item files of the main worktree = %v, want 1", mainFiles)
	}

	linked := filepath.Join(t.TempDir(), "linked")
	if out, err := exec.Command("git", "-C", mainDir, "worktree", "add", "-q", "-b", branch, linked).CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
	t.Chdir(linked)
	shipStateCall(t, "init", nil)
	if st, err := state.Find(mainDir, "ship", branch); err != nil || st == nil {
		t.Fatalf("ship state under the main worktree = %v, %v, want it there", st, err)
	}

	shipStateCall(t, "defer", map[string]any{"severity": "low", "file": "a.go", "title": "nit"})
	deferID := storedDeferred(t, linked)[0].ID
	shipStateCall(t, "deferred_add", map[string]any{"id": "shared-key", "description": "text of the linked worktree"})
	if files := itemFileNames(t, linked); len(files) != 2 {
		t.Fatalf("item files of the linked worktree = %v, want 2", files)
	}
	for _, action := range []string{"deferred_list", "deferred_propose_followups"} {
		out := shipStateCall(t, action, nil)
		wantTexts(t, out, "openCount: 2", "text of the linked worktree")
		if strings.Contains(out, "text of the main worktree") {
			t.Errorf("%s lists the item of the main worktree:\n%s", action, out)
		}
	}
	shipStateCall(t, "healing_record", map[string]any{
		"kind": "fixed", "origin": "local-review", "file": "a.go", "title": "nit", "severity": "low", "deferredId": deferID,
	})
	if rows := storedDeferred(t, linked); len(rows) != 1 || rows[0].Key != "shared-key" {
		t.Errorf("rows after the fix = %+v, want shared-key only", rows)
	}
	shipStateCall(t, "deferred_resolve", map[string]any{"id": "shared-key"})
	if files := itemFileNames(t, linked); len(files) != 0 {
		t.Errorf("item files of the linked worktree = %v, want none", files)
	}
	if after := itemFileContents(t, mainDir); !reflect.DeepEqual(after, mainFiles) {
		t.Errorf("item files of the main worktree = %v, want them unchanged: %v", after, mainFiles)
	}
}

// TestIntegration_ShipStateDeferred_UnusableStore calls the registered
// ship_state handler while the item directory cannot be read. defer still
// succeeds on the run state file and names the deferred_add call. deferred_add
// returns a tool error whose Do this text names the directory.
func TestIntegration_ShipStateDeferred_UnusableStore(t *testing.T) {
	dir := shipStateIntegrationRepo(t, "feat/unusable-int")
	shipStateCall(t, "init", nil)
	blockItemDir(t, dir)

	text := shipStateCall(t, "defer", map[string]any{"severity": "medium", "file": "internal/a.go", "title": "unchecked error"})
	wantTexts(t, text, "Item file not written: ", "The run state holds the item until the cleanup of the run.",
		"Call ship_state with action deferred_add, detail.id review-deferred-",
		"and detail.description unchecked error, then continue. Do not repeat the first call.")

	res, text := callRegisteredShipStateText(t, map[string]any{
		"action": "deferred_add",
		"detail": map[string]any{"id": "x", "description": "y"},
	})
	if !res.IsError {
		t.Fatalf("deferred_add must fail when the item directory cannot be read:\n%s", text)
	}
	wantTexts(t, text, "# ship_state — error (infra)", "## Do this\n"+itemsAccessRecovery)
}

// seedItem writes a deferred item file for row under root and returns the item
// id. The id is made from n, so items sort by n. The key is row.Key, or d<n>.
func seedItem(t *testing.T, root string, n int, row history.DeferredIssue) string {
	t.Helper()
	id := fmt.Sprintf("20260101T%02d%02d%02dZ-%06x", n/3600, n/60%60, n%60, n)
	key := row.Key
	if key == "" {
		key = fmt.Sprintf("d%d", n)
	}
	writeFile(t, filepath.Join(items.Dir(root), id+".md"), fmt.Sprintf(
		"---\nkind: deferred\nkey: %s\ncreated: \"2026-01-01T00:00:%02dZ\"\nsource: ship:review\npriority: %s\n---\n%s\n",
		key, n%60, row.Priority, strings.TrimSpace(row.Description)))
	return id
}

// seedItems writes n deferred items with the keys d1..dn and descriptions of
// about descLen characters under root. It returns the item ids in order.
func seedItems(t *testing.T, root string, n, descLen int) []string {
	t.Helper()
	ids := make([]string, 0, n)
	for i := 1; i <= n; i++ {
		prio := []string{history.PriorityHigh, history.PriorityMedium, history.PriorityLow}[i%3]
		ids = append(ids, seedItem(t, root, i, history.DeferredIssue{Priority: prio, Description: strings.Repeat("word ", descLen/5)}))
	}
	return ids
}

// TestIntegration_ShipStateDeferredProposeFollowups_Compact calls the
// registered tool with 130 open rows of 600-character descriptions. The
// output holds titles only and a next line, and the display text stays under
// 20,000 characters.
func TestIntegration_ShipStateDeferredProposeFollowups_Compact(t *testing.T) {
	dir := shipStateIntegrationRepo(t, "feat/compact-int")
	seedItems(t, dir, 130, 600)

	res, text := callRegisteredShipStateText(t, map[string]any{"action": "deferred_propose_followups"})
	if res.IsError {
		t.Fatalf("deferred_propose_followups returned a tool error:\n%s", text)
	}
	for _, want := range []string{
		"openCount: 130",
		`**Next:** To file items, call ship_state({action:"deferred_list", detail:{ids:["<id>", …]}}) for their full text.`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("output missing %q", want)
		}
	}
	if strings.Contains(text, "- description:") {
		t.Error("output holds a description field, want titles only")
	}

	out, err := shipState(dir, dir, ShipStateIn{Action: "deferred_propose_followups"}, fixedNow(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if n := len(out.(map[string]any)["display"].(string)); n >= 20000 {
		t.Errorf("display has %d characters, want under 20000", n)
	}
}

// TestShipState_DeferredProposeFollowups_Groups checks the group keys and the
// item type on the direct call: every priority key is present, an empty one
// is [] and never null, and an item holds a title and no description.
func TestShipState_DeferredProposeFollowups_Groups(t *testing.T) {
	root := t.TempDir()
	id := seedItem(t, root, 1, history.DeferredIssue{Priority: history.PriorityHigh, Description: strings.Repeat("x", 200)})
	// A repeat counts with its root item, and a bad file goes to warnings.
	if _, err := items.Create(root, items.Item{Kind: items.KindDeferred, Key: "d1", Body: "more"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	const bad = "20260102T000000Z-ffffff.md"
	writeFile(t, filepath.Join(items.Dir(root), bad), "no header\n")
	out, err := shipState(root, root, ShipStateIn{Action: "deferred_propose_followups"}, fixedNow(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	groups := m["groups"].(map[string][]DeferredFollowupItem)
	for _, k := range []string{"high", "medium", "low"} {
		if groups[k] == nil {
			t.Errorf("groups[%q] is nil, want a slice", k)
		}
	}
	if len(groups["high"]) != 1 || len(groups["medium"]) != 0 || len(groups["low"]) != 0 {
		t.Fatalf("groups = %+v, want 1 high item only", groups)
	}
	if got := groups["high"][0]; got.ID != id || got.Title != history.DeferredIssueTitle(history.DeferredIssue{ID: id, Description: strings.Repeat("x", 200)}) {
		t.Errorf("item = %+v", got)
	}
	if w := m["warnings"].([]string); m["openCount"] != 1 || len(w) != 1 || !strings.Contains(w[0], bad) {
		t.Errorf("openCount = %v, warnings = %q, want 1 and one warning that names %s", m["openCount"], w, bad)
	}
	raw, _ := json.Marshal(groups)
	if strings.Contains(string(raw), "null") {
		t.Errorf("groups JSON %s holds null", raw)
	}
	if m["next"] == "" || !strings.Contains(m["next"].(string), "deferred_list") {
		t.Errorf("next = %q, want the deferred_list call", m["next"])
	}

	// No open item: groups are still [], next says nothing to file.
	empty := t.TempDir()
	out, err = shipState(empty, empty, ShipStateIn{Action: "deferred_propose_followups"}, fixedNow(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	m = out.(map[string]any)
	if want := "No open deferred items. Nothing to file."; m["next"] != want {
		t.Errorf("next = %q, want %q", m["next"], want)
	}
	if raw, _ := json.Marshal(m["groups"]); strings.Contains(string(raw), "null") {
		t.Errorf("empty groups JSON %s holds null", raw)
	}
}

// TestShipState_DeferredList_IDs covers detail.ids: only the named items, in
// input order, in full. An item id and a key name the same item, and an item
// that is named twice gives one row. openCount counts every open item. No ids
// gives every item.
func TestShipState_DeferredList_IDs(t *testing.T) {
	root := t.TempDir()
	ids := seedItems(t, root, 5, 100)
	if _, err := items.Create(root, items.Item{Kind: items.KindDeferred, Key: "d4", Body: "more"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	call := func(d map[string]any) map[string]any {
		t.Helper()
		out, err := shipState(root, root, ShipStateIn{Action: "deferred_list", Detail: d}, fixedNow(time.Now()))
		if err != nil {
			t.Fatalf("deferred_list %v: %v", d, err)
		}
		return out.(map[string]any)
	}

	m := call(map[string]any{"ids": []any{"d4", ids[1], ids[3], "d4", "d2"}})
	got := m["issues"].([]history.DeferredIssue)
	if len(got) != 2 || got[0].ID != ids[3] || got[1].ID != ids[1] {
		t.Fatalf("issues = %+v, want d4 then d2 once", got)
	}
	if want := strings.TrimSpace(strings.Repeat("word ", 20)) + "\n\nmore"; got[0].Key != "d4" || got[0].Repeats != 1 || got[0].Description != want {
		t.Errorf("row = %+v, want d4 with the full text of the root and of its repeat", got[0])
	}
	if m["openCount"] != 5 {
		t.Errorf("openCount = %v, want 5 (every open item)", m["openCount"])
	}
	if want := "Draft one issue per item. Use the item description as the body."; m["next"] != want {
		t.Errorf("next = %q, want %q", m["next"], want)
	}

	all := call(nil)
	if n := len(all["issues"].([]history.DeferredIssue)); n != 5 {
		t.Errorf("without ids: %d issues, want 5", n)
	}
	if want := "Each item is in full. To file items, draft one issue per chosen item."; all["next"] != want {
		t.Errorf("without ids: next = %q, want %q", all["next"], want)
	}
	if w, ok := all["warnings"].([]string); !ok || w == nil || len(w) != 0 {
		t.Errorf("warnings = %#v, want an empty list", all["warnings"])
	}
}

// TestShipState_DeferredList_IDLimit builds 50 and 51 ids from
// deferredListMaxIDs. 50 passes the limit check, 51 fails it.
func TestShipState_DeferredList_IDLimit(t *testing.T) {
	root := t.TempDir()
	seedItems(t, root, deferredListMaxIDs+1, 10)
	ids := func(n int) []any {
		out := make([]any, 0, n)
		for i := 1; i <= n; i++ {
			out = append(out, fmt.Sprintf("d%d", i))
		}
		return out
	}
	out, err := shipState(root, root, ShipStateIn{Action: "deferred_list", Detail: map[string]any{"ids": ids(deferredListMaxIDs)}}, fixedNow(time.Now()))
	if err != nil {
		t.Fatalf("%d ids: %v", deferredListMaxIDs, err)
	}
	if n := len(out.(map[string]any)["issues"].([]history.DeferredIssue)); n != deferredListMaxIDs {
		t.Errorf("%d ids returned %d issues", deferredListMaxIDs, n)
	}
	_, err = shipState(root, root, ShipStateIn{Action: "deferred_list", Detail: map[string]any{"ids": ids(deferredListMaxIDs + 1)}}, fixedNow(time.Now()))
	assertDeferredListError(t, err, "deferred_list: detail.ids has 51 ids, the limit is 50", "Split the ids into calls of 50 or fewer. Nothing was read.")
}

// TestShipState_DeferredList_IDErrors pins each detail.ids input error. The
// store is unreadable (a file sits where the item directory belongs), so a call
// that read the directory would fail with another error.
func TestShipState_DeferredList_IDErrors(t *testing.T) {
	root := t.TempDir()
	blockItemDir(t, root)
	shape := "Pass detail.ids as [\"<id>\", …] with each id a non-empty string, or omit it to list every item. Nothing was read."
	for _, tc := range []struct {
		name      string
		ids       any
		msg, sugg string
	}{
		{"string", "d1", "deferred_list: detail.ids must be an array of strings, got string", shape},
		{"object", map[string]any{"a": "d1"}, "deferred_list: detail.ids must be an array of strings, got map[string]interface {}", shape},
		{"null", nil, "deferred_list: detail.ids must be an array of strings, got null", shape},
		{"number in array", []any{"d1", float64(2)}, "deferred_list: detail.ids[1] must be a non-empty string, got float64", shape},
		{"null in array", []any{nil}, "deferred_list: detail.ids[0] must be a non-empty string, got null", shape},
		{"empty string in array", []any{"d1", ""}, "deferred_list: detail.ids[1] must be a non-empty string, got a blank string", shape},
		{"blank string in array", []any{"  \t"}, "deferred_list: detail.ids[0] must be a non-empty string, got a blank string", shape},
		{"blank in a []string", []string{"d1", "d2", " "}, "deferred_list: detail.ids[2] must be a non-empty string, got a blank string", shape},
		{"empty", []any{}, "deferred_list: detail.ids is empty", "Pass at least one id, or omit detail.ids to list every item. Nothing was read."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := shipState(root, root, ShipStateIn{Action: "deferred_list", Detail: map[string]any{"ids": tc.ids}}, fixedNow(time.Now()))
			assertDeferredListError(t, err, tc.msg, tc.sugg)
		})
	}
}

// deferredListUnknownSugg is the Suggestion of the unknown-id error.
const deferredListUnknownSugg = "Call deferred_list without detail.ids to see the open items."

// TestShipState_DeferredList_UnknownID returns the unknown-id error and no
// issues, even when other ids in the call exist. The error names every
// unknown id once, in input order. The id of a closed item is unknown.
func TestShipState_DeferredList_UnknownID(t *testing.T) {
	root := t.TempDir()
	ids := seedItems(t, root, 3, 10)
	if _, err := deferredResolve(root, ids[2]); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		ids []any
		msg string
	}{
		{[]any{"d1", "nope"}, `deferred_list: 1 unknown id(s), no open item in .sdlc-v2/items has them: "nope"`},
		{[]any{"x2", "d2", "x1", "x2"}, `deferred_list: 2 unknown id(s), no open item in .sdlc-v2/items has them: "x2", "x1"`},
		{[]any{ids[2]}, `deferred_list: 1 unknown id(s), no open item in .sdlc-v2/items has them: "` + ids[2] + `"`},
	} {
		_, err := shipState(root, root, ShipStateIn{Action: "deferred_list", Detail: map[string]any{"ids": tc.ids}}, fixedNow(time.Now()))
		assertDeferredListError(t, err, tc.msg, deferredListUnknownSugg)
	}
}

// TestIntegration_ShipStateDeferredList_IDs pins deferred_list with
// detail.ids through the registered tool: the rendered next line of a good
// call, and the rendered error of a bad, empty, too long and unknown list.
func TestIntegration_ShipStateDeferredList_IDs(t *testing.T) {
	dir := shipStateIntegrationRepo(t, "feat/deferred-list-ids-int")
	seedItems(t, dir, deferredListMaxIDs+1, 10)

	res, text := callRegisteredShipStateText(t, map[string]any{"action": "deferred_list", "detail": map[string]any{"ids": []any{"d2"}}})
	if res.IsError {
		t.Fatalf("deferred_list returned a tool error:\n%s", text)
	}
	for _, want := range []string{
		"# ship_state — ok",
		"**Next:** Draft one issue per item. Use the item description as the body.",
		"openCount: 51",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("output missing %q:\n%s", want, text)
		}
	}

	many := make([]any, 0, deferredListMaxIDs+1)
	for i := 1; i <= deferredListMaxIDs+1; i++ {
		many = append(many, fmt.Sprintf("d%d", i))
	}
	shape := "Pass detail.ids as [\"<id>\", …] with each id a non-empty string, or omit it to list every item. Nothing was read."
	for _, tc := range []struct {
		name      string
		ids       any
		msg, sugg string
	}{
		{"bad element", []any{"d1", float64(7)}, "deferred_list: detail.ids[1] must be a non-empty string, got float64", shape},
		{"blank", []any{" "}, "deferred_list: detail.ids[0] must be a non-empty string, got a blank string", shape},
		{"empty", []any{}, "deferred_list: detail.ids is empty", "Pass at least one id, or omit detail.ids to list every item. Nothing was read."},
		{"over the cap", many, fmt.Sprintf("deferred_list: detail.ids has %d ids, the limit is %d", deferredListMaxIDs+1, deferredListMaxIDs), fmt.Sprintf("Split the ids into calls of %d or fewer. Nothing was read.", deferredListMaxIDs)},
		{"unknown", []any{"d1", "nope"}, `deferred_list: 1 unknown id(s), no open item in .sdlc-v2/items has them: "nope"`, deferredListUnknownSugg},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, text := callRegisteredShipStateText(t, map[string]any{"action": "deferred_list", "detail": map[string]any{"ids": tc.ids}})
			if !res.IsError {
				t.Fatalf("deferred_list returned ok, want an error:\n%s", text)
			}
			for _, want := range []string{
				"# ship_state — error (domain)",
				"## What happened\n" + tc.msg,
				"## Do this\n" + tc.sugg,
			} {
				if !strings.Contains(text, want) {
					t.Errorf("output missing %q:\n%s", want, text)
				}
			}
		})
	}
}

func assertDeferredListError(t *testing.T, err error, msg, sugg string) {
	t.Helper()
	var de *mcpserver.DomainError
	if !errors.As(err, &de) {
		t.Fatalf("err = %v (%T), want *mcpserver.DomainError", err, err)
	}
	if de.Msg != msg || de.Suggestion != sugg {
		t.Errorf("error = {%q, %q}, want {%q, %q}", de.Msg, de.Suggestion, msg, sugg)
	}
}

// TestIntegration_ShipStateDeferSetsFixRow calls the registered ship_state
// tool for init, for healing_record kind fix-progress with status queued, and
// then for defer on the same finding. The fix row on disk must move from
// queued to deferred and carry the deferredId of the run entry, which is the
// id of the item file. The output of the defer call must echo the
// row write with the prior status.
func TestIntegration_ShipStateDeferSetsFixRow(t *testing.T) {
	const branch = "feat/defer-row-int"
	dir := shipStateIntegrationRepo(t, branch)
	if res, text := callRegisteredShipStateText(t, map[string]any{"action": "init"}); res.IsError {
		t.Fatalf("init: %s", text)
	}

	res, text := callRegisteredShipStateText(t, map[string]any{
		"action": "healing_record",
		"step":   "received-review",
		"detail": map[string]any{
			"kind": "fix-progress", "origin": "local-review", "severity": "low",
			"file": "a.go", "line": 12, "title": "t", "status": "queued",
		},
	})
	if res.IsError {
		t.Fatalf("healing_record returned a tool error:\n%s", text)
	}

	res, text = callRegisteredShipStateText(t, map[string]any{
		"action": "defer",
		"detail": map[string]any{"severity": "low", "file": "a.go", "line": 12, "title": "t"},
	})
	if res.IsError {
		t.Fatalf("defer returned a tool error:\n%s", text)
	}
	if want := "Fix-progress row set to deferred (was queued)."; !strings.Contains(text, want) {
		t.Errorf("defer output missing %q:\n%s", want, text)
	}

	st, err := state.Find(dir, "ship", branch)
	if err != nil || st == nil {
		t.Fatalf("state.Find = %v, %v — want the ship state", st, err)
	}
	findings, _ := st.Data["deferredFindings"].([]any)
	if len(findings) != 1 {
		t.Fatalf("deferredFindings = %v, want one entry", findings)
	}
	entry, _ := findings[0].(map[string]any)
	entryID, _ := entry["deferredId"].(string)
	if files := itemFileNames(t, dir); len(files) != 1 || files[0] != entryID+".md" {
		t.Fatalf("deferredFindings[0].deferredId = %q, item files = %v, want one file with that id", entryID, files)
	}

	healing, _ := st.Data["healing"].(map[string]any)
	fixRows, _ := healing["fixProgress"].([]any)
	if len(fixRows) != 1 {
		t.Fatalf("fixProgress = %v, want one row", fixRows)
	}
	row, _ := fixRows[0].(map[string]any)
	if row["status"] != "deferred" || row["deferredId"] != entryID {
		t.Errorf("fix row = %v, want status deferred and deferredId %s", row, entryID)
	}
}

// TestShipState_HistoryRecordStorageFailure pins the InfraError of
// history_record and the file path in it, for a history path that is a regular
// file. That setup needs no permission bits. The path comes from the FileWriter
// accessor, so it must equal where the writer puts the file.
func TestShipState_HistoryRecordStorageFailure(t *testing.T) {
	root := t.TempDir()
	historyPath := filepath.Join(root, paths.DataDir, "history")
	writeFile(t, historyPath, "not a directory")

	_, err := shipState(root, root, ShipStateIn{Action: "history_record", Detail: map[string]any{"skill": "ship", "outcome": "success"}}, shipErrNow)
	text, _ := requireShipErr(t, err, shipErrInfra)
	if want := filepath.Join(historyPath, "runs.jsonl"); !strings.Contains(text, want) {
		t.Errorf("error text = %q, want it to contain %q", text, want)
	}
}

// TestShipState_Defer_NoStateForBranch pins the one deliberate exception to
// the no-state-means-data-error rule above: defer writes the item file only
// (see TestShipState_Defer_StatelessFallback) and does not fail, so it must
// succeed here where every other action errors.
func TestShipState_Defer_NoStateForBranch(t *testing.T) {
	dir := t.TempDir()
	_, err := shipState(dir, dir, ShipStateIn{
		Action: "defer",
		Detail: shipErrWithBranch(map[string]any{"severity": "low", "file": "a.go", "title": "t"}),
	}, shipErrNow)
	if err != nil {
		t.Fatalf("defer with no ship state: want success with the item file only, got: %v", err)
	}
	if files := itemFileNames(t, dir); len(files) != 1 {
		t.Errorf("item files = %v, want 1", files)
	}
}
