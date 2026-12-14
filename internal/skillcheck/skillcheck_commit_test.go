// Package skillcheck pins the flags, the resolve call, the push wiring, the
// instruction list step and the item commit of plugins/sdlc/skills/commit/SKILL.md.
// Every unexported identifier below is prefixed commitSkillFlags.
package skillcheck

import (
	"regexp"
	"strings"
	"testing"
)

const (
	commitSkillFlagsFile  = "skills/commit/SKILL.md"
	commitSkillFlagsAgent = "agents/commit-orchestrator.md"
)

var commitSkillFlagsHintRe = regexp.MustCompile(`(?m)^argument-hint: "(.*)"$`)

// commitSkillFlagsWorkflow returns the text of the skill from "## Workflow" to
// the next "## " heading. A flag must appear in this text, not only in the
// argument hint.
func commitSkillFlagsWorkflow(t *testing.T, content string) string {
	t.Helper()
	_, after, ok := strings.Cut(content, "\n## Workflow\n")
	if !ok {
		t.Fatal("commit SKILL.md has no ## Workflow section")
	}
	body, _, _ := strings.Cut(after, "\n## ")
	return body
}

func TestCommitSkillFlags(t *testing.T) {
	content := shipSkillsReadFile(t, shipSkillsRepoRoot(t), commitSkillFlagsFile)
	workflow := commitSkillFlagsWorkflow(t, content)

	t.Run("argument hint", func(t *testing.T) {
		m := commitSkillFlagsHintRe.FindStringSubmatch(content)
		if m == nil {
			t.Fatal("argument-hint is missing")
		}
		const want = "[--scope <scope>] [--type <type>] [--auto] [--force-default-branch] [--push] [--no-instructions]"
		if m[1] != want {
			t.Errorf("argument-hint = %q, want %q", m[1], want)
		}
	})

	t.Run("flags in workflow", func(t *testing.T) {
		for _, flag := range []string{"--push", "--no-instructions", "--auto", "--force-default-branch"} {
			if !strings.Contains(workflow, flag) {
				t.Errorf("flag %s is not in the Workflow text", flag)
			}
		}
	})

	t.Run("resolve call before Step 0", func(t *testing.T) {
		resolve := strings.Index(workflow, `instructions_resolve({ key: "commit" })`)
		step0 := strings.Index(workflow, "### Step 0 (CONSUME)")
		heading := strings.Index(workflow, "### Step 0a")
		if resolve < 0 || step0 < 0 || heading < 0 {
			t.Fatalf("resolve=%d step0=%d heading=%d: each must be present", resolve, step0, heading)
		}
		if heading > resolve || resolve > step0 {
			t.Errorf("order wrong: Step 0a heading=%d, resolve call=%d, Step 0=%d", heading, resolve, step0)
		}
		if !strings.Contains(workflow, "Skip this step when `--no-instructions` was passed") {
			t.Error("Step 0a does not skip on --no-instructions")
		}
	})

	t.Run("resolve error stops before Step 0", func(t *testing.T) {
		if !strings.Contains(workflow, "stop before Step 0") {
			t.Error("Step 0a does not say to stop before Step 0 on a resolve error")
		}
	})

	t.Run("push wiring", func(t *testing.T) {
		if !strings.Contains(workflow, "push: <true — only when --push was passed>") {
			t.Error("Step 5 does not pass push to commit_apply for --push")
		}
		if !strings.Contains(workflow, "**Push warnings:**") {
			t.Error("Step 6 does not print the push warnings")
		}
		if !strings.Contains(workflow, "push skipped: main is the default branch") {
			t.Error("Step 6 does not show the default-branch push warning")
		}
	})

	t.Run("flag pairs are independent", func(t *testing.T) {
		for _, want := range []string{
			"They are independent of each other and of `--auto`",
			"the second flag is a no-op, and the push still skips the default branch with a warning",
		} {
			if !strings.Contains(content, want) {
				t.Errorf("flag pair rule missing: %q", want)
			}
		}
	})

	t.Run("Step 7 after Step 6 with summary line", func(t *testing.T) {
		step6 := strings.Index(workflow, "### Step 6")
		step7 := strings.Index(workflow, "### Step 7")
		if step6 < 0 || step7 < 0 || step7 < step6 {
			t.Fatalf("Step 6=%d Step 7=%d: Step 7 must follow Step 6", step6, step7)
		}
		for _, want := range []string{
			"../ship/instructions-run.md",
			"Loop without run state",
			"Instructions (commit): N total, X done, Y failed, Z not run.",
			"Run the remaining instructions by hand. A new run of the skill runs the whole list again unless you pass --no-instructions.",
		} {
			if !strings.Contains(workflow[step7:], want) {
				t.Errorf("Step 7 is missing %q", want)
			}
		}
	})

	t.Run("exit routes", func(t *testing.T) {
		step7 := workflow[strings.Index(workflow, "### Step 7"):]
		if !strings.Contains(step7, "A cancel at Step 5 or a tool error in") {
			t.Error("Step 7 does not name the routes that run no list")
		}
		if !strings.Contains(content, "the `Instructions (commit): …` line names each failed or skipped instruction") {
			t.Error("What's Next has no line for the summary")
		}
	})

	t.Run("absolute rules unchanged", func(t *testing.T) {
		if !strings.Contains(content, "never stages untracked files, never stashes, never amends") {
			t.Error("the commit absolute rule changed")
		}
	})
}

// commitSkillFlagsRoutes are the rows of the route table in Step 0. Each row
// has exactly one step text, marked with the route name in bold.
var commitSkillFlagsRoutes = []string{"code", "code and items", "items only", "nothing"}

func TestCommitSkillItemCommit(t *testing.T) {
	root := shipSkillsRepoRoot(t)
	content := shipSkillsReadFile(t, root, commitSkillFlagsFile)
	workflow := commitSkillFlagsWorkflow(t, content)

	t.Run("each route row has one step text", func(t *testing.T) {
		for _, route := range commitSkillFlagsRoutes {
			row := "| `" + route + "` |"
			if n := strings.Count(workflow, row); n != 1 {
				t.Errorf("route table has %d rows for %q, want 1", n, route)
			}
			label := "**Route " + route + ".**"
			if n := strings.Count(workflow, label); n != 1 {
				t.Errorf("%d step texts for %s, want 1", n, label)
			}
		}
	})

	t.Run("fields of the item commit", func(t *testing.T) {
		for _, want := range []string{
			"itemsMessage: ITEMS_MESSAGE",
			"commit_apply({ itemsOnly: true, itemsMessage: ITEMS_MESSAGE",
			"commit_apply({ message: MESSAGE, itemsMessage: ITEMS_MESSAGE",
			"`itemPaths`",
			"`itemsSha`",
			"`staged.fileCount` is 0, `itemPaths` not empty",
		} {
			if !strings.Contains(workflow, want) {
				t.Errorf("the skill does not name %q", want)
			}
		}
	})

	t.Run("items-only skips the code message", func(t *testing.T) {
		if !strings.Contains(workflow, "Skip Step 1 to Step 4: no code message is due.") {
			t.Error("route items only does not skip Step 1 to Step 4")
		}
		if !strings.Contains(workflow, "On route `items only`, skip this step") {
			t.Error("Step 2 does not skip on route items only")
		}
	})

	t.Run("plan shows items before the question", func(t *testing.T) {
		plan := strings.Index(workflow, "Commit plan\n")
		items := strings.Index(workflow, "Items:      1 file")
		left := strings.Index(workflow, "Left out (.sdlc-v2/):")
		question := strings.Index(workflow, "Use AskUserQuestion to ask:\n> Commit as shown?")
		if plan < 0 || items < 0 || left < 0 || question < 0 {
			t.Fatalf("plan=%d items=%d left=%d question=%d: each must be present", plan, items, left, question)
		}
		if !(plan < items && items < left && left < question) {
			t.Errorf("order wrong: plan=%d items=%d left out=%d question=%d", plan, items, left, question)
		}
		if !strings.Contains(workflow, "approval covers both commits.") {
			t.Error("the approval does not cover both commits")
		}
	})

	t.Run("log entry before the plan, and none after the commit", func(t *testing.T) {
		entry := strings.Index(workflow, "learnings_log({action: \"append\"")
		plan := strings.Index(workflow, "Commit plan\n")
		apply := strings.Index(workflow, "commit_apply({ message: MESSAGE, itemsMessage: ITEMS_MESSAGE")
		if entry < 0 || plan < 0 || apply < 0 {
			t.Fatalf("entry=%d plan=%d apply=%d: each must be present", entry, plan, apply)
		}
		if !(entry < plan && plan < apply) {
			t.Errorf("order wrong: log entry=%d plan=%d commit_apply=%d", entry, plan, apply)
		}
		for _, want := range []string{
			"Add this file to the\n  `Items` block of the plan",
			"the same entry text is in an item file already. Add no second file.",
		} {
			if !strings.Contains(workflow, want) {
				t.Errorf("the failure log entry text is missing %q", want)
			}
		}
		_, capture, ok := strings.Cut(content, "\n## Learning Capture\n")
		if !ok {
			t.Fatal("no Learning Capture section")
		}
		capture, _, _ = strings.Cut(capture, "\n## ")
		if strings.Contains(capture, "learnings_log({") {
			t.Error("Learning Capture still calls learnings_log")
		}
		for _, want := range []string{"do not write a file and do not call `learnings_log`", "Lesson: <"} {
			if !strings.Contains(capture, want) {
				t.Errorf("Learning Capture is missing %q", want)
			}
		}
	})

	t.Run("no sentence leaves out every path under the data directory", func(t *testing.T) {
		for _, stale := range []string{
			"every tracked change except under `.sdlc-v2/`, plus what is already staged; untracked",
			"except any under `.sdlc-v2/`. Split the list on that prefix",
			"except those under the .sdlc-v2 data directory) together with whatever is already staged; never",
		} {
			if strings.Contains(content, stale) {
				t.Errorf("stale text is still in the skill: %q", stale)
			}
		}
	})

	t.Run("no merge input of deferred_add", func(t *testing.T) {
		if strings.Contains(content, "deferred_add") {
			t.Error("the commit skill must not call deferred_add")
		}
	})

	t.Run("item commit failure recovery", func(t *testing.T) {
		for _, want := range []string{
			"**Item commit failed:**",
			"The preparation finds\nitem files only and takes route `items only`.",
			"No item file\nchanged. Continue.",
		} {
			if !strings.Contains(workflow, want) {
				t.Errorf("Step 6 is missing %q", want)
			}
		}
	})

	t.Run("orchestrator returns the code message only", func(t *testing.T) {
		agent := shipSkillsReadFile(t, root, commitSkillFlagsAgent)
		for _, want := range []string{
			"Item files are not your input.",
			"`itemPaths` |",
			"**Do not draft a message for item files.**",
		} {
			if !strings.Contains(agent, want) {
				t.Errorf("commit-orchestrator.md is missing %q", want)
			}
		}
	})
}
