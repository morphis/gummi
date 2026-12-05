package theme

import (
	"github.com/charmbracelet/x/exp/charmtone"
)

// GummiDark is the default theme: charmtone's restrained dark base with
// gummy-bear stage accents — the fun lives in the accents, the base
// stays quiet.
func GummiDark() Theme {
	return Theme{
		Name: "gummi-dark",

		Primary:   charmtone.Dolly,   // berry
		Secondary: charmtone.Citron,  // lemon
		Accent:    charmtone.Charple, // grape

		FgBase:   charmtone.Salt,
		FgSubtle: charmtone.Smoke,
		FgMuted:  charmtone.Squid,
		FgFaint:  charmtone.Oyster,

		BgBase:    charmtone.Pepper,
		BgSubtle:  charmtone.BBQ,
		BgSurface: charmtone.Char,
		BgRaised:  charmtone.Iron,

		OnAccent:  charmtone.Butter,
		Separator: charmtone.Char,

		Error:       charmtone.Sriracha,
		Warning:     charmtone.Zest,
		Success:     charmtone.Julep,
		Info:        charmtone.Malibu,
		Destructive: charmtone.Coral,
	}
}
