package ui

import (
	"strings"

	"github.com/morphis/gummi/internal/ui/theme"
)

// closeOutFrame paints a report in the shared dialog frame, with its title
// on the first line: the title says what is on screen, which is the one
// thing a reader wants before reading anything else.
func closeOutFrame(s *theme.Styles, title, body string) string {
	return s.DialogFrame.Render(s.Subtle.Bold(true).Render(title) + "\n\n" + body)
}

// pad left-aligns one of a table's labels into a fixed gutter, so the rows
// read as a table rather than as sentences; a label wider than the gutter
// takes the space it needs plus a separating blank.
func pad(label string) string {
	const gutter = 11
	return label + strings.Repeat(" ", max(gutter-len(label), 1))
}
