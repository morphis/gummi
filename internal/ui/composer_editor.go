package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/domain"
)

// execProcess wraps tea.ExecProcess so unit tests can execute the real
// *exec.Cmd (such as a fake $EDITOR script) without a terminal runtime, while
// production always delegates directly to tea.ExecProcess.
var execProcess = tea.ExecProcess

// editorDoneMsg delivers the edited composer text back from $VISUAL/$EDITOR.
type editorDoneMsg struct {
	session domain.SessionID
	draft   bool
	editor  string
	content string
	err     error
}

// resolveComposerEditor returns the argv for the user's external editor
// ($VISUAL, then $EDITOR, fallback vi) or a human-readable problem string.
func resolveComposerEditor() (argv []string, problem string) {
	cmdline := strings.TrimSpace(os.Getenv("VISUAL"))
	if cmdline == "" {
		cmdline = strings.TrimSpace(os.Getenv("EDITOR"))
	}
	if cmdline == "" {
		cmdline = "vi"
	}
	argv = strings.Fields(cmdline)
	if len(argv) == 0 {
		return nil, "editor: $VISUAL/$EDITOR is empty"
	}
	if _, err := exec.LookPath(argv[0]); err != nil {
		return nil, "editor: " + argv[0] + " not found (set $VISUAL or $EDITOR)"
	}
	return argv, ""
}

// openComposerEditor writes the current composer text to a temp file under
// os.TempDir and launches $VISUAL / $EDITOR (fallback vi) via tea.ExecProcess.
// On exit, editorDoneMsg replaces the composer text without sending it.
func (m *Shell) openComposerEditor(session domain.SessionID, isDraft bool) tea.Cmd {
	argv, problem := resolveComposerEditor()
	if problem != "" {
		m.notice = noticeMsg{text: sanitize(problem), isErr: true, id: session}
		return nil
	}
	f, err := os.CreateTemp("", "gummi-composer-*.md")
	if err != nil {
		m.notice = noticeMsg{text: "editor: could not create temp file — " + sanitize(err.Error()), isErr: true, id: session}
		return nil
	}
	tmpPath := f.Name()
	if _, err := f.WriteString(m.threadInput.Value()); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		m.notice = noticeMsg{text: "editor: could not write temp file — " + sanitize(err.Error()), isErr: true, id: session}
		return nil
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		m.notice = noticeMsg{text: "editor: could not close temp file — " + sanitize(err.Error()), isErr: true, id: session}
		return nil
	}

	args := append(append([]string(nil), argv[1:]...), tmpPath)
	cmd := exec.CommandContext(context.Background(), argv[0], args...) //nolint:gosec // argv is operator config ($VISUAL/$EDITOR), not untrusted input
	if m.ws.Root != "" {
		cmd.Dir = m.ws.Root
	}
	editorName := argv[0]
	return execProcess(cmd, func(err error) tea.Msg {
		defer os.Remove(tmpPath)
		if err != nil {
			return editorDoneMsg{session: session, draft: isDraft, editor: editorName, err: err}
		}
		data, rerr := os.ReadFile(tmpPath)
		if rerr != nil {
			return editorDoneMsg{session: session, draft: isDraft, editor: editorName, err: rerr}
		}
		text := strings.ReplaceAll(string(data), "\r\n", "\n")
		text = strings.TrimSuffix(text, "\n")
		return editorDoneMsg{session: session, draft: isDraft, editor: editorName, content: text}
	})
}

func (m *Shell) applyEditorDone(msg editorDoneMsg) {
	if msg.err != nil {
		var exit *exec.ExitError
		if errors.As(msg.err, &exit) {
			m.notice = noticeMsg{text: fmt.Sprintf("%s exited without saving (status %d)", msg.editor, exit.ExitCode()), id: msg.session}
			return
		}
		m.notice = noticeMsg{text: fmt.Sprintf("editor: %s — %s", msg.editor, sanitize(msg.err.Error())), isErr: true, id: msg.session}
		return
	}
	m.resetCompletions()
	m.resetHistory()
	if msg.draft {
		m.draftText = msg.content
		if m.draftActive {
			m.threadInput.SetValue(msg.content)
			m.threadInput.CursorEnd()
		}
		return
	}
	if r, ok := m.selected(); ok && m.sessionOpen && r.F.ID == msg.session {
		m.threadInput.SetValue(msg.content)
		m.threadInput.CursorEnd()
		return
	}
	if msg.content != "" {
		m.threadDrafts[msg.session] = msg.content
	} else {
		delete(m.threadDrafts, msg.session)
	}
}
