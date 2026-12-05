package ui

// The read mark a session's log is looked at against.

import "github.com/morphis/gummi/internal/state"

// newestSeq is the high-water mark of an event slice, or 0 for an empty
// one — what gets recorded as read once a session has been looked at.
func newestSeq(events []state.SessionEvent) int64 {
	if len(events) == 0 {
		return 0
	}
	return events[len(events)-1].Seq
}
