package hooks

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/history"
)

// Test seams of the usage log. Tests replace them to cause a failure without a
// real file.
var (
	appendUsage = history.AppendUsage
	lastUsage   = history.LastUsage // seam of the 5-second rule read
	usageNow    = time.Now
)

// skillUsageDedupWindow is how long a PreToolUse record of a skill is held
// back after a UserPromptSubmit record of the same skill and session: a typed
// command can also fire the Skill event.
const skillUsageDedupWindow = 5 * time.Second

const skillUsageHookName = "record-skill-usage"

// pluginSkillPrefix is the namespace of the skills of this plugin.
const pluginSkillPrefix = "sdlc:"

var (
	// skillNamePattern is a safe skill name: no path separator, no dot.
	skillNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)
	// typedSkillPattern reads a typed command of this plugin from the prompt
	// envelope: <command-name>/sdlc:<name></command-name>. A command-message tag
	// may come first.
	typedSkillPattern = regexp.MustCompile(`(?s)^\s*(?:<command-message>.*?</command-message>\s*)?<command-name>/(sdlc:[A-Za-z0-9][A-Za-z0-9_-]*)</command-name>`)
)

// recordSkillUsage is the "record-skill-usage" hook handler (UserPromptSubmit
// and PreToolUse Skill). It appends one usage record for the start of a skill
// of this plugin. It never blocks: every path returns Output{} and a nil
// error, and a failed read or write only means that no record is written.
func recordSkillUsage(ctx HookCtx, event Event) (Output, error) {
	silent := Output{}
	if event.Raw == nil {
		return silent, nil
	}

	preToolUse := event.ToolName == "Skill"
	var raw string
	if preToolUse {
		toolInput, _ := event.Raw["tool_input"].(map[string]any)
		raw, _ = toolInput["skill"].(string)
	} else {
		text, _ := event.Raw["prompt_text"].(string)
		if text == "" {
			text, _ = event.Raw["prompt"].(string)
		}
		if m := typedSkillPattern.FindStringSubmatch(text); m != nil {
			raw = m[1]
		}
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return silent, nil
	}

	mainRoot, err := mainRootFunc()
	if err != nil || mainRoot == "" {
		return silent, nil
	}

	// The plugin root matters only for a short name.
	pluginRoot := ""
	if !strings.Contains(raw, ":") {
		pluginRoot, _ = safeResolvePluginRoot()
	}
	name, ok := skillUsageName(raw, pluginRoot)
	if !ok {
		return silent, nil
	}

	startedBy := history.StartedByUser
	if preToolUse {
		if agentID, _ := event.Raw["agent_id"].(string); agentID != "" {
			startedBy = history.StartedBySkill
		} else if _, _, advancing := gatedAdvancingShipState(skillUsageHookName, ctx.SessionID); advancing {
			startedBy = history.StartedBySkill
		}
	}

	now := usageNow()
	if preToolUse && typedCommandRecorded(mainRoot, name, ctx.SessionID, now) {
		return silent, nil
	}

	rec := history.UsageRecord{
		Timestamp: now.UTC().Format(time.RFC3339),
		Skill:     name,
		StartedBy: startedBy,
		Version:   PluginVersion,
		Session:   ctx.SessionID,
	}
	if err := appendUsage(mainRoot, rec); err != nil {
		fmt.Fprintf(os.Stderr, "[sdlc/hook %s] %v\n", skillUsageHookName, err)
	}
	return silent, nil
}

// skillUsageName returns the short name of a skill of this plugin from the raw
// name of a Skill call or a typed command. "sdlc:plan" gives "plan". A short
// name counts only when pluginRoot/skills/<name>/SKILL.md exists. A name of
// another plugin ("other:x") gives ok false.
func skillUsageName(raw, pluginRoot string) (name string, ok bool) {
	raw = strings.TrimSpace(raw)
	if rest, found := strings.CutPrefix(raw, pluginSkillPrefix); found {
		if !skillNamePattern.MatchString(rest) {
			return "", false
		}
		return rest, true
	}
	if strings.Contains(raw, ":") || !skillNamePattern.MatchString(raw) || pluginRoot == "" {
		return "", false
	}
	info, err := os.Stat(filepath.Join(pluginRoot, "skills", raw, "SKILL.md"))
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return raw, true
}

// typedCommandRecorded reports whether the last usage record is the record of
// a typed command that this Skill event repeats: the same skill, the same
// session, started by the user, and at most skillUsageDedupWindow old. A read
// error, no record, an empty session or a ts that does not parse gives false.
func typedCommandRecorded(mainRoot, skill, session string, now time.Time) bool {
	if session == "" {
		return false
	}
	last, found, err := lastUsage(mainRoot)
	if err != nil || !found {
		return false
	}
	if last.Skill != skill || last.Session != session || last.StartedBy != history.StartedByUser {
		return false
	}
	ts, err := time.Parse(time.RFC3339, last.Timestamp)
	if err != nil {
		return false
	}
	return now.Sub(ts) <= skillUsageDedupWindow
}
