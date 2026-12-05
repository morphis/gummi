package ui

import (
	"slices"
)

// offered reports which of ids the action list carries.
func offered(acts []cardAction, ids ...string) []string {
	var out []string
	for _, a := range acts {
		if slices.Contains(ids, a.id) {
			out = append(out, a.id)
		}
	}
	return out
}
