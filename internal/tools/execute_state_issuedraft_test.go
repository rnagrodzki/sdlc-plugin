package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/history"
	"github.com/rnagrodzki/sdlc-plugin/internal/items"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// ---------------------------------------------------------------------------
// issue-draft action
// ---------------------------------------------------------------------------

func TestExecState_IssueDraft_EmptyTitle(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/drafts", map[string]any{
		"branch": "feat/drafts",
	})
	clock := fixedClock(testNow)

	_, err := executeState(root, root, ExecuteStateIn{
		Action:          "issue-draft",
		Branch:          "feat/drafts",
		IssueDraftTitle: "   ",
		IssueDraftBody:  "some body",
	}, clock)
	if err == nil {
		t.Fatal("expected error for empty title")
	}
	if _, ok := err.(*mcpserver.DomainError); !ok {
		t.Fatalf("expected DomainError, got %T: %v", err, err)
	}
}

func TestExecState_IssueDraft_EmptyBody(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/drafts", map[string]any{
		"branch": "feat/drafts",
	})
	clock := fixedClock(testNow)

	_, err := executeState(root, root, ExecuteStateIn{
		Action:          "issue-draft",
		Branch:          "feat/drafts",
		IssueDraftTitle: "a title",
		IssueDraftBody:  "",
	}, clock)
	if err == nil {
		t.Fatal("expected error for empty body")
	}
	if _, ok := err.(*mcpserver.DomainError); !ok {
		t.Fatalf("expected DomainError, got %T: %v", err, err)
	}
}

func TestExecState_IssueDraft_SingleCall(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/drafts", map[string]any{
		"branch": "feat/drafts",
	})
	clock := fixedClock(testNow)

	result, err := executeState(root, root, ExecuteStateIn{
		Action:           "issue-draft",
		Branch:           "feat/drafts",
		IssueDraftTitle:  "Fix flaky test",
		IssueDraftBody:   "The test fails intermittently.",
		IssueDraftLabels: []string{"bug", "flaky"},
		TaskID:           "7",
	}, clock)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	out, ok := result.(IssueDraftOut)
	if !ok {
		t.Fatalf("expected IssueDraftOut, got %T", result)
	}
	if !out.Added {
		t.Error("expected Added=true")
	}
	if out.TotalDrafts != 1 {
		t.Errorf("expected TotalDrafts=1, got %d", out.TotalDrafts)
	}
	if len(out.Warnings) != 0 {
		t.Errorf("Warnings = %v, want none on a clean persist", out.Warnings)
	}

	data := readExecState(t, root, "feat/drafts")
	drafts, _ := data["pendingIssueDrafts"].([]any)
	if len(drafts) != 1 {
		t.Fatalf("expected 1 pending draft in state, got %d", len(drafts))
	}
	draft, ok := drafts[0].(map[string]any)
	if !ok {
		t.Fatalf("expected draft entry to be a map, got %T", drafts[0])
	}
	if draft["title"] != "Fix flaky test" {
		t.Errorf("expected title %q, got %v", "Fix flaky test", draft["title"])
	}
	if draft["body"] != "The test fails intermittently." {
		t.Errorf("expected body %q, got %v", "The test fails intermittently.", draft["body"])
	}
	if draft["taskId"] != "7" {
		t.Errorf("expected taskId %q, got %v", "7", draft["taskId"])
	}
	labels, _ := draft["labels"].([]any)
	if len(labels) != 2 || labels[0] != "bug" || labels[1] != "flaky" {
		t.Errorf("expected labels [bug flaky], got %v", draft["labels"])
	}
}

func TestExecState_IssueDraft_AccumulatesAcrossCalls(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/drafts", map[string]any{
		"branch": "feat/drafts",
	})
	clock := fixedClock(testNow)

	for i, title := range []string{"first issue", "second issue", "third issue"} {
		result, err := executeState(root, root, ExecuteStateIn{
			Action:          "issue-draft",
			Branch:          "feat/drafts",
			IssueDraftTitle: title,
			IssueDraftBody:  "body for " + title,
		}, clock)
		if err != nil {
			t.Fatalf("unexpected error on call %d: %v", i, err)
		}
		out := result.(IssueDraftOut)
		if out.TotalDrafts != i+1 {
			t.Errorf("call %d: expected TotalDrafts=%d, got %d", i, i+1, out.TotalDrafts)
		}
	}

	data := readExecState(t, root, "feat/drafts")
	drafts, _ := data["pendingIssueDrafts"].([]any)
	if len(drafts) != 3 {
		t.Fatalf("expected 3 accumulated drafts, got %d", len(drafts))
	}
	// Never overwritten: each entry keeps its own distinct title.
	first, _ := drafts[0].(map[string]any)
	third, _ := drafts[2].(map[string]any)
	if first["title"] != "first issue" {
		t.Errorf("expected first draft title %q, got %v", "first issue", first["title"])
	}
	if third["title"] != "third issue" {
		t.Errorf("expected third draft title %q, got %v", "third issue", third["title"])
	}
}

// ---------------------------------------------------------------------------
// issue-draft: item file in .sdlc-v2/items/
// ---------------------------------------------------------------------------

// issueDraftOnce calls issue-draft for title at the fixed clock and returns the
// output. The call must succeed: an item write that fails is no error.
func issueDraftOnce(t *testing.T, root, title string) IssueDraftOut {
	t.Helper()
	result, err := executeState(root, root, ExecuteStateIn{
		Action:          "issue-draft",
		Branch:          "feat/drafts",
		IssueDraftTitle: title,
		IssueDraftBody:  "The test fails intermittently.",
		TaskID:          "7",
	}, fixedClock(testNow))
	if err != nil {
		t.Fatalf("issue-draft %q: %v", title, err)
	}
	out, ok := result.(IssueDraftOut)
	if !ok {
		t.Fatalf("expected IssueDraftOut, got %T", result)
	}
	return out
}

// issueDraftFixture makes a root with an execute run state on feat/drafts.
func issueDraftFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	createExecState(t, root, "feat/drafts", map[string]any{"branch": "feat/drafts"})
	return root
}

// issueDraftKey is the key of the nth draft that the fixed clock records.
func issueDraftKey(n int) string {
	return fmt.Sprintf("execute-drift-%s-%d", testNow.UTC().Format(time.RFC3339), n)
}

// Condition: the item write works. One item file of source execute-drift is
// written, and deferredId is its id.
func TestExecState_IssueDraft_WritesItemFile(t *testing.T) {
	root := issueDraftFixture(t)

	out := issueDraftOnce(t, root, "Fix flaky test")

	names := itemFileNames(t, root)
	if len(names) != 1 {
		t.Fatalf("item files = %v, want 1", names)
	}
	if want := strings.TrimSuffix(names[0], ".md"); out.DeferredID != want {
		t.Errorf("DeferredID = %q, want the item id %q", out.DeferredID, want)
	}
	if out.DeferredKey != issueDraftKey(1) || out.ItemFile != ".sdlc-v2/items/"+names[0] {
		t.Errorf("DeferredKey = %q, ItemFile = %q, want %q and the path of %s", out.DeferredKey, out.ItemFile, issueDraftKey(1), names[0])
	}
	it, err := items.Get(root, out.DeferredID)
	if err != nil {
		t.Fatalf("read the item: %v", err)
	}
	want := items.Item{
		ID:       out.DeferredID,
		Kind:     items.KindDeferred,
		Key:      issueDraftKey(1),
		Created:  testNow.UTC().Format(time.RFC3339),
		Source:   history.SourceExecuteDrift,
		Priority: history.PriorityMedium,
		Body:     "Fix flaky test",
	}
	if it.Item.ID != want.ID || it.Item.Kind != want.Kind || it.Item.Key != want.Key || it.Item.Created != want.Created ||
		it.Item.Source != want.Source || it.Item.Priority != want.Priority || it.Item.Body != want.Body {
		t.Errorf("item =\n %+v\nwant\n %+v", it.Item, want)
	}
	if len(out.Warnings) != 0 {
		t.Errorf("Warnings = %v, want none", out.Warnings)
	}
	if out.Next != "Item file written. Continue the wave." {
		t.Errorf("Next = %q, want the success text", out.Next)
	}
	if !out.Added || out.TotalDrafts != 1 {
		t.Errorf("out = %+v, want Added=true TotalDrafts=1", out)
	}
	if _, err := os.Stat(paths.HistoryDir(root)); !os.IsNotExist(err) {
		t.Errorf("history directory exists (err %v), want nothing written there", err)
	}
}

// Two drafts recorded at the same instant stay two items: the key gets the
// smallest free number.
func TestExecState_IssueDraft_SameTimestampTwoItems(t *testing.T) {
	root := issueDraftFixture(t)

	first := issueDraftOnce(t, root, "first issue")
	second := issueDraftOnce(t, root, "second issue")

	if first.DeferredID == "" || second.DeferredID == "" || first.DeferredID == second.DeferredID {
		t.Fatalf("ids = %q, %q; want two distinct ids", first.DeferredID, second.DeferredID)
	}
	for id, key := range map[string]string{first.DeferredID: issueDraftKey(1), second.DeferredID: issueDraftKey(2)} {
		it, err := items.Get(root, id)
		if err != nil {
			t.Fatalf("read item %s: %v", id, err)
		}
		if it.Item.Key != key {
			t.Errorf("item %s key = %q, want %q", id, it.Item.Key, key)
		}
	}
	if names := itemFileNames(t, root); len(names) != 2 {
		t.Errorf("item files = %v, want 2", names)
	}
}

// Condition: the item write fails. A regular file at .sdlc-v2/items fails the
// list and the write. The call succeeds, the draft stays in the run state, and
// both texts of itemNotWritten are in the output.
func TestExecState_IssueDraft_ItemWriteFailureWarnsButSucceeds(t *testing.T) {
	root := issueDraftFixture(t)
	blockItemDir(t, root)

	out := issueDraftOnce(t, root, "Fix flaky test")

	if !out.Added || out.TotalDrafts != 1 {
		t.Errorf("out = %+v, want Added=true TotalDrafts=1", out)
	}
	if out.DeferredID != "" || out.DeferredKey != "" || out.ItemFile != "" {
		t.Errorf("DeferredID = %q, DeferredKey = %q, ItemFile = %q, want them empty: nothing was stored", out.DeferredID, out.DeferredKey, out.ItemFile)
	}
	wantWarning, wantNext := itemNotWritten(errors.New("items: read failed"), history.DeferredIssue{
		Key: issueDraftKey(1), Source: history.SourceExecuteDrift, Priority: history.PriorityMedium, Description: "Fix flaky test",
	}, true)
	if len(out.Warnings) != 1 || !strings.HasPrefix(out.Warnings[0], "Item file not written: ") ||
		!strings.HasSuffix(out.Warnings[0], "The run state holds the item until the cleanup of the run.") {
		t.Errorf("Warnings = %q, want one like %q", out.Warnings, wantWarning)
	}
	if out.Next != wantNext {
		t.Errorf("Next = %q, want %q", out.Next, wantNext)
	}
	for _, want := range []string{"ship_state with action deferred_add", fmt.Sprintf("detail.id %q", issueDraftKey(1)), `detail.source "execute-drift"`, `detail.priority "medium"`, `detail.description "Fix flaky test"`, "Do not repeat the first call"} {
		if !strings.Contains(out.Next, want) {
			t.Errorf("Next = %q, want it to contain %q", out.Next, want)
		}
	}
	// The run-scoped write still happened: only the item is missing.
	data := readExecState(t, root, "feat/drafts")
	if drafts, _ := data["pendingIssueDrafts"].([]any); len(drafts) != 1 {
		t.Errorf("pendingIssueDrafts = %v, want 1 entry", drafts)
	}
	if got, _ := os.ReadFile(items.Dir(root)); string(got) != "not a directory" {
		t.Errorf("the file at the item directory path = %q, want it unchanged", got)
	}
}

// Condition: the item directory is full. The result is the same as a failed
// write, and next starts with the recovery of the full directory.
func TestExecState_IssueDraft_FullItemDirectory(t *testing.T) {
	root := issueDraftFixture(t)
	fillItemDir(t, root)

	out := issueDraftOnce(t, root, "Fix flaky test")

	if out.DeferredID != "" {
		t.Errorf("DeferredID = %q, want empty", out.DeferredID)
	}
	if len(out.Warnings) != 1 || !strings.HasPrefix(out.Warnings[0], "Item file not written: ") {
		t.Errorf("Warnings = %q, want one for the failed write", out.Warnings)
	}
	if !strings.HasPrefix(out.Next, itemsFullRecovery+" Call ship_state with action deferred_add") {
		t.Errorf("Next = %q, want the recovery first", out.Next)
	}
	if got := len(itemFileNames(t, root)); got != items.MaxFiles {
		t.Errorf("item files = %d, want %d: no file added", got, items.MaxFiles)
	}
	data := readExecState(t, root, "feat/drafts")
	if drafts, _ := data["pendingIssueDrafts"].([]any); len(drafts) != 1 {
		t.Errorf("pendingIssueDrafts = %v, want 1 entry", drafts)
	}
}

func TestExecState_IssueDraft_UnknownBranch(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, paths.DataDir, "config.toml"), "")
	clock := fixedClock(testNow)

	_, err := executeState(root, root, ExecuteStateIn{
		Action:          "issue-draft",
		Branch:          "feat/does-not-exist",
		IssueDraftTitle: "title",
		IssueDraftBody:  "body",
	}, clock)
	if err == nil {
		t.Fatal("expected error for missing state file")
	}
	if _, ok := err.(*mcpserver.DataError); !ok {
		t.Fatalf("expected DataError, got %T: %v", err, err)
	}
}
