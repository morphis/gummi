package ui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/ui/theme"
)

const (
	contextMeterBarWidth = 5
	contextWarnPct       = 70
	contextDangerPct     = 90
)

// fitHeaderContextMeter formats the live context-window meter for the session
// header, degrading cleanly to fit within avail columns and returning "" when
// nothing is reported or space is too tight.
func fitHeaderContextMeter(s *theme.Styles, c agent.Context, avail int) string {
	if c.Tokens <= 0 || avail <= 0 {
		return ""
	}
	if c.Limit <= 0 {
		label := s.Subtle.Render("ctx " + compactContextTokens(c.Tokens))
		if ansi.StringWidth(label) <= avail {
			return label
		}
		return ""
	}

	pct := min(max(int(100*c.Tokens/c.Limit), 0), 999)
	style := s.Subtle
	switch {
	case pct >= contextDangerPct:
		style = s.Error
	case pct >= contextWarnPct:
		style = s.Warning
	}

	base := style.Render(fmt.Sprintf("ctx %d%%", pct))
	bar := renderContextBar(s, style, pct, contextMeterBarWidth)

	var candidates []string
	if pct >= contextDangerPct {
		hint := style.Render("/compact")
		candidates = []string{
			base + " " + bar + " " + hint,
			base + " " + hint,
			base,
		}
	} else {
		candidates = []string{
			base + " " + bar,
			base,
		}
	}
	for _, cand := range candidates {
		if ansi.StringWidth(cand) <= avail {
			return cand
		}
	}
	return ""
}

func renderContextBar(s *theme.Styles, fillStyle lipgloss.Style, pct, width int) string {
	if width <= 0 {
		return ""
	}
	clamped := clamp(pct, 0, 100)
	filled := (clamped * width) / 100
	if clamped > 0 && filled == 0 {
		filled = 1
	}
	return fillStyle.Render(strings.Repeat("█", filled)) + s.Faint.Render(strings.Repeat("░", width-filled))
}

// compactContextTokens renders token counts concisely for the header meter
// when the backend's context limit is unknown: 38000 → "38k", 1500 → "1.5k".
func compactContextTokens(n int64) string {
	switch {
	case n >= 1_000_000:
		s := fmt.Sprintf("%.1f", float64(n)/1e6)
		return strings.TrimSuffix(s, ".0") + "M"
	case n >= 10_000:
		return fmt.Sprintf("%dk", (n+500)/1000)
	case n >= 1_000:
		s := fmt.Sprintf("%.1f", float64(n)/1e3)
		return strings.TrimSuffix(s, ".0") + "k"
	default:
		return fmt.Sprintf("%d", n)
	}
}
