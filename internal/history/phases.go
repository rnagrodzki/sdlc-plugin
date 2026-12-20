package history

import (
	"sort"
	"time"
)

// PhaseWaitMs returns the wait time in the window [start, end] for the given
// sessions, in milliseconds. A period counts one time only: overlapping
// waits are merged, so the result never passes the clock time of the window.
//
// It counts:
//   - a question or permission wait of a listed session, from start to end;
//   - a session-end of a listed session, from the end of the session to the
//     next session-start in the same repository, or to the end of the window
//     when no later session-start exists.
//
// Every period is cut to the window. A wait of another session id counts 0.
// ok is false when the wait log cannot be read. The caller then leaves
// wait_ms out of the phase.
func PhaseWaitMs(mainRoot string, sessionIDs []string, start, end time.Time) (ms int64, ok bool) {
	records, _, err := ReadWaits(mainRoot)
	if err != nil {
		return 0, false
	}
	if !end.After(start) || len(sessionIDs) == 0 {
		return 0, true
	}
	wanted := make(map[string]bool, len(sessionIDs))
	for _, id := range sessionIDs {
		wanted[id] = true
	}

	// Starts of every session in the repository, to close a session-end.
	var starts []time.Time
	for _, r := range records {
		if r.Kind != WaitKindSessionStart {
			continue
		}
		if t, ok := parseWaitTime(r.Start); ok {
			starts = append(starts, t)
		}
	}

	type span struct{ from, to time.Time }
	var spans []span
	for _, r := range records {
		if !wanted[r.Session] {
			continue
		}
		from, okFrom := parseWaitTime(r.Start)
		if !okFrom {
			continue
		}
		var to time.Time
		switch r.Kind {
		case WaitKindQuestion, WaitKindPermission:
			t, okTo := parseWaitTime(r.End)
			if !okTo {
				continue
			}
			to = t
		case WaitKindSessionEnd:
			to = end
			for _, s := range starts {
				if s.After(from) && s.Before(to) {
					to = s
				}
			}
		default:
			continue
		}
		if from.Before(start) {
			from = start
		}
		if to.After(end) {
			to = end
		}
		if to.After(from) {
			spans = append(spans, span{from, to})
		}
	}

	sort.Slice(spans, func(i, j int) bool { return spans[i].from.Before(spans[j].from) })
	var total time.Duration
	var cur *span
	for i := range spans {
		s := spans[i]
		if cur == nil {
			cur = &span{s.from, s.to}
			continue
		}
		if s.from.After(cur.to) {
			total += cur.to.Sub(cur.from)
			cur = &span{s.from, s.to}
			continue
		}
		if s.to.After(cur.to) {
			cur.to = s.to
		}
	}
	if cur != nil {
		total += cur.to.Sub(cur.from)
	}
	return total.Milliseconds(), true
}

func parseWaitTime(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, s)
	return t, err == nil
}
