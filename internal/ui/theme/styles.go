package theme

import (
	"image/color"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Styles holds every derived component style. Built exactly once per
// theme by New (the quickStyle pattern): components receive *Styles and
// never construct colors themselves.
type Styles struct {
	Theme Theme

	// Text tiers.
	Base   lipgloss.Style
	Subtle lipgloss.Style
	Muted  lipgloss.Style
	Faint  lipgloss.Style

	// Headings.
	Title    lipgloss.Style
	Subtitle lipgloss.Style

	// Chrome.
	Separator       lipgloss.Style
	Border          lipgloss.Style
	PaneTitle       lipgloss.Style
	PaneTitleActive lipgloss.Style
	KeyHint         lipgloss.Style
	KeyLabel        lipgloss.Style
	Cursor          lipgloss.Style
	Accent          lipgloss.Style
	AccentBold      lipgloss.Style

	// Selection bands.
	Selection    lipgloss.Style
	SelectionDim lipgloss.Style
	SelMarker    lipgloss.Style
	SelMarkerDim lipgloss.Style
	BandText     lipgloss.Style
	BandTextDim  lipgloss.Style

	// Precomputed ANSI SGR background open codes for zero-alloc Fill/Band.
	band        color.Color
	bandDim     color.Color
	needsBg     color.Color
	needsSelBg  color.Color
	runBg       color.Color
	runSelBg    color.Color
	bandOpen    string
	bandDimOpen string
	needsOpen   string
	needsSelOp  string
	runOpen     string
	runSelOp    string
	baseOpen    string
	panelOpen   string
	sunkOpen    string

	// Buttons.
	Button            lipgloss.Style
	ButtonFocus       lipgloss.Style
	ButtonDanger      lipgloss.Style
	ButtonDangerFocus lipgloss.Style

	SessionID         lipgloss.Style
	SessionIDResearch lipgloss.Style
	SessionTitle      lipgloss.Style
	ProfileTag        lipgloss.Style

	// Top bar & status pills.
	Brand1    lipgloss.Style
	Brand2    lipgloss.Style
	Brand3    lipgloss.Style
	TopBrand  lipgloss.Style
	TopNeeds  lipgloss.Style
	TopRun    lipgloss.Style
	TopMuted  lipgloss.Style
	TagNeeds  lipgloss.Style
	TagRun    lipgloss.Style
	TagOpen   lipgloss.Style
	TagDone   lipgloss.Style
	TagRec    lipgloss.Style
	TagDanger lipgloss.Style

	// Thread & composer accents.
	UserLabel   lipgloss.Style
	AgentLabel  lipgloss.Style
	CodeInline  lipgloss.Style
	CodeKw      lipgloss.Style
	CodeStr     lipgloss.Style
	CodeFn      lipgloss.Style
	DiffHeader  lipgloss.Style
	DiffHunk    lipgloss.Style
	DiffAdd     lipgloss.Style
	DiffDel     lipgloss.Style
	DiffCtx     lipgloss.Style
	ModelDot    lipgloss.Style
	ComposerCTA lipgloss.Style

	// Status bar.
	StatusBase lipgloss.Style
	StatusMode lipgloss.Style
	PillMode   lipgloss.Style
	Pill       lipgloss.Style
	PillAlert  lipgloss.Style

	// Dialogs.
	DialogFrame lipgloss.Style
	DialogTitle lipgloss.Style

	// Statuses.
	Error       lipgloss.Style
	Warning     lipgloss.Style
	Success     lipgloss.Style
	Info        lipgloss.Style
	Destructive lipgloss.Style

	repo [RepoSlots]lipgloss.Style
}

// New derives all component styles from the theme's semantic slots.
func New(t Theme) *Styles {
	base := lipgloss.NewStyle().Foreground(t.FgBase)
	band := t.AccentSoft
	if band == nil {
		band = lipgloss.Blend1D(5, t.BgRaised, t.Accent)[1]
	}
	bandDim := t.BgRaised
	if bandDim == nil {
		bandDim = t.BgSurface
	}
	needsBg := t.WarningSoft
	needsSelBg := band
	if needsBg != nil && band != nil {
		needsSelBg = lipgloss.Blend1D(4, needsBg, band)[2]
	}
	runBg := t.InfoSoft
	runSelBg := band
	if runBg != nil && band != nil {
		runSelBg = lipgloss.Blend1D(4, runBg, band)[1]
	}
	bgPanel := t.BgPanel
	if bgPanel == nil {
		bgPanel = t.BgBase
	}
	bgSunk := t.BgSurface
	if bgSunk == nil {
		bgSunk = t.BgSubtle
	}
	borderCol := t.Border
	if borderCol == nil {
		borderCol = t.Separator
	}
	accentLine := t.AccentLine
	if accentLine == nil {
		accentLine = t.Accent
	}
	s := &Styles{
		Theme: t,

		Base:   base,
		Subtle: base.Foreground(t.FgSubtle),
		Muted:  base.Foreground(t.FgMuted),
		Faint:  base.Foreground(t.FgFaint),

		Title:    base.Foreground(t.FgBase).Bold(true),
		Subtitle: base.Foreground(t.FgSubtle).Bold(true),

		Separator:       base.Foreground(t.Separator),
		Border:          base.Foreground(borderCol),
		PaneTitle:       base.Foreground(t.FgFaint).Bold(true),
		PaneTitleActive: base.Foreground(t.Accent).Bold(true),
		KeyHint:         base.Foreground(t.FgSubtle).Bold(true),
		KeyLabel:        base.Foreground(t.FgMuted),
		Cursor:          base.Foreground(t.Accent),
		Accent:          base.Foreground(t.Accent),
		AccentBold:      base.Foreground(t.Accent).Bold(true),

		Selection:    base.Foreground(t.FgBase).Background(band),
		SelectionDim: base.Foreground(t.FgSubtle).Background(bandDim),
		SelMarker:    base.Foreground(t.Accent).Bold(true),
		SelMarkerDim: base.Foreground(t.FgMuted),
		BandText:     base.Foreground(t.FgBase),
		BandTextDim:  base.Foreground(t.FgSubtle),

		band:        band,
		bandDim:     bandDim,
		needsBg:     needsBg,
		needsSelBg:  needsSelBg,
		runBg:       runBg,
		runSelBg:    runSelBg,
		bandOpen:    bgOpen(band),
		bandDimOpen: bgOpen(bandDim),
		needsOpen:   bgOpen(needsBg),
		needsSelOp:  bgOpen(needsSelBg),
		runOpen:     bgOpen(runBg),
		runSelOp:    bgOpen(runSelBg),
		baseOpen:    bgOpen(t.BgBase),
		panelOpen:   bgOpen(bgPanel),
		sunkOpen:    bgOpen(bgSunk),

		Button:            base.Foreground(t.FgSubtle),
		ButtonFocus:       lipgloss.NewStyle().Foreground(t.OnAccent).Background(t.Accent).Bold(true),
		ButtonDanger:      base.Foreground(t.Destructive),
		ButtonDangerFocus: lipgloss.NewStyle().Foreground(t.OnFill(t.Destructive)).Background(t.Destructive).Bold(true),

		SessionID:         base.Foreground(t.FgSubtle).Bold(true),
		SessionIDResearch: base.Foreground(t.Info).Bold(true),
		SessionTitle:      base,
		ProfileTag:        base.Foreground(t.FgFaint),

		Brand1:    base.Foreground(t.Brand1),
		Brand2:    base.Foreground(t.Brand2),
		Brand3:    base.Foreground(t.Brand3),
		TopBrand:  base.Foreground(t.FgBase).Bold(true),
		TopNeeds:  lipgloss.NewStyle().Foreground(t.Warning).Background(t.WarningSoft).Bold(true).Padding(0, 1),
		TopRun:    lipgloss.NewStyle().Foreground(t.Info).Background(t.InfoSoft).Bold(true).Padding(0, 1),
		TopMuted:  lipgloss.NewStyle().Foreground(t.FgMuted).Background(bgSunk).Padding(0, 1),
		TagNeeds:  lipgloss.NewStyle().Foreground(t.Warning).Background(t.WarningSoft).Bold(true).Padding(0, 1),
		TagRun:    lipgloss.NewStyle().Foreground(t.Info).Background(t.InfoSoft).Bold(true).Padding(0, 1),
		TagOpen:   lipgloss.NewStyle().Foreground(t.FgSubtle).Background(bgSunk).Bold(true).Padding(0, 1),
		TagDone:   lipgloss.NewStyle().Foreground(t.Success).Background(t.SuccessSoft).Bold(true).Padding(0, 1),
		TagRec:    lipgloss.NewStyle().Foreground(t.Accent).Background(band).Bold(true).Padding(0, 1),
		TagDanger: lipgloss.NewStyle().Foreground(t.Error).Background(t.ErrorSoft).Bold(true).Padding(0, 1),

		UserLabel:   base.Foreground(t.Accent).Bold(true),
		AgentLabel:  base.Foreground(t.Accent).Bold(true),
		CodeInline:  lipgloss.NewStyle().Foreground(t.FgBase).Background(bgSunk),
		CodeKw:      base.Foreground(t.Accent),
		CodeStr:     base.Foreground(t.Success),
		CodeFn:      base.Foreground(t.Info),
		DiffHeader:  base.Foreground(t.FgMuted).Bold(true),
		DiffHunk:    base.Foreground(t.Info),
		DiffAdd:     lipgloss.NewStyle().Foreground(t.Success).Background(t.SuccessSoft),
		DiffDel:     lipgloss.NewStyle().Foreground(t.Error).Background(t.ErrorSoft),
		DiffCtx:     base.Foreground(t.FgMuted),
		ModelDot:    base.Foreground(lipgloss.Color("#D97757")),
		ComposerCTA: base.Foreground(t.Accent).Bold(true),

		StatusBase: base.Background(bgPanel),
		StatusMode: base.Foreground(t.Accent).Bold(true),
		PillMode:   lipgloss.NewStyle().Foreground(t.OnAccent).Background(t.Accent).Bold(true).Padding(0, 1),
		Pill:       lipgloss.NewStyle().Foreground(t.FgSubtle).Background(bgSunk).Padding(0, 1),
		PillAlert:  lipgloss.NewStyle().Foreground(t.OnFill(t.Warning)).Background(t.Warning).Bold(true).Padding(0, 1),

		DialogFrame: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(accentLine).
			Background(bgPanel).
			Padding(1, 2),
		DialogTitle: base.Foreground(t.FgBase).Bold(true),

		Error:       base.Foreground(t.Error),
		Warning:     base.Foreground(t.Warning),
		Success:     base.Foreground(t.Success),
		Info:        base.Foreground(t.Info),
		Destructive: base.Foreground(t.Destructive),
	}
	for i, c := range repoAccents {
		s.repo[i] = lipgloss.NewStyle().Foreground(t.OnFill(c)).Background(c).Padding(0, 1)
	}
	return s
}

func bgOpen(c color.Color) string {
	if c == nil {
		return ""
	}
	return ansi.Style{}.BackgroundColor(c).String()
}
