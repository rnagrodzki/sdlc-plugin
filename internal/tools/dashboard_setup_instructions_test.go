package tools

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/rnagrodzki/sdlc-plugin/internal/config"
)

const setupInstructionsEllipsis = "…"

func TestSetupInstructionKeys_EveryKeyHasText(t *testing.T) {
	keys := setupInstructionKeys()
	if len(keys) != len(config.InstructionKeys) {
		t.Fatalf("keys = %d, want %d", len(keys), len(config.InstructionKeys))
	}
	for i, k := range keys {
		if k.Key != config.InstructionKeys[i] {
			t.Errorf("key %d = %q, want %q", i, k.Key, config.InstructionKeys[i])
		}
		wantLabel, whenStart := "/"+k.Key, "After /"+k.Key+", or after "
		switch {
		case k.Key == config.InstructionKeyShip:
			whenStart = "At the end of a /ship run"
		case k.Group == setupInstructionGroupShipStep:
			wantLabel, whenStart = k.Key, "In a /ship run, after the "
		}
		if k.Label != wantLabel || !strings.HasPrefix(k.When, whenStart) || !strings.HasSuffix(k.When, ".") {
			t.Errorf("key %q has label %q and when %q, want %q and a text that starts with %q", k.Key, k.Label, k.When, wantLabel, whenStart)
		}
		if k.Group != setupInstructionGroupSkill && k.Group != setupInstructionGroupShipStep {
			t.Errorf("key %q has group %q", k.Key, k.Group)
		}
	}
	for key := range setupInstructionKeyTexts {
		found := false
		for _, k := range config.InstructionKeys {
			found = found || k == key
		}
		if !found {
			t.Errorf("row text for %q, which is not an instruction key", key)
		}
	}
	for _, k := range keys {
		if k.Key == "pr" && k.When != "After /pr, or after the pr step of /ship." {
			t.Errorf("pr when = %q", k.When)
		}
	}
	groups := map[string]string{}
	for _, k := range keys {
		groups[k.Key] = k.Group
	}
	for _, key := range []string{"execute", "commit", "review", "received-review", "harden", "pr", "verify-pipeline", "ship"} {
		if groups[key] != "skill" {
			t.Errorf("%s group = %q, want skill", key, groups[key])
		}
	}
	for _, key := range []string{"commit-fixes", "verify-openspec", "archive-openspec", "learnings-commit", "await-remote-review"} {
		if groups[key] != "ship-step" {
			t.Errorf("%s group = %q, want ship-step", key, groups[key])
		}
	}
	if !strings.Contains(setupInstructionKeyTexts["harden"].when, "[harden.instructions]") {
		t.Error("harden row text does not name [harden.instructions]")
	}
}

func TestSetupInstructionState_ListsPerFile(t *testing.T) {
	root, userPath := dashSetupRoot(t)
	dashSetupConfig(t, root, `
[[instructions.pr]]
text = ["Open the PR.", "Link the ticket."]
normalQuestions = true
onQuestionNotAllowed = "decide"

[[instructions.pr]]
text = "Last."
`)
	dashSetupWrite(t, filepath.Join(root, ".sdlc-v2", "local.toml"), "instructions.review = []\n")
	dashSetupWrite(t, userPath, "[[instructions.commit]]\ntext = \"User commit.\"\ncriticalQuestions = true\n")

	out := dashSetupState(t, root)
	in := out.Instructions
	if len(in.Keys) != len(config.InstructionKeys) {
		t.Fatalf("keys = %d, want %d", len(in.Keys), len(config.InstructionKeys))
	}
	team := in.Files["team"]["pr"]
	want := []DashboardSetupInstruction{
		{Text: "Open the PR.", NormalQuestions: true, OnQuestionNotAllowed: "decide"},
		{Text: "Link the ticket.", NormalQuestions: true, OnQuestionNotAllowed: "decide"},
		{Text: "Last.", OnQuestionNotAllowed: "skip"},
	}
	if len(team.Entries) != len(want) {
		t.Fatalf("team pr = %+v", team.Entries)
	}
	for i := range want {
		if team.Entries[i] != want[i] {
			t.Errorf("team pr[%d] = %+v, want %+v", i, team.Entries[i], want[i])
		}
	}
	if team.Hash != setupInstructionHash(want) || len(team.Hash) != 16 {
		t.Errorf("team hash = %q", team.Hash)
	}
	proj, ok := in.Files["project"]["review"]
	if !ok || proj.Entries == nil || len(proj.Entries) != 0 {
		t.Errorf("project review = %+v, ok=%v, want an empty non-nil list", proj, ok)
	}
	if _, ok := in.Files["project"]["pr"]; ok {
		t.Error("project has a pr list that the file does not set")
	}
	if u := in.Files["user"]["commit"]; len(u.Entries) != 1 || !u.Entries[0].CriticalQuestions {
		t.Errorf("user commit = %+v", u)
	}
	if len(in.Errors) != 0 {
		t.Errorf("errors = %v, want none", in.Errors)
	}
	b, _ := json.Marshal(out)
	if strings.Contains(string(b), "null") {
		t.Errorf("state JSON holds null: %s", b)
	}
}

func TestSetupInstructionState_BadEntryOfOneFile(t *testing.T) {
	root, userPath := dashSetupRoot(t)
	dashSetupConfig(t, root, "[[instructions.pr]]\ntext = \"Team.\"\n")
	dashSetupWrite(t, userPath, "[[instructions.pr]]\ntext = \"  \"\n")

	out := dashSetupState(t, root)
	in := out.Instructions
	text, ok := in.Errors["user"]
	if !ok || !strings.HasPrefix(text, "instructions.pr[1].text: ") || !strings.HasSuffix(text, ".") {
		t.Fatalf("errors[user] = %q", text)
	}
	if len(in.Files["user"]) != 0 || in.Files["user"] == nil {
		t.Errorf("user lists = %v, want {}", in.Files["user"])
	}
	if len(in.Files["team"]["pr"].Entries) != 1 {
		t.Errorf("team lists are gone: %v", in.Files["team"])
	}
	if want := dashSetupWantConfigError(root, text); out.ConfigError != want {
		t.Errorf("configError = %q, want %q", out.ConfigError, want)
	}
}

// A bad section in the project file gives an error for that file only. Two bad
// files give two errors and two notes.
func TestSetupInstructionState_BadProjectFile(t *testing.T) {
	root, userPath := dashSetupRoot(t)
	dashSetupConfig(t, root, "[[instructions.pr]]\ntext = \"Team.\"\n")
	dashSetupWrite(t, filepath.Join(root, ".sdlc-v2", "local.toml"), "[[instructions.nope]]\ntext = \"a\"\n")
	dashSetupWrite(t, userPath, "[[instructions.commit]]\ntext = \"User.\"\n")

	out := dashSetupState(t, root)
	in := out.Instructions
	project := in.Errors["project"]
	if want := "instructions.nope: \"nope\" is not a ship step name and not \"ship\". use one of: " + strings.Join(config.InstructionKeys, ", ") + "."; project != want {
		t.Errorf("errors[project] = %q, want %q", project, want)
	}
	if len(in.Errors) != 1 || in.Files["project"] == nil || len(in.Files["project"]) != 0 {
		t.Errorf("errors = %v, project lists = %v; want one error and {}", in.Errors, in.Files["project"])
	}
	if len(in.Files["team"]["pr"].Entries) != 1 || len(in.Files["user"]["commit"].Entries) != 1 {
		t.Errorf("a list of another file is gone: %v", in.Files)
	}

	dashSetupWrite(t, userPath, "[[instructions.commit]]\ntext = \"\"\n")
	out = dashSetupState(t, root)
	user := out.Instructions.Errors["user"]
	if len(out.Instructions.Errors) != 2 || out.Instructions.Errors["project"] != project || !strings.HasPrefix(user, "instructions.commit[1].text: ") {
		t.Errorf("errors = %v, want the project and the user error", out.Instructions.Errors)
	}
	if !strings.Contains(out.ConfigError, project) || !strings.Contains(out.ConfigError, user) {
		t.Errorf("configError = %q, want both notes", out.ConfigError)
	}
}

// The state masks a secret of a bad entry, also in configError.
func TestSetupInstructionState_ErrorIsMasked(t *testing.T) {
	const secret = "ghp_abcdefghijklmnopqrstuvwxyz0123456789"
	root, _ := dashSetupRoot(t)
	dashSetupConfig(t, root, "[jira]\ndefaultProject = \"A\"\n")
	dashSetupWrite(t, filepath.Join(root, ".sdlc-v2", "local.toml"), "[[instructions.pr]]\ntext = \"a\"\nonQuestionNotAllowed = \""+secret+"\"\n")
	out := dashSetupState(t, root)
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), secret) {
		t.Errorf("the state holds the secret: %s", b)
	}
	if !strings.HasSuffix(out.Instructions.Errors["project"], "use \"skip\" or \"decide\".") {
		t.Errorf("errors[project] = %q, want the fix at the end", out.Instructions.Errors["project"])
	}
}

func TestSetupInstructionState_SectionNotATable(t *testing.T) {
	root, _ := dashSetupRoot(t)
	dashSetupConfig(t, root, "instructions = 1\n")
	out := dashSetupState(t, root)
	text := out.Instructions.Errors["team"]
	if !strings.HasPrefix(text, "instructions: the value is not a table.") {
		t.Fatalf("errors[team] = %q", text)
	}
	if !strings.Contains(out.ConfigError, text) {
		t.Errorf("configError = %q, want the note %q", out.ConfigError, text)
	}
}

func TestSetupInstructionState_NoUserPath(t *testing.T) {
	root, _ := dashSetupRoot(t)
	t.Setenv(config.UserConfigPathEnv, "")
	for _, env := range []string{"HOME", "USERPROFILE", "home"} {
		t.Setenv(env, "")
	}
	dashSetupConfig(t, root, "[ship]\nbump = \"minor\"\n")
	out := dashSetupState(t, root)
	if out.Files.User != "" {
		t.Fatalf("files.user = %q, want no user config path", out.Files.User)
	}
	in := out.Instructions
	if in.Errors["user"] != "No user config path on this machine." {
		t.Errorf("errors[user] = %q", in.Errors["user"])
	}
	if in.Files["user"] == nil || len(in.Files["user"]) != 0 {
		t.Errorf("user lists = %v, want {}", in.Files["user"])
	}
	if strings.Contains(out.ConfigError, "No user config path") {
		t.Errorf("configError has a note for the missing user path: %q", out.ConfigError)
	}
}

func TestSetupInstructionState_NoConfigAndLegacy(t *testing.T) {
	root, userPath := dashSetupRoot(t)
	dashSetupWrite(t, userPath, "[[instructions.pr]]\ntext = \"User.\"\n")
	check := func(name string) {
		t.Helper()
		out := dashSetupState(t, root)
		in := out.Instructions
		if len(in.Keys) != len(config.InstructionKeys) {
			t.Errorf("%s: keys = %d, want %d", name, len(in.Keys), len(config.InstructionKeys))
		}
		for _, f := range []string{"team", "project", "user"} {
			if in.Files[f] == nil || len(in.Files[f]) != 0 {
				t.Errorf("%s: files[%s] = %v, want {}", name, f, in.Files[f])
			}
		}
		if in.Errors == nil || len(in.Errors) != 0 {
			t.Errorf("%s: errors = %v, want {}", name, in.Errors)
		}
		b, _ := json.Marshal(out)
		if strings.Contains(string(b), "null") {
			t.Errorf("%s: state JSON holds null: %s", name, b)
		}
	}
	check("no-config")
	dashSetupWrite(t, filepath.Join(root, ".sdlc-v2", "config.json"), "{}")
	check("legacy")
}

func TestSetupInstructionState_FileNotValidTOMLFails(t *testing.T) {
	root, _ := dashSetupRoot(t)
	dashSetupConfig(t, root, "[[instructions.pr\n")
	if err := dashSetupErr(t, root); err == nil {
		t.Fatal("want an error")
	}
}

func TestSetupInstructionHash(t *testing.T) {
	a := []DashboardSetupInstruction{{Text: "A", OnQuestionNotAllowed: "skip"}, {Text: "B", OnQuestionNotAllowed: "skip"}}
	same := []DashboardSetupInstruction{{Text: "A", OnQuestionNotAllowed: "skip"}, {Text: "B", OnQuestionNotAllowed: "skip"}}
	if setupInstructionHash(a) != setupInstructionHash(same) {
		t.Error("equal content gives different hashes")
	}
	if h := setupInstructionHash(a); len(h) != 16 || strings.Trim(h, "0123456789abcdef") != "" {
		t.Errorf("hash = %q, want 16 lower-case hex characters", h)
	}
	changes := map[string][]DashboardSetupInstruction{
		"text":     {{Text: "A!", OnQuestionNotAllowed: "skip"}, a[1]},
		"normal":   {{Text: "A", NormalQuestions: true, OnQuestionNotAllowed: "skip"}, a[1]},
		"critical": {{Text: "A", CriticalQuestions: true, OnQuestionNotAllowed: "skip"}, a[1]},
		"onq":      {{Text: "A", OnQuestionNotAllowed: "decide"}, a[1]},
		"order":    {a[1], a[0]},
		"shorter":  {a[0]},
		"empty":    {},
	}
	seen := map[string]string{setupInstructionHash(a): "base"}
	for name, entries := range changes {
		h := setupInstructionHash(entries)
		if prev, dup := seen[h]; dup {
			t.Errorf("%s gives the hash of %s", name, prev)
		}
		seen[h] = name
	}
	if setupInstructionHash(nil) != setupInstructionHash([]DashboardSetupInstruction{}) {
		t.Error("a nil list and an empty list hash differently")
	}
}

func TestSetupInstructionErrorText(t *testing.T) {
	t.Run("parser error without periods gets them", func(t *testing.T) {
		err := &config.InstructionsError{Field: "instructions.pr[1]", Problem: "bad", Fix: "fix it"}
		if got, want := setupInstructionErrorText(err), "instructions.pr[1]: bad. fix it."; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
	t.Run("parser error with periods keeps one", func(t *testing.T) {
		err := &config.InstructionsError{Field: "f", Problem: "bad.", Fix: "fix it."}
		if got, want := setupInstructionErrorText(err), "f: bad. fix it."; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
	t.Run("other error keeps its text", func(t *testing.T) {
		if got := setupInstructionErrorText(errString("plain failure")); got != "plain failure" {
			t.Errorf("got %q", got)
		}
	})
	t.Run("secret-shaped text is masked", func(t *testing.T) {
		err := &config.InstructionsError{Field: "instructions.pr[1].text", Problem: "token=abcdef123456 is bad.", Fix: "remove it."}
		got := setupInstructionErrorText(err)
		if strings.Contains(got, "abcdef123456") {
			t.Errorf("secret is not masked: %q", got)
		}
	})
	t.Run("length at the max stays", func(t *testing.T) {
		text := strings.Repeat("a", setupInstructionErrorMax)
		if got := setupInstructionErrorText(errString(text)); got != text {
			t.Errorf("got %d characters, want the text unchanged", utf8.RuneCountInString(got))
		}
	})
	t.Run("one character over is cut", func(t *testing.T) {
		text := strings.Repeat("a", setupInstructionErrorMax+1)
		got := setupInstructionErrorText(errString(text))
		if want := strings.Repeat("a", setupInstructionErrorMax-1) + setupInstructionsEllipsis; got != want {
			t.Errorf("got %d characters, want the cut text of %d", utf8.RuneCountInString(got), setupInstructionErrorMax)
		}
	})
	t.Run("two-byte character at the cut is not split", func(t *testing.T) {
		text := strings.Repeat("a", setupInstructionErrorMax-2) + "é" + "tail"
		got := setupInstructionErrorText(errString(text))
		if !utf8.ValidString(got) {
			t.Fatalf("result is not valid UTF-8: %q", got)
		}
		if want := strings.Repeat("a", setupInstructionErrorMax-2) + "é" + setupInstructionsEllipsis; got != want {
			t.Errorf("got %q", got[len(got)-10:])
		}
	})
	t.Run("fix stays when the problem is too long", func(t *testing.T) {
		err := &config.InstructionsError{Field: "f", Problem: strings.Repeat("é", setupInstructionErrorMax), Fix: "shorten it."}
		want := "f: " + strings.Repeat("é", setupInstructionErrorMax-utf8.RuneCountInString("f: … shorten it.")) + "… shorten it."
		if got := setupInstructionErrorText(err); got != want || utf8.RuneCountInString(got) != setupInstructionErrorMax {
			t.Errorf("got %d characters that end with %q", utf8.RuneCountInString(got), got[len(got)-30:])
		}
	})
	t.Run("fix over the max is cut", func(t *testing.T) {
		err := &config.InstructionsError{Field: "f", Problem: "bad.", Fix: strings.Repeat("a", setupInstructionErrorMax)}
		got := setupInstructionErrorText(err)
		if utf8.RuneCountInString(got) != setupInstructionErrorMax || !strings.HasPrefix(got, "f: bad. a") || !strings.HasSuffix(got, "a…") {
			t.Errorf("got %d characters: %q", utf8.RuneCountInString(got), got[:20])
		}
	})
	t.Run("invalid UTF-8 at the cut gives valid text", func(t *testing.T) {
		got := setupInstructionErrorText(errString(strings.Repeat("a\xff", setupInstructionErrorMax)))
		if !utf8.ValidString(got) || utf8.RuneCountInString(got) != setupInstructionErrorMax {
			t.Errorf("got %d characters, valid = %v", utf8.RuneCountInString(got), utf8.ValidString(got))
		}
	})
	t.Run("mask comes before the cut", func(t *testing.T) {
		secret := "token=" + strings.Repeat("s", 40)
		text := strings.Repeat("a", setupInstructionErrorMax-10) + " " + secret
		got := setupInstructionErrorText(errString(text))
		if strings.Contains(got, "sssss") {
			t.Errorf("a part of the secret stays: %q", got[len(got)-30:])
		}
	})
}

type errString string

func (e errString) Error() string { return string(e) }
