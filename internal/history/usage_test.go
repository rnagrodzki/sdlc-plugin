package history

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// swapLogSeams restores the four test seams of the log store at cleanup.
func swapLogSeams(t *testing.T) {
	t.Helper()
	o, a, c, w := openLog, openLogAppend, closeLogAppend, atomicWriteLog
	t.Cleanup(func() { openLog, openLogAppend, closeLogAppend, atomicWriteLog = o, a, c, w })
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func usageLine(ts, skill string) string {
	return fmt.Sprintf(`{"ts":%q,"skill":%q,"started_by":"user","version":"1.0.0"}`+"\n", ts, skill)
}

func TestUsageAppend(t *testing.T) {
	root := t.TempDir()
	want := UsageRecord{Timestamp: "2026-12-20T10:00:00Z", Skill: "plan", StartedBy: StartedByUser, Version: "0.6.7", Session: "s1"}

	// The history folder is absent: the append makes it.
	if err := AppendUsage(root, want); err != nil {
		t.Fatalf("AppendUsage: %v", err)
	}
	if err := AppendUsage(root, UsageRecord{Timestamp: "2026-12-20T10:01:00Z", Skill: "ship", StartedBy: StartedBySkill, Version: "0.6.7"}); err != nil {
		t.Fatalf("second AppendUsage: %v", err)
	}

	path := UsagePath(root)
	if filepath.Base(path) != UsageFile {
		t.Errorf("UsagePath base = %q, want %q", filepath.Base(path), UsageFile)
	}
	if st, err := os.Stat(filepath.Dir(path)); err != nil || !st.IsDir() {
		t.Fatalf("history folder not made: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(readFile(t, path), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("want 2 lines, got %d: %q", len(lines), lines)
	}
	if strings.Contains(lines[1], `"session"`) {
		t.Errorf("empty session must be omitted: %s", lines[1])
	}

	got, warns, err := ReadUsage(root)
	if err != nil || len(warns) != 0 {
		t.Fatalf("ReadUsage: err=%v warns=%v", err, warns)
	}
	if len(got) != 2 || !reflect.DeepEqual(got[0], want) {
		t.Errorf("ReadUsage = %+v", got)
	}
}

func TestUsageReadAbsent(t *testing.T) {
	got, warns, err := ReadUsage(t.TempDir())
	if err != nil || len(warns) != 0 || len(got) != 0 {
		t.Errorf("absent file: got=%v warns=%v err=%v", got, warns, err)
	}
}

func TestUsageReadBadLine(t *testing.T) {
	root := t.TempDir()
	writeFile(t, UsagePath(root),
		usageLine("2026-12-20T10:00:00Z", "plan")+
			"{not json\n"+
			"\n"+
			usageLine("2026-12-20T10:02:00Z", "ship"))

	got, warns, err := ReadUsage(root)
	if err != nil {
		t.Fatalf("ReadUsage: %v", err)
	}
	if len(got) != 2 || got[0].Skill != "plan" || got[1].Skill != "ship" {
		t.Errorf("records = %+v", got)
	}
	if len(warns) != 1 {
		t.Fatalf("want 1 warning, got %v", warns)
	}
	if strings.Contains(warns[0], "not json") {
		t.Errorf("warning must not echo the line: %q", warns[0])
	}
}

func TestUsageReadBound(t *testing.T) {
	// One valid line, padded with a blank-free filler line so the file size is
	// exact. The filler is itself a valid record (a long skill name).
	build := func(total int) string {
		first := usageLine("2026-12-20T10:00:00Z", "first")
		last := usageLine("2026-12-20T10:09:00Z", "last")
		fillerLen := total - len(first) - len(last)
		// filler = {"ts":"...","skill":"xxx",...}\n
		base := usageLine("2026-12-20T10:05:00Z", "")
		pad := fillerLen - len(base)
		if pad < 0 {
			t.Fatalf("total too small")
		}
		filler := usageLine("2026-12-20T10:05:00Z", strings.Repeat("x", pad))
		return first + filler + last
	}

	t.Run("exactly the bound is read whole with no warning", func(t *testing.T) {
		root := t.TempDir()
		content := build(logReadMaxBytes)
		if len(content) != logReadMaxBytes {
			t.Fatalf("size = %d", len(content))
		}
		writeFile(t, UsagePath(root), content)
		got, warns, err := ReadUsage(root)
		if err != nil || len(warns) != 0 {
			t.Fatalf("err=%v warns=%v", err, warns)
		}
		if len(got) != 3 || got[0].Skill != "first" {
			t.Errorf("want 3 records starting with first, got %d", len(got))
		}
	})

	t.Run("one byte over drops the first part line and warns once", func(t *testing.T) {
		root := t.TempDir()
		content := build(logReadMaxBytes + 1)
		writeFile(t, UsagePath(root), content)
		got, warns, err := ReadUsage(root)
		if err != nil {
			t.Fatalf("err=%v", err)
		}
		if len(warns) != 1 {
			t.Fatalf("want 1 warning, got %v", warns)
		}
		// The window starts inside the first line: that part line is dropped.
		if len(got) != 2 || got[0].Skill == "first" || got[1].Skill != "last" {
			t.Errorf("want the filler and last records, got %d records", len(got))
		}
	})
}

func TestUsageReadError(t *testing.T) {
	swapLogSeams(t)
	root := t.TempDir()
	writeFile(t, UsagePath(root), usageLine("2026-12-20T10:00:00Z", "plan"))
	openLog = func(string) (*os.File, error) { return nil, fs.ErrPermission }

	if _, _, err := ReadUsage(root); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("ReadUsage err = %v, want fs.ErrPermission", err)
	}
	if _, _, err := ReadWaits(root); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("ReadWaits err = %v, want fs.ErrPermission", err)
	}
	if _, _, err := LastUsage(root); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("LastUsage err = %v, want fs.ErrPermission", err)
	}
}

func TestUsageAppendError(t *testing.T) {
	swapLogSeams(t)
	root := t.TempDir()
	openLogAppend = func(string, int, os.FileMode) (*os.File, error) { return nil, fs.ErrPermission }

	if err := AppendUsage(root, UsageRecord{Skill: "plan"}); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("AppendUsage err = %v, want fs.ErrPermission", err)
	}
	if err := AppendWait(root, WaitRecord{Kind: WaitKindQuestion}); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("AppendWait err = %v, want fs.ErrPermission", err)
	}
	if _, err := os.Stat(UsagePath(root)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("nothing must be written, stat err = %v", err)
	}
}

func TestPruneOlderThan(t *testing.T) {
	root := t.TempDir()
	path := UsagePath(root)
	writeFile(t, path,
		usageLine("2025-01-01T00:00:00Z", "old1")+
			usageLine("2025-06-01T00:00:00Z", "old2")+
			"{bad line\n"+
			usageLine("2026-12-01T00:00:00Z", "new1")+
			usageLine("2026-12-02T00:00:00Z", "new2"))
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}

	cutoff := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	removed, err := PruneOlderThan(path, cutoff)
	if err != nil {
		t.Fatalf("PruneOlderThan: %v", err)
	}
	if removed != 2 {
		t.Errorf("removed = %d, want 2", removed)
	}
	want := "{bad line\n" +
		usageLine("2026-12-01T00:00:00Z", "new1") +
		usageLine("2026-12-02T00:00:00Z", "new2")
	if got := readFile(t, path); got != want {
		t.Errorf("file after prune:\n%s\nwant:\n%s", got, want)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o640 {
		t.Errorf("mode = %v, want 0640 kept", st.Mode().Perm())
	}
	// No temp file is left behind.
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("history folder has %d entries, want 1", len(entries))
	}
}

func TestPruneOlderThanWaits(t *testing.T) {
	root := t.TempDir()
	for _, ts := range []string{"2025-01-01T00:00:00Z", "2026-12-01T00:00:00Z"} {
		if err := AppendWait(root, WaitRecord{Timestamp: ts, Kind: WaitKindSessionStart, Session: "s", Start: ts}); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := PruneOlderThan(WaitsPath(root), time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil || removed != 1 {
		t.Fatalf("removed=%d err=%v", removed, err)
	}
	got, _, _ := ReadWaits(root)
	if len(got) != 1 || got[0].Timestamp != "2026-12-01T00:00:00Z" {
		t.Errorf("waits after prune = %+v", got)
	}
}

func TestPruneAbsentAndEmpty(t *testing.T) {
	root := t.TempDir()
	cutoff := time.Now()
	if n, err := PruneOlderThan(UsagePath(root), cutoff); n != 0 || err != nil {
		t.Errorf("absent: n=%d err=%v", n, err)
	}
	writeFile(t, UsagePath(root), "")
	if n, err := PruneOlderThan(UsagePath(root), cutoff); n != 0 || err != nil {
		t.Errorf("empty: n=%d err=%v", n, err)
	}
}

func TestPruneNoOpWhenNewest(t *testing.T) {
	swapLogSeams(t)
	root := t.TempDir()
	path := UsagePath(root)
	// The first record is newer than the cutoff. The later lines are garbage
	// and an old record: a prune that read past the first line would act on them.
	content := usageLine("2026-12-01T00:00:00Z", "new") + "{garbage\n" + usageLine("2020-01-01T00:00:00Z", "old")
	writeFile(t, path, content)
	atomicWriteLog = func(string, []byte, os.FileMode) error {
		t.Error("prune must not write when the first record is newer than the cutoff")
		return nil
	}

	removed, err := PruneOlderThan(path, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil || removed != 0 {
		t.Fatalf("removed=%d err=%v", removed, err)
	}
	if got := readFile(t, path); got != content {
		t.Errorf("file changed: %q", got)
	}
}

func TestPruneWriteFailure(t *testing.T) {
	swapLogSeams(t)
	root := t.TempDir()
	path := UsagePath(root)
	content := usageLine("2020-01-01T00:00:00Z", "old") + usageLine("2026-12-01T00:00:00Z", "new")
	writeFile(t, path, content)
	boom := errors.New("disk full")
	atomicWriteLog = func(string, []byte, os.FileMode) error { return boom }

	removed, err := PruneOlderThan(path, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if !errors.Is(err, boom) {
		t.Errorf("err = %v, want the write error", err)
	}
	if removed != 0 {
		t.Errorf("removed = %d, want 0 on a failed rewrite", removed)
	}
	if got := readFile(t, path); got != content {
		t.Errorf("old file must stay as it was, got %q", got)
	}
	got, _, _ := ReadUsage(root)
	if len(got) != 2 {
		t.Errorf("old lines read back = %d, want 2", len(got))
	}
}

func TestLastUsageAbsentEmptyAndLast(t *testing.T) {
	root := t.TempDir()
	if _, ok, err := LastUsage(root); ok || err != nil {
		t.Errorf("absent: ok=%v err=%v", ok, err)
	}
	writeFile(t, UsagePath(root), "")
	if _, ok, err := LastUsage(root); ok || err != nil {
		t.Errorf("empty: ok=%v err=%v", ok, err)
	}
	writeFile(t, UsagePath(root), usageLine("2026-12-20T10:00:00Z", "plan")+usageLine("2026-12-20T10:01:00Z", "ship"))
	r, ok, err := LastUsage(root)
	if !ok || err != nil || r.Skill != "ship" {
		t.Errorf("last: r=%+v ok=%v err=%v", r, ok, err)
	}
}

func TestLastUsagePartialLastLine(t *testing.T) {
	root := t.TempDir()
	// The last line is cut: the record before it is returned.
	writeFile(t, UsagePath(root), usageLine("2026-12-20T10:00:00Z", "plan")+`{"ts":"2026-12-20T10:01:00Z","sk`)
	r, ok, err := LastUsage(root)
	if !ok || err != nil || r.Skill != "plan" {
		t.Errorf("r=%+v ok=%v err=%v", r, ok, err)
	}
	// Only a cut line: ok false, no error.
	writeFile(t, UsagePath(root), `{"ts":"2026-12-20T10:01:00Z","sk`)
	if _, ok, err := LastUsage(root); ok || err != nil {
		t.Errorf("only partial: ok=%v err=%v", ok, err)
	}
}

func TestLastUsageWindow(t *testing.T) {
	// recordOfLen builds a valid record whose line, with its newline, is n bytes.
	recordOfLen := func(n int) string {
		base := usageLine("2026-12-20T10:00:00Z", "")
		pad := n - len(base)
		return usageLine("2026-12-20T10:00:00Z", strings.Repeat("x", pad))
	}

	t.Run("record of window-1 bytes plus newline is found", func(t *testing.T) {
		root := t.TempDir()
		last := recordOfLen(lastUsageReadBytes)
		if len(last) != lastUsageReadBytes {
			t.Fatalf("len = %d", len(last))
		}
		// An earlier record pushes the window start to the record start.
		writeFile(t, UsagePath(root), usageLine("2026-12-20T09:00:00Z", "before")+last)
		r, ok, err := LastUsage(root)
		if err != nil || !ok || len(r.Skill) != lastUsageReadBytes-len(usageLine("2026-12-20T10:00:00Z", "")) {
			t.Fatalf("r.Skill len=%d ok=%v err=%v", len(r.Skill), ok, err)
		}
	})

	t.Run("record longer than the window gives ok false and no error", func(t *testing.T) {
		root := t.TempDir()
		last := recordOfLen(lastUsageReadBytes + 1)
		writeFile(t, UsagePath(root), usageLine("2026-12-20T09:00:00Z", "before")+last)
		_, ok, err := LastUsage(root)
		if err != nil || ok {
			t.Errorf("ok=%v err=%v, want ok false and no error", ok, err)
		}
	})
}

// TestAppendLogLineFailures: each failing step of the append returns its error.
func TestAppendLogLineFailures(t *testing.T) {
	t.Run("history folder cannot be made", func(t *testing.T) {
		root := t.TempDir()
		// A regular file sits where the history folder must be.
		writeFile(t, filepath.Dir(UsagePath(root)), "not a folder")
		err := AppendUsage(root, UsageRecord{Skill: "plan"})
		if err == nil || !strings.Contains(err.Error(), "create dir") {
			t.Errorf("err = %v, want the create dir error", err)
		}
	})

	t.Run("write fails", func(t *testing.T) {
		swapLogSeams(t)
		root := t.TempDir()
		writeFile(t, UsagePath(root), "")
		// A read-only handle: the open works, the write fails.
		openLogAppend = func(path string, _ int, _ os.FileMode) (*os.File, error) { return os.Open(path) }
		err := AppendUsage(root, UsageRecord{Skill: "plan"})
		if err == nil || !strings.Contains(err.Error(), "write "+UsageFile) {
			t.Errorf("err = %v, want the write error", err)
		}
		if got := readFile(t, UsagePath(root)); got != "" {
			t.Errorf("file = %q, want empty", got)
		}
	})

	t.Run("close fails", func(t *testing.T) {
		swapLogSeams(t)
		root := t.TempDir()
		boom := errors.New("close failed")
		closeLogAppend = func(f *os.File) error {
			_ = f.Close()
			return boom
		}
		if err := AppendWait(root, WaitRecord{Kind: WaitKindQuestion}); !errors.Is(err, boom) {
			t.Errorf("err = %v, want the close error", err)
		}
	})
}

// TestPruneReadFailures: the open, stat and read errors of the prune are
// returned, and nothing is removed.
func TestPruneReadFailures(t *testing.T) {
	cutoff := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	t.Run("open fails", func(t *testing.T) {
		swapLogSeams(t)
		openLog = func(string) (*os.File, error) { return nil, fs.ErrPermission }
		n, err := PruneOlderThan(filepath.Join(t.TempDir(), UsageFile), cutoff)
		if n != 0 || !errors.Is(err, fs.ErrPermission) {
			t.Errorf("n=%d err=%v, want 0 and fs.ErrPermission", n, err)
		}
	})

	t.Run("stat fails", func(t *testing.T) {
		swapLogSeams(t)
		path := filepath.Join(t.TempDir(), UsageFile)
		writeFile(t, path, usageLine("2020-01-01T00:00:00Z", "old"))
		// A closed file: the open works, the stat fails.
		openLog = func(p string) (*os.File, error) {
			f, err := os.Open(p)
			if err != nil {
				return nil, err
			}
			_ = f.Close()
			return f, nil
		}
		n, err := PruneOlderThan(path, cutoff)
		if n != 0 || err == nil || !strings.Contains(err.Error(), "stat "+UsageFile) {
			t.Errorf("n=%d err=%v, want 0 and the stat error", n, err)
		}
	})

	t.Run("read fails", func(t *testing.T) {
		// A folder opens and stats, but does not read.
		path := filepath.Join(t.TempDir(), UsageFile)
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
		n, err := PruneOlderThan(path, cutoff)
		if n != 0 || err == nil || !strings.Contains(err.Error(), "read "+UsageFile) {
			t.Errorf("n=%d err=%v, want 0 and the read error", n, err)
		}
	})
}

// TestPruneEdgeInputs pins the prune of the line forms that the common case
// test does not seed.
func TestPruneEdgeInputs(t *testing.T) {
	cutoff := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	oldLine := usageLine("2025-01-01T00:00:00Z", "old")
	newLine := usageLine("2026-12-01T00:00:00Z", "new")
	cases := []struct {
		name        string
		content     string
		wantRemoved int
		want        string
	}{
		{"first line has no ts: slow path keeps it",
			`{"skill":"x"}` + "\n" + oldLine + newLine, 1,
			`{"skill":"x"}` + "\n" + newLine},
		{"first line ts does not parse: slow path keeps it",
			`{"ts":"yesterday"}` + "\n" + oldLine + newLine, 1,
			`{"ts":"yesterday"}` + "\n" + newLine},
		{"blank first lines are skipped and dropped",
			"\n  \n" + oldLine + newLine, 1,
			newLine},
		{"CRLF line ends",
			strings.ReplaceAll(oldLine+newLine, "\n", "\r\n"), 1,
			strings.TrimSuffix(newLine, "\n") + "\r\n"},
		{"blank lines only",
			"\n\n  \n", 0,
			"\n\n  \n"},
		{"no trailing newline gets one",
			oldLine + strings.TrimSuffix(newLine, "\n"), 1,
			newLine},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), UsageFile)
			writeFile(t, path, tc.content)
			removed, err := PruneOlderThan(path, cutoff)
			if err != nil {
				t.Fatal(err)
			}
			if removed != tc.wantRemoved {
				t.Errorf("removed = %d, want %d", removed, tc.wantRemoved)
			}
			if got := readFile(t, path); got != tc.want {
				t.Errorf("file = %q, want %q", got, tc.want)
			}
		})
	}
}
