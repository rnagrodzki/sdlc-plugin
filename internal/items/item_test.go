package items

import (
	"reflect"
	"strings"
	"testing"
)

const (
	testID     = "20261213T101500Z-3f9a1c"
	testParent = "20261213T090000Z-0a1b2c"
)

// exampleFile is the block of "Contract Data: item file" in the plan.
const exampleFile = `---
kind: deferred
key: review-deferred-2026-12-13T10:15:00Z-1
created: "2026-12-13T10:15:00Z"
source: received-review
priority: medium
severity: medium
file: internal/tools/ship.go
line: 120
reason: needs-direction
---
The retry does not stop after the last attempt.
`

func exampleItem() Item {
	return Item{
		ID:       testID,
		Kind:     KindDeferred,
		Key:      "review-deferred-2026-12-13T10:15:00Z-1",
		Created:  "2026-12-13T10:15:00Z",
		Source:   "received-review",
		Priority: "medium",
		Severity: "medium",
		File:     "internal/tools/ship.go",
		Line:     120,
		Reason:   "needs-direction",
		Body:     "The retry does not stop after the last attempt.",
	}
}

func TestRender_ExampleBytes(t *testing.T) {
	got, err := exampleItem().Render()
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if string(got) != exampleFile {
		t.Errorf("Render mismatch.\ngot:\n%s\nwant:\n%s", got, exampleFile)
	}
}

func TestParseItem_ExampleFile(t *testing.T) {
	got, err := ParseItem(testID, []byte(exampleFile))
	if err != nil {
		t.Fatalf("ParseItem: %v", err)
	}
	if !reflect.DeepEqual(got, exampleItem()) {
		t.Errorf("got %+v, want %+v", got, exampleItem())
	}
}

func TestRoundTrip(t *testing.T) {
	tests := []struct {
		name string
		item Item
	}{
		{"deferred", exampleItem()},
		{"learning", Item{
			ID: testID, Kind: KindLearning, Key: "mcp-failure-1",
			Run: "20261213T101500Z", Branch: "feat/x",
			Created: "2026-12-13T10:15:00Z", Body: "tool failed: exit 1",
		}},
		{"repeat", Item{
			ID: testID, Kind: KindDeferred, Key: "lint-fail", Parent: testParent,
			Created: "2026-12-13T11:00:00Z", Source: "received-review", Priority: "low",
			Body: "line 3",
		}},
		{"body starts with ---", withBody(exampleItem(), "---\nnot a header\n---\ntext")},
		{"body with code fence", withBody(exampleItem(), "Before.\n\n```go\nfunc f() {}\n```\n\nAfter.")},
		{"body with blank lines", withBody(exampleItem(), "a\n\n\nb\n\n\nc")},
		{"body with leading blank line", withBody(exampleItem(), "\n\ntext")},
		{"body with trailing blank line", withBody(exampleItem(), "text\n")},
		{"key with line end and ---", withKey(exampleItem(), "a\n---\nb")},
		{"key that looks like a time", withKey(exampleItem(), "2026-12-13T10:15:00Z")},
		{"key that looks like a number", withKey(exampleItem(), "123")},
		{"key with colon and quote", withKey(exampleItem(), `a: "b" # c`)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := tc.item.Render()
			if err != nil {
				t.Fatalf("Render: %v", err)
			}
			got, err := ParseItem(tc.item.ID, raw)
			if err != nil {
				t.Fatalf("ParseItem: %v\nfile:\n%s", err, raw)
			}
			if !reflect.DeepEqual(got, tc.item) {
				t.Errorf("round trip changed the item.\ngot:  %+v\nwant: %+v", got, tc.item)
			}
		})
	}
}

func TestRender_HeaderHoldsOnlySetFields(t *testing.T) {
	it := Item{ID: testID, Kind: KindDeferred, Key: "k", Created: "2026-12-13T10:15:00Z", Body: "x"}
	raw, err := it.Render()
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	want := "---\nkind: deferred\nkey: k\ncreated: \"2026-12-13T10:15:00Z\"\n---\nx\n"
	if string(raw) != want {
		t.Errorf("got %q, want %q", raw, want)
	}
}

// Each row of the parse table in the plan has one test.
func TestParseItem_Table(t *testing.T) {
	head := "---\nkind: deferred\nkey: k\ncreated: \"2026-12-13T10:15:00Z\"\n---\n"
	want := Item{ID: testID, Kind: KindDeferred, Key: "k", Created: "2026-12-13T10:15:00Z", Body: "text"}

	t.Run("no line end after the last line", func(t *testing.T) {
		got, err := ParseItem(testID, []byte(head+"text"))
		if err != nil {
			t.Fatalf("ParseItem: %v", err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v, want %+v", got, want)
		}
		raw, err := got.Render()
		if err != nil || !strings.HasSuffix(string(raw), "\ntext\n") {
			t.Errorf("Render must write one line end after the last line: %q, %v", raw, err)
		}
	})

	t.Run("lines that end with CR LF", func(t *testing.T) {
		crlf := strings.ReplaceAll(head+"text\n", "\n", "\r\n")
		got, err := ParseItem(testID, []byte(crlf))
		if err != nil {
			t.Fatalf("ParseItem: %v", err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v, want %+v", got, want)
		}
	})

	t.Run("empty body", func(t *testing.T) {
		if _, err := ParseItem(testID, []byte(head)); err == nil {
			t.Error("want an error for an empty body")
		}
	})

	t.Run("body with blank lines only", func(t *testing.T) {
		if _, err := ParseItem(testID, []byte(head+"\n  \n\n")); err == nil {
			t.Error("want an error for a body with blank lines only")
		}
	})

	t.Run("no second --- line", func(t *testing.T) {
		if _, err := ParseItem(testID, []byte("---\nkind: deferred\nkey: k\ntext\n")); err == nil {
			t.Error("want an error when the closing --- line is missing")
		}
	})
}

func TestParseItem_UnknownFieldIgnored(t *testing.T) {
	raw := "---\nkind: deferred\nkey: k\nstatus: open\nfuture: [1, 2]\ncreated: \"2026-12-13T10:15:00Z\"\n---\ntext\n"
	got, err := ParseItem(testID, []byte(raw))
	if err != nil {
		t.Fatalf("ParseItem: %v", err)
	}
	if got.Key != "k" || got.Body != "text" {
		t.Errorf("got %+v", got)
	}
}

func TestParseItem_UnquotedCreated(t *testing.T) {
	raw := "---\nkind: deferred\nkey: k\ncreated: 2026-12-13T10:15:00Z\n---\ntext\n"
	got, err := ParseItem(testID, []byte(raw))
	if err != nil {
		t.Fatalf("ParseItem: %v", err)
	}
	if got.Created != "2026-12-13T10:15:00Z" {
		t.Errorf("Created = %q", got.Created)
	}
}

func TestParseItem_Errors(t *testing.T) {
	hdr := func(fields string) string { return "---\n" + fields + "---\ntext\n" }
	tests := []struct {
		name    string
		id      string
		raw     string
		wantMsg string
	}{
		{"no header", testID, "just text\n", "no header"},
		{"empty file", testID, "", "no header"},
		{"unknown kind", testID, hdr("kind: bug\nkey: k\n"), `unknown kind "bug"`},
		{"missing kind", testID, hdr("key: k\n"), "unknown kind"},
		{"empty key", testID, hdr("kind: deferred\nkey: \"\"\n"), "key is empty"},
		{"missing key", testID, hdr("kind: deferred\n"), "key is empty"},
		{"bad parent", testID, hdr("kind: deferred\nkey: k\nparent: ../x\n"), "parent"},
		{"unknown priority", testID, hdr("kind: deferred\nkey: k\npriority: urgent\n"), `unknown priority "urgent"`},
		{"bad yaml", testID, hdr("kind: [deferred\n"), "header is not valid"},
		{"bad line type", testID, hdr("kind: deferred\nkey: k\nline: abc\n"), "header is not valid"},
		{"bad id", "../x", hdr("kind: deferred\nkey: k\n"), "id is not valid"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseItem(tc.id, []byte(tc.raw))
			if err == nil {
				t.Fatal("want an error")
			}
			if !strings.Contains(err.Error(), tc.id+".md") {
				t.Errorf("error does not name the file %q: %v", tc.id+".md", err)
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("error %q does not contain %q", err, tc.wantMsg)
			}
		})
	}
}

func TestRender_RefusesWhatParseItemRefuses(t *testing.T) {
	good := exampleItem()
	tests := []struct {
		name string
		mut  func(*Item)
	}{
		{"unknown kind", func(i *Item) { i.Kind = "x" }},
		{"empty key", func(i *Item) { i.Key = " " }},
		{"bad parent", func(i *Item) { i.Parent = "../x" }},
		{"unknown priority", func(i *Item) { i.Priority = "urgent" }},
		{"empty body", func(i *Item) { i.Body = "" }},
		{"blank body", func(i *Item) { i.Body = "\n \n" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			it := good
			tc.mut(&it)
			if _, err := it.Render(); err == nil {
				t.Error("want an error")
			}
		})
	}
}

func TestValidID(t *testing.T) {
	tests := []struct {
		id   string
		want bool
	}{
		{testID, true},
		{"20261213T101500Z-000000", true},
		{"../x", false},
		{"/etc/passwd", false},
		{"/tmp/20261213T101500Z-3f9a1c", false},
		{"../20261213T101500Z-3f9a1c", false},
		{"20261213T101500Z-3F9A1C", false},
		{"20261213T101500Z-3f9a1c.md", false},
		{"20261213T101500Z-3f9a1", false},
		{"20261213T101500Z-3f9a1cc", false},
		{"20261213T101500Z-3f9a1g", false},
		{"20261213T101500-3f9a1c", false},
		{"20261213T101500Z-3f9a1c\n", false},
		{"", false},
	}
	for _, tc := range tests {
		if got := ValidID(tc.id); got != tc.want {
			t.Errorf("ValidID(%q) = %v, want %v", tc.id, got, tc.want)
		}
	}
}

func withBody(i Item, b string) Item { i.Body = b; return i }
func withKey(i Item, k string) Item  { i.Key = k; return i }
