// Package theme is gummi's design system: semantic color tokens, the
// style builder that derives every component style from them exactly
// once, and the default web-aligned themes. Components never touch
// raw colors — they consume *Styles.
package theme

import (
	"image/color"
	"math"
)

// Theme is the complete set of semantic color slots. Everything the UI
// renders derives from these via New; adding a component style means
// extending the builder, never sprinkling colors in components.
type Theme struct {
	Name string

	// Brand.
	Primary   color.Color // wordmark ramp start, focused accents
	Secondary color.Color // wordmark ramp end
	Accent    color.Color // interactive highlights (selection, links)

	// Tri-dot brand accents for the top header bar.
	Brand1 color.Color
	Brand2 color.Color
	Brand3 color.Color

	// Accent tints.
	AccentSoft color.Color // soft accent background (selection band, recommended badge)
	AccentLine color.Color // focused frame border

	// Foreground tiers, brightest → faintest.
	FgBase   color.Color
	FgSubtle color.Color
	FgMuted  color.Color
	FgFaint  color.Color

	// Background tiers, base → most raised/visible.
	BgBase    color.Color // terminal / rail background
	BgPanel   color.Color // main conversation canvas & header/status chrome
	BgSubtle  color.Color // subtle card surface
	BgSurface color.Color // sunk surface (user message, code blocks, muted pills)
	BgRaised  color.Color // elevated surface / unfocused band

	// OnAccent is the foreground for text sitting on the Accent fill.
	// Other fills vary in brightness and use OnFill instead.
	OnAccent color.Color

	// Separator is for low-contrast rules and pane borders.
	Separator color.Color
	Border    color.Color // stronger card/unfocused composer border

	// Statuses and their soft surfaces (used strictly for status).
	Error       color.Color
	ErrorSoft   color.Color
	Warning     color.Color // amber: Needs You & near-budget
	WarningSoft color.Color
	WarningLine color.Color
	Success     color.Color
	SuccessSoft color.Color
	Info        color.Color // blue: Running
	InfoSoft    color.Color
	Destructive color.Color // irreversible actions (delete session)
}

// OnFill returns readable ink for text on the given fill. FgBase/BgBase
// always form a dark/light pair (whichever theme polarity), so the one
// with more contrast against the fill is legible on it.
func (t Theme) OnFill(fill color.Color) color.Color {
	if contrast(fill, t.FgBase) >= contrast(fill, t.BgBase) {
		return t.FgBase
	}
	return t.BgBase
}

// contrast is the WCAG contrast ratio between two colors (1–21).
func contrast(a, b color.Color) float64 {
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// luminance is WCAG relative luminance.
func luminance(c color.Color) float64 {
	r, g, b, _ := c.RGBA()
	lin := func(v uint32) float64 {
		s := float64(v) / 0xFFFF
		if s <= 0.04045 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
}
