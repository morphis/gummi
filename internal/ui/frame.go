package ui

import "strings"

// pad left-aligns one of a table's labels into a fixed gutter, so the rows
// read as a table rather than as sentences; a label wider than the gutter
// takes the space it needs plus a separating blank.
func pad(label string) string {
	const gutter = 11
	return label + strings.Repeat(" ", max(gutter-len(label), 1))
}
