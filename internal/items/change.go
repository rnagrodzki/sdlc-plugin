// This file holds the three functions that change or close an item that
// exists: Get, Save and Delete. Each one calls CheckFile, so List, Get, Save and
// Delete accept and refuse the same files and give the same text for a refused
// file.
package items

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/rnagrodzki/sdlc-plugin/internal/frontmatter"
	"github.com/rnagrodzki/sdlc-plugin/internal/fsx"
	"github.com/rnagrodzki/sdlc-plugin/internal/history"
)

// Error classes of Get, Save and Delete. A caller maps them with errors.Is.
var (
	// ErrGone — the item has no file.
	ErrGone = errors.New("items: the item has no file")
	// ErrChanged — the file differs from the version that the caller read.
	ErrChanged = errors.New("items: the file changed after the read")
)

// Seams for tests of a failed write or delete. A test that replaces one must
// not run in parallel.
var (
	// replaceFile writes a file in place of the old one, with a mode.
	// AtomicWriteBytes writes mode 0600, which an item file must not have.
	replaceFile = fsx.AtomicWriteBytesPerm
	// removeFile deletes one file.
	removeFile = os.Remove
)

// itemFileMode is the mode of each item file that Save writes.
const itemFileMode os.FileMode = 0o644

// changeMu makes the check of the version and the write of Save one step, and
// keeps Delete out of that step. It covers one process. Two processes can still
// race: the page then shows the newer text at its next read.
var changeMu sync.Mutex

// Versioned is an item with the version of its file.
type Versioned struct {
	Item    Item
	Version string // hex sha256 of the file bytes
}

// DeleteFailure is an id that Delete could not close, with the reason.
type DeleteFailure struct{ ID, Error string }

// Deleted is the result of Delete.
type Deleted struct {
	Groups      int // groups deleted
	Files       int
	AlreadyGone []string
	Failed      []DeleteFailure
}

// Get returns the item with the id id and the version of its file. A file that
// CheckFile refuses gives ErrInvalid with the text of CheckFile, and a file
// that does not exist gives ErrGone.
func Get(worktreeRoot, id string) (Versioned, error) {
	if !ValidID(id) {
		return Versioned{}, errBadID()
	}
	v, _, err := load(worktreeRoot, id)
	return v, err
}

// Save replaces the body of the item id with body, and its priority with
// *priority when priority is not nil. It changes nothing else: every other line
// of the header stays as it is on the disk, also a field that this version does
// not know. version is the Version that Get returned; a file that differs gives
// ErrChanged. Save masks body before the write, and the result holds the masked
// text. A learning item has no priority.
//
// The write goes through a temporary file and a rename, so a failed write keeps
// the old file.
func Save(worktreeRoot, id, version, body string, priority *string) (Versioned, error) {
	if !ValidID(id) {
		return Versioned{}, errBadID()
	}
	if version == "" {
		return Versioned{}, fmt.Errorf("%w: the version is empty", ErrInvalid)
	}
	// ParseItem reads CR LF as LF, so the item is the same before and after the write.
	text := MaskText(strings.ReplaceAll(body, "\r\n", "\n"))
	if strings.TrimSpace(text) == "" {
		return Versioned{}, fmt.Errorf("%w: the body is empty", ErrInvalid)
	}
	if len(text) > BodyMaxBytes {
		return Versioned{}, fmt.Errorf("%w: the body has %d bytes, the limit is %d", ErrInvalid, len(text), BodyMaxBytes)
	}
	if priority != nil && !validPriority(*priority) {
		return Versioned{}, fmt.Errorf("%w: unknown priority %q", ErrInvalid, MaskLine(*priority))
	}

	changeMu.Lock()
	defer changeMu.Unlock()

	cur, raw, err := load(worktreeRoot, id)
	if err != nil {
		return Versioned{}, err
	}
	if cur.Version != version {
		return Versioned{}, ErrChanged
	}
	if priority != nil && cur.Item.Kind == KindLearning {
		return Versioned{}, fmt.Errorf("%w: a learning item has no priority", ErrInvalid)
	}

	out, err := rewrite(raw, text, priority)
	if err != nil {
		return Versioned{}, err
	}
	if len(out) > FileMaxBytes {
		// List skips a file over the limit, so the item would vanish.
		return Versioned{}, fmt.Errorf("%w: the item file has %d bytes, the limit is %d", ErrInvalid, len(out), FileMaxBytes)
	}

	// The new file must read back as the old item with the two new values.
	want := cur.Item
	want.Body = text
	if priority != nil {
		want.Priority = *priority
	}
	next, err := ParseItem(id, out)
	if err != nil || next != want {
		return Versioned{}, fmt.Errorf("%w: the header cannot take the new values", ErrInvalid)
	}

	if err := replaceFile(filepath.Join(Dir(worktreeRoot), id+fileExt), out, itemFileMode); err != nil {
		return Versioned{}, fmt.Errorf("%w: %w", ErrWrite, err)
	}
	return Versioned{Item: next, Version: versionOf(out)}, nil
}

// Delete closes the group of each id: it removes the files of the repeats, then
// the file of the root item. A repeat that fails to go keeps the root item, so
// the next List still shows the group. An id that names a repeat closes the
// whole group, and ids of one group count one time. kind "" accepts both kinds.
//
// An input that the store refuses gives ErrInvalid and no file changes. A
// problem with one id does not stop the others: an id with no file goes to
// AlreadyGone, and a file that cannot be closed goes to Failed with the text of
// CheckFile.
func Delete(worktreeRoot, kind string, ids []string) (Deleted, error) {
	if len(ids) == 0 {
		return Deleted{}, fmt.Errorf("%w: the list of ids is empty", ErrInvalid)
	}
	if len(ids) > MaxIDs {
		return Deleted{}, fmt.Errorf("%w: %d ids, the limit is %d", ErrInvalid, len(ids), MaxIDs)
	}
	switch kind {
	case "", KindDeferred, KindLearning:
	default:
		return Deleted{}, fmt.Errorf("%w: unknown kind %q", ErrInvalid, MaskLine(kind))
	}
	for _, id := range ids {
		if !ValidID(id) {
			return Deleted{}, errBadID()
		}
	}

	changeMu.Lock()
	defer changeMu.Unlock()

	names, err := readNames(worktreeRoot)
	if err != nil {
		return Deleted{}, err
	}
	groups, _ := groupNames(worktreeRoot, "", names, ListMaxFiles)

	// Plan first, so that an id of the wrong kind stops the call before any
	// file goes.
	type target struct {
		id    string // the first id of the caller that names the group
		group Group
	}
	var (
		out     Deleted
		targets []target
		asked   = map[string]bool{}
		planned = map[string]bool{} // root ids
	)
	for _, id := range ids {
		if asked[id] {
			continue
		}
		asked[id] = true

		var g Group
		if found := Find(groups, id); len(found) > 0 {
			g = found[0]
		} else {
			// No listed group holds the id: the file is missing, is refused, or
			// came after the list was read.
			it, err := CheckFile(worktreeRoot, id+fileExt)
			switch {
			case errors.Is(err, fs.ErrNotExist):
				out.AlreadyGone = append(out.AlreadyGone, id)
				continue
			case err != nil:
				out.Failed = append(out.Failed, DeleteFailure{ID: id, Error: MaskLine(err.Error())})
				continue
			}
			g = Group{Root: it}
		}
		if kind != "" && g.Root.Kind != kind {
			return Deleted{}, fmt.Errorf("%w: the item is not of kind %s", ErrInvalid, kind)
		}
		if planned[g.Root.ID] {
			continue
		}
		planned[g.Root.ID] = true
		targets = append(targets, target{id: id, group: g})
	}

	for _, t := range targets {
		files := make([]string, 0, 1+len(t.group.Repeats))
		for _, r := range t.group.Repeats {
			files = append(files, r.ID)
		}
		// The root item goes last: when a repeat fails, the group stays.
		files = append(files, t.group.Root.ID)

		removed, failed := 0, false
		for _, fid := range files {
			err := removeFile(filepath.Join(Dir(worktreeRoot), fid+fileExt))
			if err == nil {
				removed++
				continue
			}
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			out.Failed = append(out.Failed, DeleteFailure{ID: t.id, Error: removeText(fid, err)})
			failed = true
			break
		}
		out.Files += removed
		switch {
		case failed:
		case removed == 0:
			// Another call closed the group after the read of the directory.
			out.AlreadyGone = append(out.AlreadyGone, t.id)
		default:
			out.Groups++
		}
	}
	return out, nil
}

// load runs CheckFile on the file of id, then reads its bytes for the version.
// The item comes from the same bytes as the version, so the two always match.
func load(worktreeRoot, id string) (Versioned, []byte, error) {
	if _, err := CheckFile(worktreeRoot, id+fileExt); err != nil {
		return Versioned{}, nil, checkError(id, err)
	}
	raw, err := readLimited(filepath.Join(Dir(worktreeRoot), id+fileExt))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Versioned{}, nil, fmt.Errorf("%w: %s", ErrGone, id)
		}
		return Versioned{}, nil, readError(err)
	}
	it, err := ParseItem(id, raw)
	if len(raw) > FileMaxBytes || err != nil {
		// The file changed between the check and the read.
		return Versioned{}, nil, ErrChanged
	}
	return Versioned{Item: it, Version: versionOf(raw)}, raw, nil
}

// readLimited reads at most FileMaxBytes+1 bytes of the file at path.
func readLimited(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, FileMaxBytes+1))
}

// checkError maps an error of CheckFile to the class that Get and Save return.
func checkError(id string, err error) error {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%w: %s", ErrGone, id)
	case errors.Is(err, ErrRead):
		return readError(err)
	default:
		// The text of CheckFile is masked already.
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
}

// readError keeps the class ErrRead and masks the text, which can hold a path.
func readError(err error) error {
	text := strings.TrimPrefix(err.Error(), ErrRead.Error()+": ")
	return fmt.Errorf("%w: %s", ErrRead, MaskLine(text))
}

// removeText is the text of Failed for a file that cannot be removed. It leaves
// out the path of the system error.
func removeText(id string, err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	return MaskLine(fmt.Sprintf("items: %s%s: the file cannot be removed: %v", id, fileExt, err))
}

func errBadID() error {
	return fmt.Errorf("%w: the id is not valid", ErrInvalid)
}

func validPriority(p string) bool {
	switch p {
	case history.PriorityHigh, history.PriorityMedium, history.PriorityLow:
		return true
	}
	return false
}

func versionOf(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// rewrite returns the file bytes of raw with a new body and, when priority is
// not nil, a new priority. It edits the text of the header, not the decoded
// item, so a field that Item does not know and the form of each other line stay
// as they are. A CR LF line end becomes LF.
func rewrite(raw []byte, body string, priority *string) ([]byte, error) {
	header, _, err := frontmatter.Split(bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n")))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	h := string(header)
	if priority != nil {
		h = setPriority(h, *priority)
	}
	return []byte("---\n" + h + "\n---\n" + body + "\n"), nil
}

// setPriority replaces the top-level priority line of header, or adds one at
// the end. The value is one of the three words of history, so it needs no
// quotes.
func setPriority(header, priority string) string {
	lines := strings.Split(header, "\n")
	line := "priority: " + priority
	for i, l := range lines {
		if strings.HasPrefix(l, "priority:") {
			lines[i] = line
			return strings.Join(lines, "\n")
		}
	}
	return strings.Join(append(lines, line), "\n")
}
