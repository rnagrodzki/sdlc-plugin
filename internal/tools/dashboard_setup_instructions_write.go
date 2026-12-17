// Package tools: save of instruction lists from the dashboard Setup tab.
//
// A save replaces or removes whole lists of the [instructions] sections of
// the team, project and user files. checkSetupInstructionRequest checks the
// request and reads no file. checkSetupInstructions checks each change against
// the lists on disk. writeSetupInstructions writes last, one file at a time.
// A user list and a project list of one key are both valid, so a user save
// never changes the project file.

package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2/unstable"

	"github.com/rnagrodzki/sdlc-plugin/internal/config"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// setupInstructionsSection is the config section of the lists, and the section
// name of their rows in the answer.
const setupInstructionsSection = "instructions"

// maxSetupInstructionChanges is one change for each key in each file.
var maxSetupInstructionChanges = len(setupInstructionFileOrder) * len(config.InstructionKeys)

// setupInstructionCountNote tells how an error counts the changes.
const setupInstructionCountNote = " (the first change is instructions[1])"

// The ops of an instruction change.
const (
	setupInstructionOpSet    = "set"
	setupInstructionOpRemove = "remove"
)

// setupInstructionOps holds each op.
var setupInstructionOps = []string{setupInstructionOpSet, setupInstructionOpRemove}

// setupInstructionRefusal is the message of a refused list. It is a text for
// the page, not for a log.
type setupInstructionRefusal string

func (r setupInstructionRefusal) Error() string { return string(r) }

// errSetupInstructionTooLarge marks a write whose result is over the size limit.
var errSetupInstructionTooLarge = errors.New("the file would be too large after the write")

// DashboardSetupInstructionChange is one changed list. It is a field of an
// HTTP request of the dashboard, not an input of an MCP tool.
type DashboardSetupInstructionChange struct {
	File    string                      `json:"file"`              // "team" | "project" | "user"
	Key     string                      `json:"key"`               // one of config.InstructionKeys
	Op      string                      `json:"op"`                // "set" replaces the list | "remove" deletes the key
	Hash    string                      `json:"hash"`              // the hash from the state. "" when the key was absent
	Entries []DashboardSetupInstruction `json:"entries,omitempty"` // necessary for "set", refused for "remove"
}

// id names the list of the change in an answer row, for example "project/pr".
func (c DashboardSetupInstructionChange) id() string { return c.File + "/" + c.Key }

// writeInstructionsFunc writes one [instructions] section. Tests replace it.
var writeInstructionsFunc = config.WriteFileSection

// setupInstructionFileOrder is the write order of the files.
var setupInstructionFileOrder = []string{setupInstructionFileUser, setupInstructionFileTeam, setupInstructionFileProject}

// setupInstructionWrite is the write of the [instructions] section of one file.
type setupInstructionWrite struct {
	path    string
	section map[string]any // the stored section with each change applied
	ids     []string       // the changed lists, in request order ("project/pr")
}

// checkSetupInstructionRequest checks the request rules of the instruction
// changes. It reads no file. An error names the place of the change, counted
// from 1 as in the config errors of a list, and never prints a sent value.
func checkSetupInstructionRequest(changes []DashboardSetupInstructionChange) error {
	if len(changes) > maxSetupInstructionChanges {
		return setupRequestError(
			fmt.Sprintf("instructions has %d entries, over the limit of %d", len(changes), maxSetupInstructionChanges),
			fmt.Sprintf("Save at most %d instruction lists at one time.", maxSetupInstructionChanges))
	}
	seen := map[string]int{}
	for i, c := range changes {
		place := fmt.Sprintf("instructions[%d]", i+1)
		if !slices.Contains(setupInstructionFileOrder, c.File) {
			return setupRequestError(place+".file is not a known file"+setupInstructionCountNote,
				"Use one of: "+strings.Join(setupInstructionFileOrder, ", ")+".")
		}
		if !slices.Contains(config.InstructionKeys, c.Key) {
			return setupRequestError(place+".key is not a known key"+setupInstructionCountNote,
				"Use one of: "+strings.Join(config.InstructionKeys, ", ")+".")
		}
		if !slices.Contains(setupInstructionOps, c.Op) {
			return setupRequestError(place+".op is not a known op"+setupInstructionCountNote,
				"Use one of: "+strings.Join(setupInstructionOps, ", ")+".")
		}
		if first, ok := seen[c.id()]; ok {
			return setupRequestError(
				fmt.Sprintf("instructions[%d] and %s change the same list%s", first, place, setupInstructionCountNote),
				"Send one change for each file and key.")
		}
		seen[c.id()] = i + 1
		if c.Op == setupInstructionOpSet && c.Entries == nil {
			return setupRequestError(place+" has op set with no entries", "Send entries, or use remove.")
		}
		if c.Op == setupInstructionOpRemove && c.Entries != nil {
			return setupRequestError(place+" has op remove with entries", "Send no entries with remove.")
		}
	}
	return nil
}

// setupInstructionDisk is the [instructions] section of one file on disk.
type setupInstructionDisk struct {
	path    string
	source  string // an InstructionSource* constant of config
	section map[string]any
	lists   map[string][]config.Instruction
	err     error // the config error of the section
}

// readSetupInstructionDisk reads the section of file (a setupInstructionFile*
// constant) through docs. found is false for the user file on a machine with
// no user config path. err is an error of the whole file. A bad section is in
// the err field of the result.
func readSetupInstructionDisk(root, file string, docs setupDocCache) (d *setupInstructionDisk, found bool, err error) {
	d = &setupInstructionDisk{}
	switch file {
	case setupInstructionFileTeam:
		d.path, d.source = filepath.Join(root, paths.DataDir, paths.ConfigFile), config.InstructionSourceTeam
	case setupInstructionFileProject:
		d.path, d.source = filepath.Join(root, paths.DataDir, paths.LocalConfigFile), config.InstructionSourceProjectLocal
	default:
		userPath, ok := config.UserConfigPath()
		if !ok {
			return nil, false, nil
		}
		d.path, d.source = userPath, config.InstructionSourceUser
	}
	doc, err := docs.read(d.path)
	if err != nil {
		return nil, true, err
	}
	// A section that is not a table gives d.err, so section stays nil then.
	d.section, _ = doc[setupInstructionsSection].(map[string]any)
	d.lists, d.err = config.ParseInstructionLists(d.path, d.source, doc[setupInstructionsSection])
	return d, true, nil
}

// checkSetupInstructions checks the instruction changes against the files on
// disk and returns the write of each changed file, by file name.
// checkSetupInstructionRequest already checked the request rules. It reads
// only the files that a change names, through docs. Each refused list gives one
// field error of a *DashboardSetupInvalid.
func checkSetupInstructions(root string, changes []DashboardSetupInstructionChange, docs setupDocCache) (map[string]*setupInstructionWrite, error) {
	disks := map[string]*setupInstructionDisk{} // nil for the user file with no path
	writes := map[string]*setupInstructionWrite{}
	var refused []SetupFieldError
	for _, c := range changes {
		disk, ok := disks[c.File]
		if !ok {
			d, found, err := readSetupInstructionDisk(root, c.File, docs)
			if err != nil {
				return nil, err
			}
			if found {
				disk = d
				writes[c.File] = &setupInstructionWrite{path: d.path, section: setupCopyTable(d.section)}
			}
			disks[c.File] = disk
		}
		value, err := checkSetupInstructionChange(c, disk)
		if err != nil {
			refused = append(refused, SetupFieldError{
				Section: setupInstructionsSection, Field: c.id(), Path: setupInstructionsSection + "." + c.Key, Message: setupInstructionErrorText(err),
			})
			continue
		}
		w := writes[c.File]
		w.ids = append(w.ids, c.id())
		if c.Op == setupInstructionOpRemove {
			delete(w.section, c.Key)
		} else {
			w.section[c.Key] = value
		}
	}
	if len(refused) > 0 {
		return nil, &DashboardSetupInvalid{Fields: refused}
	}
	return writes, nil
}

// checkSetupInstructionChange checks one change against disk, which is nil
// when there is no file path. It returns the value to store for a set, or nil
// for a remove. An error is the reason of a refused change
// (setupInstructionErrorText gives its text). A set with the list that disk
// already holds returns the stored value, so its form stays.
func checkSetupInstructionChange(c DashboardSetupInstructionChange, disk *setupInstructionDisk) (any, error) {
	if disk == nil {
		return nil, setupInstructionRefusal(setupInstructionNoUserPath)
	}
	if c.Op == setupInstructionOpSet && len(c.Entries) == 0 && c.File != setupInstructionFileProject {
		return nil, setupInstructionRefusal("Only the project file can hold an empty list. To delete this list, use remove.")
	}
	if disk.err != nil {
		return nil, disk.err
	}
	diskHash := ""
	stored, present := disk.lists[c.Key]
	if present {
		diskHash = setupInstructionHash(setupInstructionEntries(stored))
	}
	if c.Hash != diskHash {
		return nil, setupInstructionRefusal("The list changed on disk. Reload the page.")
	}
	if c.Op == setupInstructionOpRemove {
		if !present {
			return nil, setupInstructionRefusal("The file does not hold this list, so there is nothing to remove. Reload the page.")
		}
		return nil, nil
	}
	sent := make([]any, len(c.Entries))
	for i, e := range c.Entries {
		sent[i] = map[string]any{
			config.InstructionFieldText:                 e.Text,
			config.InstructionFieldNormalQuestions:      e.NormalQuestions,
			config.InstructionFieldCriticalQuestions:    e.CriticalQuestions,
			config.InstructionFieldOnQuestionNotAllowed: e.OnQuestionNotAllowed,
		}
	}
	lists, err := config.ParseInstructionLists(disk.path, disk.source, map[string]any{c.Key: sent})
	if err != nil {
		return nil, err
	}
	entries := setupInstructionEntries(lists[c.Key])
	if present && setupInstructionHash(entries) == diskHash {
		return disk.section[c.Key], nil
	}
	return setupInstructionValue(entries), nil
}

// setupInstructionValue returns the stored value of entries. A setting with
// its default value is left out.
func setupInstructionValue(entries []DashboardSetupInstruction) []any {
	out := make([]any, len(entries))
	for i, e := range entries {
		table := map[string]any{config.InstructionFieldText: e.Text}
		if e.NormalQuestions {
			table[config.InstructionFieldNormalQuestions] = true
		}
		if e.CriticalQuestions {
			table[config.InstructionFieldCriticalQuestions] = true
		}
		if e.OnQuestionNotAllowed != config.OnQuestionNotAllowedSkip {
			table[config.InstructionFieldOnQuestionNotAllowed] = e.OnQuestionNotAllowed
		}
		out[i] = table
	}
	return out
}

// writeSetupInstructions writes the [instructions] section of each changed
// file in the order of setupInstructionFileOrder, and adds one row for each
// changed list to out. A file that fails gets its lists in out.Failed, and the
// next file still runs.
func writeSetupInstructions(root string, writes map[string]*setupInstructionWrite, out *DashboardSetupSaveOut) {
	for _, file := range setupInstructionFileOrder {
		w := writes[file]
		if w == nil {
			continue
		}
		rewrote := false
		err := checkSetupInstructionWrite(root, w)
		if err == nil {
			rewrote, err = writeInstructionsFunc(w.path, setupInstructionsSection, w.section)
		}
		if err != nil {
			res := SetupWriteSectionsOut{
				sectionErrs:    map[string]string{setupInstructionsSection: setupInstructionErrorText(err)},
				sectionRefused: map[string]bool{setupInstructionsSection: errors.Is(err, config.ErrWouldDropComments)},
			}
			for _, id := range w.ids {
				f := setupWriteFailure(setupInstructionsSection, id, setupInstructionsSection, w.path, res)
				if errors.Is(err, errSetupInstructionTooLarge) {
					f.Suggestion = "Shorten the instruction lists or remove one, then save again."
				}
				out.Failed = append(out.Failed, f)
			}
			continue
		}
		for _, id := range w.ids {
			out.Written = append(out.Written, DashboardSetupWrite{Section: setupInstructionsSection, ID: id, File: w.path})
		}
		if rewrote {
			out.Warnings = append(out.Warnings, rewroteWarning(setupInstructionsSection, w.path))
		}
	}
	out.OK = len(out.Failed) == 0
}

// checkSetupInstructionWrite runs the write of w on a copy of its file in the
// scratch folder of root. It refuses a write that would delete a comment or
// make a file that is too large for the next read. config.WriteFileSection
// keeps comment lines between tables, but it deletes, with no error, a comment
// inside a replaced inline array and a trailing comment of a line that it
// replaces. A check that cannot run refuses the write. Only a write that
// WriteFileSection itself refuses to save a comment is not an error here: the
// real write refuses it too, with the real path.
func checkSetupInstructionWrite(root string, w *setupInstructionWrite) error {
	// The form save can have changed the file, so docs can be old here.
	before, err := readFileFunc(w.path)
	exists := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read %s: %w", w.path, err)
	}
	dir, err := scratchMkdirTemp(root, "sdlc-setup-instructions-")
	if err != nil {
		return fmt.Errorf("make a folder to check the write: %w", err)
	}
	// A copy that stays does not change the result of the save. scratchMkdirTemp
	// removes old copies.
	defer func() { _ = os.RemoveAll(dir) }()
	// The base name selects the template tips that the write restores.
	preview := filepath.Join(dir, filepath.Base(w.path))
	if exists {
		if err := writeFileFunc(preview, before, 0o600); err != nil {
			return fmt.Errorf("copy %s to check the write: %w", w.path, err)
		}
	}
	if _, err := config.WriteFileSection(preview, setupInstructionsSection, setupCopyTable(w.section)); errors.Is(err, config.ErrWouldDropComments) {
		return nil
	} else if err != nil {
		return fmt.Errorf("check the write of [%s] in %s on a copy: %w", setupInstructionsSection, w.path, err)
	}
	after, err := readFileFunc(preview)
	if err != nil {
		return fmt.Errorf("read the check copy of %s: %w", w.path, err)
	}
	if len(after) > maxCheckedFileBytes {
		return fmt.Errorf("%w: %s would have %d bytes. The limit is %d", errSetupInstructionTooLarge, w.path, len(after), maxCheckedFileBytes)
	}
	lost, err := setupLostComment(before, after)
	if err != nil {
		return fmt.Errorf("compare the comments of %s: %w", w.path, err)
	}
	if lost != "" {
		return fmt.Errorf("%w: the write of [%s] in %s would delete this comment: %s", config.ErrWouldDropComments, setupInstructionsSection, w.path, lost)
	}
	return nil
}

// setupLostComment returns the first comment of the TOML text before that the
// text after does not hold, or "". A comment that occurs n times in before
// must occur at least n times in after. A commented line that the write turned
// into a live line is not lost: the write makes "[instructions]" from the
// "# [instructions]" of the local.toml template.
func setupLostComment(before, after []byte) (string, error) {
	old, err := setupTOMLComments(before)
	if err != nil {
		return "", err
	}
	kept, err := setupTOMLComments(after)
	if err != nil {
		return "", err
	}
	count := map[string]int{}
	for _, c := range kept {
		count[c]++
	}
	live := map[string]bool{}
	for _, line := range strings.Split(string(after), "\n") {
		live[strings.TrimSpace(line)] = true
	}
	for _, c := range old {
		if count[c] > 0 {
			count[c]--
			continue
		}
		if body := strings.TrimSpace(strings.TrimPrefix(c, "#")); body == "" || !live[body] {
			return c, nil
		}
	}
	return "", nil
}

// setupTOMLComments returns each comment of data in file order: comment lines,
// trailing comments, and comments inside arrays.
func setupTOMLComments(data []byte) ([]string, error) {
	var p unstable.Parser
	p.KeepComments = true
	p.Reset(data)
	var out []string
	var walk func(n *unstable.Node)
	walk = func(n *unstable.Node) {
		for ; n.Valid(); n = n.Next() {
			if n.Kind == unstable.Comment {
				out = append(out, strings.TrimSpace(string(n.Data)))
			}
			walk(n.Child())
		}
	}
	for p.NextExpression() {
		walk(p.Expression())
	}
	return out, p.Error()
}
