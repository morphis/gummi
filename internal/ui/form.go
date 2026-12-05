package ui

import (
	"github.com/morphis/gummi/internal/ui/theme"
)

// dialogDescSize sizes have their own clamps: a small terminal keeps
// today's fixed 46×4 box (the floor), a large one stops well short of
// spanning edge to edge (the ceiling).
const (
	descWidthMin  = 46
	descWidthMax  = 104
	descHeightMin = 4
	descHeightMax = 20
)

// dialogFrameChrome is DialogFrame's own border+padding.
const (
	dialogFrameChromeW = 6
	dialogFrameChromeH = 4
)

// dialogStatusBarMargin reserves the persistent status bar's row: the
// overlay draws dialogs into the full terminal area, status bar included
// (layout.Compute carves the status row out of that same height rather
// than excluding it), so without this the dialog frame can grow to
// exactly fill the draw area and paint over the status bar.
const dialogStatusBarMargin = 1

// dialogDescSize returns the description editor's width and height for a
// dialog drawn in a w×h area, clamped so it stays usable on a small
// terminal and doesn't span an ultra-wide/ultra-tall one edge to edge.
// staticRows is the caller's own fixed non-description row count (it
// varies per dialog and by whether optional fields like repo render), so
// each View computes and passes its own rather than sharing one constant.
func dialogDescSize(w, h, staticRows int) (width, height int) {
	width = clamp(w-dialogFrameChromeW, descWidthMin, descWidthMax)
	height = clamp(h-dialogFrameChromeH-staticRows-dialogStatusBarMargin, descHeightMin, descHeightMax)
	return width, height
}

func clamp(v, min, max int) int {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

// selectCycleDelta maps a keypress to a step for a left/right-style select
// field: -1/+1, or ok=false if the key doesn't drive one. Every creation
// dialog's cycle fields (repo, profile, severity) share this so a
// field never needs a memorized letter to operate — arrows, vi h/l, and
// space (a generic "next") all just work.
func selectCycleDelta(key string) (delta int, ok bool) {
	switch key {
	case "left", "h":
		return -1, true
	case "right", "l", "space":
		return 1, true
	}
	return 0, false
}

// fieldRow renders one stacked field line: a cursor marker and the label,
// styled by focus — the shared look for every tab-stop field (repo,
// profile, severity) across the creation dialogs.
//
// The focused field wears the same band a selected list row does, so
// "where am I" answers the same way on every surface. It bands the label
// only (w=0), not a full column: these rows sit inside a dialog frame
// whose width they don't own.
func fieldRow(s *theme.Styles, focused bool, label string) string {
	if focused {
		return s.Band(s.BandMarker(true)+s.Base.Render(label), 0, true)
	}
	return "  " + s.Faint.Render(label)
}
