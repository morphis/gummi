package ui

// Zellij ergonomics: Zellij claims several Alt and Ctrl chords by default
// (Alt+[/], Alt+h/j/k/l, Alt+o, Alt+n, Ctrl+p/n/s/t/h/o/q). Every gummi
// shortcut that collides with Zellij also has a Zellij-safe chord that works
// everywhere — ctrl+] / f2 (focus mode), ctrl+e / f3 (tool outputs),
// ctrl+up/down / f6/f7 (previous/next session), f1 (help), f4 (model),
// f5 (budget), f8 (stop), ctrl+\ (switch rail/composer) — and when running
// inside Zellij (SetZellij(true), enabled from $ZELLIJ / $ZELLIJ_SESSION_NAME)
// the UI's key hints display the Zellij-safe chords instead of the ones Zellij
// intercepts.

// SetZellij switches displayed key hints to Zellij-safe chords (the chords
// themselves work regardless of this flag). Off by default in NewShell so
// golden tests stay environment-independent.
func (m *Shell) SetZellij(enabled bool) { m.zellij = enabled }

// Zellij reports whether Zellij-safe hint mode is active.
func (m *Shell) Zellij() bool { return m.zellij }

func (m *Shell) focusKeyHint() string {
	if m.zellij {
		return "ctrl+]"
	}
	return "alt+["
}

func (m *Shell) outputsKeyHint() string {
	if m.zellij {
		return "ctrl+e"
	}
	return "alt+o"
}

func (m *Shell) stepSessionKeyHint() string {
	if m.zellij {
		return "ctrl+↑↓"
	}
	return "alt+j/k"
}

func (m *Shell) helpKeyHint() string {
	if m.zellij {
		return "f1"
	}
	return "alt+/"
}

func (m *Shell) stopKeyHint() string {
	if m.zellij {
		return "f8"
	}
	return "alt+s"
}

func (m *Shell) editorKeyHint() string {
	if m.zellij {
		return "f9"
	}
	return "ctrl+g"
}

func (m *Shell) modelKeyHint() string {
	if m.zellij {
		return "f4"
	}
	return "alt+m"
}

func (m *Shell) budgetKeyHint() string {
	if m.zellij {
		return "f5"
	}
	return "alt+b"
}
