package theme

import (
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/exp/charmtone"
)

// GummiLight is the light theme: clean near-white surfaces with deepened,
// high-contrast indigo accent and status hues — aligned 1:1 with gummi web's
// light tokens.
func GummiLight() Theme {
	return Theme{
		Name: "gummi-light",

		Primary:   lipgloss.Color("#D2317A"),
		Secondary: lipgloss.Color("#B88600"),
		Accent:    lipgloss.Color("#5B44D9"),

		Brand1: lipgloss.Color("#D2317A"),
		Brand2: lipgloss.Color("#B88600"),
		Brand3: lipgloss.Color("#1E7A3F"),

		AccentSoft: lipgloss.Color("#EAE5FC"),
		AccentLine: lipgloss.Color("#B8AAF2"),

		FgBase:   lipgloss.Color("#17161C"),
		FgSubtle: lipgloss.Color("#3E3C48"),
		FgMuted:  lipgloss.Color("#63606F"),
		FgFaint:  lipgloss.Color("#918E9E"),

		BgBase:    lipgloss.Color("#F5F5F8"),
		BgPanel:   lipgloss.Color("#FFFFFF"),
		BgSubtle:  lipgloss.Color("#F5F5F8"),
		BgSurface: lipgloss.Color("#EFEFF4"),
		BgRaised:  lipgloss.Color("#E8E8F0"),

		OnAccent:  lipgloss.Color("#FFFFFF"),
		Separator: lipgloss.Color("#DDDDE6"),
		Border:    lipgloss.Color("#C4C4D2"),

		Error:       lipgloss.Color("#B02C3F"),
		ErrorSoft:   lipgloss.Color("#FADDE4"),
		Warning:     lipgloss.Color("#9E5B00"),
		WarningSoft: lipgloss.Color("#FFF5E2"),
		WarningLine: lipgloss.Color("#E6C27A"),
		Success:     lipgloss.Color("#1E7A3F"),
		SuccessSoft: lipgloss.Color("#E4F4E9"),
		Info:        lipgloss.Color("#166AA3"),
		InfoSoft:    lipgloss.Color("#E6F2FB"),
		Destructive: lipgloss.Color("#B02C3F"),
	}
}

// GummiNeon is an alternate dark theme: the same quiet neutrals as
// GummiDark, punched up with cool, high-chroma accents for users who want
// more pop than the default.
func GummiNeon() Theme {
	return Theme{
		Name: "gummi-neon",

		Primary:   charmtone.Malibu,
		Secondary: charmtone.Turtle,
		Accent:    charmtone.Guppy,

		Brand1: charmtone.Malibu,
		Brand2: charmtone.Turtle,
		Brand3: charmtone.Julep,

		AccentSoft: lipgloss.Color("#32303E"),
		AccentLine: lipgloss.Color("#3F5599"),

		FgBase:   charmtone.Salt,
		FgSubtle: charmtone.Smoke,
		FgMuted:  charmtone.Squid,
		FgFaint:  charmtone.Oyster,

		BgBase:    charmtone.Pepper,
		BgPanel:   lipgloss.Color("#28282E"),
		BgSubtle:  lipgloss.Color("#28282E"),
		BgSurface: charmtone.Char,
		BgRaised:  charmtone.Iron,

		OnAccent:  charmtone.Pepper,
		Separator: charmtone.Char,
		Border:    charmtone.Iron,

		Error:       charmtone.Cherry,
		ErrorSoft:   lipgloss.Color("#2D151E"),
		Warning:     charmtone.Mustard,
		WarningSoft: lipgloss.Color("#2F2516"),
		WarningLine: lipgloss.Color("#6B551A"),
		Success:     charmtone.Julep,
		SuccessSoft: lipgloss.Color("#14291E"),
		Info:        charmtone.Sardine,
		InfoSoft:    lipgloss.Color("#203038"),
		Destructive: charmtone.Coral,
	}
}

// registry maps a theme's short name to its constructor. GummiDark stays
// the default; ByName falls back to it for an unknown name.
var registry = map[string]func() Theme{
	"dark":  GummiDark,
	"light": GummiLight,
	"neon":  GummiNeon,
}

// ByName returns the theme for a short name ("dark"/"light"/"neon"),
// reporting whether the name was recognized; an unknown name yields
// GummiDark so a typo degrades to the default rather than crashing.
func ByName(name string) (Theme, bool) {
	if f, ok := registry[name]; ok {
		return f(), true
	}
	return GummiDark(), false
}

// Names lists the selectable theme names, default first.
func Names() []string { return []string{"dark", "light", "neon"} }
