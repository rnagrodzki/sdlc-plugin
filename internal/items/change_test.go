package items

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/rnagrodzki/sdlc-plugin/internal/history"
)

func strPtr(s string) *string { return &s }

// withPriority returns a deferred item with a priority.
func withPriority(id, key, body, priority string) Item {
	it := deferred(id, key, body)
	it.Priority = priority
	return it
}

func mustGet(t *testing.T, root, id string) Versioned {
	t.Helper()
	v, err := Get(root, id)
	if err != nil {
		t.Fatalf("Get(%s): %v", id, err)
	}
	return v
}

func setRemoveFile(t *testing.T, fn func(string) error) {
	t.Helper()
	old := removeFile
	t.Cleanup(func() { removeFile = old })
	removeFile = fn
}

// ---------------------------------------------------------------------------
// Get
// ---------------------------------------------------------------------------

func TestGet_ReturnsTheItemAndTheVersionOfTheBytes(t *testing.T) {
	root := t.TempDir()
	it := withPriority(seedID(1), "lint-fail", "line 1", history.PriorityHigh)
	seed(t, root, it)

	v := mustGet(t, root, it.ID)
	if !reflect.DeepEqual(v.Item, it) {
		t.Errorf("item = %+v, want %+v", v.Item, it)
	}
	raw, err := os.ReadFile(filepath.Join(Dir(root), it.ID+".md"))
	if err != nil {
		t.Fatal(err)
	}
	if v.Version != versionOf(raw) || len(v.Version) != 64 {
		t.Errorf("version = %q, want the sha256 of the file", v.Version)
	}

	seedRaw(t, root, it.ID+".md", append(raw, "more\n"...))
	if v2 := mustGet(t, root, it.ID); v2.Version == v.Version {
		t.Error("the version is the same after the file changed")
	}
}

func TestGet_GoneAndInvalid(t *testing.T) {
	root := t.TempDir()
	if _, err := Get(root, seedID(1)); !errors.Is(err, ErrGone) {
		t.Errorf("missing file: err = %v, want ErrGone", err)
	}
	if _, err := Get(root, "../x"); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad id: err = %v, want ErrInvalid", err)
	}
}

// ---------------------------------------------------------------------------
// Save
// ---------------------------------------------------------------------------

func TestSave_PlanExample(t *testing.T) {
	root := t.TempDir()
	it := withPriority(seedID(1), "lint-fail", "The retry does not stop after the last attempt.", history.PriorityMedium)
	it.Source = "received-review"
	seed(t, root, it)
	v := mustGet(t, root, it.ID)

	got, err := Save(root, it.ID, v.Version, "Ask jo@example.com about the retry.", strPtr(history.PriorityHigh))
	if err != nil {
		t.Fatal(err)
	}
	want := "---\n" +
		"kind: deferred\n" +
		"key: lint-fail\n" +
		"created: \"2026-12-13T10:15:00Z\"\n" +
		"source: received-review\n" +
		"priority: high\n" +
		"---\n" +
		"Ask [email:REDACTED] about the retry.\n"
	raw, err := os.ReadFile(filepath.Join(Dir(root), it.ID+".md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != want {
		t.Errorf("file:\n got: %q\nwant: %q", raw, want)
	}
	if got.Item.Body != "Ask [email:REDACTED] about the retry." || got.Item.Priority != history.PriorityHigh {
		t.Errorf("result = %+v, want the masked body and priority high", got.Item)
	}
	if got.Version != versionOf(raw) {
		t.Errorf("version = %q, want the version of the new file", got.Version)
	}
	if again := mustGet(t, root, it.ID); !reflect.DeepEqual(again, got) {
		t.Errorf("Get after Save = %+v, want %+v", again, got)
	}
}

func TestSave_ChangesBodyAndPriorityOnly(t *testing.T) {
	// A header that Render would not write: an unknown field, own quoting,
	// a comment, and a CR LF line end.
	header := "---\r\n" +
		"kind: 'deferred'   # kept\r\n" +
		"key: lint-fail\r\n" +
		"newer_field: [1, 2]\r\n" +
		"created: 2026-12-13T10:15:00Z\r\n" +
		"priority: medium\r\n" +
		"severity: warning\r\n" +
		"---\r\n"
	wantHeader := func(priority string) string {
		return strings.ReplaceAll(strings.ReplaceAll(header, "priority: medium", "priority: "+priority), "\r\n", "\n")
	}

	t.Run("priority set", func(t *testing.T) {
		root := t.TempDir()
		id := seedID(1)
		seedRaw(t, root, id+".md", []byte(header+"old text\r\n"))
		v := mustGet(t, root, id)

		if _, err := Save(root, id, v.Version, "new text\r\nsecond line", strPtr(history.PriorityLow)); err != nil {
			t.Fatal(err)
		}
		got := snapshot(t, root)[id+".md"]
		if want := wantHeader(history.PriorityLow) + "new text\nsecond line\n"; got != want {
			t.Errorf("file:\n got: %q\nwant: %q", got, want)
		}
	})

	t.Run("no priority keeps the stored one", func(t *testing.T) {
		root := t.TempDir()
		id := seedID(1)
		seedRaw(t, root, id+".md", []byte(header+"old text\r\n"))
		v := mustGet(t, root, id)

		got, err := Save(root, id, v.Version, "new text", nil)
		if err != nil {
			t.Fatal(err)
		}
		if got.Item.Priority != history.PriorityMedium {
			t.Errorf("priority = %q, want medium", got.Item.Priority)
		}
		if want := wantHeader(history.PriorityMedium) + "new text\n"; snapshot(t, root)[id+".md"] != want {
			t.Errorf("file = %q, want %q", snapshot(t, root)[id+".md"], want)
		}
	})

	t.Run("priority added when the file has none", func(t *testing.T) {
		root := t.TempDir()
		it := deferred(seedID(1), "lint-fail", "old")
		seed(t, root, it)
		v := mustGet(t, root, it.ID)

		got, err := Save(root, it.ID, v.Version, "old", strPtr(history.PriorityLow))
		if err != nil {
			t.Fatal(err)
		}
		want := it
		want.Priority = history.PriorityLow
		if !reflect.DeepEqual(got.Item, want) {
			t.Errorf("item = %+v, want %+v", got.Item, want)
		}
	})
}

func TestSave_MasksTheBodyBeforeTheWrite(t *testing.T) {
	root := t.TempDir()
	it := deferred(seedID(1), "k", "old")
	seed(t, root, it)
	v := mustGet(t, root, it.ID)

	token := fake("ghp_", "a1B2", 9)
	got, err := Save(root, it.ID, v.Version, "token: "+token+" and mail jo@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	raw := snapshot(t, root)[it.ID+".md"]
	for _, secret := range []string{"a1B2", "jo@example.com"} {
		if strings.Contains(raw, secret) || strings.Contains(got.Item.Body, secret) {
			t.Errorf("the file or the result holds %q:\n%s\n%s", secret, raw, got.Item.Body)
		}
	}
	if !strings.HasSuffix(raw, "\n"+got.Item.Body+"\n") {
		t.Errorf("the result %q is not the text of the file %q", got.Item.Body, raw)
	}
}

// TestSave_Refused has one row for each refusal of the case table. A refused
// call keeps every byte of the seeded files.
func TestSave_Refused(t *testing.T) {
	good := withPriority(seedID(1), "good", "text", history.PriorityMedium)
	learning := Item{ID: seedID(2), Kind: KindLearning, Key: "l", Created: "2026-12-13T10:15:00Z", Body: "lesson"}
	rows := []struct {
		name     string
		id       string
		version  func(v string) string
		body     string
		priority *string
		want     error
	}{
		{"bad id", "../x", same, "b", nil, ErrInvalid},
		{"empty version", good.ID, func(string) string { return "" }, "b", nil, ErrInvalid},
		{"empty body", good.ID, same, "", nil, ErrInvalid},
		{"blank body", good.ID, same, " \n\t", nil, ErrInvalid},
		{"body over 32 KiB after the mask", good.ID, same, strings.Repeat("x", BodyMaxBytes+1), nil, ErrInvalid},
		{"unknown priority", good.ID, same, "b", strPtr("urgent"), ErrInvalid},
		{"empty priority", good.ID, same, "b", strPtr(""), ErrInvalid},
		{"priority of a learning item", learning.ID, same, "b", strPtr(history.PriorityHigh), ErrInvalid},
		{"other version", good.ID, func(string) string { return strings.Repeat("0", 64) }, "b", nil, ErrChanged},
		{"file gone", seedID(9), same, "b", nil, ErrGone},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			root := t.TempDir()
			seed(t, root, good, learning)
			before := snapshot(t, root)
			version := strings.Repeat("0", 64)
			if _, ok := before[r.id+".md"]; ok {
				version = mustGet(t, root, r.id).Version
			}

			_, err := Save(root, r.id, r.version(version), r.body, r.priority)
			if !errors.Is(err, r.want) {
				t.Errorf("err = %v, want %v", err, r.want)
			}
			wantFiles(t, root, before, 2)
		})
	}
}

func same(v string) string { return v }

func TestSave_StaleVersionAfterAnotherSave(t *testing.T) {
	root := t.TempDir()
	it := deferred(seedID(1), "k", "old")
	seed(t, root, it)
	v := mustGet(t, root, it.ID)

	if _, err := Save(root, it.ID, v.Version, "first", nil); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, root)
	if _, err := Save(root, it.ID, v.Version, "second", nil); !errors.Is(err, ErrChanged) {
		t.Errorf("err = %v, want ErrChanged", err)
	}
	wantFiles(t, root, before, 1)
}

func TestSave_WriteGoesThroughReplaceFile(t *testing.T) {
	boom := errors.New("disk is full")

	t.Run("a failed write keeps the old file", func(t *testing.T) {
		root := t.TempDir()
		it := deferred(seedID(1), "k", "old")
		seed(t, root, it)
		before := snapshot(t, root)
		v := mustGet(t, root, it.ID)

		old := replaceFile
		t.Cleanup(func() { replaceFile = old })
		replaceFile = func(path string, data []byte, perm os.FileMode) error { return boom }

		_, err := Save(root, it.ID, v.Version, "new", nil)
		if !errors.Is(err, ErrWrite) || !errors.Is(err, boom) {
			t.Errorf("err = %v, want ErrWrite and the cause", err)
		}
		wantFiles(t, root, before, 1)
	})

	t.Run("the real write has mode 0644 and leaves no temporary file", func(t *testing.T) {
		root := t.TempDir()
		it := deferred(seedID(1), "k", "old")
		seed(t, root, it)
		v := mustGet(t, root, it.ID)

		var mode os.FileMode
		old := replaceFile
		t.Cleanup(func() { replaceFile = old })
		replaceFile = func(path string, data []byte, perm os.FileMode) error {
			mode = perm
			return old(path, data, perm)
		}

		if _, err := Save(root, it.ID, v.Version, "new", nil); err != nil {
			t.Fatal(err)
		}
		if mode != 0o644 {
			t.Errorf("the write asks for mode %v, want 0644", mode)
		}
		info, err := os.Stat(filepath.Join(Dir(root), it.ID+".md"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o644 {
			t.Errorf("file mode = %v, want 0644", info.Mode().Perm())
		}
		if got := snapshot(t, root); len(got) != 1 {
			t.Errorf("the directory holds %d files, want 1: %v", len(got), got)
		}
	})
}

func TestSave_RefusesAFileOverTheLimit(t *testing.T) {
	root := t.TempDir()
	it := deferred(seedID(1), "k", "old")
	// Fill the file: a long unknown field that Save keeps.
	long := "---\nkind: deferred\nkey: k\ncreated: \"2026-12-13T10:15:00Z\"\nfuture: " + strings.Repeat("f", FileMaxBytes-BodyMaxBytes+10) + "\n---\nold\n"
	seedRaw(t, root, it.ID+".md", []byte(long))
	before := snapshot(t, root)
	v := mustGet(t, root, it.ID)

	_, err := Save(root, it.ID, v.Version, strings.Repeat("x", BodyMaxBytes), nil)
	if !errors.Is(err, ErrInvalid) {
		t.Errorf("err = %v, want ErrInvalid", err)
	}
	wantFiles(t, root, before, 1)
}

// ---------------------------------------------------------------------------
// Delete
// ---------------------------------------------------------------------------

// seedGroup seeds a root item with key and one repeat. It returns the ids.
func seedGroup(t *testing.T, root string, rootN, repeatN int, key string) (rootID, repeatID string) {
	t.Helper()
	r := deferred(seedID(rootN), key, "line 1")
	rep := deferred(seedID(repeatN), key, "line 2")
	rep.Parent = r.ID
	seed(t, root, r, rep)
	return r.ID, rep.ID
}

func TestDelete_CaseTable(t *testing.T) {
	def := deferred(seedID(1), "d", "text")
	learn := Item{ID: seedID(2), Kind: KindLearning, Key: "l", Created: "2026-12-13T10:15:00Z", Body: "lesson"}
	tooMany := make([]string, MaxIDs+1)
	for i := range tooMany {
		tooMany[i] = seedID(100 + i)
	}

	t.Run("bad id", func(t *testing.T) {
		root := t.TempDir()
		seed(t, root, def, learn)
		before := snapshot(t, root)
		_, err := Delete(root, "", []string{def.ID, "../x"})
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("err = %v, want ErrInvalid", err)
		}
		wantFiles(t, root, before, 2)
	})
	t.Run("empty list", func(t *testing.T) {
		root := t.TempDir()
		seed(t, root, def)
		before := snapshot(t, root)
		if _, err := Delete(root, "", nil); !errors.Is(err, ErrInvalid) {
			t.Errorf("err = %v, want ErrInvalid", err)
		}
		wantFiles(t, root, before, 1)
	})
	t.Run("more than MaxIDs", func(t *testing.T) {
		root := t.TempDir()
		seed(t, root, def)
		before := snapshot(t, root)
		if _, err := Delete(root, "", tooMany); !errors.Is(err, ErrInvalid) {
			t.Errorf("err = %v, want ErrInvalid", err)
		}
		wantFiles(t, root, before, 1)
	})
	t.Run("exactly MaxIDs", func(t *testing.T) {
		root := t.TempDir()
		seed(t, root, def)
		ids := append([]string{def.ID}, tooMany[1:MaxIDs]...)
		got, err := Delete(root, "", ids)
		if err != nil {
			t.Fatal(err)
		}
		if got.Groups != 1 || got.Files != 1 || len(got.AlreadyGone) != MaxIDs-1 {
			t.Errorf("result = %+v", got)
		}
	})
	t.Run("unknown kind", func(t *testing.T) {
		root := t.TempDir()
		seed(t, root, def)
		before := snapshot(t, root)
		if _, err := Delete(root, "other", []string{def.ID}); !errors.Is(err, ErrInvalid) {
			t.Errorf("err = %v, want ErrInvalid", err)
		}
		wantFiles(t, root, before, 1)
	})
	t.Run("repeated id and two ids of one group count one time", func(t *testing.T) {
		root := t.TempDir()
		rootID, repeatID := seedGroup(t, root, 1, 2, "k")
		other := deferred(seedID(3), "other", "x")
		seed(t, root, other)

		got, err := Delete(root, "", []string{rootID, rootID, repeatID})
		if err != nil {
			t.Fatal(err)
		}
		if got.Groups != 1 || got.Files != 2 || len(got.AlreadyGone)+len(got.Failed) != 0 {
			t.Errorf("result = %+v, want 1 group and 2 files", got)
		}
		wantFiles(t, root, map[string]string{other.ID + ".md": snapshot(t, root)[other.ID+".md"]}, 1)
	})
	t.Run("id of another kind", func(t *testing.T) {
		root := t.TempDir()
		seed(t, root, def, learn)
		before := snapshot(t, root)
		_, err := Delete(root, KindDeferred, []string{def.ID, learn.ID})
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("err = %v, want ErrInvalid", err)
		}
		wantFiles(t, root, before, 2)
	})
	t.Run("kind filter accepts its own kind", func(t *testing.T) {
		root := t.TempDir()
		seed(t, root, def, learn)
		got, err := Delete(root, KindLearning, []string{learn.ID})
		if err != nil || got.Groups != 1 || got.Files != 1 {
			t.Errorf("result = %+v, err = %v", got, err)
		}
		wantFiles(t, root, map[string]string{def.ID + ".md": snapshot(t, root)[def.ID+".md"]}, 1)
	})
	t.Run("id with no file goes to AlreadyGone and the others continue", func(t *testing.T) {
		root := t.TempDir()
		seed(t, root, def)
		got, err := Delete(root, "", []string{seedID(8), def.ID})
		if err != nil {
			t.Fatal(err)
		}
		if got.Groups != 1 || got.Files != 1 || !slices.Equal(got.AlreadyGone, []string{seedID(8)}) {
			t.Errorf("result = %+v", got)
		}
		wantFiles(t, root, nil, 0)
	})
}

func TestDelete_RepeatIDClosesTheWholeGroup(t *testing.T) {
	root := t.TempDir()
	rootID, repeatID := seedGroup(t, root, 1, 2, "k")
	seed(t, root, deferred(seedID(3), "other", "x"))

	got, err := Delete(root, "", []string{repeatID})
	if err != nil {
		t.Fatal(err)
	}
	if got.Groups != 1 || got.Files != 2 {
		t.Errorf("result = %+v, want 1 group and 2 files", got)
	}
	files := snapshot(t, root)
	if _, ok := files[rootID+".md"]; ok || len(files) != 1 {
		t.Errorf("files after the delete: %v, want only the other item", files)
	}
}

func TestDelete_FailedRepeatKeepsTheRootItem(t *testing.T) {
	root := t.TempDir()
	rootID, repeatID := seedGroup(t, root, 1, 2, "k")
	boom := errors.New("permission denied")
	setRemoveFile(t, func(path string) error {
		if strings.HasSuffix(path, repeatID+".md") {
			return &fs.PathError{Op: "remove", Path: path, Err: boom}
		}
		return os.Remove(path)
	})

	got, err := Delete(root, "", []string{rootID})
	if err != nil {
		t.Fatal(err)
	}
	if got.Groups != 0 || got.Files != 0 || len(got.Failed) != 1 || got.Failed[0].ID != rootID {
		t.Fatalf("result = %+v, want one failure for %s", got, rootID)
	}
	if !strings.Contains(got.Failed[0].Error, repeatID+".md") || !strings.Contains(got.Failed[0].Error, "permission denied") {
		t.Errorf("failure text = %q", got.Failed[0].Error)
	}
	if !errors.Is(got.Failed[0].Err, ErrWrite) || errors.Is(got.Failed[0].Err, ErrRefused) {
		t.Errorf("failure = %v, want the class ErrWrite", got.Failed[0].Err)
	}
	if strings.Contains(got.Failed[0].Error, root) {
		t.Errorf("failure text holds the path of the system: %q", got.Failed[0].Error)
	}

	groups := mustList(t, root, "")
	if got := groupIDs(groups); !reflect.DeepEqual(got, [][]string{{rootID, repeatID}}) {
		t.Errorf("List = %v, want the whole group", got)
	}
}

func TestDelete_FailedRootKeepsTheOthers(t *testing.T) {
	root := t.TempDir()
	a, b := deferred(seedID(1), "a", "x"), deferred(seedID(2), "b", "y")
	seed(t, root, a, b)
	setRemoveFile(t, func(path string) error {
		if strings.HasSuffix(path, a.ID+".md") {
			return errors.New("busy")
		}
		return os.Remove(path)
	})

	got, err := Delete(root, "", []string{a.ID, b.ID})
	if err != nil {
		t.Fatal(err)
	}
	if got.Groups != 1 || got.Files != 1 || len(got.Failed) != 1 || got.Failed[0].ID != a.ID {
		t.Errorf("result = %+v", got)
	}
	if files := snapshot(t, root); len(files) != 1 || files[a.ID+".md"] == "" {
		t.Errorf("files = %v, want only %s", files, a.ID)
	}
}

// ---------------------------------------------------------------------------
// One input rule for List, Get, Save and Delete
// ---------------------------------------------------------------------------

// regularFiles is snapshot without the entries that are not regular files.
func regularFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	entries, err := os.ReadDir(Dir(root))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(Dir(root), e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(raw)
	}
	return out
}

func TestChange_RefusedFilesGiveTheTextOfCheckFile(t *testing.T) {
	outside := func(t *testing.T, root string) string {
		p := filepath.Join(root, "outside.md")
		raw, err := deferred("", "o", "x").Render()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	rows := []struct {
		name  string
		plant func(t *testing.T, root, name string)
		text  string
	}{
		{"symlink", func(t *testing.T, root, name string) {
			if err := os.MkdirAll(Dir(root), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside(t, root), filepath.Join(Dir(root), name)); err != nil {
				t.Fatal(err)
			}
		}, "is a symlink"},
		{"directory", func(t *testing.T, root, name string) {
			if err := os.MkdirAll(filepath.Join(Dir(root), name), 0o755); err != nil {
				t.Fatal(err)
			}
		}, "is a directory"},
		{"oversize file", func(t *testing.T, root, name string) {
			seedRaw(t, root, name, []byte("---\nkind: deferred\nkey: k\n---\n"+strings.Repeat("x", FileMaxBytes)))
		}, "larger than the limit"},
		{"bad header", func(t *testing.T, root, name string) {
			seedRaw(t, root, name, []byte("---\nkind: nothing\nkey: k\n---\nb\n"))
		}, "unknown kind"},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			root := t.TempDir()
			id := seedID(5)
			r.plant(t, root, id+".md")

			_, checkErr := CheckFile(root, id+".md")
			if checkErr == nil || !strings.Contains(checkErr.Error(), r.text) {
				t.Fatalf("CheckFile = %v, want text %q", checkErr, r.text)
			}
			text := checkErr.Error()
			before := regularFiles(t, root)

			_, warnings, err := List(root, "")
			if err != nil || !slices.Contains(warnings, text) {
				t.Errorf("List: warnings %q, err %v, want %q", warnings, err, text)
			}
			if _, err := Get(root, id); !errors.Is(err, ErrRefused) || errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), text) {
				t.Errorf("Get: err = %v, want ErrRefused with %q", err, text)
			}
			if _, err := Save(root, id, "v", "body", nil); !errors.Is(err, ErrRefused) || errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), text) {
				t.Errorf("Save: err = %v, want ErrRefused with %q", err, text)
			}
			del, err := Delete(root, "", []string{id})
			if err != nil {
				t.Fatalf("Delete: %v", err)
			}
			if len(del.Failed) != 1 || del.Failed[0].ID != id || del.Failed[0].Error != text || !errors.Is(del.Failed[0].Err, ErrRefused) ||
				del.Groups != 0 || del.Files != 0 || del.IDs != nil {
				t.Errorf("Delete: result = %+v, want one failure with %q", del, text)
			}

			// Nothing changed, and the target of a symlink is still there.
			after := regularFiles(t, root)
			for name, raw := range before {
				if after[name] != raw {
					t.Errorf("%s changed", name)
				}
			}
			if _, err := os.Lstat(filepath.Join(Dir(root), id+".md")); err != nil {
				t.Errorf("the refused path is gone: %v", err)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Parallel calls
// ---------------------------------------------------------------------------

func TestSave_ParallelSavesOfOneVersionWinOnce(t *testing.T) {
	root := t.TempDir()
	it := deferred(seedID(1), "k", "old")
	seed(t, root, it)
	v := mustGet(t, root, it.ID)

	const n = 8
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		ok, stale int
	)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := Save(root, it.ID, v.Version, "text "+string(rune('a'+i)), nil)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				ok++
			case errors.Is(err, ErrChanged):
				stale++
			default:
				t.Errorf("err = %v", err)
			}
		}()
	}
	wg.Wait()
	if ok != 1 || stale != n-1 {
		t.Errorf("%d saves won and %d were stale, want 1 and %d", ok, stale, n-1)
	}
}

func TestDelete_ThenGetIsGone(t *testing.T) {
	root := t.TempDir()
	it := deferred(seedID(1), "k", "x")
	seed(t, root, it)
	if _, err := Delete(root, "", []string{it.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := Get(root, it.ID); !errors.Is(err, ErrGone) {
		t.Errorf("Get: err = %v, want ErrGone", err)
	}
	if _, err := Save(root, it.ID, "v", "b", nil); !errors.Is(err, ErrGone) {
		t.Errorf("Save: err = %v, want ErrGone", err)
	}
}

func TestUniqueIDs(t *testing.T) {
	if got := UniqueIDs([]string{"b", "a", "b", "a", "c"}); !reflect.DeepEqual(got, []string{"b", "a", "c"}) {
		t.Errorf("UniqueIDs = %v, want the first use of each id in order", got)
	}
}
