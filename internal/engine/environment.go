package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// maxEnvironmentNote caps the workspace environment note that is prepended
// to every session's hints. The note rides every system prompt, so an
// unbounded file would be a per-turn token tax; the cap is the guardrail.
const maxEnvironmentNote = 8 << 10

// environmentNote returns the workspace's environment note — the operator-
// authored description of machinery outside the repo (dev VMs, hardware,
// services) that a session's agent must know exists. It reads
// <workspaceRoot>/.gummi/environment.md once per Engine lifetime, then
// appends any configured instruction files. Edits to these files require an
// Engine restart. A missing or unreadable file yields "" and never returns
// an error.
func (e *Engine) environmentNote() string {
	e.envOnce.Do(func() {
		var b strings.Builder

		path := filepath.Join(e.cfg.Workspace.GummiDir(), "environment.md")
		if raw, err := os.ReadFile(path); err == nil {
			b.Write(raw)
		}

		for _, inst := range e.cfg.Instructions {
			raw, err := os.ReadFile(inst)
			if err != nil {
				if e.envWarn != nil {
					e.envWarn(fmt.Sprintf("instruction file %s could not be read: %v", inst, err))
				}
				continue
			}
			if b.Len() > 0 {
				b.WriteString("\n\n")
			}
			b.Write(raw)
		}

		raw := b.String()
		if len(raw) > maxEnvironmentNote {
			e.envNote = raw[:maxEnvironmentNote]
			if e.envWarn != nil {
				e.envWarn(fmt.Sprintf("environment note exceeds %d bytes; using the first %d", maxEnvironmentNote, maxEnvironmentNote))
			}
		} else {
			e.envNote = raw
		}
	})
	return e.envNote
}

// flushEnvNotices drains buffered environment-note warnings onto s's activity
// feed. The swap-to-nil under envMu means concurrent callers cannot duplicate
// or lose a warning. It is safe to call with a nil session.
func (e *Engine) flushEnvNotices(s *Conversation) {
	if s == nil {
		return
	}
	e.envMu.Lock()
	notices := e.envNotices
	e.envNotices = nil
	e.envMu.Unlock()
	for _, n := range notices {
		s.appendActivity(n)
	}
}
