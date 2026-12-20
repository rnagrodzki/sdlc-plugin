package history

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/fsx"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// UsageFile is the JSON-lines log of skill starts. It sits next to runs.jsonl
// in the history folder of the main worktree.
const UsageFile = "usage.jsonl"

// RetentionMonths is how long a record stays in either log. The caller of
// PruneOlderThan computes the cutoff from it.
const RetentionMonths = 12

const (
	// logReadMaxBytes bounds one read of a log: a larger file gives its last
	// logReadMaxBytes bytes and one warning.
	logReadMaxBytes = 16 << 20
	// lastUsageReadBytes is the tail window that LastUsage reads.
	lastUsageReadBytes = 4096
)

// Who started a skill.
const (
	StartedByUser  = "user"
	StartedBySkill = "skill"
)

// Test seams of the read, the append and the prune rewrite. Tests replace
// them to cause a failure without chmod, so the tests also run as root.
var (
	openLog        = os.Open
	openLogAppend  = os.OpenFile
	closeLogAppend = (*os.File).Close
	atomicWriteLog = fsx.AtomicWriteBytesPerm
)

// UsageRecord is one line of usage.jsonl: one skill start. It holds no prompt
// text, file name or branch name.
type UsageRecord struct {
	Timestamp string `json:"ts"`                // UTC RFC 3339, skill start
	Skill     string `json:"skill"`             // e.g. "plan"
	StartedBy string `json:"started_by"`        // a StartedBy* constant
	Version   string `json:"version"`           // plugin version
	Session   string `json:"session,omitempty"` // session id, read only by the dedup rule of the skill usage hook
}

// UsagePath returns the usage.jsonl file of the main worktree.
func UsagePath(mainRoot string) string {
	return filepath.Join(paths.HistoryDir(mainRoot), UsageFile)
}

// AppendUsage appends r as one JSON line to usage.jsonl and makes the history
// folder when it is absent. On error nothing is written.
func AppendUsage(mainRoot string, r UsageRecord) error {
	return appendLogLine(UsagePath(mainRoot), r)
}

// ReadUsage reads usage.jsonl. An absent file gives an empty list and no
// error. A bad line is skipped with one warning. A file over logReadMaxBytes
// gives its last logReadMaxBytes bytes and one warning.
func ReadUsage(mainRoot string) ([]UsageRecord, []string, error) {
	return readLog[UsageRecord](UsagePath(mainRoot))
}

// LastUsage reads the last lastUsageReadBytes bytes of usage.jsonl and returns
// the last full record in that window. ok is false, with no error, when the
// file is absent or empty, or when the window holds no full record (for
// example the last record is longer than the window).
func LastUsage(mainRoot string) (r UsageRecord, ok bool, err error) {
	path := UsagePath(mainRoot)
	f, err := openLog(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return UsageRecord{}, false, nil
		}
		return UsageRecord{}, false, fmt.Errorf("history: open %s: %w", UsageFile, err)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return UsageRecord{}, false, fmt.Errorf("history: stat %s: %w", UsageFile, err)
	}
	size := info.Size()
	if size == 0 {
		return UsageRecord{}, false, nil
	}
	n := int64(lastUsageReadBytes)
	if size < n {
		n = size
	}
	buf := make([]byte, n)
	if _, err := f.ReadAt(buf, size-n); err != nil && !errors.Is(err, io.EOF) {
		return UsageRecord{}, false, fmt.Errorf("history: read %s: %w", UsageFile, err)
	}

	// Walk the lines from the end. A line cut by the window start, or a line
	// cut by a crashed writer, does not decode as an object and is passed over.
	lines := bytes.Split(buf, []byte{'\n'})
	for i := len(lines) - 1; i >= 0; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 {
			continue
		}
		var rec UsageRecord
		if json.Unmarshal(line, &rec) == nil {
			return rec, true, nil
		}
	}
	return UsageRecord{}, false, nil
}

// PruneOlderThan removes the records of the JSON-lines log at path whose ts is
// older than cutoff and returns how many it removed. A record with no readable
// ts stays: the prune does not delete what it cannot read.
//
// The log is append-only and sorted by time in the common case, so a first
// record that is not older than the cutoff means nothing to remove: the prune
// then reads one line and writes nothing. Otherwise the file is rewritten
// atomically with its mode kept. A record that another process appends between
// the read and the rename is lost; the prune runs once at a session start, so
// the window is small.
func PruneOlderThan(path string, cutoff time.Time) (removed int, err error) {
	f, err := openLog(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, fmt.Errorf("history: open %s: %w", filepath.Base(path), err)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return 0, fmt.Errorf("history: stat %s: %w", filepath.Base(path), err)
	}

	// Common case: the first non-blank line decides.
	br := bufio.NewReader(f)
	first, err := firstLine(br)
	if err != nil {
		return 0, fmt.Errorf("history: read %s: %w", filepath.Base(path), err)
	}
	if first == nil {
		return 0, nil // empty file
	}
	if older, known := recordOlderThan(first, cutoff); known && !older {
		return 0, nil
	}

	// Slow case: read the rest and keep what is not older than the cutoff.
	rest, err := io.ReadAll(br)
	if err != nil {
		return 0, fmt.Errorf("history: read %s: %w", filepath.Base(path), err)
	}
	all := append(slices.Clone(first), '\n')
	all = append(all, rest...)

	var kept bytes.Buffer
	for _, line := range bytes.Split(all, []byte{'\n'}) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if older, known := recordOlderThan(line, cutoff); known && older {
			removed++
			continue
		}
		kept.Write(line)
		kept.WriteByte('\n')
	}
	if removed == 0 {
		return 0, nil
	}
	if err := atomicWriteLog(path, kept.Bytes(), info.Mode().Perm()); err != nil {
		return 0, fmt.Errorf("history: rewrite %s: %w", filepath.Base(path), err)
	}
	return removed, nil
}

// recordOlderThan reports whether the ts of a JSON line is before cutoff.
// known is false when the line has no readable ts.
func recordOlderThan(line []byte, cutoff time.Time) (older, known bool) {
	var head struct {
		Timestamp string `json:"ts"`
	}
	if json.Unmarshal(line, &head) != nil {
		return false, false
	}
	ts, err := time.Parse(time.RFC3339, head.Timestamp)
	if err != nil {
		return false, false
	}
	return ts.Before(cutoff), true
}

// firstLine returns the first non-blank line of br without its newline, or nil
// at the end of the input.
func firstLine(br *bufio.Reader) ([]byte, error) {
	for {
		line, err := br.ReadBytes('\n')
		trimmed := bytes.TrimRight(line, "\r\n")
		if len(bytes.TrimSpace(trimmed)) > 0 {
			return trimmed, nil
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil, nil
			}
			return nil, err
		}
	}
}

// appendLogLine appends v as one JSON line with O_APPEND. The folder is made
// with 0755 when absent.
func appendLogLine(path string, v any) error {
	line, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("history: marshal %s record: %w", filepath.Base(path), err)
	}
	line = append(line, '\n')

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("history: create dir: %w", err)
	}
	f, err := openLogAppend(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("history: open %s: %w", filepath.Base(path), err)
	}
	// One Write of a whole line: with O_APPEND the line does not interleave
	// with a line of another process.
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		return fmt.Errorf("history: write %s: %w", filepath.Base(path), err)
	}
	if err := closeLogAppend(f); err != nil {
		return fmt.Errorf("history: close %s: %w", filepath.Base(path), err)
	}
	return nil
}

// readLog reads a JSON-lines log into records of type T. See ReadUsage for the
// rules.
func readLog[T any](path string) ([]T, []string, error) {
	name := filepath.Base(path)
	recs := []T{}
	f, err := openLog(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return recs, nil, nil
		}
		return nil, nil, fmt.Errorf("history: open %s: %w", name, err)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, nil, fmt.Errorf("history: stat %s: %w", name, err)
	}

	var warnings []string
	truncated := info.Size() > logReadMaxBytes
	if truncated {
		if _, err := f.Seek(info.Size()-logReadMaxBytes, io.SeekStart); err != nil {
			return nil, nil, fmt.Errorf("history: seek %s: %w", name, err)
		}
		warnings = append(warnings, fmt.Sprintf("%s is larger than %d MiB: read the last %d MiB only", name, logReadMaxBytes>>20, logReadMaxBytes>>20))
	}
	data, err := io.ReadAll(io.LimitReader(f, logReadMaxBytes))
	if err != nil {
		return nil, nil, fmt.Errorf("history: read %s: %w", name, err)
	}

	lines := strings.Split(string(data), "\n")
	if truncated {
		// The window starts inside a line: drop that part line.
		lines = lines[1:]
	}
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var rec T
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			warnings = append(warnings, fmt.Sprintf("%s: line %d is not a valid record, skipped", name, i+1))
			continue
		}
		recs = append(recs, rec)
	}
	return recs, warnings, nil
}
