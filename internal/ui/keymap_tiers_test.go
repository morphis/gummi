package ui

import (
	"strings"
	"testing"

	"github.com/morphis/gummi/internal/ui/theme"
)

// TestBoardDeleteIsUppercaseOnly is the regression for severity 1. x is
// the reversible key on every other surface — resolve a comment, dismiss
// an inbox item, drop a proposal, remove a dependency — and on the workspace
// it deleted a feature outright. It must now do nothing there.
func TestWorkspaceDeleteIsUppercaseOnly(t *testing.T) {
	// straight at workspaceVerb: handleKey refuses every workspace key on a shell
	// with no store attached, and what is under test is which letter the
	// verb answers to, not the attach guard above it.
	m := populatedShell(100, 30)
	m.workspaceVerb("x")
	if m.Overlay.Contains("confirm-delete") {
		t.Fatal("x still raises the workspace's delete confirm")
	}
	m.workspaceVerb("D")
	if !m.Overlay.Contains("confirm-delete") {
		t.Fatal("D did not raise the workspace's delete confirm")
	}
}

// TestReversibleXNeverDestroys states the rule the workspace was breaking,
// over the tables themselves rather than one handler: wherever x is
// bound, its help text must describe something undoable. A future
// surface that spends x on a destructive verb fails here.
func TestReversibleXNeverDestroys(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	tables := map[string][]binding{
		"workspace": m.workspaceBindings(),
		"inbox":     m.inboxBindings(),
	}
	for name, bs := range tables {
		for _, b := range bs {
			if b.key != "x" {
				continue
			}
			if strings.Contains(b.help+b.label, "delete") {
				t.Errorf("%s binds x to a destructive verb (%q) — destructive verbs are uppercase", name, b.label)
			}
		}
	}
}

// TestTabCycleCoversEveryTab: the cycle visits every tab and returns.
func TestTabCycleCoversEveryTab(t *testing.T) {
	m := populatedShell(100, 30)
	want := []Tab{TabStats, TabInbox, TabWorkspace}
	for i, w := range want {
		m.nextTab()
		if m.tab != w {
			t.Fatalf("cycle step %d: tab = %v, want %v", i+1, m.tab, w)
		}
	}
}

// TestLockIsInertWithoutAHostedChild: a lock left set over a dead child
// would swallow every key with nothing to receive them — unrecoverable
