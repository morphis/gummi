package theme

import (
	"charm.land/lipgloss/v2"
)

// GummiDark is the default theme: calm neutral dark surfaces with one
// indigo accent and status hues reserved strictly for status — aligned
// 1:1 with gummi web's dark tokens.
func GummiDark() Theme {
	return Theme{
		Name: "gummi-dark",

		Primary:   lipgloss.Color("#FF7AC6"),
		Secondary: lipgloss.Color("#F2D24B"),
		Accent:    lipgloss.Color("#9886FF"),

		Brand1: lipgloss.Color("#FF7AC6"),
		Brand2: lipgloss.Color("#F2D24B"),
		Brand3: lipgloss.Color("#79E06A"),

		AccentSoft: lipgloss.Color("#231F3D"),
		AccentLine: lipgloss.Color("#4F4491"),

		FgBase:   lipgloss.Color("#EDECF3"),
		FgSubtle: lipgloss.Color("#BDBAC9"),
		FgMuted:  lipgloss.Color("#8E8B9C"),
		FgFaint:  lipgloss.Color("#5E5B6B"),

		BgBase:    lipgloss.Color("#111015"),
		BgPanel:   lipgloss.Color("#18171E"),
		BgSubtle:  lipgloss.Color("#18171E"),
		BgSurface: lipgloss.Color("#1F1E26"),
		BgRaised:  lipgloss.Color("#23222B"),

		OnAccent:  lipgloss.Color("#14121C"),
		Separator: lipgloss.Color("#2E2D34"),
		Border:    lipgloss.Color("#3F3E47"),

		Error:       lipgloss.Color("#FF6B7F"),
		ErrorSoft:   lipgloss.Color("#2D151B"),
		Warning:     lipgloss.Color("#F2B03B"),
		WarningSoft: lipgloss.Color("#261D10"),
		WarningLine: lipgloss.Color("#6B4D18"),
		Success:     lipgloss.Color("#79E06A"),
		SuccessSoft: lipgloss.Color("#16281A"),
		Info:        lipgloss.Color("#4FB4FF"),
		InfoSoft:    lipgloss.Color("#142332"),
		Destructive: lipgloss.Color("#FF6B7F"),
	}
}
