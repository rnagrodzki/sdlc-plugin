package hooks

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/history"
)

// usageHarness replaces the usage seams of skill_usage.go for one test. The
// appended records land in records. last is what lastUsage returns, lastErr
// the error it returns, and appendErr the error of the append.
type usageHarness struct {
	records   []history.UsageRecord
	last      *history.UsageRecord
	lastErr   error
	appendErr error
	now       time.Time
	root      string
}

func newUsageHarness(t *testing.T) *usageHarness {
	t.Helper()
	h := &usageHarness{
		now:  time.Date(2026, 12, 20, 8, 12, 28, 0, time.UTC),
		root: t.TempDir(),
	}
	withAttentionSeams(t, h.root, "feat/usage", nil)

	oldAppend, oldLast, oldNow, oldVersion := appendUsage, lastUsage, usageNow, PluginVersion
	appendUsage = func(_ string, r history.UsageRecord) error {
		if h.appendErr != nil {
			return h.appendErr
		}
		h.records = append(h.records, r)
		return nil
	}
	lastUsage = func(string) (history.UsageRecord, bool, error) {
		if h.lastErr != nil {
			return history.UsageRecord{}, false, h.lastErr
		}
		if h.last == nil {
			return history.UsageRecord{}, false, nil
		}
		return *h.last, true, nil
	}
	usageNow = func() time.Time { return h.now }
	PluginVersion = "0.42.0"
	t.Cleanup(func() {
		appendUsage, lastUsage, usageNow, PluginVersion = oldAppend, oldLast, oldNow, oldVersion
	})
	return h
}

func typedEvent(command string) Event {
	return Event{Raw: map[string]any{
		"hook_event_name": "UserPromptSubmit",
		"prompt":          "<command-message>" + command + "</command-message>\n<command-name>/" + command + "</command-name>\n<command-args>do it</command-args>",
	}}
}

func skillEvent(skill string, extra map[string]any) Event {
	raw := map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Skill",
		"tool_input":      map[string]any{"skill": skill},
	}
	for k, v := range extra {
		raw[k] = v
	}
	return Event{Raw: raw, ToolName: "Skill"}
}

func TestRecordSkillUsage_Events(t *testing.T) {
	t.Run("typed command", func(t *testing.T) {
		h := newUsageHarness(t)
		out, err := recordSkillUsage(HookCtx{SessionID: "s1"}, typedEvent("sdlc:plan"))
		if err != nil {
			t.Fatal(err)
		}
		assertSilent(t, out)
		if len(h.records) != 1 {
			t.Fatalf("records = %d, want 1", len(h.records))
		}
		want := history.UsageRecord{
			Timestamp: "2026-12-20T08:12:28Z", Skill: "plan", StartedBy: history.StartedByUser,
			Version: "0.42.0", Session: "s1",
		}
		if h.records[0] != want {
			t.Errorf("record = %+v, want %+v", h.records[0], want)
		}
	})

	t.Run("typed command of another plugin", func(t *testing.T) {
		h := newUsageHarness(t)
		_, _ = recordSkillUsage(HookCtx{SessionID: "s1"}, typedEvent("other:plan"))
		_, _ = recordSkillUsage(HookCtx{SessionID: "s1"}, typedEvent("plan"))
		if len(h.records) != 0 {
			t.Errorf("records = %+v, want none", h.records)
		}
	})

	t.Run("prompt that only mentions the tag", func(t *testing.T) {
		h := newUsageHarness(t)
		ev := Event{Raw: map[string]any{"prompt": "see <command-name>/sdlc:plan</command-name> in the docs"}}
		_, _ = recordSkillUsage(HookCtx{SessionID: "s1"}, ev)
		if len(h.records) != 0 {
			t.Errorf("records = %+v, want none", h.records)
		}
	})

	t.Run("Skill event, no sub-agent, no ship run", func(t *testing.T) {
		h := newUsageHarness(t)
		_, err := recordSkillUsage(HookCtx{SessionID: "s1"}, skillEvent("sdlc:review", nil))
		if err != nil {
			t.Fatal(err)
		}
		if len(h.records) != 1 || h.records[0].Skill != "review" || h.records[0].StartedBy != history.StartedByUser {
			t.Errorf("records = %+v, want one review record started by user", h.records)
		}
	})

	t.Run("Skill event while a ship run advances", func(t *testing.T) {
		h := newUsageHarness(t)
		newShipState(t, h.root, "feat/usage", "s1", []any{
			map[string]any{"name": "review", "status": "in_progress"},
		}, map[string]any{"auto": true})
		_, err := recordSkillUsage(HookCtx{SessionID: "s1"}, skillEvent("sdlc:review", nil))
		if err != nil {
			t.Fatal(err)
		}
		if len(h.records) != 1 || h.records[0].StartedBy != history.StartedBySkill {
			t.Errorf("records = %+v, want one record started by skill", h.records)
		}
	})

	t.Run("Skill event of another plugin", func(t *testing.T) {
		h := newUsageHarness(t)
		_, _ = recordSkillUsage(HookCtx{SessionID: "s1"}, skillEvent("other-plugin:x", nil))
		if len(h.records) != 0 {
			t.Errorf("records = %+v, want none", h.records)
		}
	})

	t.Run("Skill event with no skill name", func(t *testing.T) {
		h := newUsageHarness(t)
		ev := Event{Raw: map[string]any{"tool_name": "Skill", "tool_input": map[string]any{"skill": 7}}, ToolName: "Skill"}
		_, _ = recordSkillUsage(HookCtx{SessionID: "s1"}, ev)
		_, _ = recordSkillUsage(HookCtx{SessionID: "s1"}, Event{Raw: map[string]any{"tool_name": "Skill"}, ToolName: "Skill"})
		if len(h.records) != 0 {
			t.Errorf("records = %+v, want none", h.records)
		}
	})
}

func TestRecordSkillUsage_AgentID(t *testing.T) {
	h := newUsageHarness(t)
	ev := skillEvent("sdlc:commit", map[string]any{"agent_id": "a1"})
	out, err := recordSkillUsage(HookCtx{SessionID: "s1"}, ev)
	if err != nil {
		t.Fatal(err)
	}
	assertSilent(t, out)
	if len(h.records) != 1 || h.records[0].Skill != "commit" || h.records[0].StartedBy != history.StartedBySkill {
		t.Errorf("records = %+v, want one commit record started by skill", h.records)
	}

	// An agent_id that is not a string, or is empty, does not count.
	h.records = nil
	for _, id := range []any{"", 5, nil} {
		_, _ = recordSkillUsage(HookCtx{SessionID: "s1"}, skillEvent("sdlc:commit", map[string]any{"agent_id": id}))
	}
	if len(h.records) != 3 {
		t.Fatalf("records = %d, want 3", len(h.records))
	}
	for _, r := range h.records {
		if r.StartedBy != history.StartedByUser {
			t.Errorf("started_by = %q, want user", r.StartedBy)
		}
	}
}

func TestRecordSkillUsage_AppendError(t *testing.T) {
	h := newUsageHarness(t)
	h.appendErr = errors.New("disk full")
	out, err := recordSkillUsage(HookCtx{SessionID: "s1"}, typedEvent("sdlc:plan"))
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	assertSilent(t, out)
	if len(h.records) != 0 {
		t.Errorf("records = %+v, want none", h.records)
	}
}

func TestRecordSkillUsage_LastUsageError(t *testing.T) {
	h := newUsageHarness(t)
	h.lastErr = errors.New("unreadable")
	out, err := recordSkillUsage(HookCtx{SessionID: "s1"}, skillEvent("sdlc:plan", nil))
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	assertSilent(t, out)
	if len(h.records) != 1 {
		t.Errorf("records = %d, want 1", len(h.records))
	}
}

func TestRecordSkillUsage_NoInput(t *testing.T) {
	h := newUsageHarness(t)
	out, err := recordSkillUsage(HookCtx{SessionID: "s1"}, Event{})
	if err != nil {
		t.Fatal(err)
	}
	assertSilent(t, out)
	if len(h.records) != 0 {
		t.Errorf("records = %+v, want none", h.records)
	}
}

func TestRecordSkillUsage_NoRoot(t *testing.T) {
	h := newUsageHarness(t)
	old := mainRootFunc
	mainRootFunc = func() (string, error) { return "", errors.New("not a git repo") }
	t.Cleanup(func() { mainRootFunc = old })

	out, err := recordSkillUsage(HookCtx{SessionID: "s1"}, typedEvent("sdlc:plan"))
	if err != nil {
		t.Fatal(err)
	}
	assertSilent(t, out)
	if len(h.records) != 0 {
		t.Errorf("records = %+v, want none", h.records)
	}
}

func TestRecordSkillUsage_DedupWindow(t *testing.T) {
	cases := []struct {
		name      string
		ts        func(now time.Time) string
		wantWrote bool
	}{
		{"age 0", func(now time.Time) string { return now.Format(time.RFC3339Nano) }, false},
		{"exactly the window", func(now time.Time) string { return now.Add(-skillUsageDedupWindow).Format(time.RFC3339Nano) }, false},
		{"window + 1 ms", func(now time.Time) string {
			return now.Add(-skillUsageDedupWindow - time.Millisecond).Format(time.RFC3339Nano)
		}, true},
		{"ts does not parse", func(time.Time) string { return "not a time" }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newUsageHarness(t)
			h.last = &history.UsageRecord{
				Timestamp: tc.ts(h.now), Skill: "plan", StartedBy: history.StartedByUser, Session: "s1",
			}
			_, err := recordSkillUsage(HookCtx{SessionID: "s1"}, skillEvent("sdlc:plan", nil))
			if err != nil {
				t.Fatal(err)
			}
			if got := len(h.records) == 1; got != tc.wantWrote {
				t.Errorf("wrote = %v, want %v (records %+v)", got, tc.wantWrote, h.records)
			}
		})
	}

	// One field of the match differs: the record is written.
	mismatch := map[string]history.UsageRecord{
		"other skill":      {Skill: "commit", StartedBy: history.StartedByUser, Session: "s1"},
		"other session":    {Skill: "plan", StartedBy: history.StartedByUser, Session: "s2"},
		"started by skill": {Skill: "plan", StartedBy: history.StartedBySkill, Session: "s1"},
	}
	for name, last := range mismatch {
		t.Run(name, func(t *testing.T) {
			h := newUsageHarness(t)
			last.Timestamp = h.now.Format(time.RFC3339)
			h.last = &last
			_, _ = recordSkillUsage(HookCtx{SessionID: "s1"}, skillEvent("sdlc:plan", nil))
			if len(h.records) != 1 {
				t.Errorf("records = %d, want 1", len(h.records))
			}
		})
	}
}

// A typed /sdlc:plan that also fires a Skill event gives one record.
func TestRecordSkillUsage_TypedCommandAndSkillEvent(t *testing.T) {
	h := newUsageHarness(t)
	ctx := HookCtx{SessionID: "s1"}

	if _, err := recordSkillUsage(ctx, typedEvent("sdlc:plan")); err != nil {
		t.Fatal(err)
	}
	// The log now ends with the typed record, two seconds old.
	h.last = &h.records[0]
	h.now = h.now.Add(2 * time.Second)
	if _, err := recordSkillUsage(ctx, skillEvent("sdlc:plan", nil)); err != nil {
		t.Fatal(err)
	}
	if len(h.records) != 1 {
		t.Errorf("records = %d, want 1: %+v", len(h.records), h.records)
	}
}

func TestSkillUsageName(t *testing.T) {
	pluginRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(pluginRoot, "skills", "harden"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginRoot, "skills", "harden", "SKILL.md"), []byte("---\nname: harden\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A skills folder with no SKILL.md.
	if err := os.MkdirAll(filepath.Join(pluginRoot, "skills", "empty"), 0o755); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name     string
		raw      string
		root     string
		wantName string
		wantOK   bool
	}{
		{"prefixed name", "sdlc:plan", pluginRoot, "plan", true},
		{"prefixed name, no plugin root", "sdlc:harden", "", "harden", true},
		{"short name with SKILL.md", "harden", pluginRoot, "harden", true},
		{"short name, no SKILL.md", "empty", pluginRoot, "", false},
		{"short name, unknown", "nope", pluginRoot, "", false},
		{"short name, plugin root not resolved", "harden", "", "", false},
		{"name of another plugin", "other-plugin:x", pluginRoot, "", false},
		{"empty prefixed name", "sdlc:", pluginRoot, "", false},
		{"path in name", "../harden", pluginRoot, "", false},
		{"path in prefixed name", "sdlc:../x", pluginRoot, "", false},
		{"empty", "", pluginRoot, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := skillUsageName(tc.raw, tc.root)
			if got != tc.wantName || ok != tc.wantOK {
				t.Errorf("skillUsageName(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.wantName, tc.wantOK)
			}
		})
	}
}

// TestHooksJSON checks that hooks.json wires record-skill-usage on the Skill
// matcher of PreToolUse and on UserPromptSubmit after record-user-input, and
// that the registry knows the hook.
func TestHooksJSON(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "plugins", "sdlc", "hooks", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Type    string   `json:"type"`
				Command string   `json:"command"`
				Args    []string `json:"args"`
				Timeout int      `json:"timeout"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}

	isUsageHook := func(args []string) bool {
		return len(args) == 2 && args[0] == "hook" && args[1] == "record-skill-usage"
	}

	var skillEntries int
	for _, entry := range cfg.Hooks["PreToolUse"] {
		for _, h := range entry.Hooks {
			if !isUsageHook(h.Args) {
				continue
			}
			skillEntries++
			if entry.Matcher != "Skill" {
				t.Errorf("PreToolUse matcher = %q, want Skill", entry.Matcher)
			}
			if h.Type != "command" || h.Command != "${CLAUDE_PLUGIN_ROOT}/bin/sdlc-launcher.sh" || h.Timeout != 10 {
				t.Errorf("PreToolUse entry = %+v, want the launcher command with timeout 10 (seconds)", h)
			}
		}
	}
	if skillEntries != 1 {
		t.Errorf("PreToolUse record-skill-usage entries = %d, want 1", skillEntries)
	}

	prompt := cfg.Hooks["UserPromptSubmit"]
	if len(prompt) != 1 || len(prompt[0].Hooks) != 2 {
		t.Fatalf("UserPromptSubmit = %+v, want one entry with two commands", prompt)
	}
	cmds := prompt[0].Hooks
	if len(cmds[0].Args) != 2 || cmds[0].Args[1] != "record-user-input" {
		t.Errorf("first UserPromptSubmit args = %v, want record-user-input", cmds[0].Args)
	}
	if !isUsageHook(cmds[1].Args) || cmds[1].Type != "command" || cmds[1].Timeout != 10 {
		t.Errorf("second UserPromptSubmit command = %+v, want record-skill-usage with timeout 10 (seconds)", cmds[1])
	}

	if _, ok := registry["record-skill-usage"]; !ok {
		t.Error("registry has no record-skill-usage")
	}
}

// TestRecordSkillUsage_EmptySessionNoDedup: with no session ID on the hook and
// on the last record, the Skill event is not taken for a repeat of a typed
// command, so it is written.
func TestRecordSkillUsage_EmptySessionNoDedup(t *testing.T) {
	h := newUsageHarness(t)
	h.last = &history.UsageRecord{
		Timestamp: h.now.Format(time.RFC3339), Skill: "plan", StartedBy: history.StartedByUser, Session: "",
	}
	if _, err := recordSkillUsage(HookCtx{}, skillEvent("sdlc:plan", nil)); err != nil {
		t.Fatal(err)
	}
	if len(h.records) != 1 {
		t.Errorf("records = %d, want 1: %+v", len(h.records), h.records)
	}
}

// TestRecordSkillUsage_TypedPromptForms: the typed command forms that the
// prompt envelope can take.
func TestRecordSkillUsage_TypedPromptForms(t *testing.T) {
	cases := []struct {
		name string
		raw  map[string]any
		want string
	}{
		{"no command-message tag", map[string]any{"prompt": "<command-name>/sdlc:plan</command-name>\n<command-args></command-args>"}, "plan"},
		{"leading whitespace", map[string]any{"prompt": " \n\t<command-message>sdlc:plan</command-message>\n<command-name>/sdlc:plan</command-name>"}, "plan"},
		{"prompt_text is read before prompt", map[string]any{
			"prompt_text": "<command-name>/sdlc:plan</command-name>",
			"prompt":      "<command-name>/sdlc:ship</command-name>",
		}, "plan"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newUsageHarness(t)
			if _, err := recordSkillUsage(HookCtx{SessionID: "s1"}, Event{Raw: tc.raw}); err != nil {
				t.Fatal(err)
			}
			if len(h.records) != 1 || h.records[0].Skill != tc.want {
				t.Errorf("records = %+v, want one record of %s", h.records, tc.want)
			}
		})
	}
}
