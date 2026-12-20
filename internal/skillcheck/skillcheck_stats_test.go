package skillcheck

import (
	"path/filepath"
	"strings"
	"testing"
)

// statsSkillsText returns the text of skills/stats/SKILL.md.
func statsSkillsText(t *testing.T) string {
	t.Helper()
	return executeSkillsReadFile(t, filepath.Join(executeSkillsRepoRoot(t), "skills", "stats", "SKILL.md"))
}

// TestStatsSkillFrontmatter pins the name, the model and the empty argument
// hint of the stats skill.
func TestStatsSkillFrontmatter(t *testing.T) {
	text := statsSkillsText(t)
	for field, want := range map[string]string{
		"name":           "stats",
		"model":          "haiku",
		"user-invocable": "true",
	} {
		if got := flagParityFrontmatterField(text, field); got != want {
			t.Errorf("skills/stats/SKILL.md: frontmatter %s = %q, want %q", field, got, want)
		}
	}
	if flags := flagParityHintFlags(text); len(flags) != 0 {
		t.Errorf("skills/stats/SKILL.md: the skill has no flags, but argument-hint names %v", flags)
	}
}

// TestStatsSkillSteps pins the step order, the three calls, the dashboard
// error rule, the prompt and the empty-count line.
func TestStatsSkillSteps(t *testing.T) {
	text := statsSkillsText(t)
	setupSkillsAssertInOrder(t, "skills/stats/SKILL.md", text, []string{
		"## Step 1: Open the Stats tab",
		`dashboard({action:"ensure", open:true, tab:"stats"})`,
		"A dashboard error never stops the skill.",
		"## Step 2: Count the open deferred items",
		`ship_state({action:"deferred_list"})`,
		"Keep `openCount`.",
		"## Step 3: Offer the triage",
		"`Start the deferred skill now?`",
		`Skill(sdlc:deferred, "")`,
		"`No deferred items open.`",
		"## Rules",
	})
	step1, err := setupSkillsTextSection(text, "## Step 1", "## Step 2")
	if err != nil {
		t.Fatalf("skills/stats/SKILL.md: %v", err)
	}
	if !strings.Contains(step1, "address") || !strings.Contains(step1, "cause") {
		t.Error("skills/stats/SKILL.md: Step 1 must print the address and the cause on a dashboard error")
	}
}

// TestStatsSkillSingleShot pins the single-shot rule: no run state, no repo
// file, the registry write and server start of the dashboard call, and a
// repeat of both calls on a new run.
func TestStatsSkillSingleShot(t *testing.T) {
	text := statsSkillsText(t)
	rules := text[strings.Index(text, "## Rules"):]
	setupSkillsAssertInOrder(t, "skills/stats/SKILL.md Rules", rules, []string{
		"This skill is single-shot. It keeps no run state, and it writes no repo file and no item.",
		"it registers the repo in the dashboard registry",
		"it starts the dashboard server, with its log file, when no server of this version answers.",
		"A new run after a stop or a compaction repeats the dashboard call and the count call.",
		"The repeat refreshes the registry file and starts no second server.",
	})
}

// TestStatsSkillToolsResolve checks that every tool call and action named in
// the skill resolves against the live MCP registry.
func TestStatsSkillToolsResolve(t *testing.T) {
	flagParityAssertToolsResolve(t, "stats", "dashboard:ensure", "ship_state:deferred_list")
}
