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
// err is the read error of the wait log; the caller then leaves wait_ms out
// of the phase. warnings are the ReadWaits warnings (a skipped line, a log
// read in part): the result counts only the records that were read.
func PhaseWaitMs(mainRoot string, sessionIDs []string, start, end time.Time) (ms int64, warnings []string, err error) {
	records, warnings, err := ReadWaits(mainRoot)
	if err != nil {
		return 0, nil, err
	}
	if !end.After(start) || len(sessionIDs) == 0 {
		return 0, warnings, nil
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

	var spans []waitSpan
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
			to = sessionEndClose(from, end, starts)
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
			spans = append(spans, waitSpan{from, to})
		}
	}
	return mergedSpanTotal(spans).Milliseconds(), warnings, nil
}

// waitSpan is one wait period, cut to the window.
type waitSpan struct{ from, to time.Time }

// sessionEndClose returns the end of the wait that a session-end at from
// starts: the first session-start after from and before end, or end when
// there is none.
func sessionEndClose(from, end time.Time, starts []time.Time) time.Time {
	to := end
	for _, s := range starts {
		if s.After(from) && s.Before(to) {
			to = s
		}
	}
	return to
}

// mergedSpanTotal returns the clock time that spans cover: overlapping spans
// count one time only. It sorts spans in place.
func mergedSpanTotal(spans []waitSpan) time.Duration {
	sort.Slice(spans, func(i, j int) bool { return spans[i].from.Before(spans[j].from) })
	var total time.Duration
	var cur *waitSpan
	for i := range spans {
		s := spans[i]
		if cur == nil {
			cur = &waitSpan{s.from, s.to}
			continue
		}
		if s.from.After(cur.to) {
			total += cur.to.Sub(cur.from)
			cur = &waitSpan{s.from, s.to}
			continue
		}
		if s.to.After(cur.to) {
			cur.to = s.to
		}
	}
	if cur != nil {
		total += cur.to.Sub(cur.from)
	}
	return total
}

func parseWaitTime(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, s)
	return t, err == nil
}
