//go:build integration

// plan_preplan_card_test.go drives the real sdlc binary over stdin and stdout
// (connectStdioClient) to check that the dashboard_card tool, the plan and
// preplan tools that write the state files, and the text renderer work
// together. The unit tests of internal/tools call the card handler in memory.
// The test client announces no MCP Apps support, so each card result holds the
// text block, which the assertions read.
package integration

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	cardTool        = "dashboard_card"
	cardPlanSupport = "plan_support"
	cardTopic       = "login code"
	cardGoalBody    = "Ship the login page first."
)

var (
	cardRunIDRe = regexp.MustCompile(`(?m)^- runId: (\S+)$`)
	// cardDurationRe matches a duration of Humanize (42s, 6m 12s, 1h 03m). The
	// test compares no time value, so it removes the duration of a row.
	cardDurationRe = regexp.MustCompile(`\b(?:\d+h \d{2}m|\d+m \d{2}s|\d+s)\b`)
)

// cardFixture is the server in a new git repo, with the file names that the
// card calls must not change.
type cardFixture struct {
	c   *mcp.ClientSession
	dir string
}

// newCardFixture starts the server in a new git repo. It clears the T3 thread
// variable first: in a T3 Code thread the card shows its view, so the result
// would hold no text block.
func newCardFixture(t *testing.T) cardFixture {
	t.Helper()
	t.Setenv("T3CODE_THREAD_ID", "")
	dir := realPath(t, t.TempDir())
	runGit(t, dir, "init", "-q")
	return cardFixture{c: connectStdioClient(t, dir), dir: dir}
}

// files returns the paths of the run state files and the topic files under the
// data folder of the repo.
func (fx cardFixture) files(t *testing.T) []string {
	t.Helper()
	var paths []string
	for _, pattern := range []string{"runs/*.json", "preplan/*.md"} {
		matches, err := filepath.Glob(filepath.Join(fx.dir, ".sdlc-v2", pattern))
		if err != nil {
			t.Fatalf("glob %s: %v", pattern, err)
		}
		paths = append(paths, matches...)
	}
	return paths
}

// snapshot returns the bytes of each file of files, by path.
func (fx cardFixture) snapshot(t *testing.T) map[string]string {
	t.Helper()
	snap := map[string]string{}
	for _, p := range fx.files(t) {
		snap[p] = preplanReadText(t, p)
	}
	return snap
}

// call calls a tool and fails the test unless the call is ok.
func (fx cardFixture) call(t *testing.T, tool string, args map[string]any) renderedResult {
	t.Helper()
	env := callTool(t, fx.c, tool, args)
	if !env.OK {
		t.Fatalf("%s %v: not ok: code=%s body=%s", tool, args, env.Code, env.Body)
	}
	return env
}

// card calls dashboard_card and checks that the run file and the topic file are
// byte-identical before and after the call. It returns the result.
func (fx cardFixture) card(t *testing.T, args map[string]any) renderedResult {
	t.Helper()
	before := fx.snapshot(t)
	env := callTool(t, fx.c, cardTool, args)
	after := fx.snapshot(t)
	if len(before) != len(after) {
		t.Errorf("card %v: files before = %d, after = %d", args, len(before), len(after))
	}
	for p, want := range before {
		if got, ok := after[p]; !ok || got != want {
			t.Errorf("card %v changed %s\nbefore:\n%s\nafter:\n%s", args, p, want, got)
		}
	}
	return env
}

// okCard is card, and fails the test unless the call is ok and the result holds
// the text block. It returns the rows of the block.
func (fx cardFixture) okCard(t *testing.T, args map[string]any) (renderedResult, []string) {
	t.Helper()
	// A card of a run or a topic needs its file, so an empty list means that the
	// glob patterns of files miss the real file names and the byte check is void.
	if len(fx.files(t)) == 0 {
		t.Fatalf("card %v: no run file and no topic file found under %s", args, fx.dir)
	}
	env := fx.card(t, args)
	if !env.OK {
		t.Fatalf("card %v: not ok: code=%s body=%s", args, env.Code, env.Body)
	}
	return env, cardRows(t, env.Body)
}

// cardRows returns the rows of the fenced text block of body. Each row has its
// durations removed and its runs of spaces made one space.
func cardRows(t *testing.T, body string) []string {
	t.Helper()
	var rows []string
	in := false
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "```") {
			if in {
				return rows
			}
			in = true
			continue
		}
		if in {
			rows = append(rows, strings.Join(strings.Fields(cardDurationRe.ReplaceAllString(line, "")), " "))
		}
	}
	t.Fatalf("no text block in body:\n%s", body)
	return nil
}

// wantRows fails the test unless rows holds each of want, as a whole row.
func wantRows(t *testing.T, step string, rows []string, want ...string) {
	t.Helper()
	for _, w := range want {
		found := false
		for _, r := range rows {
			if r == w {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("%s: want the row %q in the card, got:\n%s", step, w, strings.Join(rows, "\n"))
		}
	}
}

// wantNoRowWith fails the test when a row of rows holds sub.
func wantNoRowWith(t *testing.T, step string, rows []string, sub string) {
	t.Helper()
	for _, r := range rows {
		if strings.Contains(r, sub) {
			t.Errorf("%s: want no row with %q, got the row %q", step, sub, r)
		}
	}
}

// startPlanRun calls plan_prepare and returns the run id of the new run.
func (fx cardFixture) startPlanRun(t *testing.T) string {
	t.Helper()
	env := fx.call(t, "plan_prepare", map[string]any{"skipConfigCheck": true, "userPrompt": "add a login page"})
	m := cardRunIDRe.FindStringSubmatch(env.Body)
	if m == nil {
		t.Fatalf("plan_prepare: no runId in body:\n%s", env.Body)
	}
	return m[1]
}

// mark calls plan_mark for the run.
func (fx cardFixture) mark(t *testing.T, runID, marker string, data map[string]any) {
	t.Helper()
	args := map[string]any{"marker": marker, "path": "", "runId": runID}
	if data != nil {
		args["data"] = data
	}
	fx.call(t, "plan_mark", args)
}

// checkpoint calls plan_mark with the checkpoint marker for step.
func (fx cardFixture) checkpoint(t *testing.T, runID, step string) {
	t.Helper()
	fx.mark(t, runID, "checkpoint", map[string]any{"step": step, "iteration": 0})
}

// TestMCPStdio_PlanPreplanCard checks the cards of a plan run and of a preplan
// topic against the real binary. Each card shows the state that the calls
// before it wrote, and no card call changes a state file.
func TestMCPStdio_PlanPreplanCard(t *testing.T) {
	t.Run("plan run", func(t *testing.T) {
		fx := newCardFixture(t)
		runID := fx.startPlanRun(t)

		fx.checkpoint(t, runID, "0")
		env, rows := fx.okCard(t, map[string]any{"runId": runID})
		wantRows(t, "after checkpoint 0", rows,
			"PLAN [running]", runID, "STEPS 0 of 5 done", "[>....]",
			"[>] setup in_progress", "[ ] explore pending", "[ ] draft pending",
			"[ ] review pending", "[ ] finalize pending", "FINDINGS none yet")
		if want := "- status: running"; !strings.Contains(env.Body, want) {
			t.Errorf("after checkpoint 0: want %q in body, got:\n%s", want, env.Body)
		}

		fx.checkpoint(t, runID, "2")
		fx.checkpoint(t, runID, "3")
		_, rows = fx.okCard(t, map[string]any{"runId": runID, "snapshot": true})
		wantRows(t, "after checkpoint 3", rows,
			"STEPS 3 of 5 done", "[###>.]",
			"[x] setup completed", "[x] explore completed", "[x] draft completed",
			"[>] review in_progress", "[ ] finalize pending")
		wantNoRowWith(t, "after checkpoint 3", rows, "round")

		fx.mark(t, runID, "review-round", map[string]any{
			"round": 1, "mergedStatus": "Issues Found", "found": 5, "fixed": 5,
			"lenses": []any{map[string]any{"name": "risk", "verdict": "Issues Found"}},
		})
		_, rows = fx.okCard(t, map[string]any{"runId": runID, "snapshot": true})
		wantRows(t, "after review round 1", rows,
			"[>] review in_progress", "round 1 5 found, 5 fixed Issues Found",
			"round 2 in_progress", "FINDINGS 5 found, 5 fixed")

		fx.checkpoint(t, runID, "7")
		fx.mark(t, runID, "done", nil)
		env, rows = fx.okCard(t, map[string]any{"runId": runID, "final": true})
		wantRows(t, "after done", rows,
			"PLAN [completed]", "STEPS 5 of 5 done", "[#####]",
			"[x] review completed", "round 1 5 found, 5 fixed Issues Found",
			"[x] finalize completed", "FINDINGS 5 found, 5 fixed")
		wantNoRowWith(t, "after done", rows, "round 2")
		for _, want := range []string{"- status: completed", "- final: true"} {
			if !strings.Contains(env.Body, want) {
				t.Errorf("after done: want %q in body, got:\n%s", want, env.Body)
			}
		}
	})

	t.Run("plan run stopped", func(t *testing.T) {
		fx := newCardFixture(t)
		runID := fx.startPlanRun(t)

		fx.checkpoint(t, runID, "1")
		fx.mark(t, runID, "stopped", nil)
		env, rows := fx.okCard(t, map[string]any{"runId": runID, "final": true})
		wantRows(t, "after stopped", rows,
			"PLAN [stopped]", "[x] setup completed", "[!] explore failed",
			"[ ] draft pending", "[ ] review pending", "[ ] finalize pending")
		if want := "- status: stopped"; !strings.Contains(env.Body, want) {
			t.Errorf("after stopped: want %q in body, got:\n%s", want, env.Body)
		}
	})

	t.Run("topic", func(t *testing.T) {
		fx := newCardFixture(t)

		fx.call(t, cardPlanSupport, map[string]any{"action": "preplan_context", "topic": cardTopic})
		_, rows := fx.okCard(t, map[string]any{"topic": cardTopic})
		wantRows(t, "after preplan_context", rows,
			"PREPLAN [in progress]", cardTopic, "SECTIONS 0 of 8 filled", "[>.......]",
			"[>] Goal next", "[ ] Problem and benefit empty", "[ ] Decisions empty")

		fx.call(t, cardPlanSupport, map[string]any{
			"action": "preplan_write", "topic": cardTopic, "section": "Goal", "content": cardGoalBody,
		})
		fx.call(t, cardPlanSupport, map[string]any{
			"action": "preplan_check", "topic": cardTopic, "passCount": 0, "keptCount": 0, "droppedCount": 0,
		})
		_, rows = fx.okCard(t, map[string]any{"topic": cardTopic, "snapshot": true})
		wantRows(t, "after Goal", rows,
			"PREPLAN [in progress]", "SECTIONS 1 of 8 filled", "[#>......]",
			"[x] Goal filled", "[>] Problem and benefit next", "[ ] Users and effect empty")

		fx.call(t, cardPlanSupport, map[string]any{
			"action": "preplan_write", "topic": cardTopic, "topicStatus": "paused",
		})
		env, rows := fx.okCard(t, map[string]any{"topic": cardTopic, "final": true})
		wantRows(t, "after paused", rows,
			"PREPLAN [paused]", "SECTIONS 1 of 8 filled", "[#.......]",
			"[x] Goal filled", "[ ] Problem and benefit empty")
		wantNoRowWith(t, "after paused", rows, " next")
		if want := "- status: paused"; !strings.Contains(env.Body, want) {
			t.Errorf("after paused: want %q in body, got:\n%s", want, env.Body)
		}
	})

	t.Run("errors", func(t *testing.T) {
		fx := newCardFixture(t)

		// A topic with no file: a DomainError with a Suggestion, and the call
		// creates no file.
		env := fx.card(t, map[string]any{"topic": "no such topic"})
		if env.OK || env.Code != "domain" {
			t.Fatalf("card of a topic with no file: ok=%v code=%q, want a domain error; body:\n%s", env.OK, env.Code, env.Body)
		}
		for _, want := range []string{"no topic file for topic \"no such topic\"", "## Do this\nRun /sdlc:preplan with this topic"} {
			if !strings.Contains(env.Body, want) {
				t.Errorf("card of a topic with no file: want %q in body, got:\n%s", want, env.Body)
			}
		}
		if names := preplanDirEntries(t, filepath.Join(fx.dir, ".sdlc-v2", "preplan")); len(names) != 0 {
			t.Errorf("the failed card call created topic files: %v", names)
		}

		// A call with both subjects is refused.
		env = fx.card(t, map[string]any{"runId": "plan-any-20261212T000000Z", "topic": cardTopic})
		if env.OK || env.Code != "domain" || !strings.Contains(env.Body, "use exactly one of runId, topic, research: runId, topic") {
			t.Errorf("card with runId and topic: ok=%v code=%q, want a domain error \"use exactly one of runId, topic, research: runId, topic\"; body:\n%s", env.OK, env.Code, env.Body)
		}

		// The refused calls leave the next preplan calls working.
		fx.call(t, cardPlanSupport, map[string]any{"action": "preplan_context", "topic": cardTopic})
		fx.call(t, cardPlanSupport, map[string]any{
			"action": "preplan_write", "topic": cardTopic, "section": "Goal", "content": cardGoalBody,
		})
		names := preplanDirEntries(t, filepath.Join(fx.dir, ".sdlc-v2", "preplan"))
		if len(names) != 1 {
			t.Fatalf("preplan dir entries = %v, want one topic file", names)
		}
		data, err := os.ReadFile(filepath.Join(fx.dir, ".sdlc-v2", "preplan", names[0]))
		if err != nil {
			t.Fatalf("read topic file: %v", err)
		}
		if !strings.Contains(string(data), cardGoalBody) {
			t.Errorf("preplan_write after the card errors did not write the Goal:\n%s", data)
		}
	})
}
