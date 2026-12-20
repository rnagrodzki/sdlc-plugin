// Package skillcheck pins the research skill (plugins/sdlc/skills/research/SKILL.md)
// against its contract: the frontmatter and flag table, the step order, the
// resume order, the exit rows, the return lines, the caller and pair rows, the
// --context routes, the card sites and the research tool calls of the skill
// text.
//
// The registry of this file calls tools.RegisterResearchTools and
// tools.RegisterDashboardCardTools itself, because the shared registry of
// skillcheck_execute_test.go does not register the research tool. Every
// unexported identifier below is prefixed researchSkill, and every declared
// Test function is prefixed TestResearchSkill.
package skillcheck

import (
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rnagrodzki/sdlc-plugin/internal/mcpserver"
	"github.com/rnagrodzki/sdlc-plugin/internal/tools"
)

// researchSkillRead returns the research SKILL.md text.
func researchSkillRead(t *testing.T) string {
	t.Helper()
	return executeSkillsReadFile(t, filepath.Join(executeSkillsRepoRoot(t), "skills", "research", "SKILL.md"))
}

// researchSkillTable returns the data rows of the first markdown table after
// the line that equals heading. Each row holds its cells without the empty
// cells outside the leading and trailing pipes. The header row and the
// separator row are not returned. It fails the test when the heading or the
// table is missing, or when the table has no data row, so a layout change
// cannot pass on an empty table.
func researchSkillTable(t *testing.T, content, heading string) [][]string {
	t.Helper()
	lines := strings.Split(content, "\n")
	start := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == heading {
			start = i + 1
			break
		}
	}
	if start < 0 {
		t.Fatalf("research/SKILL.md has no line %q", heading)
	}
	var rows [][]string
	inTable, headerSeen := false, false
	for _, line := range lines[start:] {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "|") {
			if inTable {
				break
			}
			if strings.HasPrefix(trimmed, "#") {
				break
			}
			continue
		}
		inTable = true
		cells := flagParitySplitCells(trimmed)
		if len(cells) >= 2 {
			cells = cells[1 : len(cells)-1]
		}
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		switch {
		case !headerSeen:
			headerSeen = true
		case len(cells) > 0 && strings.Trim(cells[0], "-: ") == "":
			// Separator row such as |---|---|.
		default:
			rows = append(rows, cells)
		}
	}
	if len(rows) == 0 {
		t.Fatalf("research/SKILL.md: the table after %q has no data row", heading)
	}
	return rows
}

// researchSkillFirstCells returns the first cell of each row.
func researchSkillFirstCells(rows [][]string) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		if len(r) > 0 {
			out = append(out, r[0])
		}
	}
	return out
}

// researchSkillAssertOrder fails when got and want differ in length or order.
func researchSkillAssertOrder(t *testing.T, label string, got, want []string) {
	t.Helper()
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("%s: got %q, want %q", label, got, want)
	}
}

// researchSkillFindRow returns the first row whose first cell equals first.
func researchSkillFindRow(t *testing.T, label string, rows [][]string, first string) []string {
	t.Helper()
	for _, r := range rows {
		if len(r) > 0 && r[0] == first {
			return r
		}
	}
	t.Fatalf("%s: no row with first cell %q (rows: %q)", label, first, researchSkillFirstCells(rows))
	return nil
}

// researchSkillAssertContains fails for each want that content does not hold.
func researchSkillAssertContains(t *testing.T, label, content string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(content, w) {
			t.Errorf("%s: missing %q", label, w)
		}
	}
}

// researchSkillFlags are the six flags of the flag table.
var researchSkillFlags = []string{"--topic", "--depth", "--format", "--caller", "--context", "--question"}

func TestResearchSkillFrontmatter(t *testing.T) {
	skill := researchSkillRead(t)

	for key, want := range map[string]string{"name": "research", "user-invocable": "true", "model": "opus"} {
		if got := flagParityFrontmatterField(skill, key); got != want {
			t.Errorf("frontmatter %s = %q, want %q", key, got, want)
		}
	}

	hint := flagParityHintFlags(skill)
	table := flagParityTableFlags(flagParityBody(skill))
	want := map[string]bool{}
	for _, f := range researchSkillFlags {
		want[f] = true
		if !hint[f] {
			t.Errorf("argument-hint does not name %s", f)
		}
	}
	flagParityAssertSameSet(t, "research/SKILL.md argument-hint", hint, want)
	flagParityAssertSameSet(t, "research/SKILL.md flag table", researchSkillTableFlagSet(t, skill), want)
	for _, f := range researchSkillFlags {
		if !table[f] {
			t.Errorf("no table cell of the body declares %s", f)
		}
	}
}

// researchSkillTableFlagSet returns the flags of the first cells of the
// "## Flags" table.
func researchSkillTableFlagSet(t *testing.T, skill string) map[string]bool {
	t.Helper()
	set := map[string]bool{}
	for _, c := range researchSkillFirstCells(researchSkillTable(t, skill, "## Flags")) {
		if m := flagParityFlagCellRe.FindStringSubmatch(c); m != nil {
			set[m[1]] = true
		}
	}
	return set
}

func TestResearchSkillStepOrder(t *testing.T) {
	rows := researchSkillTable(t, researchSkillRead(t), "## Steps")
	researchSkillAssertOrder(t, "Steps table", researchSkillFirstCells(rows),
		[]string{"0", "1", "2", "3", "4", "5", "6", "7", "8"})

	skill := researchSkillRead(t)
	for i := 0; i <= 8; i++ {
		heading := "## Step " + string(rune('0'+i)) + ":"
		if !strings.Contains(skill, "\n"+heading) {
			t.Errorf("research/SKILL.md has no %q section", heading)
		}
	}
}

func TestResearchSkillResumeOrder(t *testing.T) {
	skill := researchSkillRead(t)
	rows := researchSkillTable(t, skill, "### Resume rules")
	researchSkillAssertOrder(t, "Resume table", researchSkillFirstCells(rows),
		[]string{"R0", "R1", "R2", "R3", "R4", "R5", "R6", "—"})

	next := map[string]string{
		"R0": "2. On a complete or partial file, step 2 reopens the file first",
		"R1": "2",
		"R2": "5",
		"R3": "7",
		"R4": "6. The round is `checkRuns` + 1",
		"R5": "3 (the caller check of step 3 applies)",
		"R6": "4, for those rows only",
		"—":  "8, the file as it is",
	}
	for _, r := range rows {
		if len(r) != 4 {
			t.Errorf("Resume row %q has %d cells, want 4", r, len(r))
			continue
		}
		if r[3] != next[r[0]] {
			t.Errorf("Resume row %s next = %q, want %q", r[0], r[3], next[r[0]])
		}
	}

	// The R1 and R3 rows of the multi-call write table: a stop between two
	// calls resumes at the step that sends both calls again.
	writes := researchSkillTable(t, skill, "### Writes with more than one call")
	researchSkillAssertOrder(t, "Writes table", researchSkillFirstCells(writes),
		[]string{"2, new file", "2, R0 (new question on a continued file, reopen included)", "6", "7", "5"})
	researchSkillAssertContains(t, "Writes row 2, new file", strings.Join(researchSkillFindRow(t, "Writes", writes, "2, new file"), "|"),
		"R1 sends step 2 again")
	researchSkillAssertContains(t, "Writes row 7", strings.Join(researchSkillFindRow(t, "Writes", writes, "7"), "|"),
		"R3 sends step 7 again", "`researchStatus: \"polishing\"` in one call")
	researchSkillAssertContains(t, "Writes row R0", strings.Join(writes[1], "|"),
		"1. write Sub-questions", "2. write Question with the `**Added question:**` line", "R6 runs the open rows")
}

// researchSkillExits are the exit rows in order, each with its file status,
// its return lines and its card cell.
var researchSkillExits = []struct{ exit, status, lines, card string }{
	{"complete", "complete", "the 5 lines", "end card"},
	{"partial", "partial", "the 5 lines", "end card"},
	{"cancel at step 1 (cancel option of the continue, fresh or cancel question)", "unchanged", "the 5 lines with the stored status", "end card"},
	{"cancel at step 3", "paused. After a reopen, the file keeps the Added question line", "the 5 lines and `Resume:`", "end card"},
	{"tool error after the start card, not at step 7", "paused (best effort). A complete or partial file stays as it is", "the 5 lines, `Research error:` and `Resume:`", "end card"},
	{"tool error at step 7", "stays `polishing`, so R3 resumes at step 7", "the 5 lines with `Status: paused`, `Research error:` and `Resume:`", "end card"},
	{"a worker fails or returns no note", "no change. Its rows stay open, and the check routes run them again once", "one more line `Workers failed: <ids>` before `Summary:`", "none extra"},
	{"interrupt or compaction", "stays as written", "none", "none. The next run resumes"},
	{"refused flag, pair or caller, cancel at step 0, context error", "no file", "one line `Research error: <first line of the error>`", "no card. Print `Research card: not shown, the run did not start.`"},
}

func TestResearchSkillExitRows(t *testing.T) {
	rows := researchSkillTable(t, researchSkillRead(t), "### Exits")
	if len(rows) != len(researchSkillExits) {
		t.Fatalf("Exits table has %d rows, want %d: %q", len(rows), len(researchSkillExits), researchSkillFirstCells(rows))
	}
	for i, want := range researchSkillExits {
		r := rows[i]
		if len(r) != 4 {
			t.Errorf("Exits row %d has %d cells, want 4 (Exit, File status, Return lines, Card): %q", i+1, len(r), r)
			continue
		}
		if r[0] != want.exit {
			t.Errorf("Exits row %d exit = %q, want %q", i+1, r[0], want.exit)
		}
		if r[1] != want.status {
			t.Errorf("Exits row %q status = %q, want %q", want.exit, r[1], want.status)
		}
		if r[2] != want.lines {
			t.Errorf("Exits row %q return lines = %q, want %q", want.exit, r[2], want.lines)
		}
		if r[3] != want.card {
			t.Errorf("Exits row %q card = %q, want %q", want.exit, r[3], want.card)
		}
	}
}

func TestResearchSkillReturnLines(t *testing.T) {
	skill := researchSkillRead(t)
	block := researchSkillCodeBlockAfter(t, skill, "### Return lines")
	want := []string{
		"Research file: <path>",
		"Topic: <topic>",
		"Status: complete | partial | paused",
		"Gaps: <n>",
		"Workers failed: <ids>",
		"Workers not stopped: <ids>",
		"Summary: <3-5 sentences>",
		"Research error: <first line of the error>",
		`Resume: /sdlc:research --topic "<topic>"`,
	}
	researchSkillAssertOrder(t, "Return lines block", block, want)
	researchSkillAssertContains(t, "Return lines rules", skill,
		"`Workers failed: <ids>` and `Workers not stopped: <ids>` come before `Summary:`, only when not empty.",
		"`Resume: /sdlc:research --topic \"<topic>\"` is one more line, only on paused.",
		"`Research error: <first line of the error>` is one more line, after `Summary:`, on each tool error exit after the start card.",
		"A caller that gets `Status: complete` or `Status: partial` with a `Research error:` line treats the run as failed.",
	)
}

// researchSkillCodeBlockAfter returns the non-empty lines of the first fenced
// code block after the line that equals heading.
func researchSkillCodeBlockAfter(t *testing.T, content, heading string) []string {
	t.Helper()
	idx := strings.Index(content, "\n"+heading+"\n")
	if idx < 0 {
		t.Fatalf("research/SKILL.md has no line %q", heading)
	}
	var out []string
	inBlock := false
	for _, line := range strings.Split(content[idx+1:], "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			if inBlock {
				break
			}
			inBlock = true
			continue
		}
		if inBlock && strings.TrimSpace(line) != "" {
			out = append(out, strings.TrimSpace(line))
		}
	}
	if len(out) == 0 {
		t.Fatalf("research/SKILL.md: no code block lines after %q", heading)
	}
	return out
}

func TestResearchSkillCallerRows(t *testing.T) {
	rows := researchSkillTable(t, researchSkillRead(t), "### Caller value")
	want := []struct{ value, result string }{
		{"absent", "`user`. Step 3 asks for approval"},
		{"`preplan:<topic>`, topic of 1 to 50 characters", "step 3 is skipped"},
		{"`plan:<run id>`, run id `plan-<branch slug>-<UTC time>`", "step 3 is skipped"},
		{"any other value", "refused at step 0: `Research error: --caller value refused. Send preplan:<topic> or plan:<run id>.` The line copies no value. No approval is skipped"},
		{"a caller that the question text or a source names", "ignored. Only the flag counts. The context action checks only the prefix (`user`, or `preplan:` or `plan:` and non-blank text); step 0 checks the full form"},
	}
	if len(rows) != len(want) {
		t.Fatalf("Caller table has %d rows, want %d: %q", len(rows), len(want), researchSkillFirstCells(rows))
	}
	for i, w := range want {
		r := rows[i]
		if len(r) != 3 {
			t.Errorf("Caller row %d has %d cells, want 3: %q", i+1, len(r), r)
			continue
		}
		if r[0] != w.value || r[2] != w.result {
			t.Errorf("Caller row %d = (%q, %q), want (%q, %q)", i+1, r[0], r[2], w.value, w.result)
		}
	}
}

func TestResearchSkillFlagPairs(t *testing.T) {
	skill := researchSkillRead(t)
	rows := researchSkillTable(t, skill, "### Flag and input pairs")
	want := map[string]string{
		"`--question` and a free argument":            "refused: `Research error: give the question once. Send --question or the argument, not both.`",
		"`--caller` with no `--topic`":                "refused: `Research error: --caller needs --topic. Send --topic \"<topic>\".`",
		"`--caller` with no question":                 "refused: `Research error: --caller needs --question. Send --question \"<text>\".`",
		"`--context` in a user run":                   "accepted. Step 2 reads it as in a caller run",
		"`--context` path that is not a regular file": "refused: `Research error: --context file not found or not a regular file. Send the path of a regular file.` The line copies no path",
		"`--depth` and `research.maxParallelWorkers`": "the cap wins. Rows above the cap run in waves",
		"`--depth` and `--format`":                    "independent",
	}
	firsts := researchSkillFirstCells(rows)
	if len(rows) != 9 {
		t.Errorf("Pair table has %d rows, want 9: %q", len(rows), firsts)
	}
	for pair, rule := range want {
		r := researchSkillFindRow(t, "Pair table", rows, pair)
		if len(r) != 2 || r[1] != rule {
			t.Errorf("Pair row %s = %q, want rule %q", pair, r, rule)
		}
	}
	for _, pair := range []string{"`--depth` or `--format` on a continued file", "`--topic` of a file that another branch, worktree or session started"} {
		researchSkillFindRow(t, "Pair table", rows, pair)
	}

	refused := researchSkillTable(t, skill, "Refused flag values (step 0):")
	researchSkillAssertOrder(t, "Refused flag values", researchSkillFirstCells(refused), []string{"`--depth`", "`--format`"})
}

func TestResearchSkillContextRoutes(t *testing.T) {
	rows := researchSkillTable(t, researchSkillRead(t), "### `--context` by route")
	want := [][]string{
		{"new file, R0, R1", "yes", "step 2 reads the first 64 KiB"},
		{"R2, R3, R4, R5, R6, a complete or partial file with no new question", "no", "not read. The skill prints one line `Research: --context not used, the file continues at step <n>.` to the user only. A caller does not read the line"},
		{"any route, path is not a regular file", "—", "refused at step 0 (pair table), before the context action"},
	}
	if len(rows) != len(want) {
		t.Fatalf("--context route table has %d rows, want %d", len(rows), len(want))
	}
	for i := range want {
		if strings.Join(rows[i], "|") != strings.Join(want[i], "|") {
			t.Errorf("--context route row %d = %q, want %q", i+1, rows[i], want[i])
		}
	}
}

func TestResearchSkillCardSites(t *testing.T) {
	skill := researchSkillRead(t)
	for _, call := range []string{
		`dashboard_card({ research: "<topic>" })`,
		`dashboard_card({ research: "<topic>", snapshot: true })`,
		`dashboard_card({ research: "<topic>", final: true })`,
	} {
		if !strings.Contains(skill, call) {
			t.Errorf("research/SKILL.md has no card call %s", call)
		}
	}
	rows := researchSkillTable(t, skill, "### Research card")
	researchSkillAssertOrder(t, "Research card table", researchSkillFirstCells(rows), []string{
		"start, step 1, after the context action",
		"after each check of step 6",
		"each exit after the start card",
		"card error",
	})
	// Each exit row names its card (asserted value by value in
	// TestResearchSkillExitRows); here: none of them is blank.
	for _, r := range researchSkillTable(t, skill, "### Exits") {
		if len(r) < 4 || strings.TrimSpace(r[3]) == "" {
			t.Errorf("Exits row %q names no card", r)
		}
	}
}

// researchSkillErrorPlaceholders are the only angle-bracket placeholders a
// Research error: line may hold. <first line of the error> is the masked, cut
// tool text; <topic>, <text> and <run id> are literal parts of the
// instruction, never a value copied from the input.
var researchSkillErrorPlaceholders = map[string]bool{
	"<first line of the error>": true,
	"<topic>":                   true,
	"<text>":                    true,
	"<run id>":                  true,
}

var researchSkillPlaceholderRe = regexp.MustCompile(`<[^<>\n]+>`)

func TestResearchSkillCopySites(t *testing.T) {
	skill := researchSkillRead(t)
	// The copy-sites table lives in the contributor design notes; the
	// Research error: lines it governs are checked in the skill below.
	design := executeSkillsReadFile(t, filepath.Join(filepath.Dir(filepath.Dir(executeSkillsRepoRoot(t))), "docs", "internal", "research-design.md"))
	rows := researchSkillTable(t, design, "## Copy sites of the `Research error:` line")
	researchSkillAssertOrder(t, "Copy sites table", researchSkillFirstCells(rows),
		[]string{"first line of a tool error", "a refused flag, pair or caller"})

	lineRe := regexp.MustCompile("Research error: [^`\n]*")
	matches := lineRe.FindAllString(skill, -1)
	if len(matches) < 7 {
		t.Fatalf("found %d Research error: lines, want at least 7 (3 pairs, context, caller, depth, format)", len(matches))
	}
	for _, m := range matches {
		for _, ph := range researchSkillPlaceholderRe.FindAllString(m, -1) {
			if !researchSkillErrorPlaceholders[ph] {
				t.Errorf("Research error: line %q holds the value or path placeholder %s", m, ph)
			}
		}
		if strings.Contains(m, "<first line of the error>") && m != "Research error: <first line of the error>" {
			t.Errorf("Research error: line %q mixes the tool text with other text", m)
		}
	}
}

func TestResearchSkillWorkerBrief(t *testing.T) {
	skill := researchSkillRead(t)
	rows := researchSkillTable(t, skill, "### Worker brief")
	researchSkillAssertOrder(t, "Worker brief parts", researchSkillFirstCells(rows), []string{
		"objective", "sub-questions", "viewpoint", "source hints", "constraints", "source rule",
		"note rule", "tools rule", "untrusted-content rule", "date", "budget", "no questions",
	})
	verifier := researchSkillTable(t, skill, "### Verifier brief")
	researchSkillAssertOrder(t, "Verifier brief parts", researchSkillFirstCells(verifier), []string{
		"input", "fetch rule", "match rule", "results", "output", "untrusted-content rule",
	})
	researchSkillAssertContains(t, "Worker ids", skill, "Worker ids are `w1` to `w99` and `verifier`.", "Glob `<notesDir>/w*.jsonl`")
}

func TestResearchSkillDepthTiers(t *testing.T) {
	rows := researchSkillTable(t, researchSkillRead(t), "## Depth tiers")
	want := [][]string{
		{"quick", "1", "at most 8", "no", "no", "no"},
		{"standard", "1 for a simple fact, 2 to 4 for a comparison, 1 for each row for a broad question", "about 10, at most 15", "1", "yes", "yes"},
		{"deep", "1 for each row", "at most 15", "1", "yes", "yes"},
		{"no flag", "the skill picks standard, or quick for one simple fact", "as the tier", "as the tier", "as the tier", "as the tier"},
	}
	if len(rows) != len(want) {
		t.Fatalf("Depth tiers table has %d rows, want %d", len(rows), len(want))
	}
	for i := range want {
		if strings.Join(rows[i], "|") != strings.Join(want[i], "|") {
			t.Errorf("Depth tier row %d = %q, want %q", i+1, rows[i], want[i])
		}
	}
}

// researchSkillBuildRegistry lists the tools of an in-process MCP server that
// registers the research tool and the dashboard_card tool, with the action
// enum of each tool that has one.
func researchSkillBuildRegistry(t *testing.T) flagParityRegistry {
	t.Helper()
	srv := mcpserver.New("skillcheck-research-test", "0.0.0-test")
	tools.RegisterResearchTools(srv)
	tools.RegisterDashboardCardTools(srv)

	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	if _, err := srv.MCPServer().Connect(ctx, serverTransport, nil); err != nil {
		t.Fatalf("server Connect: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "skillcheck-research-test", Version: "0.0.0"}, nil)
	c, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client Connect: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	resp, err := c.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}

	reg := flagParityRegistry{tools: map[string]bool{}, actions: map[string]map[string]bool{}}
	for _, tl := range resp.Tools {
		reg.tools[tl.Name] = true
		raw, err := json.Marshal(tl.InputSchema)
		if err != nil {
			t.Fatalf("%s: marshal input schema: %v", tl.Name, err)
		}
		var schema struct {
			Properties struct {
				Action struct {
					Enum []string `json:"enum"`
				} `json:"action"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatalf("%s: unmarshal input schema: %v", tl.Name, err)
		}
		if len(schema.Properties.Action.Enum) > 0 {
			set := map[string]bool{}
			for _, v := range schema.Properties.Action.Enum {
				set[v] = true
			}
			reg.actions[tl.Name] = set
		}
	}
	if !reg.tools["research"] || !reg.tools["dashboard_card"] {
		t.Fatalf("registry lacks research or dashboard_card: %v", reg.tools)
	}
	return reg
}

func TestResearchSkillToolCalls(t *testing.T) {
	reg := researchSkillBuildRegistry(t)
	skill := researchSkillRead(t)

	called := map[string]bool{}
	for _, c := range flagParityToolCalls(skill) {
		called[c.name] = true
		if c.action != "" {
			called[c.name+":"+c.action] = true
		}
		switch enum := reg.actions[c.name]; {
		case !reg.tools[c.name]:
			t.Errorf("research/SKILL.md:%d: calls %q, which is not the research tool or dashboard_card", c.line, c.name)
		case c.action == "":
			if c.name == "research" {
				t.Errorf("research/SKILL.md:%d: research call sets no action", c.line)
			}
		case enum == nil:
			t.Errorf("research/SKILL.md:%d: %s call sets action %q, but %s has no action enum", c.line, c.name, c.action, c.name)
		case !enum[c.action]:
			t.Errorf("research/SKILL.md:%d: research call action %q is not in the registered enum", c.line, c.action)
		}
	}
	for _, want := range []string{"research:context", "research:write", "research:note", "research:merge", "research:check", "dashboard_card"} {
		if !called[want] {
			t.Errorf("research/SKILL.md makes no %s call, or the call regex no longer matches its call style", want)
		}
	}
}
