package ui

import (
	"strings"
)

// firstLines keeps a failure's log to the part that carries the header.
func firstLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, "\n")
}
