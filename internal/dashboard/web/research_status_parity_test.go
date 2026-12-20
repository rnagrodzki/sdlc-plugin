package web

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/rnagrodzki/sdlc-plugin/internal/tools"
)

// researchStatusMenuJSRe finds the RESEARCH_STATUS_MENU list in view.js.
var researchStatusMenuJSRe = regexp.MustCompile(`var RESEARCH_STATUS_MENU = \[([^\]]*)\];`)

// TestResearchStatusMenuParity checks that RESEARCH_STATUS_MENU in view.js
// equals tools.ResearchMenuStatuses in value and order, and that the check
// sees a status that is changed, removed or added in the view.js text. The
// Research tab shows a status menu only for these statuses, and the status
// route refuses any other.
func TestResearchStatusMenuParity(t *testing.T) {
	js := staticFile(t, "view.js")
	want := tools.ResearchMenuStatuses
	if got := jsListFromJS(t, js, researchStatusMenuJSRe, "RESEARCH_STATUS_MENU"); !reflect.DeepEqual(got, want) {
		t.Errorf("view.js RESEARCH_STATUS_MENU = %q, tools.ResearchMenuStatuses = %q", got, want)
	}

	line := researchStatusMenuJSRe.FindString(js)
	for name, drifted := range map[string]string{
		"status renamed": strings.Replace(js, line, strings.Replace(line, "'paused'", "'stopped'", 1), 1),
		"status removed": strings.Replace(js, line, strings.Replace(line, ", 'paused'", "", 1), 1),
		"status added":   strings.Replace(js, line, strings.Replace(line, "'paused'", "'paused', 'complete'", 1), 1),
		"order changed":  strings.Replace(js, line, strings.Replace(line, "'in progress', 'paused'", "'paused', 'in progress'", 1), 1),
	} {
		if drifted == js {
			t.Fatalf("%s: the drift edit changed nothing; update the test to the view.js line", name)
		}
		if got := jsListFromJS(t, drifted, researchStatusMenuJSRe, "RESEARCH_STATUS_MENU"); reflect.DeepEqual(got, want) {
			t.Errorf("%s: the parity check did not see the change", name)
		}
	}
}
