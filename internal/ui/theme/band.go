package theme

import (
	"image/color"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// Band paints an already-rendered row as a selection band w columns wide:
// the whole row is highlighted, not just a marker glyph in front of it.
// Uses precomputed SGR open codes so per-frame rendering avoids allocations.
func (s *Styles) Band(line string, w int, focused bool) string {
	open := s.bandDimOpen
	if focused {
		open = s.bandOpen
	}
	return fillWithOpen(line, w, open)
}

// NeedsBand paints a Needs-You row with its subtle amber tint (blended
// slightly toward the focus band when selected).
func (s *Styles) NeedsBand(line string, w int, selected bool) string {
	open := s.needsOpen
	if selected {
		open = s.needsSelOp
	}
	return fillWithOpen(line, w, open)
}

// FillPanel paints a row edge-to-edge on the main panel surface.
func (s *Styles) FillPanel(line string, w int) string {
	return fillWithOpen(line, w, s.panelOpen)
}

// FillBase paints a row edge-to-edge on the base/rail surface.
func (s *Styles) FillBase(line string, w int) string {
	return fillWithOpen(line, w, s.baseOpen)
}

// FillSunk paints a row edge-to-edge on the sunk surface (user bubbles, code blocks).
func (s *Styles) FillSunk(line string, w int) string {
	return fillWithOpen(line, w, s.sunkOpen)
}

// Fill paints a row edge-to-edge on an arbitrary theme background color.
func (s *Styles) Fill(line string, w int, bg color.Color) string {
	return fillWithOpen(line, w, bgOpen(bg))
}

func fillWithOpen(line string, w int, open string) string {
	if open == "" {
		if w > 0 {
			line = ansi.Truncate(line, w, "…")
			if pad := w - ansi.StringWidth(line); pad > 0 {
				line += strings.Repeat(" ", pad)
			}
		}
		return line
	}
	if w > 0 {
		line = ansi.Truncate(line, w, "…")
		if pad := w - ansi.StringWidth(line); pad > 0 {
			line += strings.Repeat(" ", pad)
		}
	}
	line = strings.ReplaceAll(line, "\x1b[0m", ansi.ResetStyle)
	line = strings.ReplaceAll(line, ansi.ResetStyle, ansi.ResetStyle+open)
	return open + line + ansi.ResetStyle
}

// BandMarker is the ▸ marker to put in front of a banded row: bright and
// bold on a focused band, quietly legible on an unfocused one.
func (s *Styles) BandMarker(focused bool) string {
	if focused {
		return s.SelMarker.Render("▸ ")
	}
	return s.SelMarkerDim.Render("▸ ")
}
