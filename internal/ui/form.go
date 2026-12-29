package ui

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
	availW := w - dialogFrameChromeW
	if availW < descWidthMin {
		width = max(availW, 1)
	} else {
		width = clamp(availW, descWidthMin, descWidthMax)
	}
	availH := h - dialogFrameChromeH - staticRows - dialogStatusBarMargin
	if availH < descHeightMin {
		height = max(availH, 1)
	} else {
		height = clamp(availH, descHeightMin, descHeightMax)
	}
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
