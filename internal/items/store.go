// Package items stores deferred items and failure log entries as one Markdown
// file each under .sdlc-v2/items/, so git can share them across a team.
//
// store.go holds the store: Create, List, Find and the one check that decides
// which files the store accepts (CheckFile). No function changes an existing
// file. A repeat of an open item writes a new file that names its root item, so
// two branches that add items never touch the same file.
package items

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/fsx"
	"github.com/rnagrodzki/sdlc-plugin/internal/history"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// Limits of the store. No config key changes them.
const (
	// FileMaxBytes is the size limit of one item file. A larger file is
	// skipped with a warning.
	FileMaxBytes = 64 << 10
	// MaxFiles is the number of files in the item directory at which Create
	// refuses a new item. Both kinds count.
	MaxFiles = 5000
	// ListMaxFiles is the number of files that one list reads. It is above
	// MaxFiles because a merge can bring more than MaxFiles files.
	ListMaxFiles = 4 * MaxFiles
	// MaxIDs is the number of ids that one remove or delete request accepts.
	MaxIDs = 500
)

// createTries is how many names Create tries before it gives up.
const createTries = 5

// Error classes of the store. A caller maps them with errors.Is.
var (
	// ErrInvalid — the caller sent an input that the store refuses. The error is
	// an *InputError.
	ErrInvalid = errors.New("items: the input is not valid")
	// ErrRefused — the file of the item breaks a rule of CheckFile. The input of
	// the caller is not the cause.
	ErrRefused = errors.New("items: the item file is refused")
	// ErrFull — the item directory holds MaxFiles files or more.
	ErrFull = errors.New("items: the directory holds the maximum number of files")
	// ErrRead — the item directory or an item file cannot be read.
	ErrRead = errors.New("items: read failed")
	// ErrWrite — the item directory or an item file cannot be written.
	ErrWrite = errors.New("items: write failed")
)

// InputError is an error of the class ErrInvalid. Rule is the masked text of the
// rule that the input breaks, without the text of the class.
type InputError struct{ Rule string }

// Error returns the text of the class and the rule.
func (e *InputError) Error() string { return ErrInvalid.Error() + ": " + e.Rule }

// Unwrap returns the class, so errors.Is(err, ErrInvalid) is true.
func (e *InputError) Unwrap() error { return ErrInvalid }

// invalid returns an InputError for a rule.
func invalid(format string, args ...any) error {
	return &InputError{Rule: MaskLine(fmt.Sprintf(format, args...))}
}

// Seams for tests of a failed create. A test that replaces one must not run in
// parallel.
var (
	// createFile writes a new file and refuses an existing name.
	createFile = createExclusive
	// writeData writes the content of a file that createExclusive opened.
	writeData = func(f *os.File, data []byte) error {
		_, err := f.Write(data)
		return err
	}
	// randomPart returns the 6 hex characters at the end of an item id.
	randomPart = func() (string, error) {
		var b [3]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", err
		}
		return hex.EncodeToString(b[:]), nil
	}
)

// createMu makes the search for a root item and the write one step, so two
// parallel calls with the same key never make two root items. It covers one
// process. Two processes can still make two root items with one key: List then
// shows two groups and no text is lost.
var createMu sync.Mutex

// Group is one open item: the root item and the files that repeat it.
type Group struct {
	Root    Item
	Repeats []Item // oldest first
}

// Created is the result of Create.
type Created struct {
	Item     Item     // the file that holds the text after the call
	GroupID  string   // id of the root
	New      bool     // false: no new line, no file
	Repeats  int      // repeat files of the group after the call
	Warnings []string // truncated text
	Skipped  []string // one text for each file that the search for the root skipped
}

// Skipped is one file that Scan leaves out of the groups.
type Skipped struct {
	Name   string // the name of the directory entry
	Unread bool   // true: the read failed (ErrRead). false: CheckFile refuses the file
	Text   string // the masked text of CheckFile
}

// Listing is the result of Scan.
type Listing struct {
	Groups   []Group   // oldest first
	Skipped  []Skipped // the files that CheckFile refuses or cannot read
	Warnings []string  // the text of each skipped file, and a text when the directory holds too many files
}

// Dir returns the item directory of the worktree at worktreeRoot.
func Dir(worktreeRoot string) string {
	return paths.ItemsDir(worktreeRoot)
}

// CheckFile reads the file name of the item directory. It accepts a regular
// file with a valid name, at most FileMaxBytes and a header that parses. List
// and the commit tool call it, so both skip the same files.
//
// A refused file gives an error with a masked text that a caller can show as it
// is. A file that does not exist gives an error that matches fs.ErrNotExist and
// not ErrRead. Any other failed read gives an error that matches ErrRead. The
// text of these two can hold a path of the file system: mask it with MaskLine.
func CheckFile(worktreeRoot, name string) (Item, error) {
	it, _, err := readItem(worktreeRoot, name)
	return it, err
}

// readItem does the work of CheckFile with one read. raw holds the bytes that
// the item comes from.
func readItem(worktreeRoot, name string) (it Item, raw []byte, err error) {
	refuse := func(format string, args ...any) (Item, []byte, error) {
		return Item{}, nil, errors.New(MaskLine("items: " + name + ": " + fmt.Sprintf(format, args...)))
	}
	readErr := func(err error) (Item, []byte, error) {
		if errors.Is(err, fs.ErrNotExist) {
			return Item{}, nil, fmt.Errorf("items: %s: the file does not exist: %w", name, err)
		}
		return Item{}, nil, fmt.Errorf("%w: %s: %w", ErrRead, name, err)
	}

	// The name check comes first: a valid id cannot leave the directory.
	id, ok := IDFromName(name)
	if !ok {
		return refuse("the file name is not <YYYYMMDDThhmmssZ>-<6 hex characters>%s", fileExt)
	}

	path := filepath.Join(Dir(worktreeRoot), name)
	info, err := os.Lstat(path)
	if err != nil {
		return readErr(err)
	}
	switch mode := info.Mode(); {
	case mode&fs.ModeSymlink != 0:
		return refuse("the path is a symlink, not a regular file")
	case mode.IsDir():
		return refuse("the path is a directory, not a regular file")
	case !mode.IsRegular():
		return refuse("the path is not a regular file")
	}

	f, err := os.Open(path)
	if err != nil {
		return readErr(err)
	}
	defer func() { _ = f.Close() }()
	// One byte over the limit is enough to see that the file is too large.
	raw, err = io.ReadAll(io.LimitReader(f, FileMaxBytes+1))
	if err != nil {
		return readErr(err)
	}
	if len(raw) > FileMaxBytes {
		return refuse("the file is larger than the limit of %d bytes", FileMaxBytes)
	}

	it, err = ParseItem(id, raw)
	if err != nil {
		// The text of ParseItem names the file. It can also copy a header
		// value from the disk, so it goes through the mask too.
		return Item{}, nil, errors.New(MaskLine(err.Error()))
	}
	return it, raw, nil
}

// Create stores the text of in as a new file, or finds that an open item holds
// the text already. It masks each header value and the body before it compares
// or writes them. The first rule that matches wins:
//
//	a root with the same key and kind:                repeat of the oldest one
//	reason needs-direction, file set, a root of the
//	  same kind with the same file and reason:        repeat of the oldest one
//	any other case:                                   new root item
//
// A repeat holds only the lines that no file of its group holds. With no such
// line, Create writes nothing: New is false and Item is the root item.
//
// Create ignores in.ID and in.Parent. The id comes from now, and so does
// Created when in.Created is empty. No existing file changes.
func Create(worktreeRoot string, in Item, now time.Time) (Created, error) {
	createMu.Lock()
	defer createMu.Unlock()

	it, err := maskItem(in, now)
	if err != nil {
		return Created{}, err
	}
	names, err := readNames(worktreeRoot)
	if err != nil {
		return Created{}, err
	}
	return create(worktreeRoot, it, names, scanNames(worktreeRoot, it.Kind, names, ListMaxFiles), now)
}

// CreateNumbered is Create with the key <in.Key>-<n>. n is the smallest number
// from 1 that gives a key that no open item and no repeat of the kind uses. The
// choice of the key and the write are one step, so two parallel calls in one
// process never get the same key.
//
// key is set also when err is not nil, so that the caller can name it.
func CreateNumbered(worktreeRoot string, in Item, now time.Time) (out Created, key string, err error) {
	createMu.Lock()
	defer createMu.Unlock()

	names, readErr := readNames(worktreeRoot)
	var list Listing
	if readErr == nil {
		list = scanNames(worktreeRoot, in.Kind, names, ListMaxFiles)
	}
	in.Key = freeKey(list.Groups, in.Key)
	it, err := maskItem(in, now)
	switch {
	case err != nil:
		return Created{}, in.Key, err
	case readErr != nil:
		return Created{}, in.Key, readErr
	}
	out, err = create(worktreeRoot, it, names, list, now)
	return out, in.Key, err
}

// freeKey returns prefix-n with the smallest n that no file of groups uses. A
// repeat keeps the key of its own call, so its key counts too.
func freeKey(groups []Group, prefix string) string {
	used := map[string]bool{}
	for _, g := range groups {
		used[g.Root.Key] = true
		for _, r := range g.Repeats {
			used[r.Key] = true
		}
	}
	for n := 1; ; n++ {
		if key := fmt.Sprintf("%s-%d", prefix, n); !used[key] {
			return key
		}
	}
}

// create does the work of Create for the masked item it. names holds the
// entries of the directory and list its open items. The caller holds createMu.
// On an error, the result holds only Skipped.
func create(worktreeRoot string, it Item, names []string, list Listing, now time.Time) (Created, error) {
	var (
		out       = Created{Skipped: list.Warnings}
		failed    = Created{Skipped: list.Warnings}
		text      string
		truncated bool
		err       error
	)
	if root, ok := findRoot(list.Groups, it); ok {
		out.Repeats = len(root.Repeats)
		held := root.lines()
		text, truncated = TruncateBody(newLines(held, it.Body))
		// The second check is for a line that is longer than the body limit.
		// The store holds only its first part, so the full line looks new in
		// each call. The truncated text shows that it is there already.
		if newLines(held, text) == "" {
			out.Item, out.GroupID = root.Root, root.Root.ID
			if truncated {
				out.Warnings = []string{truncatedWarning(it.Key)}
			}
			return out, nil
		}
		it.Parent = root.Root.ID
	} else {
		text, truncated = TruncateBody(it.Body)
	}
	it.Body = text
	if truncated {
		out.Warnings = []string{truncatedWarning(it.Key)}
	}

	if len(names) >= MaxFiles {
		return failed, fmt.Errorf("%w: %d files, the limit is %d", ErrFull, len(names), MaxFiles)
	}

	data, err := it.Render()
	if err != nil {
		return failed, invalid("%s", err)
	}
	if len(data) > FileMaxBytes {
		// YAML escapes some characters, so header values that are inside
		// their own limit can still make a file that List skips.
		return failed, invalid("the item file has %d bytes, the limit is %d", len(data), FileMaxBytes)
	}

	it.ID, err = writeNew(Dir(worktreeRoot), data, now)
	if err != nil {
		return failed, err
	}
	out.Item, out.New, out.GroupID = it, true, it.ID
	if it.Parent != "" {
		out.GroupID = it.Parent
		out.Repeats++
	}
	return out, nil
}

// List returns the open items of kind, oldest first. An empty kind returns both
// kinds. A file that CheckFile refuses is skipped, with one warning that holds
// the text of CheckFile. A missing directory is an empty list. A directory that
// cannot be read gives ErrRead.
func List(worktreeRoot, kind string) (groups []Group, warnings []string, err error) {
	list, err := Scan(worktreeRoot, kind)
	return list.Groups, list.Warnings, err
}

// Scan is List with a record for each skipped file, for a caller that needs the
// name of the file or the reason and not only the text.
func Scan(worktreeRoot, kind string) (Listing, error) {
	return scanMax(worktreeRoot, kind, ListMaxFiles)
}

// scanMax does the work of Scan. Scan sends ListMaxFiles.
func scanMax(worktreeRoot, kind string, maxFiles int) (Listing, error) {
	names, err := readNames(worktreeRoot)
	if err != nil {
		return Listing{}, err
	}
	return scanNames(worktreeRoot, kind, names, maxFiles), nil
}

// Find returns the groups that idOrKey names. A valid item id names the group
// that holds the file with this id, as the root item or as a repeat. Any other
// text is the key of a root item, and two groups can have the same key. A key
// with the form of an id is never found by key.
func Find(groups []Group, idOrKey string) []Group {
	var found []Group
	if ValidID(idOrKey) {
		for _, g := range groups {
			if g.hasID(idOrKey) {
				found = append(found, g)
			}
		}
		return found
	}
	key := MaskLine(idOrKey)
	for _, g := range groups {
		if g.Root.Key == key {
			found = append(found, g)
		}
	}
	return found
}

// Row returns g in the output shape of the tools. The description holds the root
// text and each repeat text, with a blank line between them.
func (g Group) Row() history.DeferredIssue {
	texts := make([]string, 0, 1+len(g.Repeats))
	texts = append(texts, g.Root.Body)
	for _, r := range g.Repeats {
		texts = append(texts, r.Body)
	}
	return history.DeferredIssue{
		ID:          g.Root.ID,
		Created:     g.Root.Created,
		Source:      g.Root.Source,
		Priority:    g.Root.Priority,
		Description: strings.Join(texts, "\n\n"),
		Status:      history.StatusOpen,
		Severity:    g.Root.Severity,
		File:        g.Root.File,
		Line:        g.Root.Line,
		Reason:      g.Root.Reason,
		Key:         g.Root.Key,
		Repeats:     len(g.Repeats),
	}
}

// hasID reports whether id is the id of the root item or of a repeat.
func (g Group) hasID(id string) bool {
	if g.Root.ID == id {
		return true
	}
	for _, r := range g.Repeats {
		if r.ID == id {
			return true
		}
	}
	return false
}

// lines returns the set of line texts that the files of g hold.
func (g Group) lines() map[string]bool {
	held := map[string]bool{}
	add := func(body string) {
		for _, l := range strings.Split(body, "\n") {
			held[lineText(l)] = true
		}
	}
	add(g.Root.Body)
	for _, r := range g.Repeats {
		add(r.Body)
	}
	return held
}

// maskItem checks the required input and returns in with masked text. The body
// is not truncated: Create truncates it after it knows which lines are new.
func maskItem(in Item, now time.Time) (Item, error) {
	it := Item{
		Kind:     in.Kind,
		Key:      MaskLine(in.Key),
		Run:      MaskLine(in.Run),
		Branch:   MaskLine(in.Branch),
		Created:  MaskLine(in.Created),
		Source:   MaskLine(in.Source),
		Priority: MaskLine(in.Priority),
		Severity: MaskLine(in.Severity),
		File:     MaskLine(in.File),
		Line:     in.Line,
		Reason:   MaskLine(in.Reason),
		// ParseItem reads CR LF as LF, so the item is the same before and after the write.
		Body: MaskText(strings.ReplaceAll(in.Body, "\r\n", "\n")),
	}
	if it.Created == "" {
		it.Created = now.UTC().Format(time.RFC3339)
	}
	if err := it.validate(); err != nil {
		return Item{}, invalid("%s", err)
	}
	return it, nil
}

// findRoot returns the open group that the masked item it repeats. groups holds
// one kind only, oldest first.
func findRoot(groups []Group, it Item) (Group, bool) {
	for _, g := range groups {
		if g.Root.Key == it.Key {
			return g, true
		}
	}
	if it.Reason != history.ReasonNeedsDirection || it.File == "" {
		return Group{}, false
	}
	for _, g := range groups {
		if g.Root.Reason == it.Reason && g.Root.File == it.File {
			return g, true
		}
	}
	return Group{}, false
}

// newLines returns the non-blank lines of body whose text is not in held, each
// one time. It compares lines as internal/history does, and keeps each line as
// it is in body.
func newLines(held map[string]bool, body string) string {
	var out []string
	seen := map[string]bool{}
	for _, l := range strings.Split(body, "\n") {
		text := lineText(l)
		if text == "" || held[text] || seen[text] {
			continue
		}
		seen[text] = true
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// lineText trims a line and drops one leading "- " list marker.
func lineText(line string) string {
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
}

func truncatedWarning(key string) string {
	return MaskLine(fmt.Sprintf("The text of the item is longer than %d bytes and was truncated. Key: %s", BodyMaxBytes, key))
}

// readNames returns the name of each entry of the item directory, oldest item
// first. Entries with a name that is not valid come last, so they never push an
// item out of a list that is cut. A missing directory has no names.
func readNames(worktreeRoot string) ([]string, error) {
	entries, err := os.ReadDir(Dir(worktreeRoot))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: %w", ErrRead, err)
	}
	// os.ReadDir sorts by name, and the name starts with the UTC time.
	names := make([]string, 0, len(entries))
	var other []string
	for _, e := range entries {
		if _, ok := IDFromName(e.Name()); ok {
			names = append(names, e.Name())
		} else {
			other = append(other, e.Name())
		}
	}
	return append(names, other...), nil
}

// scanNames reads the first maxFiles files of names and returns the groups of
// kind, with one record and one warning for each skipped file.
func scanNames(worktreeRoot, kind string, names []string, maxFiles int) Listing {
	var out Listing
	if len(names) > maxFiles {
		out.Warnings = append(out.Warnings, fmt.Sprintf(
			"The item directory holds %d files. The list shows the oldest %d files only.", len(names), maxFiles))
		names = names[:maxFiles]
	}
	var list []Item
	for _, name := range names {
		it, err := CheckFile(worktreeRoot, name)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// Another call closed the item after the read of the directory.
		case err != nil:
			s := Skipped{Name: name, Unread: errors.Is(err, ErrRead), Text: MaskLine(err.Error())}
			out.Skipped = append(out.Skipped, s)
			out.Warnings = append(out.Warnings, s.Text)
		case kind == "" || it.Kind == kind:
			list = append(list, it)
		}
	}
	out.Groups = groupItems(list)
	return out
}

// groupItems puts each repeat into the group of its root item. Groups and
// repeats are in id order, which is the order of their time. An item whose
// parent is not in list is the root of its own group, so no text disappears
// when one branch closes an item that another branch repeats.
func groupItems(list []Item) []Group {
	byID := make(map[string]Item, len(list))
	for _, it := range list {
		byID[it.ID] = it
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })

	repeats := map[string][]Item{}
	var roots []Item
	for _, it := range list {
		if root := rootID(byID, it); root != it.ID {
			repeats[root] = append(repeats[root], it)
		} else {
			roots = append(roots, it)
		}
	}
	groups := make([]Group, 0, len(roots))
	for _, r := range roots {
		groups = append(groups, Group{Root: r, Repeats: repeats[r.ID]})
	}
	return groups
}

// rootID follows the parents of it to the last one that is in byID and has the
// same kind. A repeat of a repeat is possible: a repeat with no parent on disk
// acts as a root item, and a later merge can bring the parent back. A hand
// edit can make a circle of parents; its oldest item is then the root.
func rootID(byID map[string]Item, it Item) string {
	seen := map[string]bool{}
	for {
		seen[it.ID] = true
		parent, ok := byID[it.Parent]
		if !ok || parent.Kind != it.Kind {
			return it.ID
		}
		if seen[parent.ID] {
			return oldestInCircle(byID, parent)
		}
		it = parent
	}
}

// oldestInCircle returns the lowest id of the circle of parents that start is in.
func oldestInCircle(byID map[string]Item, start Item) string {
	oldest := start.ID
	for it := byID[start.Parent]; it.ID != start.ID; it = byID[it.Parent] {
		oldest = min(oldest, it.ID)
	}
	return oldest
}

// writeNew writes data to a new file of dir and returns its item id. An
// existing file never changes: a name that exists gets a new random part.
func writeNew(dir string, data []byte, now time.Time) (string, error) {
	if err := fsx.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("%w: %w", ErrWrite, err)
	}
	stamp := now.UTC().Format("20060102T150405Z")
	var last error
	for range createTries {
		part, err := randomPart()
		if err != nil {
			return "", fmt.Errorf("%w: %w", ErrWrite, err)
		}
		id := stamp + "-" + part
		err = createFile(filepath.Join(dir, FileName(id)), data)
		if err == nil {
			return id, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", fmt.Errorf("%w: %w", ErrWrite, err)
		}
		last = err
	}
	return "", fmt.Errorf("%w: no free file name after %d tries: %w", ErrWrite, createTries, last)
}

// createExclusive writes data to a new file at path with mode 0644. An existing
// path stays unchanged and gives an error that matches fs.ErrExist. When the
// write fails after the create, it removes the part that it wrote.
func createExclusive(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	err = writeData(f, data)
	if err == nil {
		// The umask of the process can take bits away from the open mode.
		err = f.Chmod(0o644)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		// Best-effort cleanup; the original error is returned.
		_ = os.Remove(path)
	}
	return err
}
