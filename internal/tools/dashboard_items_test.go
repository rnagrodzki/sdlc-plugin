package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rnagrodzki/sdlc-plugin/internal/items"
)

const (
	dashItemID  = "20261213T101500Z-3f9a1c"
	dashItemID2 = "20261213T101501Z-b07e42"
)

// dashItemSeed writes a deferred item with a priority, a source and a body.
func dashItemSeed(t *testing.T, root, id, body string) {
	t.Helper()
	dashItemSeedKind(t, root, id, items.KindDeferred, "priority: medium\nsource: received-review\n", "", body)
}

// dashItemSeedKind writes an item file with the header lines in extra. parent
// is the id of the root item of a repeat, or "".
func dashItemSeedKind(t *testing.T, root, id, kind, extra, parent, body string) {
	t.Helper()
	if kind == items.KindLearning {
		extra = ""
	}
	if parent != "" {
		extra += "parent: " + parent + "\n"
	}
	writeFile(t, filepath.Join(items.Dir(root), id+".md"),
		"---\nkind: "+kind+"\nkey: k-"+id[len(id)-6:]+"\ncreated: \"2026-12-13T10:15:00Z\"\n"+extra+"---\n"+body+"\n")
}

func dashItemRead(t *testing.T, root, id string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(items.Dir(root), id+".md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func dashItemVersion(t *testing.T, root, id string) string {
	t.Helper()
	out, err := DashboardItemGet(root, id)
	if err != nil {
		t.Fatalf("get %s: %v", id, err)
	}
	return out.Version
}

// dashItemWant checks that err is an *ItemError with the code, the HTTP class
// and a suggestion that holds each text of wantSugg.
func dashItemWant(t *testing.T, err error, code string, status int, wantSugg ...string) {
	t.Helper()
	var ie *ItemError
	if !errors.As(err, &ie) {
		t.Fatalf("error = %v, want an *ItemError", err)
	}
	if ie.Code != code || ie.Status != status {
		t.Errorf("code %q status %d, want %q %d (message %q)", ie.Code, ie.Status, code, status, ie.Message)
	}
	if ie.Message == "" {
		t.Error("the message is empty")
	}
	for _, s := range wantSugg {
		if !strings.Contains(ie.Suggestion, s) {
			t.Errorf("suggestion = %q, want it to hold %q", ie.Suggestion, s)
		}
	}
}

func strPtr(s string) *string { return &s }

func TestDashboardItemGet_ReturnsFieldsAndVersion(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(items.Dir(root), dashItemID+".md"),
		"---\nkind: deferred\nkey: retry\ncreated: \"2026-12-13T10:15:00Z\"\nsource: received-review\n"+
			"priority: medium\nseverity: high\nfile: a/b.go\nline: 120\nreason: needs-direction\nrun: r1\nbranch: feat/x\n---\nThe retry does not stop.\n")

	out, err := DashboardItemGet(root, dashItemID)
	if err != nil {
		t.Fatal(err)
	}
	want := DashboardItemFields{Kind: "deferred", Key: "retry", Created: "2026-12-13T10:15:00Z", Source: "received-review",
		Priority: "medium", Severity: "high", File: "a/b.go", Line: 120, Reason: "needs-direction", Run: "r1", Branch: "feat/x"}
	if out.ID != dashItemID || out.Fields != want || out.Body != "The retry does not stop." || out.Version == "" {
		t.Errorf("out = %+v, want id, fields %+v, the body and a version", out, want)
	}
}

// Row 1 of the error table: the input breaks a rule.
func TestDashboardItemErrors_Invalid(t *testing.T) {
	root := t.TempDir()
	dashItemSeed(t, root, dashItemID, "text")
	dashItemSeedKind(t, root, dashItemID2, items.KindLearning, "", "", "entry")
	version := dashItemVersion(t, root, dashItemID)
	before := dashItemRead(t, root, dashItemID)
	long := strings.Repeat("x", items.BodyMaxBytes+1)

	for _, tc := range []struct {
		name string
		call func() error
		want []string // texts of the message and the suggestion
	}{
		{"get bad id", func() error { _, err := DashboardItemGet(root, "../x"); return err },
			[]string{"The id has 4 bytes", "20261213T101500Z-3f9a1c"}},
		{"save bad id", func() error { _, err := DashboardItemSave(root, "x", version, strPtr("a"), nil); return err },
			[]string{"The id has 1 bytes"}},
		{"save absent version", func() error { _, err := DashboardItemSave(root, dashItemID, "", strPtr("a"), nil); return err },
			[]string{"The version is absent"}},
		{"save absent body", func() error { _, err := DashboardItemSave(root, dashItemID, version, nil, nil); return err },
			[]string{"The body is absent"}},
		{"save empty body", func() error { _, err := DashboardItemSave(root, dashItemID, version, strPtr(" \n"), nil); return err },
			[]string{"The body is empty"}},
		{"save body too long", func() error { _, err := DashboardItemSave(root, dashItemID, version, &long, nil); return err },
			[]string{"The body has 32769 bytes", "The limit is 32768 bytes"}},
		{"save priority not allowed", func() error {
			_, err := DashboardItemSave(root, dashItemID, version, strPtr("a"), strPtr("urgent"))
			return err
		},
			[]string{`"urgent" is not allowed`, "high, medium, low"}},
		{"save priority on a learning", func() error {
			_, err := DashboardItemSave(root, dashItemID2, dashItemVersion(t, root, dashItemID2), strPtr("a"), strPtr("high"))
			return err
		}, []string{"A learning item has no priority."}},
		{"delete empty list", func() error { _, err := DashboardItemDelete(root, nil); return err },
			[]string{"The list of ids is empty", "1 to 500"}},
		{"delete bad id", func() error { _, err := DashboardItemDelete(root, []string{dashItemID, "bad"}); return err },
			[]string{"The id has 3 bytes"}},
		{"delete 501 ids", func() error {
			ids := make([]string, 501)
			for i := range ids {
				ids[i] = fmt.Sprintf("20260101T000000Z-%06x", i)
			}
			_, err := DashboardItemDelete(root, ids)
			return err
		}, []string{"The list has 501 ids", "The limit is 500 ids"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call()
			dashItemWant(t, err, ItemCodeInvalid, http.StatusBadRequest)
			var ie *ItemError
			errors.As(err, &ie)
			// The message names the field and the rule, and the suggestion the recovery.
			if ie.Suggestion == "" || !strings.Contains(ie.Message, tc.want[0]) {
				t.Errorf("message %q, suggestion %q, want the message to hold %q", ie.Message, ie.Suggestion, tc.want[0])
			}
			for _, want := range tc.want {
				if !strings.Contains(ie.Message+" "+ie.Suggestion, want) {
					t.Errorf("message %q, suggestion %q, want them to hold %q", ie.Message, ie.Suggestion, want)
				}
			}
		})
	}
	if got := dashItemRead(t, root, dashItemID); got != before {
		t.Errorf("a refused call changed the file:\n%s", got)
	}
	if got := itemFileNames(t, root); len(got) != 2 {
		t.Errorf("files = %v, want both items", got)
	}
}

func TestDashboardItemDelete_FiveHundredIDsPass(t *testing.T) {
	root := t.TempDir()
	ids := make([]string, 500)
	for i := range ids {
		ids[i] = fmt.Sprintf("20260101T000000Z-%06x", i)
	}
	out, err := DashboardItemDelete(root, ids)
	if err != nil {
		t.Fatal(err)
	}
	if out.AlreadyGone != 500 || out.Deleted != 0 {
		t.Errorf("out = %+v, want 500 already gone", out)
	}
}

// Row 2 of the error table: a file over 64 KiB or with a bad header.
func TestDashboardItemErrors_RefusedFile(t *testing.T) {
	root := t.TempDir()
	const bad = "20260101T000000Z-ffffff"
	writeFile(t, filepath.Join(items.Dir(root), bad+".md"), "no header\n")
	writeItemFile(t, root, dashItemID, items.KindDeferred, "big", strings.Repeat("x", items.FileMaxBytes))
	sugg := func(id string) string {
		return "Correct the header of .sdlc-v2/items/" + id + ".md, or delete the file."
	}

	for _, id := range []string{bad, dashItemID} {
		t.Run("get "+id, func(t *testing.T) {
			_, err := DashboardItemGet(root, id)
			dashItemWant(t, err, ItemCodeInvalid, http.StatusBadRequest, sugg(id))
		})
		t.Run("save "+id, func(t *testing.T) {
			_, err := DashboardItemSave(root, id, "v", strPtr("text"), nil)
			dashItemWant(t, err, ItemCodeInvalid, http.StatusBadRequest, sugg(id))
		})
	}

	out, err := DashboardItemDelete(root, []string{bad, dashItemID})
	if err != nil {
		t.Fatal(err)
	}
	if out.Deleted != 0 || len(out.Failed) != 2 || out.Failed[0].ID != bad || !strings.Contains(out.Failed[0].Error, bad+".md") {
		t.Errorf("out = %+v, want two failed entries and no delete", out)
	}
	if got := itemFileNames(t, root); !slices.Equal(got, []string{dashItemID + ".md", bad + ".md"}) && !slices.Equal(got, []string{bad + ".md", dashItemID + ".md"}) {
		t.Errorf("files = %v, want both files", got)
	}
}

// Row 3 of the error table: the item has no file.
func TestDashboardItemErrors_Gone(t *testing.T) {
	root := t.TempDir()
	_, err := DashboardItemGet(root, dashItemID)
	dashItemWant(t, err, ItemCodeGone, http.StatusNotFound, "Close this view. The item is closed.")
	_, err = DashboardItemSave(root, dashItemID, "v", strPtr("text"), nil)
	dashItemWant(t, err, ItemCodeGone, http.StatusNotFound, "Close this view. The item is closed.")

	out, err := DashboardItemDelete(root, []string{dashItemID})
	if err != nil || out.AlreadyGone != 1 || out.Deleted != 0 || len(out.Failed) != 0 {
		t.Errorf("out = %+v, err = %v, want one already gone", out, err)
	}
}

// Row 4 of the error table: the file changed after the read.
func TestDashboardItemErrors_Changed(t *testing.T) {
	root := t.TempDir()
	dashItemSeed(t, root, dashItemID, "old text")
	version := dashItemVersion(t, root, dashItemID)
	dashItemSeed(t, root, dashItemID, "text that another session wrote")
	before := dashItemRead(t, root, dashItemID)

	_, err := DashboardItemSave(root, dashItemID, version, strPtr("my edit"), nil)
	dashItemWant(t, err, ItemCodeChanged, http.StatusConflict, "Read the new text, then apply your edit again.")
	if got := dashItemRead(t, root, dashItemID); got != before {
		t.Errorf("the file changed:\n%s", got)
	}
}

// Row 5 of the error table: a read or a write fails.
func TestDashboardItemErrors_WriteFailed(t *testing.T) {
	const sugg = itemsAccessRecovery
	t.Run("read", func(t *testing.T) {
		root := t.TempDir()
		dashItemSeed(t, root, dashItemID, "text")
		shipErrChmod(t, filepath.Join(items.Dir(root), dashItemID+".md"), 0o000)
		_, err := DashboardItemGet(root, dashItemID)
		dashItemWant(t, err, ItemCodeWriteFailed, http.StatusInternalServerError, sugg)
	})
	t.Run("write", func(t *testing.T) {
		root := t.TempDir()
		dashItemSeed(t, root, dashItemID, "text")
		version := dashItemVersion(t, root, dashItemID)
		before := dashItemRead(t, root, dashItemID)
		shipErrChmod(t, items.Dir(root), 0o555)
		_, err := DashboardItemSave(root, dashItemID, version, strPtr("new"), nil)
		dashItemWant(t, err, ItemCodeWriteFailed, http.StatusInternalServerError, sugg)
		if got := dashItemRead(t, root, dashItemID); got != before {
			t.Errorf("the file changed:\n%s", got)
		}
	})
}

func TestDashboardItemSave_MessageAndVersion(t *testing.T) {
	root := t.TempDir()
	dashItemSeed(t, root, dashItemID, "old text")
	out, err := DashboardItemSave(root, dashItemID, dashItemVersion(t, root, dashItemID), strPtr("new text\r\nsecond line"), strPtr("high"))
	if err != nil {
		t.Fatal(err)
	}
	if !out.Saved || out.Body != "new text\nsecond line" || out.Version != dashItemVersion(t, root, dashItemID) {
		t.Errorf("out = %+v, want the stored text and the new version", out)
	}
	for _, want := range []string{"not committed", "next item commit takes it"} {
		if !strings.Contains(out.Message, want) {
			t.Errorf("message = %q, want it to hold %q", out.Message, want)
		}
	}
	if strings.Contains(out.Message, "mask") {
		t.Errorf("message = %q, want no mask: the text did not change", out.Message)
	}
	got, err := DashboardItemGet(root, dashItemID)
	if err != nil || got.Fields.Priority != "high" || got.Fields.Source != "received-review" {
		t.Errorf("get = %+v, %v, want priority high and the source kept", got, err)
	}
}

func TestDashboardItemSave_MaskStoresNoToken(t *testing.T) {
	root := t.TempDir()
	dashItemSeed(t, root, dashItemID, "old text")
	const token = "abcdefghijklmnopqrstuvwxyz0123456789"
	out, err := DashboardItemSave(root, dashItemID, dashItemVersion(t, root, dashItemID),
		strPtr("call it with Authorization: Bearer "+token), nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.Body, token) || strings.Contains(dashItemRead(t, root, dashItemID), token) {
		t.Errorf("a token is stored: body %q", out.Body)
	}
	if !strings.Contains(out.Message, "mask") || !strings.Contains(out.Message, "not committed") {
		t.Errorf("message = %q, want the mask and the commit note", out.Message)
	}
}

func TestDashboardItemSave_KeepsPriorityAndRefusesAbsentBody(t *testing.T) {
	root := t.TempDir()
	dashItemSeed(t, root, dashItemID, "old text")
	version := dashItemVersion(t, root, dashItemID)
	before := dashItemRead(t, root, dashItemID)

	_, err := DashboardItemSave(root, dashItemID, version, nil, strPtr("high"))
	dashItemWant(t, err, ItemCodeInvalid, http.StatusBadRequest)
	if got := dashItemRead(t, root, dashItemID); got != before {
		t.Errorf("a save with no body changed the file:\n%s", got)
	}

	if _, err := DashboardItemSave(root, dashItemID, version, strPtr("new text"), nil); err != nil {
		t.Fatal(err)
	}
	got, err := DashboardItemGet(root, dashItemID)
	if err != nil || got.Fields.Priority != "medium" || got.Body != "new text" {
		t.Errorf("get = %+v, %v, want the stored priority medium and the new text", got, err)
	}
}

func TestDashboardItemDelete_CountsGroupsNotFiles(t *testing.T) {
	root := t.TempDir()
	dashItemSeed(t, root, dashItemID, "root")
	dashItemSeedKind(t, root, dashItemID2, items.KindDeferred, "", dashItemID, "repeat")
	const other = "20261213T101502Z-aaaaaa"
	dashItemSeedKind(t, root, other, items.KindLearning, "", "", "entry")

	out, err := DashboardItemDelete(root, []string{dashItemID, dashItemID, dashItemID2, other, "20260101T000000Z-000000"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Deleted != 2 || out.AlreadyGone != 1 || out.Failed == nil || len(out.Failed) != 0 {
		t.Errorf("out = %+v, want 2 deleted groups, 1 already gone, an empty failed list", out)
	}
	if got := itemFileNames(t, root); len(got) != 0 {
		t.Errorf("files = %v, want none", got)
	}
	raw, _ := json.Marshal(out)
	if !strings.Contains(string(raw), `"failed":[]`) {
		t.Errorf("json = %s, want failed as []", raw)
	}
	if !strings.Contains(out.Message, "Deleted 2 of 4 items.") || !strings.Contains(out.Message, "1 already gone") {
		t.Errorf("message = %q", out.Message)
	}
}

// TestDashboardItemDelete_Messages pins the full sentence of each result.
func TestDashboardItemDelete_Messages(t *testing.T) {
	const gone, bad = "20260101T000000Z-000000", "20260101T000000Z-ffffff"
	for _, tc := range []struct {
		name string
		ids  []string
		want string
	}{
		{"one deleted", []string{dashItemID}, "Deleted 1 item."},
		{"two deleted", []string{dashItemID, dashItemID2}, "Deleted 2 items."},
		{"one gone", []string{gone}, "Deleted 0 of 1 item. 1 already gone."},
		{"one failed", []string{bad}, "Deleted 0 of 1 item. 1 could not be deleted."},
		{"one of each", []string{dashItemID, gone, bad}, "Deleted 1 of 3 items. 1 already gone. 1 could not be deleted."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dashItemSeed(t, root, dashItemID, "one")
			dashItemSeed(t, root, dashItemID2, "two")
			writeFile(t, filepath.Join(items.Dir(root), bad+".md"), "no header\n")
			out, err := DashboardItemDelete(root, tc.ids)
			if err != nil {
				t.Fatal(err)
			}
			if out.Message != tc.want {
				t.Errorf("message = %q, want %q", out.Message, tc.want)
			}
		})
	}
}

func TestDashboardItemDelete_MessageNamesFailure(t *testing.T) {
	root := t.TempDir()
	const bad = "20260101T000000Z-ffffff"
	writeFile(t, filepath.Join(items.Dir(root), bad+".md"), "no header\n")
	dashItemSeed(t, root, dashItemID, "text")
	out, err := DashboardItemDelete(root, []string{dashItemID, bad})
	if err != nil {
		t.Fatal(err)
	}
	if out.Deleted != 1 || len(out.Failed) != 1 || !strings.HasPrefix(out.Message, "Deleted 1 of 2 items.") {
		t.Errorf("out = %+v", out)
	}
}

// closeOutcome is what one close action tells and leaves on the disk.
type closeOutcome struct {
	cause string // the text of the refusal, or ""
	gone  bool
	files []string
}

// TestCloseActions_SameState runs the three close actions of an item on each
// state of the state table: deferred_resolve, the remove action of
// learnings_log and the delete of the dashboard. The files on disk are the
// same, and the three causes name the same refusal.
func TestCloseActions_SameState(t *testing.T) {
	const (
		rootID   = "20261213T101500Z-3f9a1c"
		repeatID = "20261213T101501Z-b07e42"
		badID    = "20260101T000000Z-ffffff"
	)
	states := []struct {
		name  string
		id    string
		seed  func(t *testing.T, root, kind string)
		files []string // after each action
		gone  bool
		cause bool // the state is refused
	}{
		{"good root with one repeat", rootID, func(t *testing.T, root, kind string) {
			dashItemSeedKind(t, root, rootID, kind, "", "", "root")
			dashItemSeedKind(t, root, repeatID, kind, "", rootID, "repeat")
		}, nil, false, false},
		{"bad header", badID, func(t *testing.T, root, _ string) {
			writeFile(t, filepath.Join(items.Dir(root), badID+".md"), "no header\n")
		}, []string{badID + ".md"}, false, true},
		{"file over 64 KiB", badID, func(t *testing.T, root, kind string) {
			writeItemFile(t, root, badID, kind, "big", strings.Repeat("x", items.FileMaxBytes))
		}, []string{badID + ".md"}, false, true},
		{"symlink", badID, func(t *testing.T, root, _ string) {
			target := filepath.Join(root, "target.md")
			writeFile(t, target, "keep")
			if err := os.MkdirAll(items.Dir(root), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(items.Dir(root), badID+".md")); err != nil {
				t.Fatal(err)
			}
		}, []string{badID + ".md"}, false, true},
		{"directory", badID, func(t *testing.T, root, _ string) {
			if err := os.MkdirAll(filepath.Join(items.Dir(root), badID+".md"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, []string{badID + ".md"}, false, true},
		{"id with no file", rootID, func(t *testing.T, root, _ string) {
			if err := os.MkdirAll(items.Dir(root), 0o755); err != nil {
				t.Fatal(err)
			}
		}, nil, true, false},
	}

	for _, st := range states {
		t.Run(st.name, func(t *testing.T) {
			actions := map[string]func(root string) closeOutcome{
				"deferred_resolve": func(root string) closeOutcome {
					st.seed(t, root, items.KindDeferred)
					closed, err := resolveDeferredItem(root, st.id)
					o := closeOutcome{gone: closed.AlreadyClosed}
					if err != nil {
						o.cause = err.Error()
					}
					return o
				},
				"learnings_log remove": func(root string) closeOutcome {
					st.seed(t, root, items.KindLearning)
					res, err := learningsRemove(root, []string{st.id})
					if err != nil {
						t.Fatalf("learningsRemove: %v", err)
					}
					o := closeOutcome{gone: strings.Contains(res.Next, "1 were gone already")}
					if len(res.Warnings) > 0 {
						o.cause = res.Warnings[0]
					}
					return o
				},
				"dashboard delete": func(root string) closeOutcome {
					st.seed(t, root, items.KindDeferred)
					res, err := DashboardItemDelete(root, []string{st.id})
					if err != nil {
						t.Fatalf("DashboardItemDelete: %v", err)
					}
					o := closeOutcome{gone: res.AlreadyGone == 1}
					if len(res.Failed) > 0 {
						o.cause = res.Failed[0].Error
					}
					return o
				},
			}

			got := map[string]closeOutcome{}
			for name, run := range actions {
				root := t.TempDir()
				o := run(root)
				o.files = itemFileNames(t, root)
				got[name] = o
			}

			refusal := got["dashboard delete"].cause
			if st.cause && refusal == "" {
				t.Fatal("the dashboard delete gave no cause for a refused file")
			}
			for name, o := range got {
				if !slices.Equal(o.files, st.files) {
					t.Errorf("%s: files = %v, want %v", name, o.files, st.files)
				}
				if o.gone != st.gone {
					t.Errorf("%s: gone = %v, want %v", name, o.gone, st.gone)
				}
				if st.cause != (o.cause != "") || !strings.Contains(o.cause, refusal) {
					t.Errorf("%s: cause = %q, want it to hold %q", name, o.cause, refusal)
				}
			}
		})
	}
}
