package ui

import (
	"image/color"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
)

func TestThemeANSI256NoNavyBlueDowngrade(t *testing.T) {
	for _, name := range theme.Names() {
		th, _ := theme.ByName(name)
		slots := map[string]color.Color{
			"BgBase":     th.BgBase,
			"BgPanel":    th.BgPanel,
			"BgSurface":  th.BgSurface,
			"BgRaised":   th.BgRaised,
			"Separator":  th.Separator,
			"Border":     th.Border,
			"AccentSoft": th.AccentSoft,
			"InfoSoft":   th.InfoSoft,
		}
		for slot, c := range slots {
			c256 := colorprofile.ANSI256.Convert(c)
			if idx, ok := c256.(ansi.IndexedColor); ok && idx == 17 {
				t.Errorf("theme %s slot %s downgrades to ANSI-256 index 17 (#00005f navy blue)", name, slot)
			}
		}
	}
}

func TestAllViewsRenderInvariants(t *testing.T) {
	sizes := [][2]int{{140, 38}, {100, 30}, {80, 24}, {52, 18}}
	checkFrame := func(label string, m *Shell, w, h int) {
		t.Helper()
		v := m.View()
		if v.BackgroundColor != m.styles.Theme.BgPanel {
			t.Errorf("[%s %dx%d] View.BackgroundColor != Theme.BgPanel", label, w, h)
		}
		lines := strings.Split(v.Content, "\n")
		if len(lines) != h {
			t.Errorf("[%s %dx%d] line count=%d want %d", label, w, h, len(lines), h)
		}
		canvas := uv.NewScreenBuffer(w, h)
		uv.NewStyledString(v.Content).Draw(&canvas, canvas.Bounds())
		for y, l := range lines {
			gw := ansi.StringWidth(l)
			ww := ansi.WcWidth.StringWidth(l)
			if gw != w || ww != w {
				t.Errorf("[%s %dx%d] row %d width mismatch: grapheme=%d wc=%d want=%d stripped=%q",
					label, w, h, y, gw, ww, w, ansi.Strip(l))
			}
			if idx := strings.Index(l, ansi.ResetStyle); idx >= 0 && idx != len(l)-len(ansi.ResetStyle) {
				t.Errorf("[%s %dx%d] row %d drops background mid-line: %q", label, w, h, y, l)
			}
			for x := 0; x < w; x++ {
				c := canvas.CellAt(x, y)
				if c != nil && !c.IsZero() && c.Style.Bg == nil {
					t.Errorf("[%s %dx%d] row %d col %d has Bg==nil", label, w, h, y, x)
					break
				}
			}
		}
	}

	for _, sz := range sizes {
		w, h := sz[0], sz[1]

		m := populatedShell(w, h)
		m.OpenNewSession()
		checkFrame("draft-populated", m, w, h)

		m.threadInput.SetValue("Line one\nLine two with https://example.com/very/long/unbroken/path/that/must/not/overflow/1234567890\nLine three")
		checkFrame("draft-multiline", m, w, h)

		m.threadInput.SetValue("/")
		m.refreshCompletions(nil)
		checkFrame("draft-complete", m, w, h)

		m = populatedShell(w, h)
		m.draftActive = false
		m.sessionOpen = false
		checkFrame("sessions-list", m, w, h)

		m = populatedShell(w, h)
		m.openSession()
		checkFrame("thread-active", m, w, h)

		m.focusMode = true
		m.openPalette("")
		checkFrame("focus-palette", m, w, h)
		m.Overlay.Pop()

		m.openSpendOverlay()
		checkFrame("spend-overlay", m, w, h)
		m.Overlay.Pop()

		m.Overlay.Push(newEnvelopeDialog(m.rows[0].F, func(int) tea.Cmd { return nil }))
		checkFrame("envelope-dialog", m, w, h)
		m.Overlay.Pop()

		m.openModelPicker()
		checkFrame("model-picker", m, w, h)
		m.Overlay.Pop()

		m.Update(tea.KeyPressMsg{Code: '/', Mod: tea.ModAlt})
		checkFrame("help-dialog", m, w, h)
		m.Overlay.Pop()

		m.notice = noticeMsg{
			text:  "something went wrong across several lines with a detailed remedy that wraps past one status pill\nsecond line of the notice\nthird line of the notice",
			isErr: true,
		}
		checkFrame("notice-band", m, w, h)
		m.notice = noticeMsg{}

		m.Overlay.Push(&confirmDialog{
			id:       "confirm-audit",
			question: "Delete this very long session title that would overflow an eighty column terminal if unwrapped?",
			detail:   "This permanently removes the session record, transcript, and all associated attachments from the local store.",
			option:   "include nested child sessions in deletion",
		})
		checkFrame("confirm-dialog", m, w, h)
		m.Overlay.Pop()

		m.Overlay.Push(newSwarmOverlayDialog(m, webapi.Swarm{
			ID:   "sw-audit",
			Name: "Audit Swarm",
		}))
		checkFrame("swarm-overlay", m, w, h)
		m.Overlay.Pop()

		m.find.mode = findEdit
		m.find.session = m.selectedID()
		m.find.query = "session"
		checkFrame("thread-find", m, w, h)
		m.find = threadFind{}

		m.openEffortPicker()
		checkFrame("effort-picker", m, w, h)
		m.Overlay.Pop()
	}
}

func TestDialogFrameNoBackgroundLeak(t *testing.T) {
	s := theme.New(theme.GummiDark())
	body := s.DialogTitle.Render("keys · session") + "\n\n" +
		s.KeyHint.Render("enter    ") + "  " + s.Subtle.Render("send the line")
	framed := s.RenderDialog(body, 0)
	lines := strings.Split(framed, "\n")
	w := ansi.StringWidth(lines[0])
	buf := uv.NewScreenBuffer(w, len(lines))
	uv.NewStyledString(framed).Draw(&buf, buf.Bounds())
	rp, gp, bp, _ := s.Theme.BgPanel.RGBA()
	for y := 1; y < len(lines)-1; y++ {
		for x := 1; x < w-1; x++ {
			c := buf.CellAt(x, y)
			if c == nil || c.IsZero() {
				continue
			}
			if c.Style.Bg == nil {
				t.Fatalf("dialog interior (%d,%d) has nil Bg", x, y)
			}
			r, g, b, _ := c.Style.Bg.RGBA()
			if r != rp || g != gp || b != bp {
				t.Fatalf("dialog interior (%d,%d) Bg=(%d,%d,%d), want BgPanel (%d,%d,%d)", x, y, r>>8, g>>8, b>>8, rp>>8, gp>>8, bp>>8)
			}
		}
	}
}

func TestTranscriptInlineCodeWrapAndLongTokens(t *testing.T) {
	s := theme.New(theme.GummiDark())
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	snap := engine.Snapshot{
		Transcript: []engine.Message{
			{Author: engine.AuthorUser, Content: "Check https://example.com/extremely/long/url/that/exceeds/fifty/characters/easily/right/here", At: now},
			{Author: engine.AuthorTool, Tool: "Bash", Content: "Bash  git status", ToolStatus: engine.ToolOK, ToolOutput: "M a.go\n", At: now},
			{Author: engine.AuthorAssistant, Content: "## Summary\n\n- **Empty file** (0 bytes): defaults apply.\n\nThere's no install section to tidy, so I changed nothing. `README.md` contains only the heading `# Demo repo`, and `NOTES.md` says only \"Initial notes.\" Also check https://example.com/extremely/long/url/that/exceeds/eighty/characters/easily/right/here/now.", At: now.Add(4 * time.Second)},
		},
	}

	codeBg := ansi.Style{}.BackgroundColor(s.Theme.BgSurface).String()
	for _, tw := range []int{80, 60, 40} {
		for _, expanded := range []bool{false, true} {
			lines := transcriptLines(s, snap, tw, expanded)
			for i, l := range lines {
				if gw := ansi.StringWidth(l); gw > tw {
					t.Errorf("transcript w=%d expanded=%v line %d overflows: got %d > %d: %q", tw, expanded, i, gw, tw, ansi.Strip(l))
				}
			}
			joined := strings.Join(lines, "\n")
			stripped := ansi.Strip(joined)
			if strings.Contains(stripped, "**Empty file**") {
				t.Errorf("w=%d left raw bold markers:\n%s", tw, stripped)
			}
			if strings.Contains(stripped, "## Summary") {
				t.Errorf("w=%d left raw heading markers:\n%s", tw, stripped)
			}
			// Verify ", and" is NEVER styled with CodeInline background!
			codeSpan := s.CodeInline.Render(", and")
			if strings.Contains(joined, codeSpan) || strings.Contains(joined, codeBg+", and") {
				t.Errorf("w=%d inverted inline code onto prose ', and':\n%q", tw, joined)
			}
			// Verify "# Demo repo" and "NOTES.md" both got CodeInline styling.
			if !strings.Contains(joined, s.CodeInline.Render("# Demo repo")) {
				t.Errorf("w=%d lost CodeInline styling on '# Demo repo':\n%q", tw, joined)
			}
			if !strings.Contains(joined, s.CodeInline.Render("NOTES.md")) {
				t.Errorf("w=%d lost CodeInline styling on 'NOTES.md':\n%q", tw, joined)
			}
			// Verify expanded activity uses rounded box corners, and collapsed has no dangling right │.
			if expanded {
				if !strings.Contains(stripped, "╭─") || !strings.Contains(stripped, "╰─") {
					t.Errorf("w=%d expanded activity missing rounded frame:\n%s", tw, stripped)
				}
			} else {
				for _, l := range lines {
					sl := ansi.Strip(l)
					if strings.Contains(sl, "▸ 1 tool call") && strings.HasSuffix(strings.TrimRight(sl, " "), "│") {
						t.Errorf("w=%d collapsed activity has dangling right │: %q", tw, sl)
					}
				}
			}
		}
	}
}

// TestMainPanelNoBgBaseBlackBars ensures the main conversation canvas (composer,
// starters, completion popup, activity rows) never drops down to BgBase
// (#111015 near-black) inside BgPanel (#18171E), matching gummi web's panel
// and sunk surfaces.
func TestMainPanelNoBgBaseBlackBars(t *testing.T) {
	assertNoBgBase := func(label string, m *Shell) {
		t.Helper()
		v := m.View()
		w, h := m.width, m.height
		canvas := uv.NewScreenBuffer(w, h)
		uv.NewStyledString(v.Content).Draw(&canvas, canvas.Bounds())
		l := m.computeLayout()
		rb, gb, bb, _ := m.styles.Theme.BgBase.RGBA()
		for y := l.Main.Min.Y; y < l.Main.Max.Y; y++ {
			for x := l.Main.Min.X; x < l.Main.Max.X; x++ {
				c := canvas.CellAt(x, y)
				if c == nil || c.IsZero() || c.Style.Bg == nil {
					continue
				}
				r, g, b, _ := c.Style.Bg.RGBA()
				if r == rb && g == gb && b == bb {
					t.Errorf("[%s] main pane (%d,%d) uses BgBase (%d,%d,%d); want BgPanel/BgSurface/tint", label, x, y, r>>8, g>>8, b>>8)
					return
				}
			}
		}
	}

	m := populatedShell(120, 34)
	m.OpenNewSession()
	assertNoBgBase("draft-composer-and-starters", m)

	m.threadInput.SetValue("/")
	m.refreshCompletions(nil)
	assertNoBgBase("draft-completions", m)

	m = populatedShell(120, 34)
	m.openSession()
	assertNoBgBase("thread-composer", m)
}

// TestActiveSessionRunningIndicators verifies that a running session renders
// its InfoSoft working strip, animated spinner in the top bar/rail/header, and
// Stop cue in the composer footer.
func TestActiveSessionRunningIndicators(t *testing.T) {
	m := populatedShell(120, 34)
	m.openSession()
	m.inbox = newInbox(m.now)
	r := m.rows[m.sel]
	m.turnSending = map[domain.SessionID]string{r.F.ID: "implement feature"}
	m.frame = 2

	v := m.View().Content
	plain := ansi.Strip(v)
	// One animated cue per place: the top bar's count, the rail row's mark
	// and the thread's strip. The header and composer name the state still.
	if strings.Contains(plain, m.spinner()+" Running") {
		t.Errorf("running session view still animates a %q badge:\n%s", m.spinner()+" Running", plain)
	}
	if !strings.Contains(plain, "● Running") {
		t.Errorf("running session header missing its still %q tag:\n%s", "● Running", plain)
	}
	if n := strings.Count(plain, m.spinner()); n != 3 {
		t.Errorf("running session view has %d spinners, want 3 (top bar, rail, strip):\n%s", n, plain)
	}
	if n := strings.Count(plain, "Stop"); n != 1 || !strings.Contains(plain, "■ Stop") {
		t.Errorf("running session view should offer Stop once, in the composer; got %d:\n%s", n, plain)
	}
	if !strings.Contains(plain, m.spinner()+" 1 running") {
		t.Errorf("top bar missing animated running count pill")
	}
	// Verify InfoSoft tint is present on the rendered frame (Sending strip).
	infoOpen := ansi.Style{}.BackgroundColor(m.styles.Theme.InfoSoft).String()
	if !strings.Contains(v, infoOpen) {
		t.Errorf("running session frame missing InfoSoft highlight %q", infoOpen)
	}
}

// TestRailSelectedDistinctFromRunning verifies that when multiple sessions are
// running in the rail, only the selected session carries the left accent bar
// ("▎") and selection band, while unselected running sessions stay on BgBase
// instead of painting a competing blue rectangle.
func TestRailSelectedDistinctFromRunning(t *testing.T) {
	m := populatedShell(120, 34)
	m.openSession()
	m.inbox = newInbox(m.now)
	if len(m.rows) < 2 {
		t.Fatalf("need at least 2 rows, got %d", len(m.rows))
	}
	m.turnSending = map[domain.SessionID]string{
		m.rows[0].F.ID: "first running",
		m.rows[1].F.ID: "second running",
	}
	m.sel = 0

	selLines := m.railLines(0, true, 30)
	unselLines := m.railLines(1, false, 30)

	bandOpen := ansi.Style{}.BackgroundColor(m.styles.Theme.AccentSoft).String()
	baseOpen := ansi.Style{}.BackgroundColor(m.styles.Theme.BgBase).String()
	infoOpen := ansi.Style{}.BackgroundColor(m.styles.Theme.InfoSoft).String()

	if !strings.Contains(ansi.Strip(selLines[0]), "▎") {
		t.Errorf("selected running rail row missing left selection bar: %q", ansi.Strip(selLines[0]))
	}
	if !strings.Contains(selLines[0], bandOpen) {
		t.Errorf("selected running rail row missing AccentSoft selection band")
	}
	if strings.Contains(ansi.Strip(unselLines[0]), "▎") {
		t.Errorf("unselected running rail row must not show selection bar: %q", ansi.Strip(unselLines[0]))
	}
	if strings.Contains(unselLines[0], infoOpen) || strings.Contains(unselLines[0], bandOpen) {
		t.Errorf("unselected running rail row should not paint a blue/selection background band")
	}
	if !strings.Contains(unselLines[0], baseOpen) {
		t.Errorf("unselected running rail row missing BgBase fill")
	}
}
