package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/paths"
)

// rtoolRoot returns a main root for the research tool tests: a temp folder,
// the store clock fixed at researchTestNow, and no local config layers.
func rtoolRoot(t *testing.T) string {
	t.Helper()
	old := researchNow
	researchNow = func() time.Time { return researchTestNow }
	t.Cleanup(func() { researchNow = old })
	stubResearchLayers(t, nil, nil, nil)
	return t.TempDir()
}

// rtoolCall runs the research tool body against root, input checks included,
// and returns the typed output of context and write.
func rtoolCall(root string, in ResearchIn) (ResearchOut, error) {
	out, err := researchRun(root, nil, in)
	if err != nil {
		return ResearchOut{}, err
	}
	typed, _ := out.(ResearchOut)
	return typed, nil
}

// rtoolText returns a pointer to s, for ResearchIn.Content.
func rtoolText(s string) *string { return &s }

// rtoolFile returns the path of the research file name under root.
func rtoolFile(root, name string) string {
	return filepath.Join(root, ".sdlc-v2", "research", name)
}

// rtoolSeed writes a research file name with body under root.
func rtoolSeed(t *testing.T, root, name, body string) string {
	t.Helper()
	path := rtoolFile(root, name)
	writeFile(t, path, body)
	return path
}

// rtoolSkeleton is the text of a new research file of topic at researchTestNow.
func rtoolSkeleton(topic string) string {
	return string(researchSkeleton(topic, "user", researchTestNow))
}

// rtoolRead returns the bytes of path.
func rtoolRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

// rtoolWantErr fails the test unless err has the class code, a message that
// holds msg, and the Suggestion suggestion (when not empty).
func rtoolWantErr(t *testing.T, err error, code, msg, suggestion string) {
	t.Helper()
	if err == nil {
		t.Fatalf("got no error, want %s error %q", code, msg)
	}
	gotCode, gotMsg, gotSug := mcpserver.ErrorParts(err)
	if gotCode != code {
		t.Errorf("class = %s, want %s (msg %q)", gotCode, code, gotMsg)
	}
	if !strings.Contains(gotMsg, msg) {
		t.Errorf("msg = %q, want it to hold %q", gotMsg, msg)
	}
	if suggestion != "" && gotSug != suggestion {
		t.Errorf("suggestion = %q, want %q", gotSug, suggestion)
	}
	if gotSug == "" {
		t.Errorf("error %q has no Suggestion", gotMsg)
	}
}

// rtoolContext creates the research file of topic and returns its path.
func rtoolContext(t *testing.T, root, topic string) string {
	t.Helper()
	out, err := rtoolCall(root, ResearchIn{Action: "context", Topic: topic})
	if err != nil {
		t.Fatalf("context: %v", err)
	}
	return out.ResearchFile
}

func TestResearchActionTable(t *testing.T) {
	root := rtoolRoot(t)
	out, err := rtoolCall(root, ResearchIn{Action: "context", Topic: "cache eviction", Caller: "user"})
	if err != nil {
		t.Fatalf("context: %v", err)
	}
	file := rtoolFile(root, "2026-12-20-cache-eviction.md")
	if out.ResearchFile != file || out.ResearchCreated == nil || !*out.ResearchCreated {
		t.Errorf("researchFile %q created %v, want %q true", out.ResearchFile, out.ResearchCreated, file)
	}
	if out.ExistingFiles == nil || len(*out.ExistingFiles) != 1 || (*out.ExistingFiles)[0] != file {
		t.Errorf("existingFiles = %v, want [%s]", out.ExistingFiles, file)
	}
	if out.NotesDir != strings.TrimSuffix(file, ".md")+".notes" {
		t.Errorf("notesDir = %q", out.NotesDir)
	}
	if out.UnmergedNotes == nil || *out.UnmergedNotes != 0 || out.Today != "2026-12-20" {
		t.Errorf("unmergedNotes %v today %q", out.UnmergedNotes, out.Today)
	}
	if out.MaxParallelWorkers == nil || *out.MaxParallelWorkers != defaultResearchMaxParallelWorkers {
		t.Errorf("maxParallelWorkers = %v, want %d", out.MaxParallelWorkers, defaultResearchMaxParallelWorkers)
	}
	if out.Summary == "" || out.Next != "Write the Question section, or follow the resume rules." {
		t.Errorf("summary %q next %q", out.Summary, out.Next)
	}
	if got := rtoolRead(t, file); got != rtoolSkeleton("cache eviction") {
		t.Errorf("new file:\n%s\nwant the skeleton", got)
	}

	out, err = rtoolCall(root, ResearchIn{Action: "write", Topic: "cache eviction", Section: "Answer", Content: rtoolText("The cache keeps 100 entries [S1].")})
	if err != nil {
		t.Fatalf("write Answer: %v", err)
	}
	if out.ResearchFile != file || out.Written == nil || !*out.Written || out.Summary == "" {
		t.Errorf("write Answer: file %q written %v summary %q", out.ResearchFile, out.Written, out.Summary)
	}
	if out.Next != "Answer saved. Run the check action with final true." {
		t.Errorf("write Answer next = %q", out.Next)
	}
	if got := rtoolRead(t, file); !strings.Contains(got, "## Answer\n\nThe cache keeps 100 entries [S1].\n\n## Open questions\n") {
		t.Errorf("Answer body not written:\n%s", got)
	}

	out, err = rtoolCall(root, ResearchIn{Action: "write", Topic: "cache eviction", ResearchStatus: "paused"})
	if err != nil {
		t.Fatalf("write status: %v", err)
	}
	if out.ResearchFile != file || out.Status != "paused" || out.Written != nil || out.Summary == "" {
		t.Errorf("write status: file %q status %q written %v", out.ResearchFile, out.Status, out.Written)
	}
	if out.Next != "Status set to paused. Continue the current step." {
		t.Errorf("write status next = %q", out.Next)
	}
	if got := rtoolRead(t, file); !strings.Contains(got, "\n**Status:** paused\n") {
		t.Errorf("status not written:\n%s", got)
	}
}

func TestResearchWriteNextTable(t *testing.T) {
	complete := strings.Replace(rtoolSkeleton("topic"), "**Status:** in progress", "**Status:** complete", 1)
	cases := []struct {
		name, seed string
		in         ResearchIn
		next       string
	}{
		{"Question", "", ResearchIn{Section: "Question", Content: rtoolText("**Question:** Why?")}, "Question saved. Write the Sub-questions section."},
		{"Sub-questions", "", ResearchIn{Section: "Sub-questions", Content: rtoolText("| # | Sub-question | Lane | Status |\n|---|---|---|---|\n| Q1 | Why? | web | open |")},
			"Sub-questions saved. Continue with the approval step, or start the workers when the plan is approved."},
		{"Open questions", "", ResearchIn{Section: "Open questions", Content: rtoolText("- none yet")}, "Open questions saved. Continue the current step."},
		{"Answer", "", ResearchIn{Section: "Answer", Content: rtoolText("Yes [S1].")}, "Answer saved. Run the check action with final true."},
		{"unchanged", strings.Replace(rtoolSkeleton("topic"), "## Answer\n\n", "## Answer\n\nYes [S1].\n\n", 1),
			ResearchIn{Section: "Answer", Content: rtoolText("Yes [S1].")}, "Section unchanged. Continue the current step."},
		{"paused", "", ResearchIn{ResearchStatus: "paused"}, "Status set to paused. Continue the current step."},
		{"polishing", "", ResearchIn{ResearchStatus: "polishing"}, "Status set to polishing. Continue the current step."},
		{"reopen", complete, ResearchIn{ResearchStatus: "in progress"}, "File reopened. Write the Question section with the Added question line."},
		{"in progress", strings.Replace(rtoolSkeleton("topic"), "**Status:** in progress", "**Status:** paused", 1),
			ResearchIn{ResearchStatus: "in progress"}, "Status set to in progress. Continue the current step."},
		{"section and status", "", ResearchIn{Section: "Question", Content: rtoolText("**Question:** Why?"), ResearchStatus: "polishing"},
			"Question saved. Write the Sub-questions section."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := rtoolRoot(t)
			seed := c.seed
			if seed == "" {
				seed = rtoolSkeleton("topic")
			}
			rtoolSeed(t, root, "2026-12-20-topic.md", seed)
			in := c.in
			in.Action, in.Topic = "write", "topic"
			out, err := rtoolCall(root, in)
			if err != nil {
				t.Fatalf("write: %v", err)
			}
			if out.Next != c.next {
				t.Errorf("next = %q, want %q", out.Next, c.next)
			}
		})
	}
}

func TestResearchFieldActionPairs(t *testing.T) {
	type field struct {
		name, takenBy, suggestion string
		set                       func(*ResearchIn)
	}
	fields := []field{
		{"caller", "context", "Remove caller, then call %s again.", func(in *ResearchIn) { in.Caller = "user" }},
		{"fresh", "context", "Remove fresh. Send it with the context action.", func(in *ResearchIn) { in.Fresh = true }},
		{"section", "write", "Send the section with the write action.", func(in *ResearchIn) { in.Section = "Answer" }},
		{"content", "write", "Send the content with the write action.", func(in *ResearchIn) { in.Content = rtoolText("x") }},
		{"researchStatus", "write", "Set the status with the write action.", func(in *ResearchIn) { in.ResearchStatus = "paused" }},
		{"workerId", "note", "Send workerId with the note action.", func(in *ResearchIn) { in.WorkerID = "w1" }},
		{"items", "note", "Send items with the note action.", func(in *ResearchIn) { in.Items = []ResearchNoteItem{{Kind: "gap"}} }},
		{"final", "check", "Send final with the check action.", func(in *ResearchIn) { in.Final = true }},
	}
	n := 0
	for _, f := range fields {
		for _, action := range researchActions {
			if action == f.takenBy {
				continue
			}
			n++
			t.Run(f.name+"/"+action, func(t *testing.T) {
				root := rtoolRoot(t)
				in := ResearchIn{Action: action, Topic: "topic"}
				f.set(&in)
				_, err := rtoolCall(root, in)
				suggestion := f.suggestion
				if strings.Contains(suggestion, "%s") {
					suggestion = fmt.Sprintf(suggestion, action)
				}
				rtoolWantErr(t, err, "domain", fmt.Sprintf("%s: %s is taken only by %s", action, f.name, f.takenBy), suggestion)
				if _, statErr := os.Stat(filepath.Join(root, ".sdlc-v2")); !errors.Is(statErr, fs.ErrNotExist) {
					t.Errorf("a refused call wrote under .sdlc-v2: %v", statErr)
				}
			})
		}
	}
	if n != 32 {
		t.Errorf("field and action cases = %d, want 32", n)
	}
	t.Run("action/unknown", func(t *testing.T) {
		_, err := rtoolCall(rtoolRoot(t), ResearchIn{Action: "delete", Topic: "topic"})
		rtoolWantErr(t, err, "domain", "research: action delete is not context, write, note, merge or check", "Send one of context, write, note, merge or check.")
	})
}

func TestResearchRefusals(t *testing.T) {
	big := strings.Repeat("a", researchSectionMaxBytes+1)
	rows13 := "| # | Sub-question | Lane | Status |\n|---|---|---|---|\n"
	for i := 1; i <= 13; i++ {
		rows13 += fmt.Sprintf("| Q%d | q | web | open |\n", i)
	}
	sources21 := make([]string, 21)
	for i := range sources21 {
		sources21[i] = fmt.Sprintf("w1-s%d", i+1)
	}
	cases := []struct {
		name            string
		in              ResearchIn
		msg, suggestion string
	}{
		{"section without content", ResearchIn{Action: "write", Section: "Answer"}, "write: content is required with section", "Send the full section body in content."},
		{"content without section", ResearchIn{Action: "write", Content: rtoolText("x")}, "write: section is required with content", "Name the section that content replaces."},
		{"neither", ResearchIn{Action: "write"}, "write: send section with content, or researchStatus", "Send section with content, or researchStatus."},
		{"merge section", ResearchIn{Action: "write", Section: "Sources", Content: rtoolText("x")}, "write: section Sources is written only by the merge action", "Send the items with the note action, then run the merge action."},
		{"complete", ResearchIn{Action: "write", ResearchStatus: "complete"}, "write: status complete is set only by the check action", "Run the check action with final true."},
		{"partial", ResearchIn{Action: "write", ResearchStatus: "partial"}, "write: status partial is set only by the check action", "Run the check action with final true."},
		{"blank", ResearchIn{Action: "write", Section: "Answer", Content: rtoolText(" \n\t")}, "write: content of Answer is blank. Send the full new body", "Send the full section body. The stored text stays as it is."},
		{"heading", ResearchIn{Action: "write", Section: "Answer", Content: rtoolText("text\n## Next")}, "write: line 2 starts a heading", "Use ### or deeper headings, or put the line in a code fence."},
		{"title heading", ResearchIn{Action: "write", Section: "Answer", Content: rtoolText("# Title")}, "write: line 1 starts a heading", "Use ### or deeper headings, or put the line in a code fence."},
		{"open fence", ResearchIn{Action: "write", Section: "Answer", Content: rtoolText("a\n```go\nx := 1")}, "write: a code fence opens at line 2 and does not close", "Close the fence, then send the body again."},
		{"too big", ResearchIn{Action: "write", Section: "Answer", Content: &big}, "write: content is 65537 bytes, limit 65536", "Shorten the section to 65536 bytes or less."},
		{"13 rows", ResearchIn{Action: "write", Section: "Sub-questions", Content: &rows13}, "write: Sub-questions has 13 rows, limit 12", "Merge sub-questions until 12 rows or fewer stay."},
		{"bad caller", ResearchIn{Action: "context", Caller: "robot"}, "context: caller robot is not user, preplan:<topic> or plan:<run id>", "Send caller user, or the form that the calling skill uses."},
		{"empty preplan caller", ResearchIn{Action: "context", Caller: "preplan:"}, "context: caller preplan: is not user", "Send caller user, or the form that the calling skill uses."},
		{"bad section", ResearchIn{Action: "write", Section: "Notes", Content: rtoolText("x")}, "write: section Notes is not one of Question, Sub-questions, Answer, Open questions", "Send one of Question, Sub-questions, Answer, Open questions."},
		{"bad status", ResearchIn{Action: "write", ResearchStatus: "done"}, "write: researchStatus done is not one of in progress, polishing, paused", "Send one of in progress, polishing, paused."},
		{"no worker", ResearchIn{Action: "note", Items: []ResearchNoteItem{{Kind: "gap"}}}, `note: worker id "" is not w1 to w99 or verifier`, "Send w1 to w99 for a worker, or verifier for the verifier."},
		{"worker check", ResearchIn{Action: "note", WorkerID: "check", Items: []ResearchNoteItem{{Kind: "gap"}}}, "note: worker id check is not w1 to w99 or verifier", "Send w1 to w99 for a worker, or verifier for the verifier."},
		{"worker w100", ResearchIn{Action: "note", WorkerID: "w100", Items: []ResearchNoteItem{{Kind: "gap"}}}, "note: worker id w100 is not w1 to w99 or verifier", "Send w1 to w99 for a worker, or verifier for the verifier."},
		{"0 items", ResearchIn{Action: "note", WorkerID: "w1", Items: []ResearchNoteItem{}}, "note: items holds 0 items, limit 1 to 200", "Send 1 to 200 items in one call. Split a larger list into more calls."},
		{"201 items", ResearchIn{Action: "note", WorkerID: "w1", Items: make([]ResearchNoteItem, 201)}, "note: items holds 201 items, limit 1 to 200", "Send 1 to 200 items in one call. Split a larger list into more calls."},
		{"21 sources", ResearchIn{Action: "note", WorkerID: "w1", Items: []ResearchNoteItem{{Kind: "claim", Sources: sources21}}}, "note: item 1 lists 21 sources, limit 20", "Keep the 20 strongest sources of item 1."},
		{"repeated source", ResearchIn{Action: "note", WorkerID: "w1", Items: []ResearchNoteItem{{Kind: "gap"}, {Kind: "claim", Sources: []string{"w1-s1", "w1-s1"}}}}, "note: item 2 lists source w1-s1 twice", "Remove the repeated source id from item 2."},
		{"blank topic", ResearchIn{Action: "context", Topic: " "}, "context: topic", researchTopicSuggestion},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := rtoolRoot(t)
			file := rtoolSeed(t, root, "2026-12-20-topic.md", rtoolSkeleton("topic"))
			in := c.in
			if in.Topic == "" {
				in.Topic = "topic"
			}
			_, err := rtoolCall(root, in)
			rtoolWantErr(t, err, "domain", c.msg, c.suggestion)
			if got := rtoolRead(t, file); got != rtoolSkeleton("topic") {
				t.Errorf("a refused call changed the file:\n%s", got)
			}
		})
	}

	t.Run("combinations", func(t *testing.T) {
		root := rtoolRoot(t)
		file := rtoolSeed(t, root, "2026-12-20-topic.md", rtoolSkeleton("topic"))
		out, err := rtoolCall(root, ResearchIn{Action: "write", Topic: "topic", Section: "Answer", Content: rtoolText("Yes."), ResearchStatus: "polishing"})
		if err != nil {
			t.Fatalf("section and status: %v", err)
		}
		got := rtoolRead(t, file)
		if !strings.Contains(got, "**Status:** polishing\n") || !strings.Contains(got, "## Answer\n\nYes.\n") {
			t.Errorf("both parts not written:\n%s", got)
		}
		if out.Written == nil || !*out.Written || out.Status != "polishing" {
			t.Errorf("written %v status %q", out.Written, out.Status)
		}
		out, err = rtoolCall(root, ResearchIn{Action: "write", Topic: "topic", Section: "Answer", Content: rtoolText("No.")})
		if err != nil || !strings.Contains(out.Summary, "status unchanged") {
			t.Errorf("section only: err %v summary %q, want status unchanged", err, out.Summary)
		}
		out, err = rtoolCall(root, ResearchIn{Action: "write", Topic: "topic", ResearchStatus: "paused"})
		if err != nil || !strings.Contains(out.Summary, "sections unchanged") {
			t.Errorf("status only: err %v summary %q, want sections unchanged", err, out.Summary)
		}
	})
}

func TestResearchContentGuards(t *testing.T) {
	exact := strings.Repeat("a", researchSectionMaxBytes)
	cases := []struct {
		name    string
		content string
		ok      bool
	}{
		{"65536 bytes", exact, true},
		{"65537 bytes", exact + "a", false},
		{"fenced heading", "text\n```\n## not a heading\n# nor this\n```\nmore", true},
		{"tilde fenced heading", "~~~~\n## not a heading\n~~~~", true},
		{"open fence", "text\n```\n## inside", false},
		{"no final newline", "last line", true},
		{"deeper heading", "### Q1 detail", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := researchContentError("Answer", c.content)
			if (err == nil) != c.ok {
				t.Fatalf("researchContentError ok = %v, want %v (err %v)", err == nil, c.ok, err)
			}
		})
	}
	t.Run("12 rows", func(t *testing.T) {
		rows := "| # | Sub-question | Lane | Status |\n|---|---|---|---|\n"
		for i := 1; i <= 12; i++ {
			rows += fmt.Sprintf("| Q%d | q | web | open |\n", i)
		}
		if err := researchContentError("Sub-questions", rows); err != nil {
			t.Errorf("12 rows refused: %v", err)
		}
	})
	t.Run("written without a final newline", func(t *testing.T) {
		root := rtoolRoot(t)
		file := rtoolContext(t, root, "topic")
		if _, err := rtoolCall(root, ResearchIn{Action: "write", Topic: "topic", Section: "Open questions", Content: rtoolText("- Why?")}); err != nil {
			t.Fatalf("write: %v", err)
		}
		if got := rtoolRead(t, file); !strings.HasSuffix(got, "## Open questions\n\n- Why?\n") {
			t.Errorf("last section:\n%s", got)
		}
	})
}

func TestResearchPreplanParity(t *testing.T) {
	const topic = "parity topic"
	const name = "2026-12-20-parity-topic.md"
	preplanBody := preplanSkeleton(topic, researchTestNow)
	researchBody := rtoolSkeleton(topic)

	type result struct {
		code string // "" means success
		hold string // a text the message (error) or the summary (success) holds
	}
	cases := []struct {
		name          string
		preplanIn     PlanSupportIn
		preplanSeed   func(t *testing.T, root string)
		researchIn    ResearchIn
		researchSeed  func(t *testing.T, root string)
		preplan, rsch result
		suggestion    string // research Suggestion, "" for success
	}{
		{name: "topic blank", preplanIn: PlanSupportIn{Topic: " ", Section: "Goal", Content: rtoolText("x")},
			researchIn: ResearchIn{Topic: " ", Section: "Answer", Content: rtoolText("x")},
			preplan:    result{code: "domain"}, rsch: result{code: "domain"}, suggestion: researchTopicSuggestion},
		{name: "topic over 50", preplanIn: PlanSupportIn{Topic: strings.Repeat("a", 51), Section: "Goal", Content: rtoolText("x")},
			researchIn: ResearchIn{Topic: strings.Repeat("a", 51), Section: "Answer", Content: rtoolText("x")},
			preplan:    result{code: "domain"}, rsch: result{code: "domain", hold: "51 characters"}, suggestion: researchTopicSuggestion},
		{name: "topic with no ASCII letter", preplanIn: PlanSupportIn{Topic: "ąę", Section: "Goal", Content: rtoolText("x")},
			researchIn: ResearchIn{Topic: "ąę", Section: "Answer", Content: rtoolText("x")},
			preplan:    result{code: "domain"}, rsch: result{code: "domain", hold: "no ASCII letter or digit"}, suggestion: researchTopicSuggestion},
		{name: "no file", preplanIn: PlanSupportIn{Topic: topic, Section: "Goal", Content: rtoolText("x")},
			researchIn: ResearchIn{Topic: topic, Section: "Answer", Content: rtoolText("x")},
			preplan:    result{code: "domain"}, rsch: result{code: "domain", hold: "no research file"}, suggestion: researchNoFileSuggestion},
		{name: "path is a link",
			preplanIn: PlanSupportIn{Topic: topic, Section: "Goal", Content: rtoolText("x")},
			preplanSeed: func(t *testing.T, root string) {
				rtoolLink(t, filepath.Join(root, ".sdlc-v2", "preplan", name), preplanBody)
			},
			researchIn:   ResearchIn{Topic: topic, Section: "Answer", Content: rtoolText("x")},
			researchSeed: func(t *testing.T, root string) { rtoolLink(t, rtoolFile(root, name), researchBody) },
			preplan:      result{code: "domain"}, rsch: result{code: "domain", hold: "not a regular file"}, suggestion: "Remove %PATH%, then run the context action again."},
		{name: "path is a folder",
			preplanIn: PlanSupportIn{Topic: topic, Section: "Goal", Content: rtoolText("x")},
			preplanSeed: func(t *testing.T, root string) {
				rtoolMkdir(t, filepath.Join(root, ".sdlc-v2", "preplan", name))
			},
			researchIn:   ResearchIn{Topic: topic, Section: "Answer", Content: rtoolText("x")},
			researchSeed: func(t *testing.T, root string) { rtoolMkdir(t, rtoolFile(root, name)) },
			preplan:      result{code: "domain"}, rsch: result{code: "domain", hold: "a folder, not a regular file"}, suggestion: "Remove %PATH%, then run the context action again."},
		{name: "file over 8 MiB",
			preplanIn: PlanSupportIn{Topic: topic, Section: "Goal", Content: rtoolText("x")},
			preplanSeed: func(t *testing.T, root string) {
				rtoolBig(t, filepath.Join(root, ".sdlc-v2", "preplan", name))
			},
			researchIn:   ResearchIn{Topic: topic, Section: "Answer", Content: rtoolText("x")},
			researchSeed: func(t *testing.T, root string) { rtoolBig(t, rtoolFile(root, name)) },
			preplan:      result{code: "data"}, rsch: result{code: "data", hold: "limit 8388608"}, suggestion: researchFreshSuggestion},
		{name: "no Status line",
			preplanIn: PlanSupportIn{Topic: topic, TopicStatus: "paused"},
			preplanSeed: func(t *testing.T, root string) {
				writePreplanTopic(t, root, name, strings.Replace(preplanBody, "**Status:** in progress\n\n", "", 1))
			},
			researchIn: ResearchIn{Topic: topic, ResearchStatus: "paused"},
			researchSeed: func(t *testing.T, root string) {
				rtoolSeed(t, root, name, strings.Replace(researchBody, "**Status:** in progress\n\n", "", 1))
			},
			// preplan_write inserts an absent Status line (preplanInsertStatus);
			// the research status writer refuses, as researchSetStatus does.
			preplan: result{hold: "Inserted the Status line"}, rsch: result{code: "data", hold: "has no **Status:** line"}, suggestion: researchStatusLineSuggestion},
		{name: "section heading absent",
			preplanIn: PlanSupportIn{Topic: topic, Section: "Goal", Content: rtoolText("x")},
			preplanSeed: func(t *testing.T, root string) {
				writePreplanTopic(t, root, name, strings.Replace(preplanBody, "## Goal\n", "", 1))
			},
			researchIn: ResearchIn{Topic: topic, Section: "Answer", Content: rtoolText("x")},
			researchSeed: func(t *testing.T, root string) {
				rtoolSeed(t, root, name, strings.Replace(researchBody, "## Answer\n", "", 1))
			},
			preplan: result{code: "data"}, rsch: result{code: "data", hold: "write: section Answer has no ## heading outside a code fence"},
			suggestion: "Add the ## Answer heading by hand outside any code fence, then send the write again."},
		{name: "section heading hidden by an open fence",
			preplanIn: PlanSupportIn{Topic: topic, Section: "Goal", Content: rtoolText("x")},
			preplanSeed: func(t *testing.T, root string) {
				writePreplanTopic(t, root, name, strings.Replace(preplanBody, "## Goal\n", "```\n## Goal\n", 1))
			},
			researchIn: ResearchIn{Topic: topic, Section: "Answer", Content: rtoolText("x")},
			researchSeed: func(t *testing.T, root string) {
				rtoolSeed(t, root, name, strings.Replace(researchBody, "## Search log\n", "## Search log\n\n```\n", 1))
			},
			preplan: result{code: "data"}, rsch: result{code: "data", hold: "write: section Answer has no ## heading outside a code fence"},
			suggestion: "Add the ## Answer heading by hand outside any code fence, then send the write again."},
		{name: "open fence after the section",
			preplanIn: PlanSupportIn{Topic: topic, Section: "Goal", Content: rtoolText("x")},
			preplanSeed: func(t *testing.T, root string) {
				writePreplanTopic(t, root, name, preplanBody+"\n```\nopen\n")
			},
			researchIn: ResearchIn{Topic: topic, Section: "Question", Content: rtoolText("**Question:** Why?")},
			researchSeed: func(t *testing.T, root string) {
				rtoolSeed(t, root, name, researchBody+"\n```\nopen\n")
			},
			preplan: result{hold: "fence is still open"}, rsch: result{hold: "does not close"}},
		{name: "two files",
			preplanIn: PlanSupportIn{Topic: topic, Section: "Goal", Content: rtoolText("x")},
			preplanSeed: func(t *testing.T, root string) {
				writePreplanTopic(t, root, name, preplanBody)
				writePreplanTopic(t, root, "2026-12-19-parity-topic.md", preplanBody)
			},
			researchIn: ResearchIn{Topic: topic, Section: "Answer", Content: rtoolText("x")},
			researchSeed: func(t *testing.T, root string) {
				rtoolSeed(t, root, name, researchBody)
				rtoolSeed(t, root, "2026-12-19-parity-topic.md", researchBody)
			},
			preplan: result{code: "data"}, rsch: result{hold: "Research file " + name}},
	}
	check := func(t *testing.T, label string, got result, out string, err error) {
		t.Helper()
		if got.code == "" {
			if err != nil {
				t.Fatalf("%s: got error %v, want success", label, err)
			}
			if !strings.Contains(out, got.hold) {
				t.Errorf("%s: summary %q, want it to hold %q", label, out, got.hold)
			}
			return
		}
		if err == nil {
			t.Fatalf("%s: got success, want %s error", label, got.code)
		}
		code, msg, _ := mcpserver.ErrorParts(err)
		if code != got.code {
			t.Errorf("%s: class %s, want %s (%s)", label, code, got.code, msg)
		}
		if !strings.Contains(msg, got.hold) {
			t.Errorf("%s: msg %q, want it to hold %q", label, msg, got.hold)
		}
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			preplanRoot := rtoolRoot(t)
			setPreplanNow(t, researchTestNow)
			if c.preplanSeed != nil {
				c.preplanSeed(t, preplanRoot)
			}
			pin := c.preplanIn
			pin.Action = preplanWriteAction
			pout, perr := planPreplanWrite(preplanRoot, pin)
			check(t, "preplan_write", c.preplan, pout.Summary, perr)

			researchRoot := t.TempDir()
			if c.researchSeed != nil {
				c.researchSeed(t, researchRoot)
			}
			rin := c.researchIn
			rin.Action = "write"
			rout, rerr := rtoolCall(researchRoot, rin)
			check(t, "research write", c.rsch, rout.Summary, rerr)
			if c.suggestion != "" && rerr != nil {
				want := strings.ReplaceAll(c.suggestion, "%PATH%", rtoolFile(researchRoot, name))
				if _, _, sug := mcpserver.ErrorParts(rerr); sug != want {
					t.Errorf("research Suggestion = %q, want %q", sug, want)
				}
			}
			if c.name == "two files" {
				if got := rtoolRead(t, rtoolFile(researchRoot, "2026-12-19-parity-topic.md")); got != researchBody {
					t.Errorf("the older file changed:\n%s", got)
				}
			}
		})
	}

	// The note, merge and check cases of the no-file row: the same class as
	// preplan_write, with the research Suggestion.
	for _, in := range []ResearchIn{
		{Action: "note", Topic: topic, WorkerID: "w1", Items: []ResearchNoteItem{{Kind: "gap", Q: "Q1", Text: "No source."}}},
		{Action: "merge", Topic: topic},
		{Action: "check", Topic: topic},
	} {
		t.Run("no file/"+in.Action, func(t *testing.T) {
			preplanRoot := rtoolRoot(t)
			setPreplanNow(t, researchTestNow)
			_, perr := planPreplanWrite(preplanRoot, PlanSupportIn{Action: preplanWriteAction, Topic: topic, Section: "Goal", Content: rtoolText("x")})
			check(t, "preplan_write", result{code: "domain"}, "", perr)
			_, rerr := researchRun(t.TempDir(), nil, in)
			check(t, "research "+in.Action, result{code: "domain", hold: in.Action + ": no research file"}, "", rerr)
			rtoolWantErr(t, rerr, "domain", "no research file", researchNoFileSuggestion)
		})
	}

	t.Run("read failure", func(t *testing.T) {
		cause := errors.New("read denied: Bearer abcdefghijklmnopqrstuvwxyz0123456789")
		preplanRoot := rtoolRoot(t)
		writePreplanTopic(t, preplanRoot, name, preplanBody)
		oldRead := preplanReadFile
		preplanReadFile = func(string) ([]byte, error) { return nil, cause }
		t.Cleanup(func() { preplanReadFile = oldRead })
		_, perr := planPreplanWrite(preplanRoot, PlanSupportIn{Action: preplanWriteAction, Topic: topic, Section: "Goal", Content: rtoolText("x")})
		check(t, "preplan_write", result{code: "infra"}, "", perr)

		researchRoot := t.TempDir()
		file := rtoolSeed(t, researchRoot, name, researchBody)
		researchTestReadFile(t, func(string) ([]byte, error) { return nil, cause })
		_, rerr := rtoolCall(researchRoot, ResearchIn{Action: "write", Topic: topic, Section: "Answer", Content: rtoolText("x")})
		rtoolWantErr(t, rerr, "infra", "[REDACTED]", fmt.Sprintf("Check the permissions of %s, then call the action again.", file))
		if _, msg, _ := mcpserver.ErrorParts(rerr); strings.Contains(msg, "abcdefghij") {
			t.Errorf("the cause is not masked: %q", msg)
		}
		if got := rtoolRead(t, file); got != researchBody {
			t.Errorf("the file changed:\n%s", got)
		}
	})
}

// rtoolLink writes target next to link and makes link a symlink to it.
func rtoolLink(t *testing.T, link, body string) {
	t.Helper()
	target := filepath.Join(t.TempDir(), "target.md")
	writeFile(t, target, body)
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// rtoolMkdir makes the folder path.
func rtoolMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

// rtoolBig makes path a sparse file one byte over 8 MiB.
func rtoolBig(t *testing.T, path string) {
	t.Helper()
	writeFile(t, path, "")
	if err := os.Truncate(path, researchMaxFileBytes+1); err != nil {
		t.Fatal(err)
	}
}

func TestResearchErrorEchoMasked(t *testing.T) {
	const token = "Bearer abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJ"
	cases := []struct {
		name string
		in   ResearchIn
	}{
		{"caller", ResearchIn{Action: "context", Topic: "topic", Caller: token}},
		{"action", ResearchIn{Action: token, Topic: "topic"}},
		{"section", ResearchIn{Action: "write", Topic: "topic", Section: token, Content: rtoolText("x")}},
		{"status", ResearchIn{Action: "write", Topic: "topic", ResearchStatus: token}},
	}
	tail := " " + strings.Repeat("y", 60)
	for _, c := range cases {
		for _, suffix := range []string{"", tail} {
			t.Run(fmt.Sprintf("%s/tail=%v", c.name, suffix != ""), func(t *testing.T) {
				in := c.in
				switch c.name {
				case "caller":
					in.Caller += suffix
				case "action":
					in.Action += suffix
				case "section":
					in.Section += suffix
				case "status":
					in.ResearchStatus += suffix
				}
				_, err := rtoolCall(rtoolRoot(t), in)
				if err == nil {
					t.Fatal("got no error")
				}
				_, msg, _ := mcpserver.ErrorParts(err)
				if !strings.Contains(msg, "[REDACTED]") || strings.Contains(msg, "abcdefghij") {
					t.Errorf("msg %q, want [REDACTED] and no token", msg)
				}
				if strings.Contains(msg, strings.Repeat("y", researchEchoMaxRunes)) {
					t.Errorf("msg %q holds more than %d runes of the value", msg, researchEchoMaxRunes)
				}
				if suffix != "" && !strings.Contains(msg, "…") {
					t.Errorf("msg %q, want the value cut with …", msg)
				}
			})
		}
	}
	long := "user " + strings.Repeat("x", 100)
	got := researchEcho(long)
	if n := utf8.RuneCountInString(got); n > researchEchoMaxRunes || !strings.HasSuffix(got, "…") {
		t.Errorf("researchEcho of a long value = %q (%d runes), want at most %d runes with …", got, n, researchEchoMaxRunes)
	}
	if got := researchEcho("w1-s1"); got != "w1-s1" {
		t.Errorf("researchEcho of a short value = %q", got)
	}
}

func TestResearchContextFresh(t *testing.T) {
	root := rtoolRoot(t)
	first := rtoolContext(t, root, "topic")
	if _, err := rtoolCall(root, ResearchIn{Action: "write", Topic: "topic", Section: "Answer", Content: rtoolText("Old answer.")}); err != nil {
		t.Fatalf("write: %v", err)
	}
	before := rtoolRead(t, first)

	out, err := rtoolCall(root, ResearchIn{Action: "context", Topic: "topic"})
	if err != nil || out.ResearchFile != first || *out.ResearchCreated {
		t.Fatalf("context without fresh: file %q created %v err %v, want the existing file", out.ResearchFile, out.ResearchCreated, err)
	}

	out, err = rtoolCall(root, ResearchIn{Action: "context", Topic: "topic", Fresh: true, Caller: "plan:20261220T135702"})
	if err != nil {
		t.Fatalf("context fresh: %v", err)
	}
	second := rtoolFile(root, "2026-12-20-topic.2.md")
	if out.ResearchFile != second || !*out.ResearchCreated {
		t.Errorf("fresh file %q created %v, want %q true", out.ResearchFile, *out.ResearchCreated, second)
	}
	if want := []string{second, first}; strings.Join(*out.ExistingFiles, ",") != strings.Join(want, ",") {
		t.Errorf("existingFiles = %v, want %v", *out.ExistingFiles, want)
	}
	if got := rtoolRead(t, first); got != before {
		t.Errorf("fresh replaced the first file:\n%s", got)
	}
	if got := rtoolRead(t, second); !strings.Contains(got, "**Caller:** plan:20261220T135702\n") {
		t.Errorf("fresh file caller line:\n%s", got)
	}

	out, err = rtoolCall(root, ResearchIn{Action: "write", Topic: "topic", Section: "Answer", Content: rtoolText("New answer.")})
	if err != nil || out.ResearchFile != second {
		t.Errorf("write after fresh: file %q err %v, want the newest file", out.ResearchFile, err)
	}
}

// TestResearchOutputNone renders a context call through the shared renderer:
// each empty list shows as (none).
func TestResearchOutputNone(t *testing.T) {
	root := rtoolRoot(t)
	s := mcpserver.New("test", "0.0.0-test")
	mcpserver.Register(s, "research", researchDescription,
		mcpserver.Annotations{Title: "Research file store", ReadOnly: true, Idempotent: true, OpenWorld: false},
		func(_ mcpserver.Ctx, in ResearchIn) (ResearchOut, error) { return rtoolCall(root, in) })
	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	if _, err := s.MCPServer().Connect(ctx, serverTransport, nil); err != nil {
		t.Fatalf("server Connect: %v", err)
	}
	c, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0.0.0"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client Connect: %v", err)
	}
	t.Cleanup(func() { c.Close() })

	args, _ := json.Marshal(ResearchIn{Action: "context", Topic: "topic"})
	res, err := c.CallTool(ctx, &mcp.CallToolParams{Name: "research", Arguments: json.RawMessage(args)})
	if err != nil || res.IsError {
		t.Fatalf("CallTool: err %v result %+v", err, res)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	for _, want := range []string{"- question: (none)", "## rows\n(none)", "- depth: (none)", "- researchCreated: true", "- findings: 0"} {
		if !strings.Contains(text, want) {
			t.Errorf("output does not hold %q:\n%s", want, text)
		}
	}
}

func TestResearchWriteReadFailure(t *testing.T) {
	root := rtoolRoot(t)
	file := rtoolContext(t, root, "topic")
	researchTestReadFile(t, func(string) ([]byte, error) { return nil, fs.ErrPermission })
	_, err := rtoolCall(root, ResearchIn{Action: "write", Topic: "topic", ResearchStatus: "paused"})
	rtoolWantErr(t, err, "infra", "read failed", researchRetrySuggestion(file))
	if got := rtoolRead(t, file); got != rtoolSkeleton("topic") {
		t.Errorf("the file changed:\n%s", got)
	}
}

func TestResearchWriteRenameFailure(t *testing.T) {
	root := rtoolRoot(t)
	file := rtoolContext(t, root, "topic")
	old := researchRename
	researchRename = func(string, string) error { return fs.ErrPermission }
	t.Cleanup(func() { researchRename = old })
	_, err := rtoolCall(root, ResearchIn{Action: "write", Topic: "topic", Section: "Answer", Content: rtoolText("x")})
	rtoolWantErr(t, err, "infra", "rename failed", researchRetrySuggestion(file))
	if got := rtoolRead(t, file); got != rtoolSkeleton("topic") {
		t.Errorf("the file changed:\n%s", got)
	}
	entries, _ := os.ReadDir(filepath.Dir(file))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("temp file left: %s", e.Name())
		}
	}
}

// rtoolFilled is a research file of topic with a body in each section.
func rtoolFilled(status string) string {
	s := rtoolSkeleton("topic")
	s = strings.Replace(s, "**Status:** in progress", "**Status:** "+status, 1)
	s = strings.Replace(s, "## Question\n\n", "## Question\n\n**Question:** Why?\n\n", 1)
	s = strings.Replace(s, "|---|---|---|---|\n\n## Findings\n\n", "|---|---|---|---|\n| Q1 | Why? | web | answered |\n\n## Findings\n\n### Q1\n\n- It is so [S1].\n\n", 1)
	s = strings.Replace(s, "## Answer\n\n", "## Answer\n\nBecause [S1].\n\n", 1)
	return s + "\n- Open item\n"
}

// rtoolSections returns the body of every section of data.
func rtoolSections(data string) map[string]string {
	out := map[string]string{}
	for _, s := range researchSectionSpans([]byte(data)) {
		out[s.name] = data[s.bodyStart:s.bodyEnd]
	}
	return out
}

func TestResearchWriteOmittedSectionKeepsText(t *testing.T) {
	root := rtoolRoot(t)
	seed := rtoolFilled("in progress")
	file := rtoolSeed(t, root, "2026-12-20-topic.md", seed)
	if _, err := rtoolCall(root, ResearchIn{Action: "write", Topic: "topic", ResearchStatus: "polishing"}); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := rtoolRead(t, file)
	want := rtoolSections(seed)
	for name, body := range rtoolSections(got) {
		if body != want[name] {
			t.Errorf("section %s changed: %q, want %q", name, body, want[name])
		}
	}
	if got != strings.Replace(seed, "**Status:** in progress", "**Status:** polishing", 1) {
		t.Errorf("more than the Status line changed:\n%s", got)
	}
}

func TestResearchWriteOmittedInputKeepsText(t *testing.T) {
	root := rtoolRoot(t)
	seed := rtoolFilled("in progress")
	file := rtoolSeed(t, root, "2026-12-20-topic.md", seed)
	_, err := rtoolCall(root, ResearchIn{Action: "write", Topic: "topic"})
	rtoolWantErr(t, err, "domain", "write: send section with content, or researchStatus", "Send section with content, or researchStatus.")
	if got := rtoolRead(t, file); got != seed {
		t.Errorf("the file changed:\n%s", got)
	}
}

func TestResearchCallerLimit(t *testing.T) {
	root := rtoolRoot(t)
	ok := "plan:" + strings.Repeat("r", researchCallerMaxRunes-5)
	if _, err := rtoolCall(root, ResearchIn{Action: "context", Topic: "topic", Caller: ok}); err != nil {
		t.Errorf("caller of 210 runes: %v", err)
	}
	_, err := rtoolCall(root, ResearchIn{Action: "context", Topic: "other", Caller: ok + "r"})
	rtoolWantErr(t, err, "domain", "context: caller has 211 runes, limit 210",
		"Send a caller of 210 runes or fewer: user, preplan:<topic> or plan:<run id>.")
}

func TestResearchWriteReopens(t *testing.T) {
	for _, status := range []string{"complete", "partial"} {
		t.Run(status, func(t *testing.T) {
			root := rtoolRoot(t)
			seed := rtoolFilled(status)
			file := rtoolSeed(t, root, "2026-12-20-topic.md", seed)
			out, err := rtoolCall(root, ResearchIn{Action: "write", Topic: "topic", ResearchStatus: "in progress"})
			if err != nil {
				t.Fatalf("write: %v", err)
			}
			if !strings.Contains(out.Summary, "reopened") || out.Status != "in progress" {
				t.Errorf("summary %q status %q, want reopened and in progress", out.Summary, out.Status)
			}
			got := rtoolRead(t, file)
			if got != strings.Replace(seed, "**Status:** "+status, "**Status:** in progress", 1) {
				t.Errorf("a section changed on reopen:\n%s", got)
			}
		})
	}
}

func TestResearchContextDuplicateRow(t *testing.T) {
	root := rtoolRoot(t)
	seed := strings.Replace(rtoolSkeleton("topic"), "|---|---|---|---|\n\n## Findings", "|---|---|---|---|\n| Q1 | a | web | open |\n| Q1 | b | web | open |\n\n## Findings", 1)
	rtoolSeed(t, root, "2026-12-20-topic.md", seed)
	_, err := rtoolCall(root, ResearchIn{Action: "context", Topic: "topic"})
	rtoolWantErr(t, err, "data", "Sub-questions rows 1 and 2 hold the same # cell", "Give each Sub-questions row its own Q id by hand, then try again.")
}

func TestResearchContextResumeFields(t *testing.T) {
	root := rtoolRoot(t)
	s := rtoolSkeleton("topic")
	s = strings.Replace(s, "## Question\n\n", "## Question\n\n**Question:** Is ghp_abcdefghijklmnopqrstuvwxyz0123456789 valid?\n\n**Added question:** What else?\n\n**Depth:** deep\n\n**Format:** report\n\n", 1)
	s = strings.Replace(s, "|---|---|---|---|\n\n## Findings\n\n", "|---|---|---|---|\n| Q1 | a | web | open |\n| Q2 | b | web | answered |\n| Q3 | c | code | gap |\n\n## Findings\n\n### Q2\n\n- Yes [S1].\n- Also [S2].\n\n### Q3\n\nGap: no source found.\n\n", 1)
	file := rtoolSeed(t, root, "2026-12-20-topic.md", s)
	notes := researchNotesDir(file)
	writeFile(t, filepath.Join(notes, "check.jsonl"), `{"kind":"check-run"}`+"\nnot json\n"+`{"kind":"check-run"}`+"\n")

	out, err := rtoolCall(root, ResearchIn{Action: "context", Topic: "topic"})
	if err != nil {
		t.Fatalf("context: %v", err)
	}
	if *out.ResearchCreated || out.ResearchStatus != "in progress" || *out.Depth != "deep" || *out.Format != "report" {
		t.Errorf("created %v status %q depth %q format %q", *out.ResearchCreated, out.ResearchStatus, *out.Depth, *out.Format)
	}
	q := *out.Question
	if len(q) != 2 || strings.Contains(q[0], "ghp_abc") || !strings.Contains(q[0], "REDACTED") || q[1] != "What else?" {
		t.Errorf("question = %q, want the token masked and the Added question", q)
	}
	wantRows := []ResearchRowOut{{"Q1", "open"}, {"Q2", "answered"}, {"Q3", "gap"}}
	if fmt.Sprint(*out.Rows) != fmt.Sprint(wantRows) {
		t.Errorf("rows = %v, want %v", *out.Rows, wantRows)
	}
	if *out.Findings != 2 || *out.Gaps != 1 || *out.CheckRuns != 2 || *out.UnmergedNotes != 0 {
		t.Errorf("findings %d gaps %d checkRuns %d unmerged %d, want 2 1 2 0", *out.Findings, *out.Gaps, *out.CheckRuns, *out.UnmergedNotes)
	}
	if !strings.Contains(strings.Join(out.Warnings, "|"), "check.jsonl line 2 does not parse (") ||
		!strings.Contains(strings.Join(out.Warnings, "|"), "): the line is skipped and does not count as a check run. Back up the file, then repair or delete the line by hand.") {
		t.Errorf("warnings = %q, want the bad check.jsonl line", out.Warnings)
	}
}

func TestResearchWriteOpenFenceInBody(t *testing.T) {
	root := rtoolRoot(t)
	seed := rtoolSkeleton("topic") + "\n```\nopen fence\n"
	file := rtoolSeed(t, root, "2026-12-20-topic.md", seed)
	out, err := rtoolCall(root, ResearchIn{Action: "write", Topic: "topic", Section: "Open questions", Content: rtoolText("- Why?")})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if !strings.Contains(out.Summary, "replaced the text up to the end of the file") {
		t.Errorf("summary %q, want the note of the open fence in the old body", out.Summary)
	}
	if got := rtoolRead(t, file); !strings.HasSuffix(got, "## Open questions\n\n- Why?\n") {
		t.Errorf("file:\n%s", got)
	}
}

// TestResearchTagNumbers compares the numbers and lists that the struct tags
// of the research tool type by hand with the constants and slices that the
// code uses. A tag cannot hold a constant, so each one is pinned here.
func TestResearchTagNumbers(t *testing.T) {
	cutText := func(n int) string {
		return fmt.Sprintf("cut to %d characters with %q added after a cut; never refused, and a cut gives a warning", n, researchCutMarker)
	}
	for _, tc := range []struct {
		typ         reflect.Type
		field, want string
	}{
		{reflect.TypeFor[ResearchIn](), "Items", fmt.Sprintf("1 to %d note items", researchItemsMax)},
		{reflect.TypeFor[ResearchNoteItem](), "Sources", fmt.Sprintf("1 to %d source ids", researchItemSourcesMax)},
		{reflect.TypeFor[ResearchNoteItem](), "Text", cutText(researchTextMaxRunes)},
		{reflect.TypeFor[ResearchNoteItem](), "Quote", cutText(researchQuoteMaxRunes)},
		{reflect.TypeFor[ResearchNoteItem](), "Title", cutText(researchTitleMaxRunes)},
		{reflect.TypeFor[ResearchNoteItem](), "Location", cutText(researchLocationMaxRunes)},
		{reflect.TypeFor[ResearchNoteItem](), "Query", cutText(researchQueryMaxRunes)},
		{reflect.TypeFor[ResearchFailedCheck](), "Detail", fmt.Sprintf("cut to %d characters", researchCheckDetailMaxRunes)},
	} {
		t.Run(tc.typ.Name()+"."+tc.field, func(t *testing.T) {
			f, ok := tc.typ.FieldByName(tc.field)
			if !ok {
				t.Fatalf("%s has no field %s", tc.typ.Name(), tc.field)
			}
			if got := f.Tag.Get("jsonschema_description"); !strings.Contains(got, tc.want) {
				t.Errorf("description of %s = %q, want it to hold %q", tc.field, got, tc.want)
			}
		})
	}

	// The enum tags of the closed-set item fields match the slices that the
	// note action checks.
	enum := func(vals ...[]string) string {
		var parts []string
		for _, v := range slices.Concat(vals...) {
			parts = append(parts, "enum="+v)
		}
		return strings.Join(parts, ",")
	}
	for field, want := range map[string]string{
		"Kind":       enum(researchItemKinds),
		"SourceKind": enum(researchSourceKinds),
		"Result":     enum(researchSearchResults, researchQuoteResults),
	} {
		f, _ := reflect.TypeFor[ResearchNoteItem]().FieldByName(field)
		if got := f.Tag.Get("jsonschema"); got != want {
			t.Errorf("jsonschema tag of %s = %q, want %q", field, got, want)
		}
	}
	if len(researchItemKinds) != len(researchItemTaken) {
		t.Errorf("researchItemKinds has %d kinds, researchItemTaken %d", len(researchItemKinds), len(researchItemTaken))
	}
	for _, k := range researchItemKinds {
		if _, ok := researchItemTaken[k]; !ok {
			t.Errorf("kind %s has no researchItemTaken entry", k)
		}
	}
}

// TestResearchDescriptionNumbers checks that the tool description states each
// limit, path and file name from its constant, and the note caps.
func TestResearchDescriptionNumbers(t *testing.T) {
	for _, want := range []string{
		"<main-worktree>/" + paths.DataDir + "/" + paths.ResearchSubdir + "/",
		researchMergeFile + " (merge)", researchCheckFile + " (check)",
		fmt.Sprintf("more than %d items", researchItemsMax),
		fmt.Sprintf("notes file that would pass %d bytes, is refused", researchNotesFileMaxBytes),
		fmt.Sprintf("cut to %d, %d, %d, %d and\n%d characters with %q added", researchTextMaxRunes, researchQuoteMaxRunes,
			researchTitleMaxRunes, researchLocationMaxRunes, researchQueryMaxRunes, researchCutMarker),
		fmt.Sprintf("a file over %d MiB", researchMaxFileBytes>>20),
		fmt.Sprintf("more than %d notes files", researchNotesFilesMax),
		fmt.Sprintf("masked and cut to %d characters", researchEchoMaxRunes),
	} {
		if !strings.Contains(researchDescription, want) {
			t.Errorf("description does not hold %q:\n%s", want, researchDescription)
		}
	}
	if strings.Contains(researchDescription, "%!") {
		t.Errorf("description has a format error:\n%s", researchDescription)
	}
}
