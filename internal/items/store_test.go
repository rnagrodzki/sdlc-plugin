package items

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/history"
)

// testNow is the time of a Create call that comes after the seeded files.
var testNow = time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)

// seedID returns a valid item id; a higher n is a later item.
func seedID(n int) string {
	return fmt.Sprintf("20261213T101500Z-%06x", n)
}

// seed writes each item to its file, with no help of Create.
func seed(t *testing.T, root string, list ...Item) {
	t.Helper()
	for _, it := range list {
		raw, err := it.Render()
		if err != nil {
			t.Fatal(err)
		}
		seedRaw(t, root, it.ID+".md", raw)
	}
}

func seedRaw(t *testing.T, root, name string, raw []byte) {
	t.Helper()
	if err := os.MkdirAll(Dir(root), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(Dir(root), name), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func deferred(id, key, body string) Item {
	return Item{ID: id, Kind: KindDeferred, Key: key, Created: "2026-12-13T10:15:00Z", Body: body}
}

// snapshot returns the content of each file of the item directory.
func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	entries, err := os.ReadDir(Dir(root))
	if errors.Is(err, fs.ErrNotExist) {
		return out
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(Dir(root), e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(raw)
	}
	return out
}

// wantFiles checks the number of files, and that no file of before changed.
func wantFiles(t *testing.T, root string, before map[string]string, want int) {
	t.Helper()
	after := snapshot(t, root)
	if len(after) != want {
		t.Errorf("the directory holds %d files, want %d", len(after), want)
	}
	for name, raw := range before {
		if after[name] != raw {
			t.Errorf("%s changed:\n got: %q\nwant: %q", name, after[name], raw)
		}
	}
}

func mustCreate(t *testing.T, root string, in Item, now time.Time) Created {
	t.Helper()
	c, err := Create(root, in, now)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	return c
}

func mustList(t *testing.T, root, kind string) []Group {
	t.Helper()
	groups, warnings, err := List(root, kind)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("List gives warnings: %q", warnings)
	}
	return groups
}

// groupIDs returns the ids of each group, the root item first.
func groupIDs(groups []Group) [][]string {
	var out [][]string
	for _, g := range groups {
		ids := []string{g.Root.ID}
		for _, r := range g.Repeats {
			ids = append(ids, r.ID)
		}
		out = append(out, ids)
	}
	return out
}

// setRandom makes randomPart return parts in order, and the last one again
// after the end of the list. It returns the number of calls.
func setRandom(t *testing.T, parts ...string) *int {
	t.Helper()
	old, calls := randomPart, 0
	randomPart = func() (string, error) {
		p := parts[min(calls, len(parts)-1)]
		calls++
		return p, nil
	}
	t.Cleanup(func() { randomPart = old })
	return &calls
}

// ---------------------------------------------------------------------------
// Create: the repeat table
// ---------------------------------------------------------------------------

func TestCreate_NewRoot(t *testing.T) {
	root := t.TempDir()
	// The same key with another kind is not a repeat.
	learning := deferred(seedID(1), "lint-fail", "line 1")
	learning.Kind = KindLearning
	seed(t, root, learning)
	before := snapshot(t, root)

	in := exampleItem()
	in.ID, in.Parent, in.Key = "", testParent, "lint-fail"
	c := mustCreate(t, root, in, testNow)

	wantFiles(t, root, before, 2)
	if !c.New || c.GroupID != c.Item.ID || c.Item.Parent != "" || len(c.Warnings) != 0 {
		t.Errorf("Created = %+v", c)
	}
	if !ValidID(c.Item.ID) || !strings.HasPrefix(c.Item.ID, "20261214T090000Z-") {
		t.Errorf("id = %q", c.Item.ID)
	}
	want := in
	want.ID, want.Parent = c.Item.ID, ""
	if c.Item != want {
		t.Errorf("Item\n got: %+v\nwant: %+v", c.Item, want)
	}
	onDisk, err := CheckFile(root, c.Item.ID+".md")
	if err != nil {
		t.Fatal(err)
	}
	if onDisk != c.Item {
		t.Errorf("the file differs from the result\n got: %+v\nwant: %+v", onDisk, c.Item)
	}
	info, err := os.Stat(filepath.Join(Dir(root), c.Item.ID+".md"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Errorf("mode = %v, want 0644", info.Mode().Perm())
	}
}

func TestCreate_CreatedComesFromNowWhenEmpty(t *testing.T) {
	in := deferred("", "k", "b")
	in.Created = ""
	c := mustCreate(t, t.TempDir(), in, testNow.In(time.FixedZone("x", 3600)))
	if c.Item.Created != "2026-12-14T09:00:00Z" {
		t.Errorf("Created = %q", c.Item.Created)
	}
	if !strings.HasPrefix(c.Item.ID, "20261214T090000Z-") {
		t.Errorf("id = %q, want UTC", c.Item.ID)
	}
}

func TestCreate_RepeatHoldsOnlyNewLines(t *testing.T) {
	root := t.TempDir()
	// Two roots with the key: the oldest one gets the repeat. Line 2 is in an
	// earlier repeat, so the lines of the whole group count.
	repeat := deferred(seedID(2), "lint-fail", "- line 2")
	repeat.Parent = seedID(1)
	seed(t, root,
		deferred(seedID(1), "lint-fail", "line 1"),
		repeat,
		deferred(seedID(3), "lint-fail", "other"))
	before := snapshot(t, root)

	c := mustCreate(t, root, deferred("", "lint-fail", "line 1\n\nline 2\n- line 3\n  line 3\nline 4"), testNow)

	wantFiles(t, root, before, 4)
	if !c.New || c.GroupID != seedID(1) || c.Item.Parent != seedID(1) {
		t.Errorf("Created = %+v", c)
	}
	if want := "- line 3\nline 4"; c.Item.Body != want {
		t.Errorf("body = %q, want %q", c.Item.Body, want)
	}
	if got := groupIDs(mustList(t, root, "")); !reflect.DeepEqual(got,
		[][]string{{seedID(1), seedID(2), c.Item.ID}, {seedID(3)}}) {
		t.Errorf("groups = %v", got)
	}
}

func TestCreate_NoNewLine(t *testing.T) {
	root := t.TempDir()
	seed(t, root, deferred(seedID(1), "lint-fail", "line 1\nline 2"))
	before := snapshot(t, root)

	c := mustCreate(t, root, deferred("", "lint-fail", "- line 2\n\nline 1 "), testNow)

	wantFiles(t, root, before, 1)
	if c.New || c.GroupID != seedID(1) || c.Item.ID != seedID(1) || c.Item.Body != "line 1\nline 2" {
		t.Errorf("Created = %+v", c)
	}
}

func TestCreate_NeedsDirectionSameFile(t *testing.T) {
	withFile := func(id, key, body, file, reason string) Item {
		it := deferred(id, key, body)
		it.File, it.Reason = file, reason
		return it
	}
	seeded := withFile(seedID(1), "first", "line 1", "a.go", history.ReasonNeedsDirection)

	rows := []struct {
		name      string
		in        Item
		wantFiles int
		wantRoot  bool // the new text goes to the seeded group
	}{
		{"new line", withFile("", "second", "line 1\nline 2", "a.go", history.ReasonNeedsDirection), 2, true},
		{"no new line", withFile("", "second", "line 1", "a.go", history.ReasonNeedsDirection), 1, true},
		{"other file", withFile("", "second", "line 1", "b.go", history.ReasonNeedsDirection), 2, false},
		{"other reason", withFile("", "second", "line 1", "a.go", history.ReasonBelowThreshold), 2, false},
		{"no file", withFile("", "second", "line 1", "", history.ReasonNeedsDirection), 2, false},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			root := t.TempDir()
			seed(t, root, seeded)
			before := snapshot(t, root)
			c := mustCreate(t, root, r.in, testNow)
			wantFiles(t, root, before, r.wantFiles)
			if got := c.GroupID == seedID(1); got != r.wantRoot {
				t.Errorf("GroupID = %q, want the seeded group: %v", c.GroupID, r.wantRoot)
			}
			if c.New != (r.wantFiles == 2) {
				t.Errorf("New = %v", c.New)
			}
		})
	}

	t.Run("key wins over file", func(t *testing.T) {
		root := t.TempDir()
		seed(t, root, seeded, withFile(seedID(2), "second", "x", "b.go", history.ReasonNeedsDirection))
		c := mustCreate(t, root, withFile("", "second", "y", "a.go", history.ReasonNeedsDirection), testNow)
		if c.GroupID != seedID(2) {
			t.Errorf("GroupID = %q, want %q", c.GroupID, seedID(2))
		}
	})
}

func TestCreate_MaxFiles(t *testing.T) {
	root := t.TempDir()
	for n := range MaxFiles - 1 {
		seed(t, root, deferred(seedID(n), fmt.Sprintf("seed-%d", n), "b"))
	}
	mustCreate(t, root, deferred("", "last", "b"), testNow)

	_, err := Create(root, deferred("", "one-more", "b"), testNow)
	if !errors.Is(err, ErrFull) {
		t.Fatalf("err = %v, want ErrFull", err)
	}
	if !strings.Contains(err.Error(), "5000 files, the limit is 5000") {
		t.Errorf("the error does not name the count and the limit: %v", err)
	}
	// A repeat with new text is a new file too. Text that is there needs none.
	if _, err := Create(root, deferred("", "last", "c"), testNow); !errors.Is(err, ErrFull) {
		t.Errorf("repeat: err = %v, want ErrFull", err)
	}
	if c := mustCreate(t, root, deferred("", "last", "b"), testNow); c.New {
		t.Error("New = true for a text that is there")
	}
	if entries, _ := os.ReadDir(Dir(root)); len(entries) != MaxFiles {
		t.Errorf("the directory holds %d files, want %d", len(entries), MaxFiles)
	}
}

func TestCreate_InvalidInput(t *testing.T) {
	rows := []struct {
		name string
		edit func(*Item)
	}{
		{"empty key", func(i *Item) { i.Key = "" }},
		{"blank key", func(i *Item) { i.Key = " \n" }},
		{"empty body", func(i *Item) { i.Body = "" }},
		{"blank body", func(i *Item) { i.Body = " \n\n" }},
		{"unknown kind", func(i *Item) { i.Kind = "other" }},
		{"unknown priority", func(i *Item) { i.Priority = "urgent" }},
		// Each character takes 10 bytes in the YAML header.
		{"header over the file limit", func(i *Item) {
			long := strings.Repeat("\U0001F600", LineMaxRunes)
			i.Key, i.Run, i.Branch, i.Source, i.Severity, i.File, i.Reason = long, long, long, long, long, long, long
			i.Body = strings.Repeat("x", BodyMaxBytes)
		}},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			root := t.TempDir()
			in := exampleItem()
			r.edit(&in)
			if _, err := Create(root, in, testNow); !errors.Is(err, ErrInvalid) {
				t.Errorf("err = %v, want ErrInvalid", err)
			}
			wantFiles(t, root, nil, 0)
		})
	}
}

func TestCreate_DirectoryFailures(t *testing.T) {
	t.Run("cannot be listed", func(t *testing.T) {
		root := t.TempDir()
		dir := Dir(root)
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dir, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Create(root, exampleItem(), testNow); !errors.Is(err, ErrRead) {
			t.Errorf("err = %v, want ErrRead", err)
		}
		if raw, err := os.ReadFile(dir); err != nil || string(raw) != "x" {
			t.Errorf("the file at the directory path changed: %q, %v", raw, err)
		}
	})
	t.Run("cannot be created", func(t *testing.T) {
		root := t.TempDir()
		dir := Dir(root)
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			t.Fatal(err)
		}
		// A link with no target reads as a missing directory.
		if err := os.Symlink(filepath.Join(root, "gone"), dir); err != nil {
			t.Fatal(err)
		}
		if _, err := Create(root, exampleItem(), testNow); !errors.Is(err, ErrWrite) {
			t.Errorf("err = %v, want ErrWrite", err)
		}
		if _, err := os.Lstat(filepath.Join(root, "gone")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("Create made the target of the link: %v", err)
		}
		wantFiles(t, root, nil, 0)
	})
}

func TestCreate_WriteFailure(t *testing.T) {
	boom := errors.New("disk is full")

	t.Run("part of the file is removed", func(t *testing.T) {
		root := t.TempDir()
		seed(t, root, deferred(seedID(1), "lint-fail", "line 1"))
		before := snapshot(t, root)

		old := writeData
		t.Cleanup(func() { writeData = old })
		wrote := false
		writeData = func(f *os.File, data []byte) error {
			if err := old(f, data[:10]); err != nil {
				return err
			}
			_, err := os.Stat(f.Name())
			wrote = err == nil
			return boom
		}

		_, err := Create(root, deferred("", "lint-fail", "line 2"), testNow)
		if !errors.Is(err, ErrWrite) || !errors.Is(err, boom) {
			t.Errorf("err = %v, want ErrWrite and the cause", err)
		}
		if !wrote {
			t.Error("the test wrote no part of the file")
		}
		wantFiles(t, root, before, 1)
	})

	t.Run("no retry", func(t *testing.T) {
		old, calls := createFile, 0
		t.Cleanup(func() { createFile = old })
		createFile = func(string, []byte) error { calls++; return boom }
		root := t.TempDir()
		if _, err := Create(root, exampleItem(), testNow); !errors.Is(err, ErrWrite) {
			t.Errorf("err = %v, want ErrWrite", err)
		}
		if calls != 1 {
			t.Errorf("createFile ran %d times, want 1", calls)
		}
		wantFiles(t, root, nil, 0)
	})
}

// ---------------------------------------------------------------------------
// Create: file names
// ---------------------------------------------------------------------------

func TestCreate_NameExists(t *testing.T) {
	t.Run("same random part 2 times", func(t *testing.T) {
		root := t.TempDir()
		calls := setRandom(t, "aaaaaa", "aaaaaa", "aaaaaa", "bbbbbb")
		mustCreate(t, root, deferred("", "a", "b"), testNow)
		before := snapshot(t, root)
		c := mustCreate(t, root, deferred("", "b", "b"), testNow)
		if c.Item.ID != "20261214T090000Z-bbbbbb" || *calls != 4 {
			t.Errorf("id = %q after %d random parts", c.Item.ID, *calls)
		}
		wantFiles(t, root, before, 2)
	})
	t.Run("same random part 5 times", func(t *testing.T) {
		root := t.TempDir()
		calls := setRandom(t, "aaaaaa")
		mustCreate(t, root, deferred("", "a", "b"), testNow)
		before := snapshot(t, root)
		if _, err := Create(root, deferred("", "b", "b"), testNow); !errors.Is(err, ErrWrite) {
			t.Errorf("err = %v, want ErrWrite", err)
		}
		if *calls != 6 {
			t.Errorf("%d random parts, want 1 for the first item and 5 tries", *calls)
		}
		wantFiles(t, root, before, 1)
	})
}

func TestCreate_Parallel(t *testing.T) {
	const n = 50
	run := func(t *testing.T, root string, item func(i int) Item) {
		t.Helper()
		var wg sync.WaitGroup
		errs := make([]error, n)
		for i := range n {
			wg.Go(func() { _, errs[i] = Create(root, item(i), testNow) })
		}
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
		wantFiles(t, root, nil, n)
	}

	t.Run("different keys", func(t *testing.T) {
		root := t.TempDir()
		run(t, root, func(i int) Item { return deferred("", fmt.Sprintf("key-%d", i), "b") })
		if got := len(mustList(t, root, "")); got != n {
			t.Errorf("%d groups, want %d", got, n)
		}
	})
	t.Run("one key", func(t *testing.T) {
		root := t.TempDir()
		run(t, root, func(i int) Item { return deferred("", "key", fmt.Sprintf("line %d", i)) })
		groups := mustList(t, root, "")
		if len(groups) != 1 || len(groups[0].Repeats) != n-1 {
			t.Errorf("groups = %v, want one group with %d repeats", groupIDs(groups), n-1)
		}
	})
}

func TestCreate_LongKeys(t *testing.T) {
	root := t.TempDir()
	same := strings.Repeat("k", LineMaxRunes)
	first := mustCreate(t, root, deferred("", same+"-one", "line 1"), testNow)
	second := mustCreate(t, root, deferred("", same+"-two", "line 2"), testNow.Add(time.Second))
	if second.GroupID != first.Item.ID || !second.New || second.Item.Body != "line 2" {
		t.Errorf("Created = %+v, want a repeat of %s", second, first.Item.ID)
	}
	if got := Find(mustList(t, root, ""), same+"-three"); len(got) != 1 {
		t.Errorf("Find gives %d groups for a long key, want 1", len(got))
	}
}

// ---------------------------------------------------------------------------
// Create: mask and size
// ---------------------------------------------------------------------------

func TestCreate_MasksHeaderAndBody(t *testing.T) {
	setHome(t, "/opt/hidden-home")

	// One secret for each kind of the mask. secret is the part that must not
	// be on disk.
	rows := []struct{ name, text, secret string }{
		{"bearer", "Authorization: bearer " + fake("", "a1B2", 6), "a1B2"},
		{"jwt", "t=" + "eyJ" + "hbGciOiJIUzI1NiJ9" + "." + "eyJzdWIiOiJ4In0" + "." + "c2lnNA", "zdWIiOiJ4"},
		{"cookie", "cookie: sid=" + fake("", "aB12", 3), "aB12"},
		{"cloud id", "cloudid=" + "0a1b2c3d-4e5f-6a7b-8c9d-0e1f2a3b4c5d", "4e5f-6a7b"},
		{"email", "mail jo.doe@example.com now", "jo.doe"},
		{"private key", keyBegin + " AbCdEfGh " + keyEnd, "AbCdEfGh"},
		{"url", "git clone https://jo:hunter2@github.com/x/y.git", "hunter2"},
		{"github token", "t " + fake("ghp_", "a1B2", 9), "a1B2"},
		{"github pat", "t " + fake("github_pat_", "a1B2", 9), "a1B2"},
		{"sk token", "t " + fake("sk-", "a1B2", 9), "a1B2"},
		{"slack token", "t " + fake("xoxb-", "a1B2", 5), "a1B2"},
		{"aws key", "t " + "AKIA" + "ABCDEFGH12345678", "ABCDEFGH"},
		{"secret value", "client_secret=s3cr3tvalue", "s3cr3tvalue"},
		{"home folder", "open /Users/jodoe/app/x.go", "jodoe"},
		{"process home", "open /opt/hidden-home/app/x.go", "hidden-home"},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			root := t.TempDir()
			in := Item{
				Kind: KindDeferred, Key: r.text, Run: r.text, Branch: r.text, Created: r.text, Source: r.text,
				Severity: r.text, File: r.text, Reason: r.text, Body: "before\n" + r.text + "\nafter",
			}
			c := mustCreate(t, root, in, testNow)

			// A repeat writes its own body, so it needs the mask too.
			in.Body += "\nagain " + r.text
			rep := mustCreate(t, root, in, testNow.Add(time.Second))
			if rep.GroupID != c.Item.ID || !rep.New {
				t.Errorf("the masked key does not find the root: %+v", rep)
			}
			for name, raw := range snapshot(t, root) {
				if strings.Contains(raw, r.secret) {
					t.Errorf("%s holds %q:\n%s", name, r.secret, raw)
				}
			}
			if c.Item.Body != MaskText(c.Item.Body) || !strings.HasPrefix(c.Item.Body, "before\n") {
				t.Errorf("body = %q", c.Item.Body)
			}
		})
	}

	t.Run("refused input", func(t *testing.T) {
		in := exampleItem()
		in.Kind = fake("ghp_", "a1B2", 9)
		_, err := Create(t.TempDir(), in, testNow)
		if !errors.Is(err, ErrInvalid) || strings.Contains(err.Error(), "a1B2") {
			t.Errorf("err = %v, want ErrInvalid with no token", err)
		}
	})
}

func TestCreate_TruncatesBody(t *testing.T) {
	var sb strings.Builder
	for i := 0; sb.Len() < BodyMaxBytes+8000; i++ {
		fmt.Fprintf(&sb, "line %d\n", i)
	}
	rows := []struct {
		name, body string
		files      int // after enough equal calls
	}{
		// The second call stores the lines that the first one cut.
		{"many lines", sb.String(), 2},
		// The full line never fits, so a repeat adds nothing.
		{"one line", strings.Repeat("x", BodyMaxBytes+1), 1},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			root := t.TempDir()
			c := mustCreate(t, root, deferred("", "k", r.body), testNow)
			if len(c.Item.Body) > BodyMaxBytes || !strings.HasSuffix(c.Item.Body, truncateMarker) {
				t.Errorf("body has %d bytes and ends with %q", len(c.Item.Body), c.Item.Body[len(c.Item.Body)-40:])
			}
			if len(c.Warnings) != 1 || !strings.Contains(c.Warnings[0], "32768 bytes") {
				t.Errorf("warnings = %q", c.Warnings)
			}
			for i := range 4 {
				c = mustCreate(t, root, deferred("", "k", r.body), testNow.Add(time.Duration(i+1)*time.Second))
			}
			if c.New {
				t.Error("the same text still writes a file after 5 calls")
			}
			wantFiles(t, root, nil, r.files)
		})
	}
}

func TestCreate_NewLineAfterTheLimitIsKept(t *testing.T) {
	root := t.TempDir()
	long := strings.Repeat("0123456789\n", 10) + strings.Repeat("y\n", BodyMaxBytes)
	mustCreate(t, root, deferred("", "k", "0123456789\ny"), testNow)
	c := mustCreate(t, root, deferred("", "k", long+"the end"), testNow.Add(time.Second))
	if c.Item.Body != "the end" || !c.New || len(c.Warnings) != 0 {
		t.Errorf("Created = %+v, want a repeat with the last line", c)
	}
}

// ---------------------------------------------------------------------------
// CheckFile and List
// ---------------------------------------------------------------------------

// itemOfSize returns an item whose file has exactly size bytes.
func itemOfSize(t *testing.T, id string, size int) Item {
	t.Helper()
	it := deferred(id, "size-"+id, "x")
	raw, err := it.Render()
	if err != nil {
		t.Fatal(err)
	}
	it.Body = strings.Repeat("x", size-len(raw)+1)
	return it
}

func TestList_SkipsBadFilesWithTheTextOfCheckFile(t *testing.T) {
	root := t.TempDir()
	good, exact := deferred(seedID(1), "good", "b"), itemOfSize(t, seedID(2), FileMaxBytes)
	seed(t, root, good, exact, itemOfSize(t, seedID(3), FileMaxBytes+1))

	token := fake("ghp_", "a1B2", 9)
	seedRaw(t, root, seedID(4)+".md", []byte("no header\n"))
	seedRaw(t, root, seedID(5)+".md", []byte("---\nkind: "+token+"\nkey: k\n---\nb\n"))
	seedRaw(t, root, "notes.md", []byte("x"))
	seedRaw(t, root, token+".md", []byte("x"))
	if err := os.Mkdir(filepath.Join(Dir(root), seedID(6)+".md"), 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside.md")
	raw, err := good.Render()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(Dir(root), seedID(7)+".md")); err != nil {
		t.Fatal(err)
	}

	groups, warnings, err := List(root, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := groupIDs(groups); !reflect.DeepEqual(got, [][]string{{good.ID}, {exact.ID}}) {
		t.Errorf("groups = %v, want the two good files", got)
	}

	bad := []struct{ name, text string }{
		{seedID(3) + ".md", "larger than the limit of 65536 bytes"},
		{seedID(4) + ".md", "no header"},
		{seedID(5) + ".md", "unknown kind"},
		{seedID(6) + ".md", "is a directory"},
		{seedID(7) + ".md", "is a symlink"},
		{token + ".md", "file name"},
		{"notes.md", "file name"},
	}
	if len(warnings) != len(bad) {
		t.Errorf("%d warnings, want %d: %q", len(warnings), len(bad), warnings)
	}
	for _, b := range bad {
		_, err := CheckFile(root, b.name)
		if err == nil {
			t.Errorf("CheckFile(%s) accepts the file", b.name)
			continue
		}
		if !strings.Contains(err.Error(), b.text) || !strings.Contains(err.Error(), MaskLine(b.name)) {
			t.Errorf("CheckFile(%s) = %q, want the file name and %q", b.name, err, b.text)
		}
		if strings.Contains(err.Error(), "a1B2") {
			t.Errorf("the text holds the token: %q", err)
		}
		if !slices.Contains(warnings, err.Error()) {
			t.Errorf("no warning with the text %q in %q", err, warnings)
		}
	}
}

func TestCheckFile_NamesOutsideTheDirectory(t *testing.T) {
	root := t.TempDir()
	seed(t, root, deferred(seedID(1), "k", "b"))
	for _, name := range []string{"", ".md", seedID(1), "../items/" + seedID(1) + ".md", filepath.Join(Dir(root), seedID(1)+".md")} {
		if _, err := CheckFile(root, name); err == nil || !strings.Contains(err.Error(), "file name") {
			t.Errorf("CheckFile(%q) = %v, want an error about the file name", name, err)
		}
	}
}

func TestCheckFile_MissingFile(t *testing.T) {
	_, err := CheckFile(t.TempDir(), seedID(1)+".md")
	if !errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrRead) {
		t.Errorf("err = %v, want fs.ErrNotExist and not ErrRead", err)
	}
}

func TestList_Directory(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		if groups := mustList(t, t.TempDir(), ""); len(groups) != 0 {
			t.Errorf("groups = %v", groups)
		}
	})
	t.Run("cannot be read", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Dir(Dir(root)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(Dir(root), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := List(root, ""); !errors.Is(err, ErrRead) {
			t.Errorf("err = %v, want ErrRead", err)
		}
	})
}

func TestList_Groups(t *testing.T) {
	item := func(n int, key string, parent int) Item {
		it := deferred(seedID(n), key, fmt.Sprintf("text %d", n))
		if parent > 0 {
			it.Parent = seedID(parent)
		}
		return it
	}
	learning := func(it Item) Item { it.Kind = KindLearning; return it }

	rows := []struct {
		name, kind string
		list       []Item
		want       [][]int
	}{
		{"two roots with the same key", "", []Item{item(2, "k", 0), item(1, "k", 0)}, [][]int{{1}, {2}}},
		{"repeats, oldest first", "", []Item{item(1, "k", 0), item(4, "k", 1), item(2, "x", 0), item(3, "k", 1)}, [][]int{{1, 3, 4}, {2}}},
		{"no parent on disk", "", []Item{item(1, "k", 0), item(3, "k", 9), item(4, "k", 9)}, [][]int{{1}, {3}, {4}}},
		{"repeat of a repeat", "", []Item{item(1, "k", 0), item(2, "k", 1), item(3, "k", 2)}, [][]int{{1, 2, 3}}},
		{"parent of the other kind", "", []Item{learning(item(1, "k", 0)), item(2, "k", 1)}, [][]int{{1}, {2}}},
		{"circle of parents", "", []Item{item(1, "k", 3), item(2, "k", 3), item(3, "k", 2), item(4, "k", 4)}, [][]int{{2, 1, 3}, {4}}},
		{"kind deferred", KindDeferred, []Item{item(1, "k", 0), learning(item(2, "k", 0))}, [][]int{{1}}},
		{"kind learning", KindLearning, []Item{item(1, "k", 0), learning(item(2, "k", 0))}, [][]int{{2}}},
		{"both kinds", "", []Item{item(1, "k", 0), learning(item(2, "k", 0))}, [][]int{{1}, {2}}},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			root := t.TempDir()
			seed(t, root, r.list...)
			var want [][]string
			for _, g := range r.want {
				var ids []string
				for _, n := range g {
					ids = append(ids, seedID(n))
				}
				want = append(want, ids)
			}
			if got := groupIDs(mustList(t, root, r.kind)); !reflect.DeepEqual(got, want) {
				t.Errorf("groups\n got: %v\nwant: %v", got, want)
			}
		})
	}
}

func TestScanMax_KeepsTheOldestFiles(t *testing.T) {
	root := t.TempDir()
	for n := 4; n >= 1; n-- {
		seed(t, root, deferred(seedID(n), fmt.Sprintf("k%d", n), "b"))
	}
	want := [][]string{{seedID(1)}, {seedID(2)}, {seedID(3)}}

	list, err := scanMax(root, "", 3)
	if err != nil {
		t.Fatal(err)
	}
	if got := groupIDs(list.Groups); !reflect.DeepEqual(got, want) {
		t.Errorf("groups = %v, want %v", got, want)
	}
	if len(list.Warnings) != 1 || !strings.Contains(list.Warnings[0], "4 files") || !strings.Contains(list.Warnings[0], "oldest 3 files") {
		t.Errorf("warnings = %q, want one that names 4 and 3", list.Warnings)
	}

	list, err = scanMax(root, "", 4)
	if err != nil || len(list.Groups) != 4 || len(list.Warnings) != 0 {
		t.Errorf("at the maximum: %d groups, warnings %q, err %v", len(list.Groups), list.Warnings, err)
	}
}

func TestScanMax_OtherFileNeverPushesAnItemOut(t *testing.T) {
	root := t.TempDir()
	seed(t, root, deferred(seedID(1), "k", "b"))
	seedRaw(t, root, ".DS_Store", []byte("x")) // sorts before each item id
	list, err := scanMax(root, "", 1)
	if err != nil || len(list.Groups) != 1 || len(list.Warnings) != 1 {
		t.Errorf("%d groups, warnings %q, err %v", len(list.Groups), list.Warnings, err)
	}
}

// ---------------------------------------------------------------------------
// Find and Row
// ---------------------------------------------------------------------------

func TestFind(t *testing.T) {
	idKey := "20200101T000000Z-abcdef"
	oldID := "review-deferred-2026-12-13T10:15:00Z-1"
	groups := []Group{
		{Root: deferred(seedID(1), "same", "b"), Repeats: []Item{deferred(seedID(2), "same", "c")}},
		{Root: deferred(seedID(3), "same", "b")},
		{Root: deferred(seedID(4), idKey, "b")},
		{Root: deferred(seedID(5), oldID, "b")},
		{Root: deferred(seedID(6), MaskLine("mail jo@example.com"), "b")},
	}
	rows := []struct {
		name, in string
		want     []string
	}{
		{"id of a root", seedID(3), []string{seedID(3)}},
		{"id of a repeat", seedID(2), []string{seedID(1)}},
		{"key with the form of an id", idKey, nil},
		{"key of two roots", "same", []string{seedID(1), seedID(3)}},
		{"old id is a key", oldID, []string{seedID(5)}},
		{"key before the mask", "mail jo@example.com", []string{seedID(6)}},
		{"unknown key", "none", nil},
		{"empty", "", nil},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			var got []string
			for _, g := range Find(groups, r.in) {
				got = append(got, g.Root.ID)
			}
			if !slices.Equal(got, r.want) {
				t.Errorf("Find(%q) = %v, want %v", r.in, got, r.want)
			}
		})
	}
}

func TestGroup_Row(t *testing.T) {
	g := Group{Root: exampleItem(), Repeats: []Item{{Body: "Second."}, {Body: "Third."}}}
	want := history.DeferredIssue{
		ID:          testID,
		Created:     "2026-12-13T10:15:00Z",
		Source:      "received-review",
		Priority:    "medium",
		Description: "The retry does not stop after the last attempt.\n\nSecond.\n\nThird.",
		Status:      "open",
		Severity:    "medium",
		File:        "internal/tools/ship.go",
		Line:        120,
		Reason:      "needs-direction",
		Key:         "review-deferred-2026-12-13T10:15:00Z-1",
		Repeats:     2,
	}
	if got := g.Row(); got != want {
		t.Errorf("Row\n got: %+v\nwant: %+v", got, want)
	}
}

// TestCreate_PlanExample runs the example of the plan and compares the bytes.
func TestCreate_PlanExample(t *testing.T) {
	root := t.TempDir()
	first := deferred(testID, "lint-fail", "line 1\nline 2")
	seed(t, root, first)
	before := snapshot(t, root)
	setRandom(t, "b20c77")

	in := Item{Kind: KindDeferred, Key: "lint-fail", Body: "line 1\nline 2\nline 3"}
	mustCreate(t, root, in, testNow)

	wantFiles(t, root, before, 2)
	got, err := os.ReadFile(filepath.Join(Dir(root), "20261214T090000Z-b20c77.md"))
	if err != nil {
		t.Fatal(err)
	}
	want := []byte("---\nkind: deferred\nkey: lint-fail\nparent: " + testID +
		"\ncreated: \"2026-12-14T09:00:00Z\"\n---\nline 3\n")
	if !bytes.Equal(got, want) {
		t.Errorf("file\n got: %q\nwant: %q", got, want)
	}
}

// ---------------------------------------------------------------------------
// Scan, CreateNumbered and the file names
// ---------------------------------------------------------------------------

func TestScan_NamesEachSkippedFile(t *testing.T) {
	root := t.TempDir()
	seed(t, root, deferred(seedID(1), "k", "b"))
	seedRaw(t, root, FileName(seedID(2)), []byte("no header"))
	seedRaw(t, root, "notes.txt", []byte("x"))

	list, err := Scan(root, "")
	if err != nil || len(list.Groups) != 1 || len(list.Skipped) != 2 || len(list.Warnings) != 2 {
		t.Fatalf("list = %+v, err %v, want 1 group and 2 skipped files", list, err)
	}
	for i, name := range []string{FileName(seedID(2)), "notes.txt"} {
		s := list.Skipped[i]
		if s.Name != name || s.Unread || s.Text != list.Warnings[i] || !strings.Contains(s.Text, name) {
			t.Errorf("skipped[%d] = %+v, want the refused file %s with its warning", i, s, name)
		}
	}
}

func TestCreateNumbered(t *testing.T) {
	root := t.TempDir()
	in := Item{Kind: KindDeferred, Key: "p", Body: "one", File: "a.go", Reason: history.ReasonNeedsDirection}
	for i, want := range []struct {
		body, key string
		repeats   int
	}{{"one", "p-1", 0}, {"two", "p-2", 1}, {"three", "p-3", 2}} {
		// The second and the third call repeat the first item, and the key of a
		// repeat is not free.
		in.Body = want.body
		c, key, err := CreateNumbered(root, in, testNow)
		if err != nil || key != want.key || c.Item.Key != want.key || c.Repeats != want.repeats {
			t.Errorf("call %d: key %q, repeats %d, err %v, want key %q and %d repeats", i, key, c.Repeats, err, want.key, want.repeats)
		}
	}
}

// The key is there also after a failure, because the caller names it in the
// recovery text.
func TestCreateNumbered_KeyAfterAFailure(t *testing.T) {
	root := t.TempDir()
	seedRaw(t, root, "notes.txt", []byte("x"))
	if err := os.RemoveAll(Dir(root)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Dir(root), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, key, err := CreateNumbered(root, Item{Kind: KindDeferred, Key: "p", Body: "b"}, testNow)
	if key != "p-1" || !errors.Is(err, ErrRead) {
		t.Errorf("key %q, err %v, want p-1 and ErrRead", key, err)
	}
}

func TestIDFromName(t *testing.T) {
	id := seedID(1)
	if got, ok := IDFromName(FileName(id)); got != id || !ok {
		t.Errorf("IDFromName(FileName(%q)) = %q, %v", id, got, ok)
	}
	for _, name := range []string{id, "x.md", ".md", "", id + ".md.md"} {
		if got, ok := IDFromName(name); got != "" || ok {
			t.Errorf("IDFromName(%q) = %q, %v, want no id", name, got, ok)
		}
	}
}

func TestInputError_RuleHasNoClassText(t *testing.T) {
	_, err := Get(t.TempDir(), "bad")
	var ie *InputError
	if !errors.As(err, &ie) || !errors.Is(err, ErrInvalid) || ie.Rule != "the id is not valid" {
		t.Errorf("err = %v, want an InputError with the rule only", err)
	}
}
