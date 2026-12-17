// Package tools: instruction lists in the state of the dashboard Setup tab.
//
// setupInstructionState turns the [instructions] section of the three config
// files into the lists that the page shows. It reuses the decoded files of
// DashboardSetupState, so the lists need no second read.

package tools

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/rnagrodzki/sdlc-plugin/internal/config"
	"github.com/rnagrodzki/sdlc-plugin/internal/items"
)

// setupInstructionErrorMax is the most characters (not bytes) of an error text
// for the page. A longer text is cut there and ends with "…".
const setupInstructionErrorMax = 500

// setupInstructionHashLen is the count of hex characters of a list hash.
const setupInstructionHashLen = 16

// setupInstructionHashFailed is the hash of a list that cannot become JSON. It
// is not "", because "" means that the file does not hold the key.
const setupInstructionHashFailed = "not-hashed"

// The files that hold instruction lists, as the keys of
// DashboardSetupInstructions.Files and .Errors.
const (
	setupInstructionFileTeam    = "team"
	setupInstructionFileProject = "project"
	setupInstructionFileUser    = "user"
)

// The groups of an instruction key.
const (
	setupInstructionGroupSkill    = "skill"
	setupInstructionGroupShipStep = "ship-step"
)

// setupInstructionNoUserPath is the error text of the user file on a machine
// with no user config path.
const setupInstructionNoUserPath = "No user config path on this machine."

// DashboardSetupInstruction is one entry of an instruction list.
type DashboardSetupInstruction struct {
	Text                 string `json:"text"`
	NormalQuestions      bool   `json:"normalQuestions"`
	CriticalQuestions    bool   `json:"criticalQuestions"`
	OnQuestionNotAllowed string `json:"onQuestionNotAllowed"` // one of the config.OnQuestionNotAllowed* constants
}

// DashboardSetupInstructionList is the list of one key in one file.
type DashboardSetupInstructionList struct {
	Hash    string                      `json:"hash"`    // see setupInstructionHash
	Entries []DashboardSetupInstruction `json:"entries"` // never null
}

// DashboardSetupInstructionKey is the row text of one instruction key.
type DashboardSetupInstructionKey struct {
	Key   string `json:"key"`   // "pr"
	Label string `json:"label"` // "/pr"
	Group string `json:"group"` // one of the setupInstructionGroup* constants
	When  string `json:"when"`  // "After /pr, or after the pr step of /ship."
}

// DashboardSetupInstructions is the instruction part of the Setup state.
type DashboardSetupInstructions struct {
	Keys []DashboardSetupInstructionKey `json:"keys"`
	// Files maps a file (a setupInstructionFile* constant), then the key, to
	// the list. An absent key has no entry.
	Files map[string]map[string]DashboardSetupInstructionList `json:"files"`
	// Errors maps a file to its error text. A file with an error has no lists.
	Errors map[string]string `json:"errors"`
}

// setupInstructionKeyText is the row text of one key.
type setupInstructionKeyText struct {
	label string
	when  string
}

// setupInstructionKeyTexts holds the row text of each key of
// config.InstructionKeys. TestSetupInstructionKeys_EveryKeyHasText fails when a
// key has no entry.
var setupInstructionKeyTexts = map[string]setupInstructionKeyText{
	"execute":             {"/execute", "After /execute, or after the execute step of /ship."},
	"commit":              {"/commit", "After /commit, or after the commit step of /ship."},
	"review":              {"/review", "After /review, or after the review step of /ship."},
	"received-review":     {"/received-review", "After /received-review, or after /ship runs it behind the review step."},
	"harden":              {"/harden", "After /harden, or after the harden step of /ship. A hand edit of [harden.instructions] sets the rules for what harden writes."},
	"pr":                  {"/pr", "After /pr, or after the pr step of /ship."},
	"verify-pipeline":     {"/verify-pipeline", "After /verify-pipeline, or after the verify-pipeline step of /ship."},
	"ship":                {"/ship", "At the end of a /ship run, after the last step."},
	"commit-fixes":        {"commit-fixes", "In a /ship run, after the commit of the received-review fixes."},
	"verify-openspec":     {"verify-openspec", "In a /ship run, after the verify-openspec step."},
	"archive-openspec":    {"archive-openspec", "In a /ship run, after the archive-openspec step."},
	"learnings-commit":    {"learnings-commit", "In a /ship run, after the learnings-commit step."},
	"await-remote-review": {"await-remote-review", "In a /ship run, after the await-remote-review step."},
}

// setupInstructionKeys returns the rows of all instruction keys, in the order
// of config.InstructionKeys.
func setupInstructionKeys() []DashboardSetupInstructionKey {
	keys := make([]DashboardSetupInstructionKey, 0, len(config.InstructionKeys))
	for _, key := range config.InstructionKeys {
		t := setupInstructionKeyTexts[key]
		keys = append(keys, DashboardSetupInstructionKey{Key: key, Label: t.label, Group: setupInstructionGroup(key), When: t.when})
	}
	return keys
}

// setupInstructionGroup returns the group of key. The "skill" group holds the
// keys that a skill can run outside a ship run, and the end list of /ship.
func setupInstructionGroup(key string) string {
	if key == config.InstructionKeyShip || slices.Contains(config.StandaloneInstructionKeys, key) {
		return setupInstructionGroupSkill
	}
	return setupInstructionGroupShipStep
}

// setupInstructionHash returns the hash of a list: the first
// setupInstructionHashLen hex characters of the SHA-256 of entries as JSON. A
// nil list hashes as an empty list. The result is never "".
func setupInstructionHash(entries []DashboardSetupInstruction) string {
	if entries == nil {
		entries = []DashboardSetupInstruction{}
	}
	b, err := json.Marshal(entries)
	if err != nil { // a slice of plain fields cannot fail to marshal
		return setupInstructionHashFailed
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:setupInstructionHashLen]
}

// setupInstructionErrorText gives the text of err for the page. An
// *InstructionsError becomes Field + ": " + Problem + " " + Fix. Problem and
// Fix each get a period only when they do not end with one. Any other error
// keeps its text. Then items.MaskText masks the text. A text over
// setupInstructionErrorMax characters is cut so that the result, with its "…",
// has setupInstructionErrorMax characters. The cut is at the end of the
// Problem, so the Fix stays. Only a Fix that fills the limit alone is cut too.
func setupInstructionErrorText(err error) string {
	text, fix := err.Error(), ""
	var ie *config.InstructionsError
	if errors.As(err, &ie) {
		text = ie.Field + ": " + setupInstructionSentence(ie.Problem)
		fix = items.MaskText(" " + setupInstructionSentence(ie.Fix))
	}
	text = items.MaskText(text)
	if utf8.RuneCountInString(fix) >= setupInstructionErrorMax {
		text, fix = text+fix, ""
	}
	room := setupInstructionErrorMax - utf8.RuneCountInString(fix)
	runes := []rune(text)
	if len(runes) <= room {
		return text + fix
	}
	return string(runes[:room-1]) + "…" + fix
}

// setupInstructionSentence adds a period to s when s does not end with one.
func setupInstructionSentence(s string) string {
	if strings.HasSuffix(s, ".") {
		return s
	}
	return s + "."
}

// setupInstructionEntries converts a parsed list to the entries of the page.
func setupInstructionEntries(list []config.Instruction) []DashboardSetupInstruction {
	entries := make([]DashboardSetupInstruction, len(list))
	for i, in := range list {
		entries[i] = DashboardSetupInstruction{
			Text:                 in.Text,
			NormalQuestions:      in.NormalQuestions,
			CriticalQuestions:    in.CriticalQuestions,
			OnQuestionNotAllowed: in.OnQuestionNotAllowed,
		}
	}
	return entries
}

// setupInstructionDocs holds the decoded config files. A file that does not
// exist has a nil doc.
type setupInstructionDocs struct {
	team    map[string]any
	project map[string]any
	user    map[string]any
}

// setupInstructionState returns the instruction part of the Setup state. A
// state that is not SetupStateReady gives empty maps. A file with a bad section has no
// lists, an entry in Errors, and one note through addNote. A machine with no
// user config path has an error text and no note.
func setupInstructionState(state string, files DashboardSetupFiles, docs setupInstructionDocs,
	addNote func(string)) DashboardSetupInstructions {
	out := DashboardSetupInstructions{
		Keys: setupInstructionKeys(),
		Files: map[string]map[string]DashboardSetupInstructionList{
			setupInstructionFileTeam:    {},
			setupInstructionFileProject: {},
			setupInstructionFileUser:    {},
		},
		Errors: map[string]string{},
	}
	if state != SetupStateReady {
		return out
	}
	sources := []struct {
		name   string
		label  string
		source string
		doc    map[string]any
	}{
		{setupInstructionFileTeam, files.Config, config.InstructionSourceTeam, docs.team},
		{setupInstructionFileProject, files.Project, config.InstructionSourceProjectLocal, docs.project},
		{setupInstructionFileUser, files.User, config.InstructionSourceUser, docs.user},
	}
	for _, s := range sources {
		if s.name == setupInstructionFileUser && s.label == "" {
			out.Errors[s.name] = setupInstructionNoUserPath
			continue
		}
		lists, err := config.ParseInstructionLists(s.label, s.source, s.doc[setupInstructionsSection])
		if err != nil {
			text := setupInstructionErrorText(err)
			out.Errors[s.name] = text
			addNote(text)
			continue
		}
		for key, list := range lists {
			entries := setupInstructionEntries(list)
			out.Files[s.name][key] = DashboardSetupInstructionList{Hash: setupInstructionHash(entries), Entries: entries}
		}
	}
	return out
}
