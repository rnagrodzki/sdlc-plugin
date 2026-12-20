package history

import (
	"reflect"
	"strings"
	"testing"
)

func TestWaitsAppendRead(t *testing.T) {
	root := t.TempDir()
	recs := []WaitRecord{
		{Timestamp: "2026-12-20T10:00:00Z", Kind: WaitKindSessionStart, Session: "s1", Start: "2026-12-20T10:00:00Z"},
		{Timestamp: "2026-12-20T10:05:00Z", Kind: WaitKindQuestion, Session: "s1", Start: "2026-12-20T10:01:00Z", End: "2026-12-20T10:05:00Z"},
	}
	// The history folder is absent: the first append makes it.
	for _, r := range recs {
		if err := AppendWait(root, r); err != nil {
			t.Fatalf("AppendWait: %v", err)
		}
	}

	raw := readFile(t, WaitsPath(root))
	lines := strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("want 2 lines, got %d", len(lines))
	}
	if strings.Contains(lines[0], `"end"`) {
		t.Errorf("empty end must be omitted: %s", lines[0])
	}

	got, warns, err := ReadWaits(root)
	if err != nil || len(warns) != 0 {
		t.Fatalf("ReadWaits: err=%v warns=%v", err, warns)
	}
	if !reflect.DeepEqual(got, recs) {
		t.Errorf("ReadWaits = %+v, want %+v", got, recs)
	}
}

func TestWaitsReadAbsentAndBadLine(t *testing.T) {
	root := t.TempDir()
	got, warns, err := ReadWaits(root)
	if err != nil || len(warns) != 0 || len(got) != 0 {
		t.Errorf("absent: got=%v warns=%v err=%v", got, warns, err)
	}

	good := `{"ts":"2026-12-20T10:00:00Z","kind":"permission","session":"s1","start":"2026-12-20T10:00:00Z","end":"2026-12-20T10:01:00Z"}` + "\n"
	writeFile(t, WaitsPath(root), good+"[1,2]\n"+good)
	got, warns, err = ReadWaits(root)
	if err != nil || len(got) != 2 || len(warns) != 1 {
		t.Errorf("bad line: got=%d warns=%v err=%v", len(got), warns, err)
	}
}
