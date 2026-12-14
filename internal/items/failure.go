package items

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/rnagrodzki/sdlc-plugin/internal/telemetry"
)

// failureErrorMaxRunes is the length limit of the error text of a failure.
const failureErrorMaxRunes = 300

// failureMu makes the search for an open failure and the write one step, so two
// parallel calls with the same day, class and tool never write two files. It
// covers one process, as createMu does.
var failureMu sync.Mutex

// failureLineBreak turns the line ends of an error text into spaces.
var failureLineBreak = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ")

// RecordFailure writes one learning item for f. Before Create, it looks for an
// open item with the same key (day, class and tool). When one exists, it writes
// nothing, also when the error text differs, as telemetry.Record does today. New is
// then false and GroupID names that item, so the caller can report the result.
func RecordFailure(worktreeRoot string, f telemetry.Failure, now time.Time) (Created, error) {
	now = now.UTC()
	class := f.Class
	if class == "" {
		class = "unknown"
	}
	tool := MaskLine(f.Tool)
	site := MaskLine(f.Site)
	project := MaskLine(f.Project)

	// The mask runs before the cut, so a cut never splits a secret in a way that
	// the mask misses. The cut counts characters, so it never splits one.
	errText := MaskText(failureLineBreak.Replace(f.Error))
	if runes := []rune(errText); len(runes) > failureErrorMaxRunes {
		errText = string(runes[:failureErrorMaxRunes])
	}

	recovered := f.Recovered
	if recovered == "" {
		recovered = "no"
	}

	// The heading uses the em dash (U+2014) and names only the failing tool: any
	// skill records failures, not only the jira skill.
	heading := fmt.Sprintf("## %s — mcp-failure[%s]: %s", now.Format("2006-01-02"), class, tool)
	key := MaskLine(heading)

	failureMu.Lock()
	defer failureMu.Unlock()

	groups, _, err := List(worktreeRoot, KindLearning)
	if err != nil {
		return Created{}, err
	}
	if found := Find(groups, key); len(found) > 0 {
		root := found[0].Root
		return Created{Item: root, GroupID: root.ID}, nil
	}

	return Create(worktreeRoot, Item{
		Kind:    KindLearning,
		Key:     key,
		Created: now.Format(time.RFC3339),
		Body: strings.Join([]string{
			heading,
			"tool: " + tool,
			"site: " + site,
			"project: " + project,
			"error: " + errText,
			"recovered: " + recovered,
		}, "\n"),
	}, now)
}
