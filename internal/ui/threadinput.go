package ui

import (
	"context"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/attachment"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
)

// The thread's input (thread.go's bottom slot) is a persistent textarea
// on Shell, not one rebuilt per render — so an unsent draft survives
// leaving the tab and coming back (boardSurfacesLive hides, never
// destroys, exactly like the chat pane's m.chat). There is only ever one
// widget, but not one draft: threadDrafts (backlog.go) holds every session's
// line except the one currently loaded into the widget, keyed by
// feature, and openSession/stepSession/leaveSession swap the buffer in and out of
// it on every session change — so the persistence is per session, not global.
//
// It is FOCUSED the moment a session page opens, the way a coding agent's
// composer is: the thread is a conversation, and a conversation you have
// to unlock before you can answer it is a worse conversation. Typing
// goes straight in.
//
// It also never gives the keyboard back on esc. That was the original
// trade — esc blurred to the session's single-letter accelerators, esc again
// left the page — and it stopped paying: the accelerator layer it landed
// in has no surface of its own since the action list became an overlay,
// so the first esc appeared to open a mode rather than back out of
// anything, and the status bar swapping wholesale was the only sign it
// had happened. esc leaves the page now, in one press. What the layer
// uniquely offered was J/K; that is alt+j/alt+k here.
//
// The accelerators stay reachable from the line itself, which is where
// the two-way trade actually lives:
//
//   - as words. The closed verb vocabulary (verbs.go) covers what the
//     letters cover — "diff", "approve", "verify" — and the action
//     inventory lists them beside their keys.
//   - as the inventory. Up on an empty line opens it (the placeholder
//     says so), and it carries the keyless actions too — gate, duplicate
//     — which no accelerator ever reached.
//   - as globals. "/" opens the command menu; tab and the alt+digits are
//     answered above every surface.
//
// The blurred accelerator layer still exists (backlog.go's backlogKey),
// but only a session another process drives can be in it: that session
// withholds the composer, so there is nothing for esc to leave from.
//
// While a decision is open the composer and the decision are one control
// (DESIGN §6.3): the composer's emptiness drives the highlight — an empty
// line keeps the highlight where the arrows put it and enter answers it,
// while a typed prose line aims it at the option that consumes words,
// whose label then names what enter will do with them — and enter
// delivers the words to what the screen names. A command never aims: the
// first word being a verb makes the line a command, so the parser (and
// its confirm chip) keeps verb-words while the decision keeps prose; the
// chip's esc hands the line back as a message untouched. With no
// decision, enter is a no-op and up opens the action inventory. None can
// surprise anyone mid-sentence — the moment there is text, they belong to
// the text.
// The composer's placeholder is the one place the action inventory can
// be advertised, because it occupies exactly the state that opens it: an
// empty line. It is not decoration — with esc no longer blurring, up is
// how the session's actions are reached by key at all, and a route with no
// visible sign of itself is the thing this whole change is undoing.
//
// There used to be a second, quieter placeholder for while a decision was
// pinned above the line, because up belonged to the decision then and
// promising the inventory too would have been a lie one keystroke from
// being found out. F11 made that untrue: up still moves the highlight
// while the decision is open, but off the top of it the very same key
// escapes into the inventory — one route, reachable everywhere the
// composer is empty — so the two placeholders collapsed back into one.
const placeholderText = "Ask about this retired session…"

// researchPlaceholderText is the retired-session placeholder for a research
// session, advertising slash commands without opening a modal on cursor up.
const researchPlaceholderText = "Ask about this retired session, or / for commands…"

// composerPlaceholder returns the idle composer placeholder for a session,
// matching gummi web's composer placeholders.
func composerPlaceholder(k domain.Kind) string {
	switch k {
	case domain.KindResearch:
		return researchPlaceholderText
	case domain.KindFreeform:
		return freeformPlaceholderText
	}
	return placeholderText
}

// freeformPlaceholderText is the composer's idle placeholder on an open
// session, aligned 1:1 with gummi web.
const freeformPlaceholderText = "Message the agent…"

// threadInputMaxHeight caps how many rows the composer (newThreadInput's
// DynamicHeight) can grow to before it scrolls internally instead of
// taking more of the page (F18). composeThread's priority is foot >
// decision > head > body, so an uncapped composer would not just eat the
// conversation on a short terminal — it would eat it on an ordinary one
// too, and eventually the pinned decision, on nothing more than a long
// paste. The cap has to be a small number of rows in absolute terms, not
// a fraction of the window. Five is enough to read a multi-sentence
// kickoff note or bounce reason without scrolling — the prose these
// decisions actually carry (deliverDecisionWords) — while still leaving
// a normal-height thread most of its room for the conversation and the
// decision above the line; a message past threadInputCharLimit is refused,
// and anything under it is still typeable, just scrolls inside the five
// rows like the one-row box always scrolled.
const threadInputMaxHeight = 5

// threadInputCharLimit is the most characters the composer takes in one
// message. It is a sanity bound on a pasted document, not a context-window
// budget: the agent backends take the prompt on stdin (stream-json for
// Claude Code), so argv's per-argument size limit does not
// apply, and the model's own context window is the real ceiling.
const threadInputCharLimit = 64000

// newThreadInput builds the composer, styled from the theme rather than
// left on the widget's own defaults.
//
// Those defaults are raw ANSI palette indices — white on black for the
// focused line, grey 240 for the placeholder — which is the one thing
// §6.2 rules out outright ("no raw colors in components, ever"). Against
// a truecolor charmtone surface they do not read as a quiet input; they
// read as a foreign box someone pasted onto the page, because that is
// literally what a 16-colour fill is next to everything around it.
//
// So: no fill at all. The composer is a line you type on, and the page
// already separates it with a row of its own (thread.go's sep) and names
// what enter does in the bar. What marks it is the ┃ down its left edge,
// which takes the accent while the keyboard is here and goes faint when
// it is not — the same question every other surface answers by colour,
// answered the same way (§6.2: focus is answerable without moving).
//
// No rule above or below it either. In this thread ─── already means a
// boundary in time: the stage rule and the folded receipts both use it
// that way, and spending the same glyph on a fixed edge of the chrome
// would make a spatial divider read as a temporal one.
func newThreadInput(s *theme.Styles) textarea.Model {
	in := textarea.New()
	in.Placeholder = placeholderText
	in.CharLimit = threadInputCharLimit
	in.Prompt = ""
	in.ShowLineNumbers = false
	// grows with the wrapped line count instead of forcing every
	// multi-sentence note into a permanently scrolling one-row tail
	// (F18); threadInputMaxHeight's comment has the cap and the why.
	// recalculateHeight (the widget's own) reruns on every keystroke and
	// on SetWidth, so a resize rewraps and reflows the height too.
	in.DynamicHeight = true
	in.MinHeight = 1
	in.MaxHeight = threadInputMaxHeight
	in.SetHeight(1)

	plain := lipgloss.NewStyle()
	st := in.Styles()
	st.Focused.Base = plain
	st.Focused.CursorLine = plain // the fill this used to paint is the whole complaint
	st.Focused.EndOfBuffer = plain
	st.Focused.Text = s.Base
	st.Focused.Placeholder = s.Faint
	st.Focused.Prompt = s.KeyHint
	st.Blurred.Base = plain
	st.Blurred.CursorLine = plain
	st.Blurred.EndOfBuffer = plain
	st.Blurred.Text = s.Subtle
	st.Blurred.Placeholder = s.Faint
	st.Blurred.Prompt = s.Faint
	// the cursor is the accent: with no fill behind it, it is what says
	// the keyboard is here and where the next character lands.
	st.Cursor.Color = s.Theme.Accent
	in.SetStyles(st)
	return in
}

// focusThreadInput gives the thread's input the keyboard.
func (m *Shell) focusThreadInput() {
	if !m.draftActive {
		if _, ok := m.selected(); !ok {
			return
		}
	}
	m.threadInput.Focus()
}

// blurThreadInput hands the keyboard back to the session's accelerators
// without discarding the draft — "leaving hides, never discards" applies
// within the page too, not just across a tab switch. Arming ends with
// the blur: refocusing returns to the picker contract (threadinput.go's
// doc comment owns the full story).
//
// esc is no longer a caller — leaving the page keeps the composer focused
// (leaveSession). This now runs only for the no-selected-session guard below,
// which is not reachable in practice.
func (m *Shell) blurThreadInput() {
	m.threadInput.Blur()
	m.threadFreeForm = false
}

// handleThreadInputKey routes a key while the thread input has the
// keyboard (shell.go's handleKey, gated on m.cardOpen &&
// m.threadInput.Focused()).
//
// While the composer is armed as the open ask's free-form channel ('o' —
// the chat pane's channel, inherited with its retirement), the composer
// owns every key the way a plain input does: the decision's picker keys
// stand down so a line that starts with a digit types as prose, and
// enter delivers the line verbatim as the answer. Esc still blurs with
// the draft kept — refocusing disarms.
func (m *Shell) handleThreadInputKey(msg tea.KeyPressMsg) tea.Cmd {
	r, ok := m.selected()
	if !ok {
		// Not reachable in practice — focusThreadInput already refuses —
		// but never leave a focused input feeding no selected session.
		m.blurThreadInput()
		return nil
	}
	if m.histSearch.active {
		return m.handleHistorySearchKey(msg)
	}
	// alt+o, alt+j/alt+k and pgup/pgdown all predate the chip and have to
	// keep working over it (F6): they are a modifier chord and page keys,
	// never text, and a pending chip used to route here first — its
	// default case cancels whatever it does not recognise and forwards
	// the key to the textarea, which does nothing with a chord, so the
	// chip died for nothing and the key still did not fire. Hoisted above
	// the chip branch, they leave it standing: a pending chip is exactly
	// when you might want to scroll up and check what you are about to
	// confirm, or step to another session without losing your place in this
	// one's.
	//
	// alt+o, not ctrl+o: zellij binds ctrl+o to session mode, so the
	// toggle never arrived there. The composer owns every printable key,
	// so this needs a modifier — alt is the one no multiplexer claims,
	// and alt+enter already sets that precedent in the forms.
	if msg.String() == "alt+o" || msg.String() == "ctrl+e" || msg.String() == "f3" {
		m.threadOutputs = !m.threadOutputs
		return nil
	}
	if msg.String() == "alt+t" || msg.String() == "f10" {
		m.toggleTodos()
		return nil
	}
	// alt+j/alt+k (and Zellij-safe ctrl+up/down, f6/f7) step between sessions
	// without leaving the composer.
	switch msg.String() {
	case "alt+k", "ctrl+up", "f6":
		return m.stepSession(-1)
	case "alt+j", "ctrl+down", "f7":
		return m.stepSession(1)
	case "alt+m", "f4":
		return m.openModelPicker()
	case "alt+e":
		return m.openEffortPicker()
	case "alt+b", "f5":
		return m.workspaceVerb("u")
	case "alt+s", "f8":
		return m.parkVerb()
	case "alt+[", "ctrl+]", "f2":
		m.focusMode = !m.focusMode
		return nil
	case "alt+u":
		return m.unqueueFreeform(r)
	case "alt+z":
		return m.rewindFreeform(r)
	case "ctrl+r":
		m.startHistorySearch(r)
		return nil
	case "ctrl+g", "f9":
		return m.openComposerEditor(r.F.ID, false)
	case "alt+x":
		m.popThreadAttachment(r.F.ID)
		return nil
	case "shift+enter", "alt+enter":
		m.threadInput.InsertString("\n")
		return m.refreshCompletions(&r)
	case "pgup", "pgdown":
		// scrolling the conversation is never text, so it works mid-draft
		m.scrollThread(msg.String() == "pgup")
		return nil
	}
	if cmd, handled := m.handleCompletionKey(msg.String(), &r); handled {
		return cmd
	}
	switch msg.String() {
	case "esc":
		if m.threadFreeForm {
			// armed by 'o', and visibly so — the decision names the
			// free-form option and the bar names the key. esc backs out of
			// that, and the decision's own picker keys come back; the draft
			// stays, since disarming is not discarding.
			m.threadFreeForm = false
			return nil
		}
		// nothing pending: esc leaves the page. The composer keeps both
		// its focus and its draft — the session page hides, it is never
		// discarded (backlog.go's leaveSession), so coming back finds the
		// line exactly as it was.
		return m.leaveSession()
	case "enter":
		m.resetCompletions()
		m.resetHistory()
		text := strings.TrimSpace(m.threadInput.Value())
		if text != "" && r.F.IsFreeform() && m.visibleDecision(r) == nil {
			if m.remote != nil {
				cleaned, imgPaths := extractInlineImagePaths(text, m.ws.Root)
				if len(imgPaths) > 0 {
					existing := m.threadAttachments[r.F.ID]
					if len(existing)+len(imgPaths) > attachment.MaxPerRequest {
						m.notice = noticeMsg{text: fmt.Sprintf("at most %d images per message", attachment.MaxPerRequest), isErr: true, id: r.F.ID}
						return nil
					}
					existing = m.takeThreadAttachments(r.F.ID)
					m.threadScroll = 0
					return m.remoteSendWithInlineImages(r.F, strings.TrimSpace(cleaned), existing, imgPaths)
				}
			} else {
				cleaned, ok := m.extractInlineImageMentions(r.F.ID, text)
				if !ok {
					return nil
				}
				text = strings.TrimSpace(cleaned)
			}
		}
		if text == "" {
			if m.threadFreeForm {
				// armed, an empty line sends nothing — the pane's own
				// free-form contract, inherited
				return nil
			}
			if d := m.visibleDecision(r); d != nil {
				m.syncDecision(d)
				m.threadScroll = 0 // jump to the newest, where the answer lands
				return m.answerDecision(r, d)
			}
			// An open decision that did not fit is not the same thing as
			// no decision, and enter must not treat them alike. Acting on
			// a picker the reader cannot see is the bug BG-058 fixed, so
			// this still refuses to answer — but it says why, instead of
			// swallowing the keystroke and leaving the session parked on a
			// question the reader believes they just answered.
			if m.openDecision(r) != nil {
				m.notice = noticeMsg{text: "the decision needs more room than this window has — make the terminal taller to answer it", isErr: true}
				return nil
			}
			if r.F.IsFreeform() && len(m.threadAttachments[r.F.ID]) > 0 {
				m.threadScroll = 0
				return m.sendThreadMessage(r.F, "")
			}
			return nil
		}
		m.threadScroll = 0 // jump to the latest on send, as the pane did
		if r.F.IsFreeform() && strings.EqualFold(text, "/model") {
			m.threadInput.Reset()
			return m.openModelPicker()
		}
		if r.F.IsFreeform() && strings.EqualFold(text, "/effort") {
			m.threadInput.Reset()
			return m.openEffortPicker()
		}
		return m.submitThreadLine(r, text)
	case "backspace":
		if m.threadInput.Value() == "" && m.popThreadAttachment(r.F.ID) {
			return nil
		}
	}
	if m.threadFreeForm {
		// armed: the line is the answer, not a picker — everything else is text
		return m.updateThreadInput(msg)
	}
	switch msg.String() {
	case "up", "down":
		// Match gummi web's composer: ↑/↓ navigate an open decision when the
		// composer is empty (staying inside the decision); with no open
		// decision, recall this session's earlier user lines, and otherwise
		// act as ordinary textarea cursor movement — never opening a modal.
		if strings.TrimSpace(m.threadInput.Value()) == "" {
			if d := m.visibleDecision(r); d != nil {
				m.syncDecision(d)
				delta := 1
				if msg.String() == "up" {
					delta = -1
				}
				m.moveDecision(d, delta)
				return nil
			}
		}
		if m.visibleDecision(r) == nil && m.handleHistoryArrow(r, msg.String() == "up") {
			return nil
		}
	case "space":
		if strings.TrimSpace(m.threadInput.Value()) == "" {
			if d := m.visibleDecision(r); d != nil && d.ask != nil && d.ask.MultiPick && len(d.ask.Options) > 0 {
				m.syncDecision(d)
				// the synthetic "Chat about this" row (index
				// len(d.ask.Options), on every ask) has no tick box —
				// decisions.AnswerText never reads it — so toggling here would
				// record picked state the render doesn't show and the answer
				// ignores.
				if m.decisionCursor < len(d.ask.Options) {
					m.decisionPicked[m.decisionCursor] = !m.decisionPicked[m.decisionCursor]
				}
				return nil
			}
		} else if r.F.IsFreeform() {
			if cmd, ok := m.tryAttachTrailingMention(r.F.ID); ok {
				return cmd
			}
		}
	case "o":
		// the free-form channel: at any open question, 'o' arms the
		// composer as the answer — the picker keys stand down so the
		// words type unmolested, digit-leading included (the pane's own
		// 'o', inherited when the pane retired). Any question, because
		// every one of them takes the reader's own words.
		if strings.TrimSpace(m.threadInput.Value()) == "" {
			if d := m.visibleDecision(r); d != nil && d.ask != nil {
				m.syncDecision(d)
				// syncDecision alone won't move the cursor here: wordAim's
				// ask branch only aims once the composer holds prose, and
				// this handler is gated on an empty one — so land on the
				// synthetic row explicitly, the same index digit-select and
				// answerDecision's enter guard reach.
				m.decisionCursor = len(d.ask.Options)
				m.threadFreeForm = true
				return nil
			}
		}
	}
	// A digit SELECTS, never commits (F14): on a live ask it used to fire
	// the answer immediately — one stray keystroke with no confirm and no
	// undo, and option 2 on a gate is routinely "approve — creates the
	// worktree and starts the agent stages". Now it only moves the
	// highlight, the same as ↑↓, for both an ask and a workflow decision
	// alike — enter is what commits. This is also what stops a workflow
	// decision's digit from typing into the composer and letting wordAim
	// yank the highlight onto the word-consuming option instead of the
	// one the digit named (the four-option-gate bug: pressing 2 used to
	// select 1). Multi-pick keeps space as its own toggle, unchanged.
	if strings.TrimSpace(m.threadInput.Value()) == "" {
		if key := msg.String(); len(key) == 1 && key[0] >= '1' && key[0] <= '9' {
			if d := m.visibleDecision(r); d != nil {
				i := int(key[0] - '1')
				if i < d.optionCount() {
					m.syncDecision(d)
					m.decisionCursor = i
					m.decisionAimed = false
					return nil
				}
			}
		}
	}
	cmd := m.updateThreadInput(msg)
	if ccmd := m.refreshCompletions(&r); ccmd != nil {
		return tea.Batch(cmd, ccmd)
	}
	return cmd
}

// updateThreadInput runs msg through the composer textarea and tags the
// result as a subscription (subscription.go) when there is one. The only
// commands textarea.Update produces for a plain key are its own — a
// viewport scroll and, on every cursor move, bubbles' cursor.Blink
// restarting the on-screen caret's blink timer — and Blink is exactly the
// re-arming, indefinite-lived timer subscription() exists to flag: nothing
// in this package ever wants to observe cursor.BlinkMsg, but flow_test.go's
// pump doesn't know that unless told, so left unmarked it ran that 530ms
// timer to completion on every single keystroke a test typed into this
// composer — real work in the live TUI, since Bubble Tea's own runtime
// executes commands off the update loop, but a serial 530ms tax per
// character in a test harness that runs commands to find out what they
// say next.
func (m *Shell) updateThreadInput(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	m.threadInput, cmd = m.threadInput.Update(msg)
	if cmd != nil {
		cmd = subscription(cmd)
	}
	return cmd
}

func (m *Shell) openSessionActions(r sessionRow) {
	l := m.sessionActions()
	d := newSessionActionsDialog(r.F.Name(), l, func(cursor int, expanded bool) {
		m.actionCursor = cursor
		m.actionsExpanded = expanded
	}, func(a sessionAction) tea.Cmd {
		m.clearTransientNotice()
		return m.runSessionAction(a)
	})
	m.Overlay.Push(d)
}

// handleThreadPaste routes a bracketed paste into the thread input
// (shell.go's handlePaste).
func (m *Shell) handleThreadPaste(msg tea.PasteMsg) tea.Cmd {
	if m.histSearch.active {
		pasted := strings.ReplaceAll(strings.ReplaceAll(sanitize(msg.Content), "\r\n", " "), "\n", " ")
		pasted = strings.ReplaceAll(pasted, "\r", " ")
		if pasted != "" {
			m.histSearch.query += pasted
			m.histSearch.cursor = 0
		}
		return nil
	}
	if !m.draftActive {
		if r, ok := m.selected(); ok && r.F.IsFreeform() {
			if path, isImg := parseImagePastePath(msg.Content, m.ws.Root); isImg {
				return m.attachImageCmd(r.F.ID, path)
			}
			if path, isImg := resolveImageMention(strings.TrimSpace(msg.Content), m.ws.Root); isImg {
				return m.attachImageCmd(r.F.ID, path)
			}
		}
	}
	cmd := m.updateThreadInput(msg)
	var rowPtr *sessionRow
	if !m.draftActive {
		if r, ok := m.selected(); ok {
			rowPtr = &r
		}
	}
	if ccmd := m.refreshCompletions(rowPtr); ccmd != nil {
		return tea.Batch(cmd, ccmd)
	}
	return cmd
}

// submitThreadLine routes a non-empty line from the composer, deciding
// first whether a decision gets it. With one open, the line and the
// decision are one control (DESIGN §6.3): classified prose is aimed at
// the option that consumes words and enter delivers it there — the ask's
// free-form answer, or the run/bounce whose delivery takes prose. A
// command keeps the parser: a line whose first word is a verb routes
// exactly as the bare composer routes it, chip included, because the
// classification is deterministic and context-free and the mitigation
// belongs at the point of action. Prose nothing consumes, and the chip's
// esc contract, send as a message — always safe prose (§6.3).
func (m *Shell) submitThreadLine(r sessionRow, text string) tea.Cmd {
	return m.routeThreadLine(r, text, func() *threadDecision { return m.visibleDecision(r) })
}

// lineRoute is where a composer line goes. classifyThreadLine decides it
// without sending anything, so the one set of rules serves both enter
// (routeThreadLine) and the web composer's "what would this line do"
// (WebComposer), which asks while the line is still being typed.
type lineRoute int

const (
	// lineFreeformTurn: prose on a freeform session is a turn.
	lineFreeformTurn lineRoute = iota
	// lineAskAnswer: prose (or the armed channel) at an open ask is its
	// answer.
	lineAskAnswer
	// lineWords: prose at a stop goes with the answer that takes words —
	// the follow-up session, a legacy session's re-run or send-back.
	lineWords
	// lineInput: no decision claims the line — verbs, or a message.
	lineInput
)

// lineClass is a classified line: its route, the decision that claimed
// it, and for lineWords the answer that takes the words.
type lineClass struct {
	route    lineRoute
	d        *threadDecision
	consumer int
}

// classifyThreadLine decides where a line goes, reading the model and
// changing nothing. decide yields the decision the line meets; it is only
// asked once the session is one whose decisions can take a line at all, the
// order the routing has always asked in.
func (m *Shell) classifyThreadLine(r sessionRow, text string, decide func() *threadDecision) lineClass {
	prose := parseInput(text).Kind == verbNone
	// EVERY PROSE LINE ON A FREEFORM SESSION IS A TURN. It must not reach the
	// decision reader below, and the reason is not only that the answer is
	// always the same: the reader is a MODEL PASS. On a session whose answer
	// set is permanently on screen ("read the diff / land it / hand off" —
	// there is no gate, so it never goes away) every sentence typed would
	// be classified before being delivered, at a real turn's cost and
	// latency, only to be sent as a message anyway. The pty drive found
	// this as the status line "could not tell what kind of change that is
	// — sent as a message instead".
	//
	// A verb still keeps the parser: "/land" on a freeform session means what
	// it says, and the branches below own it.
	//
	// The one prose line that is not a turn is the answer to a question the
	// session's agent is asking. The agent is blocked inside its ask_user
	// call, so a second turn is refused; the words belong to the question,
	// as they do on a stage session. The only read added here is decide(). On the
	// TUI that is visibleDecision, which re-renders the thread to confirm the
	// question is drawn before it is answered, so every prose submit on a
	// freeform session pays that redraw. It stops at "is there an ask" — the
	// decision reader's model pass is never reached from this branch.
	if r.F.IsFreeform() && (prose || m.isProjectCommand(r, text)) {
		if prose {
			if d := decide(); d != nil && d.ask != nil {
				return lineClass{route: lineAskAnswer, d: d}
			}
		}
		return lineClass{route: lineFreeformTurn}
	}
	d := decide()
	if d == nil {
		return lineClass{route: lineInput}
	}
	// routeThreadLine syncs the decision before routing, and a decision
	// the composer has not been looking at drops the channel armed for
	// the last one and the conversation held against it (syncDecision).
	fresh := d.key != m.decisionKey
	c := lineClass{d: d}
	if m.threadFreeForm && !fresh && d.ask != nil {
		c.route = lineAskAnswer
		return c
	}
	if !prose {
		// a command keeps the parser, always.
		c.route = lineInput
		return c
	}
	if d.ask != nil {
		// EVERY PROSE LINE AT AN OPEN ASK IS THE ANSWER. A structured ask
		// used to "keep its terms" and route prose as a turn instead —
		// which is the one thing that cannot work here: the ask is
		// blocking the agent's turn from inside a client tool, so the
		// backend refuses the second turn, and the line was lost after
		// being echoed into the transcript as if it had been delivered.
		// Engine.Answer takes arbitrary text and hands it back as the
		// tool's result, so the model reads the sentence the person
		// actually wrote.
		c.route = lineAskAnswer
		return c
	}
	// Prose at a stop goes with the answer that takes words, when the
	// stop offers one; otherwise it is a message to the session's agent.
	if i := d.wordConsumer(); i >= 0 {
		c.route, c.consumer = lineWords, i
		return c
	}
	c.route = lineInput
	return c
}

// deliverWords carries a line to the answer that takes words: the
// follow-up session.
func (m *Shell) deliverWords(r sessionRow, id, note string) tea.Cmd {
	switch id {
	case "newbug":
		return m.bugFromLine(r, note)
	}
	return nil
}

// routeThreadLine carries a line where classifyThreadLine sends it.
func (m *Shell) routeThreadLine(r sessionRow, text string, decide func() *threadDecision) tea.Cmd {
	c := m.classifyThreadLine(r, text, decide)
	if c.d != nil {
		m.syncDecision(c.d)
		if c.route == lineWords {
			m.decisionCursor = c.consumer
		}
	}
	switch c.route {
	case lineFreeformTurn:
		return m.sendThreadMessage(r.F, text)
	case lineAskAnswer:
		return m.answerAskWith(r, text)
	case lineWords:
		return m.deliverWords(r, c.d.actions[c.consumer].id, text)
	}
	return m.submitThreadInput(r)
}

// submitThreadInput parses a line and routes it as the bare composer
// always has (no decision open, or a line the decision does not claim):
//
//   - verbNone -> sent as a message to the agent, exactly as the chat
//     pane's own send path does.
//   - verbMenu -> the same command menu overlay workspaceKey's
//     space key opens, pre-filtered by whatever followed the "/". On a
//     session page that menu now also carries the selected session's own
//     action inventory (globalCommands), so "/envelope", "/duplicate"
//     and the rest of sessionactions.go's list — none of them in the verb
//     vocabulary — find something too, instead of needing a second,
//     narrower inventory here.
//   - verbCommand ("/verb") -> fires it when the option it names is on
//     screen; otherwise opens the same menu, pre-filtered to it (the
//     on-screen rule, below). Nothing confirms: the sigil already said
//     this was meant as a verb.
func (m *Shell) submitThreadInput(r sessionRow) tea.Cmd {
	text := strings.TrimSpace(m.threadInput.Value())
	if text == "" {
		return nil
	}
	parsed := parseInput(text)
	switch parsed.Kind {
	case verbMenu:
		return m.openCommandMenu(parsed.Remainder)
	case verbCommand:
		// ON SCREEN = ACTIONABLE. A verb naming an option the session is
		// actually offering fires; every other verb degrades to the menu
		// with itself typed into the filter, one enter from running.
		//
		// This is what the surface owed the reader once the option list
		// stopped enumerating everything legal. The alternative — a verb
		// that silently does nothing, or reports that it "isn't wired to
		// an action yet", which is what /changes, /bounce and /autopilot
		// all did — teaches that the vocabulary is a lie, and a
		// vocabulary you cannot trust is one you stop typing.
		//
		// The degradation is existing machinery, not new work: parseInput
		// already carries a filter for the menu, and the menu already
		// carries the selected session's whole action inventory
		// (globalCommands' sessionCommands branch), so everything a verb can
		// name is in there to be filtered down to.
		//
		// One exception, and it is the difference between a word and an
		// instruction: a verb that carries a sentence — "/bounce the jq
		// bootstrap never ran" — says what it wants, and degrading it to
		// a filtered list would drop the sentence on the floor. The
		// on-screen rule exists so a BARE word with nothing to answer to
		// lands somewhere useful; a word with its reason attached already
		// has somewhere to go (fireVerb routes both through the same
		// reader the highlighted row takes), and losing the reason is
		// the one outcome worse than either firing or refusing.
		if m.verbDegrades(r, parsed.Verb) {
			return m.openCommandMenu(parsed.Verb)
		}
		return m.routeVerb(r.F, parsed.Verb, parsed.Remainder)
	default: // verbNone
		return m.sendThreadMessage(r.F, text)
	}
}

// openCommandMenu opens the unified Command Palette pre-filtered by filter,
// and clears the composer line.
func (m *Shell) openCommandMenu(filter string) tea.Cmd {
	m.threadInput.Reset()
	m.openPalette(filter)
	return nil
}

// verbActionIDs maps the composer's verb vocabulary (verbs.go) onto the
// action ids the session's answer set is built from, so "is this verb on
// screen" is asked of the same table the screen is rendered from rather
// than of a second list free to drift.
//
// close and ask are deliberately absent, so neither ever degrades to the
// menu: close fires straight away (verbKeys), and ask needs no live
// session (verbOnScreen).
var verbActionIDs = map[string]string{
	"park": "pause",
}

// verbDegrades reports whether a verb should open the "/" menu instead
// of firing.
//
// Three cases, and the third is why this is not simply "is it on
// screen":
//
//   - ON SCREEN — an answer in the session's set. It fires, with its
//     remainder.
//   - VALID BUT OFF SCREEN — legal on this session, just not one of the
//     answers to "what now". It degrades to the menu, pre-filtered, one
//     enter from firing.
//   - NOT VALID AT ALL — "/park" on a session with nothing to stop. It
//     must NOT degrade: the menu is built from this same validity table
//     (globalCommands' sessionCommands branch), so filtering it by a word
//     nothing valid answers to opens an empty list, which is a worse dead
//     end than the refusal it replaced. It routes instead, and
//     workspaceVerb says why the session cannot do it.
func (m *Shell) verbDegrades(r sessionRow, verb string) bool {
	// The rule is about what is on screen, so it needs a screen. With no
	// session page open there is no answer set and no tab bar to be off, and
	// — decisively — globalCommands only merges the session's inventory in
	// when a page is open, so the menu this would degrade INTO carries no
	// session actions at all. Degrading there would open an empty list.
	if !m.sessionOpen {
		return false
	}
	id, ok := verbActionIDs[verb]
	if !ok {
		return false
	}
	return !m.verbOnScreen(r, verb) && m.verbValid(r, id)
}

// verbValid reports whether id is legal on this session at all, asked of
// the session's own action inventory so the answer is the same one the "/"
// menu and the ↑ list are built from.
func (m *Shell) verbValid(r sessionRow, id string) bool {
	for _, a := range sessionActionsFor(m.nextInputFor(r), r) {
		if a.id == id {
			return true
		}
	}
	return false
}

// verbOnScreen reports whether the verb names something the reader can
// currently see: an option in the session's answer set.
func (m *Shell) verbOnScreen(r sessionRow, verb string) bool {
	id, ok := verbActionIDs[verb]
	if !ok {
		return false
	}
	for _, a := range stageActions(m.nextInputFor(r)) {
		if a.id == id {
			return true
		}
	}
	return false
}

// routeVerb performs a recognised verb. It fires immediately, always:
// under the sigil rule a "/verb" line cannot be prose that happened to
// start with a verb word, so there is nothing left for a confirm to
// protect against. This is the whole of what the inline confirm chip used
// to do, minus the confirm.
func (m *Shell) routeVerb(_ domain.Session, verb, remainder string) tea.Cmd {
	m.threadInput.Reset()
	return m.fireVerb(verb, remainder)
}

// verbKeys maps a parsed verb to the workspace accelerator that performs the
// same action (shell.go's workspaceVerb). Every entry here has to land on
// a workspaceVerb case that means what the word means for every state that
// case can run in, because fireVerb hands the key straight to workspaceVerb
// with no session-page context of its own.
//
// park is deliberately ABSENT, not mapped to "p": workspaceVerb's "p" case
// is two workspace-only actions sharing one key — pause a live session, or
// (with nothing to pause) open the dependency picker. A word typed on
// purpose never means "open something unrelated", so fireVerb special-cases
// "park" to reach exactly the pause and nothing else (parkVerb, shell.go).
var verbKeys = map[string]string{
	"close": "h",
}

// fireVerb performs a parsed verb's action: routes to the same key
// workspaceVerb already answers when one is mapped (against whichever
// session is currently selected — the same session the input belongs to),
// special-cases "park" (verbKeys' doc comment has the why), otherwise
// reports that it isn't wired to an action rather than inventing new
// engine behaviour for it.
func (m *Shell) fireVerb(verb, remainder string) tea.Cmd {
	if verb == "park" {
		return m.parkVerb()
	}
	if key, ok := verbKeys[verb]; ok {
		return m.workspaceVerb(key)
	}
	return m.notWiredVerb(verb, remainder)
}

// notWiredVerb is the floor under fireVerb: a verb in the vocabulary
// that reached here with no key, no special case and no route.
//
// The floor stays because a vocabulary that
// silently swallows a word is worse than one that admits it has nowhere
// to put it — and the next verb added gets a legible failure instead of
// a no-op while it is being wired.
func (m *Shell) notWiredVerb(verb, remainder string) tea.Cmd {
	text := verb + " isn't wired to an action yet"
	if remainder != "" {
		text += " — " + remainder
	}
	m.notice = noticeMsg{text: text}
	return nil
}

// sendThreadMessage delivers a line typed into the thread as a turn to a
// freeform session. Retired workflow sessions cannot take messages.
func (m *Shell) sendThreadMessage(f domain.Session, text string) tea.Cmd {
	images := m.intentImages()
	if f.IsFreeform() {
		if len(images) == 0 && (m.engine != nil || m.remote != nil) {
			images = m.takeThreadAttachments(f.ID)
		}
		return m.sendFreeformTurn(f, text, images)
	}
	m.notice = noticeMsg{text: f.Name() + " is a retired session and cannot take messages", isErr: true, id: f.ID}
	return nil
}

// sendFreeformTurn delivers a line to a session's conversation, opening
// one first if this is the first thing said to this session
// (Engine.OpenFreeform is idempotent, so every later line reuses it).
//
// Opening the session is itself a model call, so turnSending holds the line
// in flight until the session takes it, so the composer does not empty into
// nothing visible.
func (m *Shell) sendFreeformTurn(f domain.Session, text string, images []engine.AttachmentRef) tea.Cmd {
	if m.remote != nil {
		return m.remoteSendLine(f, text, images)
	}
	if m.engine == nil {
		m.notice = noticeMsg{text: m.noAgent(" (set a model/provider to enable agents)")}
		return nil
	}
	m.threadInput.Reset()
	if m.turnSending == nil {
		m.turnSending = map[domain.SessionID]string{}
	}
	m.turnSending[f.ID] = text
	eng := m.engine
	id := f.ID
	who := engine.WithActor(context.Background(), m.lineActor())
	return func() tea.Msg {
		ff, err := eng.OpenFreeform(context.Background(), f)
		if err != nil {
			return turnSentMsg{id: id, err: err}
		}
		if err := ff.SendTurn(who, text, images); err != nil {
			return turnSentMsg{id: id, err: err}
		}
		return turnSentMsg{id: id}
	}
}

// isProjectCommand reports whether a line on a freeform session invokes one
// of the repository's own command files (engine.ProjectCommand): a turn,
// which the session expands, rather than a word for the "/" menu. gummi's
// own verbs are parsed first and so win a clash.
func (m *Shell) isProjectCommand(r sessionRow, text string) bool {
	if (m.engine == nil && m.remote == nil) || parseInput(text).Kind != verbMenu {
		return false
	}
	// a session not open yet still answers its own commands: sending
	// opens it
	cmds := engine.SessionCommands()
	if m.engine != nil {
		if ff := m.engine.Freeform(r.F.ID); ff != nil {
			cmds = ff.Commands()
		} else if m.ws.Root != "" {
			cmds = append(cmds, cachedProjectCommands(m.ws.Root)...)
		}
	}
	if _, _, ok := engine.FindProjectCommand(cmds, text); ok {
		return true
	}
	if m.remote != nil {
		word, ok := strings.CutPrefix(strings.TrimSpace(text), "/")
		if ok {
			fields := strings.Fields(word)
			if len(fields) > 0 {
				want := "/" + strings.ToLower(fields[0])
				if m.comp.knownRemoteCmds[r.F.ID][want] {
					return true
				}
				for _, it := range m.comp.items {
					if (it.Group == "project" || it.Group == "agent") && strings.HasPrefix(it.Text, "/") && strings.ToLower(strings.TrimSpace(it.Text)) == want {
						return true
					}
				}
			}
		}
	}
	return false
}

// rewindFreeform takes a freeform conversation back to before the last
// thing the reader said and puts it in the composer to edit and resend
// (engine.FreeformSession.Rewind — the conversation, never the branch).
// Pressed again with that line still untouched in the composer, it goes
// one message further back; any other draft is never overwritten.
func (m *Shell) rewindFreeform(r sessionRow) tea.Cmd {
	if !r.F.IsFreeform() {
		return nil
	}
	draft := strings.TrimSpace(m.threadInput.Value())
	if draft != "" && draft != strings.TrimSpace(m.rewound[r.F.ID]) {
		m.notice = noticeMsg{text: "clear the composer first — rewind puts your earlier message there", id: r.F.ID}
		return nil
	}
	if m.remote != nil {
		return m.remoteRewind(r.F.ID)
	}
	if m.engine == nil {
		return nil
	}
	ff := m.engine.Freeform(r.F.ID)
	if ff == nil {
		return nil
	}
	text, err := ff.Rewind(1)
	if err != nil {
		m.notice = noticeMsg{text: sanitize(err.Error()), isErr: true, id: r.F.ID}
		return nil
	}
	if m.rewound == nil {
		m.rewound = map[domain.SessionID]string{}
	}
	m.rewound[r.F.ID] = text
	m.threadInput.SetValue(text)
	m.threadInput.CursorEnd()
	m.resetCompletions()
	m.resetHistory()
	m.notice = noticeMsg{text: r.F.Name() + ": rewound to before your last message — edit and send it, or alt+z to go further back. What it changed in the workspace stays.", id: r.F.ID}
	return nil
}

// unqueueFreeform takes the newest line still waiting for a freeform
// session's turn in flight back into the composer, to be edited or dropped
// before the agent hears it (engine.FreeformSession.Unqueue). Only into
// an empty composer: a draft is never overwritten.
func (m *Shell) unqueueFreeform(r sessionRow) tea.Cmd {
	if !r.F.IsFreeform() || strings.TrimSpace(m.threadInput.Value()) != "" {
		return nil
	}
	if m.remote != nil {
		snap, ok := m.remoteSessionSnap(r.F.ID)
		if !ok || len(snap.Queued) == 0 {
			return nil
		}
		return m.remoteUnqueue(r.F.ID, len(snap.Queued)-1)
	}
	if m.engine == nil {
		return nil
	}
	ff := m.engine.Freeform(r.F.ID)
	if ff == nil {
		return nil
	}
	q := ff.Queued()
	if len(q) == 0 {
		return nil
	}
	if text, ok := ff.Unqueue(len(q) - 1); ok {
		m.threadInput.SetValue(text)
		m.threadInput.CursorEnd()
		m.resetCompletions()
		m.resetHistory()
	}
	return nil
}

// interruptFreeform stops a freeform session's turn in flight, reporting
// whether it took the keystroke at all. It is what p means on such a session
// while it is working: the session is interactive, so nothing else on this
// workspace would have stopped it, and a turn a reader can see going the wrong
// way is one they should not have to pay out.
//
// Only a BUSY session is interrupted. Between turns there is nothing to
// stop, so the key falls through to what it does on every other session.
func (m *Shell) interruptFreeform(f domain.Session) (tea.Cmd, bool) {
	if !f.IsFreeform() {
		return nil, false
	}
	if m.remote != nil {
		if !m.remoteRowBusy(f.ID) {
			return nil, false
		}
		name := m.sessionName(f.ID)
		return m.remoteRunAction(f.ID, "pause", webapi.ActionRequest{}, name+": stopped mid-turn — whatever it had written is committed"), true
	}
	if m.engine == nil {
		return nil, false
	}
	ff := m.engine.Freeform(f.ID)
	if ff == nil || !ff.Busy() {
		return nil, false
	}
	eng, id := m.engine, f.ID
	name := m.sessionName(id)
	return func() tea.Msg {
		if err := eng.InterruptFreeform(context.Background(), id); err != nil {
			return noticeMsg{text: sanitize(err.Error()), isErr: true, id: id}
		}
		return noticeMsg{text: name + ": stopped mid-turn — whatever it had written is committed", id: id, reload: true}
	}, true
}

// startFreeform opens a session's conversation and hands it the text the
// session was created with as its first turn (FreeformSession.KickoffWith),
// every line of it — the session itself keeps only a title. It is what
// creating such a session does: the description IS the task, and a session that
// sat waiting for the reader to retype it would be waiting for nothing —
// there is no gate to start it at and no backlog for it to wait in.
func (m *Shell) startFreeform(f domain.Session, opening string) tea.Cmd {
	if m.engine == nil {
		return nil
	}
	eng := m.engine
	id := f.ID
	// the brief is the line of whoever created the session: on a workspace
	// several people share, it is theirs, not every viewer's "you"
	who := engine.WithActor(context.Background(), m.lineActor())
	return func() tea.Msg {
		ff, err := eng.OpenFreeform(context.Background(), f)
		if err != nil {
			return noticeMsg{text: sanitize(err.Error()), isErr: true, id: id}
		}
		if err := ff.KickoffWith(who, opening); err != nil {
			return noticeMsg{text: sanitize(err.Error()), isErr: true, id: id}
		}
		return nil
	}
}

// turnSentMsg settles one turn delivery: the session has the line
// (and renders it from its own transcript from here on), or it never
// took it. Either way the asking marker comes down — a marker that
// outlived its send would leave a session reading busy forever.
type turnSentMsg struct {
	id  domain.SessionID
	err error
}

// inputBlock renders the framed composer box at the bottom of the session
// thread, matching gummi web's composer with an integrated model chip and
// contextual submit/pick/stop bar.
func (m *Shell) inputBlock(s *theme.Styles, r sessionRow, w, h int) string {
	d := m.openDecision(r)
	busy := m.sessionBusy(r)

	switch {
	case d != nil && d.ask != nil:
		m.threadInput.Placeholder = "Answer, or tell the agent something else…"
		if m.compactMode() {
			m.threadInput.Placeholder = "Answer or reply…"
		}
	case busy:
		m.threadInput.Placeholder = "Steer or queue a message while the agent works…"
		if m.compactMode() {
			m.threadInput.Placeholder = "Steer or queue…"
		}
	default:
		m.threadInput.Placeholder = composerPlaceholder(r.F.Kind)
	}

	_, _, shortModel := m.sessionModelDisplay(r.F)
	_, _, curEffort := m.sessionModelTriple(r.F)
	chip := shortModel
	if curEffort != "" {
		chip += " · " + curEffort
	}
	left := s.ModelDot.Render("■") + " " + s.Subtle.Render(chip)
	if !m.compactMode() {
		mk := "alt+m"
		if m.zellij {
			mk = "f4"
		}
		left += " " + s.Faint.Render(mk)
	}

	var right string
	switch {
	case d != nil && d.ask != nil:
		n := len(d.ask.Options)
		if n > 0 {
			right = s.Muted.Bold(true).Render(fmt.Sprintf("1-%d", n)) + s.Faint.Render(" pick · ") + s.ComposerCTA.Render("↵ answer")
		} else {
			right = s.ComposerCTA.Render("↵ answer")
		}
	case busy:
		right = s.Muted.Bold(true).Render("↵") + s.Faint.Render(" queue · ") + s.TagDanger.Render("■ Stop "+m.stopKeyHint())
	default:
		right = s.ComposerCTA.Render("↵ send")
	}
	if !m.compactMode() && !busy {
		right += s.Faint.Render(" · ") + s.Muted.Bold(true).Render("/") + s.Faint.Render(" commands")
	}

	focused := m.threadInput.Focused() && !m.railFocused
	var lines []string
	if chips := m.attachmentChipLines(s, r.F.ID, w); len(chips) > 0 {
		lines = append(lines, chips...)
	}
	if hs := m.historySearchLines(s, w); len(hs) > 0 {
		lines = append(lines, hs...)
	}
	lines = append(lines, m.framedComposerLines(s, w, h, focused, left, right)...)
	return strings.Join(lines, "\n")
}

// framedComposerLines draws the rounded composer frame on BgPanel (matching
// gummi web's panel-colored composer card), tinting the border AccentLine when
// focused. A running turn does not tint it: the thread's working strip already
// says so.
func (m *Shell) framedComposerLines(s *theme.Styles, w, h int, focused bool, footLeft, footRight string) []string {
	innerW := max(w-2, 10)
	// Ultra-short terminals (<11 rows): drop box frame to save vertical rows.
	effH := h
	if effH <= 0 {
		effH = m.height
	}
	if effH > 0 && effH < 11 {
		m.threadInput.SetWidth(max(w-2, 8))
		raw := strings.Split(m.threadInput.View(), "\n")
		barStyle := s.AccentBold
		for i := range raw {
			raw[i] = barStyle.Render("┃") + " " + raw[i]
		}
		return raw
	}
	m.threadInput.SetWidth(max(innerW-2, 8))
	bdrCol := s.Theme.Border
	if focused {
		bdrCol = s.Theme.AccentLine
	}
	bdr := s.Base.Foreground(bdrCol)

	rawLines := strings.Split(m.threadInput.View(), "\n")
	out := make([]string, 0, len(rawLines)+4)
	out = append(out, bdr.Render("╭"+strings.Repeat("─", innerW)+"╮"))
	for _, rl := range rawLines {
		out = append(out, bdr.Render("│")+s.FillPanel(" "+rl, innerW)+bdr.Render("│"))
	}
	// Integrated 1-row footer inside the box.
	if ansi.StringWidth(footLeft)+ansi.StringWidth(footRight)+2 > innerW {
		footLeft = ansi.Truncate(footLeft, max(innerW-ansi.StringWidth(footRight)-2, 4), "…")
	}
	gap := max(innerW-2-ansi.StringWidth(footLeft)-ansi.StringWidth(footRight), 1)
	footLine := " " + footLeft + strings.Repeat(" ", gap) + footRight + " "
	out = append(out,
		bdr.Render("├")+s.Separator.Render(strings.Repeat("─", innerW))+bdr.Render("┤"),
		bdr.Render("│")+s.FillPanel(footLine, innerW)+bdr.Render("│"),
		bdr.Render("╰"+strings.Repeat("─", innerW)+"╯"),
	)
	return out
}

// threadInputBindings is the session page's key table while the thread
// input has the keyboard — cardPageBindings' focused branch (backlog.go),
// the same filtering-split convention bugIngestView.bindings() uses. The
// enter row names what enter will do in THIS state: the highlighted
// option's label on an empty line, the words' destination while one is
// typed (wordAim), and plain "send" when nothing consumes the words —
// the bar may not claim enter for a choice the line is not aimed at.
func (m *Shell) threadInputBindings() []binding {
	if m.find.mode != findOff {
		return m.threadFindBindings()
	}
	if m.histSearch.active {
		return []binding{
			{key: "ctrl+r/↑↓", label: "next", help: "cycle through matching earlier prompts", bar: true},
			{key: "enter", label: "select", help: "load the matched prompt into the composer without sending", bar: true, sticky: true},
			{key: "esc", label: "cancel", help: "leave reverse search and restore the previous draft", bar: true},
		}
	}
	if r, ok := m.selected(); ok {
		if d := m.visibleDecision(r); d != nil {
			aim := m.wordAim(d)
			text := strings.TrimSpace(m.threadInput.Value())
			typed := text != ""
			if m.threadFreeForm && d.ask != nil {
				// armed: the composer owns the keyboard the way a plain
				// input does; enter delivers the line as the answer
				return []binding{
					// sticky (F15): this enter delivers the line as the
					// decision's answer — on a gate that can mean
					// attaching an agent — so a tight bar sheds pgup/pgdn
					// and outputs before it ever touches this row, not the
					// other way around.
					{key: "enter", label: "answer", help: "your line is the answer — empty sends nothing", bar: true, sticky: true},
					{key: "pgup/pgdn", label: "scroll", help: "scroll the history above the pinned decision", bar: true},
					m.threadOutputsBinding(), m.todoBinding(),
					{key: m.stepSessionKeyHint(), label: "prev/next", help: "next / previous session without leaving the page"},
					{key: "esc", label: "picker", help: "drop the free-form channel — the decision's own keys come back (the draft is kept)", bar: true},
				}
			}
			label, help := "answer", "answer the highlighted option"
			switch {
			case d.ask != nil && typed && parseInput(text).Kind == verbNone:
				// Prose in front of an open question is the answer — and
				// the picker's own "Chat about this" row says so. It used
				// to be the answer only for a free-form ask; a structured
				// one "kept its terms" and the line went out as an
				// ordinary turn, which is the one thing that cannot work
				// while the ask is blocking that very turn from inside a
				// client tool. The bar said "send", and the send was
				// refused. It says "answer" now because that is what enter
				// does (submitThreadLine).
				help = "your line is the answer"
			case typed && aim < 0:
				// aim is -1 for two reasons: prose a workflow decision has
				// nowhere to spend (send is right), or a verb-leading line
				// the parser owns regardless of what the decision offers.
				// submitThreadLine falls both through to submitThreadInput
				// alike, so the bar names that real destination instead of
				// the picker's "answer" — the bar may not claim enter for
				// a choice the line is not aimed at (F7). The parse is
				// deterministic and context-free, so asking it directly is
				// safe here.
				label, help = threadEnterLabel(text)
			case d.ask == nil:
				// the option the highlight sits on — the word-eater while
				// the composer holds prose aimed at it, the cursor's own
				// choice otherwise. The bar carries the option's own name:
				// the relabel ("with your words") is the decision row's
				// statement, and a suffix long enough to spell the words
				// out here is the first hint the bar drops.
				i := aim
				if i < 0 {
					i = m.decisionCursor
				}
				if i >= 0 && i < len(d.actions) {
					label = d.actions[i].label
					if i == aim {
						help = "your line goes with this answer"
					}
				}
			}
			bs := []binding{
				{key: "↑↓", label: "choose", help: "move through the open decision's options while the composer is empty", bar: true},
				{key: "1-9", label: "choose", help: "jump the highlight straight to that option — still just selects; enter commits"},
				// sticky (F15): this row names what enter actually commits —
				// an option label that can read "start the architect", an
				// attach that spends credits. A tight bar (a 120-column
				// terminal with the workspace's usual pills and a long option
				// label falls a few characters short of fitting everything)
				// must shed pgup/pgdn and outputs first; silently collapsing
				// to "↑↓ choose · esc backlog" would drop the one row saying
				// enter does anything consequential at all.
				{key: "enter", label: label, help: help, bar: true, sticky: true},
				{key: "verb", label: "command", help: "type a verb (approve, verify, diff…) instead of choosing — the same vocabulary the empty composer takes"},
				{key: "pgup/pgdn", label: "scroll", help: "scroll the history above the pinned decision", bar: true},
			}
			if d.ask != nil {
				// every question offers it, so the key is named whenever
				// one is open
				bs = append(bs, binding{key: "o", label: "own answer", help: "type your own answer — the digits stop picking while it's armed", bar: true})
			}
			bs = append(bs, m.threadOutputsBinding(), m.todoBinding(),
				binding{key: m.stepSessionKeyHint(), label: "prev/next", help: "next / previous session without leaving the page"})
			// esc stays last: the status bar drops hints from the
			// second-to-last backwards precisely so the surface's escape
			// hatch outlives every other row (statusbar.Render).
			escLabel := "sessions"
			if m.railVisible() {
				escLabel = "rail"
			}
			return append(bs, binding{key: "esc", label: escLabel, help: "back to the session list (the draft is kept)", bar: true})
		}
	}
	var unqueue []binding
	if r, ok := m.selected(); ok && r.F.IsFreeform() {
		if m.remote != nil {
			if snap, ok := m.remoteSessionSnap(r.F.ID); ok {
				if len(snap.Queued) > 0 {
					unqueue = []binding{{key: "alt+u", label: "unqueue", help: "take the newest queued line back into the empty composer, before the agent hears it", bar: true}}
				} else if !snap.Busy && len(snap.Transcript) > 0 {
					unqueue = []binding{{key: "alt+z", label: "rewind", help: "take the conversation back to before your last message and put it in the composer to edit; again to go further back. What it changed in the workspace stays"}}
				}
			}
		} else if m.engine != nil {
			if ff := m.engine.Freeform(r.F.ID); ff != nil && len(ff.Queued()) > 0 {
				unqueue = []binding{{key: "alt+u", label: "unqueue", help: "take the newest queued line back into the empty composer, before the agent hears it", bar: true}}
			} else if ff != nil && !ff.Busy() && ff.HasTranscript() {
				unqueue = []binding{{key: "alt+z", label: "rewind", help: "take the conversation back to before your last message and put it in the composer to edit; again to go further back. What it changed in the workspace stays"}}
			}
		}
	}
	hasImages := false
	if r, ok := m.selected(); ok && len(m.threadAttachments[r.F.ID]) > 0 {
		hasImages = true
	}
	bs := append(unqueue, []binding{
		{key: "enter", label: "send", help: "send the line — a message, or route a verb command; does nothing when the line is empty", bar: true},
		{key: "↑↓", label: "history", help: "recall earlier prompts in this session when the composer is empty"},
		{key: "ctrl+r", label: "search", help: "reverse-search earlier prompts in this session"},
		{key: "ctrl+f", label: "find", help: "search this conversation (n/N or enter/shift+enter step, esc closes)"},
		{key: "alt+y", label: "copy last", help: "copy the last agent message (OSC 52, works over SSH/tmux/Zellij)"},
		{key: "alt+c", label: "select", help: "select a message or code block to copy: j/k move, y/enter copy"},
		{key: m.editorKeyHint(), label: "editor", help: "open the composer draft in $VISUAL / $EDITOR (fallback vi)"},
		{key: "alt+x", label: "drop image", help: "remove the last attached image chip (or backspace on empty composer)", bar: hasImages},
		{key: "ctrl+k", label: "actions", help: "open the command palette (sessions, session actions, workspace settings)", bar: true},
		{key: "pgup/pgdn", label: "scroll", help: "scroll the thread without leaving the line", bar: true},
		m.threadOutputsBinding(), m.todoBinding(),
		{key: m.stepSessionKeyHint(), label: "prev/next", help: "next / previous session without leaving the page"},
	}...)
	// esc last, for the reason the decision table gives above: the bar
	// sheds the second-to-last hint first, so the way out is the last
	// thing to go.
	escLabel := "sessions"
	if m.railVisible() {
		escLabel = "rail"
	}
	return append(bs, binding{key: "esc", label: escLabel, help: "back to the session list (the draft is kept)", bar: true})
}

// threadEnterLabel names what enter will actually do with a verb-leading
// line while a decision is open and wordAim came back -1 for it (F7): the
// parser owns a command line regardless of what the decision offers, so
// it routes exactly as the bare composer would (submitThreadInput) —
// immediately for a "/verb" line, and as a plain message for prose.
// parseInput is deterministic and context-free, so this can ask it
// directly rather than guess from wordAim's -1 alone.
func threadEnterLabel(text string) (label, help string) {
	switch parsed := parseInput(text); parsed.Kind {
	case verbMenu:
		return "menu", "open the command menu, filtered by what follows the /"
	case verbCommand:
		return verbEnterLabel(parsed.Verb, parsed.Remainder)
	default: // verbNone: nothing here consumes it either, so it sends as a turn
		return "send", "send the line as a message"
	}
}

// verbEnterLabel names what routeVerb will do with a recognised verb, so
// the bar's preview can never drift from routeVerb's own behaviour.
func verbEnterLabel(verb, _ string) (label, help string) {
	return verb, "run " + verb
}

// threadOutputsBinding is the alt+o row every session-page table carries:
// the toggle that expands (or folds back) the captured tool outputs in
// the thread, working mid-draft like pgup/pgdn — it is not text. The
// label names what alt+o will do NEXT, the same convention the decision
// row's own label follows above — "fold" while expanded is state you can
// read off the bar itself; before this the label stayed "outputs"
// either way and only the help text (behind alt+/) said which (F19).
func (m *Shell) threadOutputsBinding() binding {
	label, help := "outputs", "expand the activity rows and captured tool outputs"
	if m.threadOutputs {
		label, help = "fold", "fold the activity rows and captured tool outputs back"
	}
	return binding{key: m.outputsKeyHint(), label: label, help: help, bar: true}
}

// lineActor is who a composer line is from, for its author on the
// transcript: the web person an intent acts for, and nobody in particular
// (the terminal's own "you") otherwise.
func (m *Shell) lineActor() string {
	if a := m.humanActor(); a != state.ActorUser {
		return a
	}
	return ""
}
