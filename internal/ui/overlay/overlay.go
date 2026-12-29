// Package overlay is the dialog-stack primitive: modal surfaces (gate
// prompts, forms, comment popovers) pushed over the main UI, drawn over
// a dimmed backdrop, top dialog receiving input first.
package overlay

import (
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/morphis/gummi/internal/ui/theme"
)

// Dialog is one modal surface. Dialogs are plain stateful structs (the
// Crush pattern): the shell routes input to the top dialog and paints
// the stack last.
type Dialog interface {
	// ID uniquely names the dialog within the stack.
	ID() string
	// HandleKey processes a key press. done=true asks the stack to pop
	// this dialog; cmd carries any side effects.
	HandleKey(key tea.KeyPressMsg) (done bool, cmd tea.Cmd)
	// View renders the dialog's framed content for the available area.
	View(s *theme.Styles, width, height int) string
}

// Stack manages the open dialogs, last element on top.
type Stack struct {
	dialogs  []Dialog
	lastRect uv.Rectangle
}

// Len returns the number of open dialogs.
func (st *Stack) Len() int { return len(st.dialogs) }

// HasDialogs reports whether anything is open.
func (st *Stack) HasDialogs() bool { return len(st.dialogs) > 0 }

// Push opens a dialog on top of the stack.
func (st *Stack) Push(d Dialog) {
	st.dialogs = append(st.dialogs, d)
	st.lastRect = uv.Rectangle{}
}

// Pop closes the top dialog and returns it (nil when empty).
func (st *Stack) Pop() Dialog {
	if len(st.dialogs) == 0 {
		return nil
	}
	d := st.dialogs[len(st.dialogs)-1]
	st.dialogs = st.dialogs[:len(st.dialogs)-1]
	st.lastRect = uv.Rectangle{}
	return d
}

// Top returns the active dialog (nil when empty).
func (st *Stack) Top() Dialog {
	if len(st.dialogs) == 0 {
		return nil
	}
	return st.dialogs[len(st.dialogs)-1]
}

// Contains reports whether a dialog with the given ID is open.
func (st *Stack) Contains(id string) bool {
	for _, d := range st.dialogs {
		if d.ID() == id {
			return true
		}
	}
	return false
}

// HandleKey routes a key press to the top dialog. It returns true when
// the key was consumed (a dialog was open).
func (st *Stack) HandleKey(key tea.KeyPressMsg) (consumed bool, cmd tea.Cmd) {
	if len(st.dialogs) == 0 {
		return false, nil
	}
	// remember where the handling dialog sits. A handler is allowed to
	// open another dialog (the command menu running "new feature" is
	// exactly that), and anything it pushes lands above this index — so
	// removing by index closes the dialog that finished rather than the
	// one it just opened. Identity comparison is not an option: Dialog is
	// an interface and some implementations are value types holding
	// slices, where == panics at runtime with "comparing uncomparable
	// type" (helpDialog did, on every esc).
	idx := len(st.dialogs) - 1
	done, cmd := st.dialogs[idx].HandleKey(key)
	if done {
		st.removeAt(idx)
	}
	return true, cmd
}

// At returns the dialog at index i, bottom first (nil when out of range).
func (st *Stack) At(i int) Dialog {
	if i < 0 || i >= len(st.dialogs) {
		return nil
	}
	return st.dialogs[i]
}

// RemoveAt closes the dialog at index i, leaving anything pushed above it
// in place. It is how a dialog answered other than by a key press (the
// web face's intents) is closed without closing what its answer opened.
func (st *Stack) RemoveAt(i int) { st.removeAt(i) }

// removeAt splices out the dialog at i, leaving anything pushed above it
// in place.
func (st *Stack) removeAt(i int) {
	if i < 0 || i >= len(st.dialogs) {
		return
	}
	st.dialogs = append(st.dialogs[:i], st.dialogs[i+1:]...)
	st.lastRect = uv.Rectangle{}
}

// Paster is an optional Dialog extension: dialogs hosting a text input
// implement it to receive bracketed-paste text.
type Paster interface {
	HandlePaste(msg tea.PasteMsg) tea.Cmd
}

// HandlePaste routes pasted text to the top dialog. It returns true
// whenever a dialog is open — a paste never leaks past a modal, even
// one with nothing to paste into.
func (st *Stack) HandlePaste(msg tea.PasteMsg) (consumed bool, cmd tea.Cmd) {
	top := st.Top()
	if top == nil {
		return false, nil
	}
	if p, ok := top.(Paster); ok {
		return true, p.HandlePaste(msg)
	}
	return true, nil
}

// MouseHandler is an optional Dialog extension: dialogs that respond to
// mouse clicks or wheel scrolling implement it. localX and localY are
// relative to the top dialog's rendered top-left corner.
type MouseHandler interface {
	HandleMouse(msg tea.MouseMsg, localX, localY int) (done bool, cmd tea.Cmd)
}

// HandleMouse routes a mouse event to the top dialog. It returns true
// whenever a dialog is open so clicks and scrolls never leak behind a modal.
// A left-click outside the top dialog's frame dismisses it.
func (st *Stack) HandleMouse(msg tea.MouseMsg) (consumed bool, cmd tea.Cmd) {
	if len(st.dialogs) == 0 {
		return false, nil
	}
	idx := len(st.dialogs) - 1
	m := msg.Mouse()
	if click, ok := msg.(tea.MouseClickMsg); ok && click.Button == tea.MouseLeft && !st.lastRect.Empty() {
		if m.X < st.lastRect.Min.X || m.X >= st.lastRect.Max.X || m.Y < st.lastRect.Min.Y || m.Y >= st.lastRect.Max.Y {
			st.removeAt(idx)
			return true, nil
		}
	}
	if mh, ok := st.dialogs[idx].(MouseHandler); ok {
		if st.lastRect.Empty() {
			return true, nil
		}
		lx := m.X - st.lastRect.Min.X
		ly := m.Y - st.lastRect.Min.Y
		done, cmd := mh.HandleMouse(msg, lx, ly)
		if done {
			st.removeAt(idx)
		}
		return true, cmd
	}
	return true, nil
}

// Draw dims the backdrop and paints every open dialog, bottom to top,
// centered in area.
func (st *Stack) Draw(scr uv.Screen, area uv.Rectangle, s *theme.Styles) {
	if len(st.dialogs) == 0 {
		st.lastRect = uv.Rectangle{}
		return
	}
	Dim(scr, area, s)
	for _, d := range st.dialogs {
		view := d.View(s, area.Dx(), area.Dy())
		w, h := lipgloss.Width(view), lipgloss.Height(view)
		x := area.Min.X + max((area.Dx()-w)/2, 0)
		y := area.Min.Y + max((area.Dy()-h)/2, 0)
		r := uv.Rect(x, y, min(w, area.Dx()), min(h, area.Dy()))
		uv.NewStyledString(view).Draw(scr, r)
		st.lastRect = r
	}
}

// Dim repaints every cell's foreground in area with the theme's faint
// tier, visually receding the backdrop behind a modal.
func Dim(scr uv.Screen, area uv.Rectangle, s *theme.Styles) {
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			c := scr.CellAt(x, y)
			if c == nil {
				continue
			}
			// Skip the zero-width placeholder that trails a double-width
			// grapheme. It is not a redundant nil-guard: writing to a
			// placeholder is destructive. ultraviolet's Line.Set, seeing a
			// width-0 cell under the cursor, walks BACK to the wide cell
			// that owns it and blanks the pair — so dimming cell x+1 erases
			// the glyph at x. The row then renders one column short and the
			// dialog frame sits a column left on that line alone. The
			// placeholder carries no content and no style of its own (it is
			// a bare Cell{}), so the wide cell's own recolour, one x
			// earlier, is the whole of its dimming.
			if c.Width == 0 {
				continue
			}
			cc := *c
			cc.Style.Fg = s.Theme.FgFaint
			cc.Style.Bg = s.Theme.BgBase
			cc.Style.Attrs = 0
			scr.SetCell(x, y, &cc)
		}
	}
}
