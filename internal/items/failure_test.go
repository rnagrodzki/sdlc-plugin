package items

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/rnagrodzki/sdlc-plugin/internal/telemetry"
)

var failureNow = time.Date(2026, 12, 13, 10, 15, 0, 0, time.UTC)

func sampleFailure() telemetry.Failure {
	return telemetry.Failure{
		Class:   "invalid-input",
		Tool:    "createJiraIssue",
		Site:    "example.atlassian.net",
		Project: "ABC",
		Error:   "field summary is required",
	}
}

func TestRecordFailure_WritesOneLearningItem(t *testing.T) {
	root := t.TempDir()
	got, err := RecordFailure(root, sampleFailure(), failureNow)
	if err != nil {
		t.Fatal(err)
	}
	if !got.New || got.GroupID != got.Item.ID || got.Item.ID == "" {
		t.Fatalf("Created = %+v, want New and GroupID = Item.ID", got)
	}

	groups := mustList(t, root, KindLearning)
	if len(groups) != 1 || len(groups[0].Repeats) != 0 {
		t.Fatalf("groups = %v, want one root item", groupIDs(groups))
	}
	it := groups[0].Root
	wantKey := "## 2026-12-13 — mcp-failure[invalid-input]: createJiraIssue"
	if it.Kind != KindLearning || it.Key != wantKey || it.Created != "2026-12-13T10:15:00Z" {
		t.Errorf("header = kind %q key %q created %q", it.Kind, it.Key, it.Created)
	}
	wantBody := strings.Join([]string{
		wantKey,
		"tool: createJiraIssue",
		"site: example.atlassian.net",
		"project: ABC",
		"error: field summary is required",
		"recovered: no",
	}, "\n")
	if it.Body != wantBody {
		t.Errorf("body =\n%s\nwant\n%s", it.Body, wantBody)
	}
}

func TestRecordFailure_SameDayClassAndToolGivesOneFile(t *testing.T) {
	root := t.TempDir()
	first, err := RecordFailure(root, sampleFailure(), failureNow)
	if err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, root)

	other := sampleFailure()
	other.Error = "a different error text"
	second, err := RecordFailure(root, other, failureNow.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if second.New {
		t.Error("second call: New = true, want false")
	}
	if second.GroupID != first.Item.ID || second.Item.ID != first.Item.ID {
		t.Errorf("second call names %q / %q, want %q", second.GroupID, second.Item.ID, first.Item.ID)
	}
	wantFiles(t, root, before, 1)
	if got := mustList(t, root, KindLearning)[0].Root.Body; !strings.Contains(got, "error: field summary is required") ||
		strings.Contains(got, "a different error text") {
		t.Errorf("the first text must stay, body =\n%s", got)
	}
}

func TestRecordFailure_OtherDayClassOrToolGivesNewFile(t *testing.T) {
	root := t.TempDir()
	if _, err := RecordFailure(root, sampleFailure(), failureNow); err != nil {
		t.Fatal(err)
	}
	otherClass := sampleFailure()
	otherClass.Class = "auth"
	otherTool := sampleFailure()
	otherTool.Tool = "editJiraIssue"
	for name, c := range map[string]struct {
		f   telemetry.Failure
		now time.Time
	}{
		"day":   {sampleFailure(), failureNow.Add(24 * time.Hour)},
		"class": {otherClass, failureNow},
		"tool":  {otherTool, failureNow},
	} {
		got, err := RecordFailure(root, c.f, c.now)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !got.New {
			t.Errorf("%s: New = false, want true", name)
		}
	}
	if n := len(mustList(t, root, KindLearning)); n != 4 {
		t.Errorf("open items = %d, want 4", n)
	}
}

func TestRecordFailure_EmptyClassAndRecovered(t *testing.T) {
	root := t.TempDir()
	f := sampleFailure()
	f.Class = ""
	f.Recovered = "yes"
	if _, err := RecordFailure(root, f, failureNow); err != nil {
		t.Fatal(err)
	}
	it := mustList(t, root, KindLearning)[0].Root
	if it.Key != "## 2026-12-13 — mcp-failure[unknown]: createJiraIssue" {
		t.Errorf("key = %q", it.Key)
	}
	if !strings.HasSuffix(it.Body, "\nrecovered: yes") {
		t.Errorf("body = %q", it.Body)
	}
}

func TestRecordFailure_ErrorTextHoldsAtMost300CharactersAndNoPartOfOne(t *testing.T) {
	root := t.TempDir()
	f := sampleFailure()
	// 3-byte characters: a cut at a byte count would split one.
	f.Error = strings.Repeat("あ", 400)
	if _, err := RecordFailure(root, f, failureNow); err != nil {
		t.Fatal(err)
	}
	body := mustList(t, root, KindLearning)[0].Root.Body
	var errLine string
	for _, l := range strings.Split(body, "\n") {
		if v, ok := strings.CutPrefix(l, "error: "); ok {
			errLine = v
		}
	}
	if !utf8.ValidString(errLine) {
		t.Fatal("the error text is not valid UTF-8")
	}
	if n := utf8.RuneCountInString(errLine); n != 300 {
		t.Errorf("error text holds %d characters, want 300", n)
	}
}

func TestRecordFailure_ErrorTextIsOneLineAndMasked(t *testing.T) {
	root := t.TempDir()
	f := sampleFailure()
	f.Error = "first line\nsecond line\r\nBearer abcdefghijklmnopqrstuvwxyz0123456789"
	if _, err := RecordFailure(root, f, failureNow); err != nil {
		t.Fatal(err)
	}
	body := mustList(t, root, KindLearning)[0].Root.Body
	lines := strings.Split(body, "\n")
	if len(lines) != 6 {
		t.Fatalf("body has %d lines, want 6:\n%s", len(lines), body)
	}
	if strings.Contains(body, "abcdefghijklmnopqrstuvwxyz") {
		t.Errorf("the token is not masked:\n%s", body)
	}
	if lines[4] != "error: first line second line Bearer [REDACTED]" {
		t.Errorf("error line = %q", lines[4])
	}
}
