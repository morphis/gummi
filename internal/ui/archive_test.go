package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/ui/theme"
)

// The workspace used to keep every session it had ever finished, with the jump
// numbers and alt+j/alt+k walking through all of it.

// settledRow builds a done session that closed `ago` before now.
func settledRow(id domain.SessionID, ago time.Duration, landed bool) sessionRow {
	return sessionRow{
		F:        domain.Session{ID: id, Kind: domain.KindFreeform, Stage: domain.StageDone},
		ClosedAt: time.Now().Add(-ago),
	}
}

func TestArchiveFoldsWhatSettledEarlier(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0-test")
	m.rows = []sessionRow{
		{F: domain.Session{ID: "FF-001", Kind: domain.KindFreeform, Stage: domain.StageOpen}},
		settledRow("FF-002", time.Hour, false),
		settledRow("FF-003", 72*time.Hour, false),
		settledRow("FF-004", 96*time.Hour, true),
	}

	if got := m.archiveCount(); got != 2 {
		t.Fatalf("archiveCount = %d, want 2", got)
	}
	// folded: the two old ones are not in the order at all, which is what
	// keeps the jump numbers contiguous
	order := m.displayOrder()
	if len(order) != 2 {
		t.Fatalf("folded order = %v, want the live session and today's", order)
	}
	// and opening it brings them back
	m.toggleArchive()
	if order := m.displayOrder(); len(order) != 4 {
		t.Fatalf("open order = %v, want every row", order)
	}
}

// The fold's header says what it holds and how to open it.
func TestArchiveHeaderCarriesTheCleanupAsk(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0-test")
	m.rows = []sessionRow{
		settledRow("FF-003", 72*time.Hour, true),
		settledRow("FF-004", 96*time.Hour, true),
		settledRow("FF-005", 96*time.Hour, false),
	}
	line := m.archiveLine()
	for _, want := range []string{"EARLIER", "3 sessions", "f opens"} {
		if !strings.Contains(line, want) {
			t.Fatalf("archive line %q is missing %q", line, want)
		}
	}
	m.toggleArchive()
	if !strings.Contains(m.archiveLine(), "f folds") {
		t.Fatalf("an open archive says how to close it: %q", m.archiveLine())
	}
}

// A workspace with nothing archived is the workspace it has always been: the
// qualifier only earns its place once something is folded behind it.
func TestDoneHeadingStaysPlainWithoutAnArchive(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0-test")
	m.rows = []sessionRow{settledRow("FF-002", time.Hour, false)}
	if got := m.groupOf(m.rows[0], m.archiveCount() > 0); got != "DONE" {
		t.Fatalf("group = %q, want DONE", got)
	}
	if m.archiveLine() != "" {
		t.Fatalf("no archive, no line: %q", m.archiveLine())
	}

	m.rows = append(m.rows, settledRow("FF-003", 96*time.Hour, false))
	if got := m.groupOf(m.rows[0], m.archiveCount() > 0); got != "DONE · today" {
		t.Fatalf("group = %q, want DONE · today", got)
	}
}

// A done session the archive cannot date must never be swallowed.
func TestUndatableSessionStaysVisible(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0-test")
	m.rows = []sessionRow{{F: domain.Session{ID: "FF-009", Kind: domain.KindFreeform, Stage: domain.StageDone}}}
	if m.archived(m.rows[0]) {
		t.Fatal("a done session with no closing edge on record was folded away")
	}
}

// Closing the archive while the cursor is inside it must not leave the
// cursor on a line nothing draws.
func TestClosingTheArchiveMovesTheCursorOut(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0-test")
	m.rows = []sessionRow{
		{F: domain.Session{ID: "FF-001", Kind: domain.KindFreeform, Stage: domain.StageOpen}},
		settledRow("FF-003", 96*time.Hour, false),
	}
	m.toggleArchive() // open
	m.sel = 1         // inside it
	m.toggleArchive() // close
	if m.archived(m.rows[m.sel]) {
		t.Fatalf("selection %d is on a row nothing renders", m.sel)
	}
}

// A row of a retired kind is in the retired group whatever stage it was
// left at — a done one included — and never folds into the archive.
func TestARetiredRowSitsInTheRetiredGroup(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0-test")
	m.rows = []sessionRow{
		{F: domain.Session{ID: "FD-001", Kind: domain.KindFeature, Stage: domain.StageVerify}},
		{F: domain.Session{ID: "BG-002", Kind: domain.KindBug, Stage: domain.StageDone}, ClosedAt: time.Now().Add(-96 * time.Hour)},
		{F: domain.Session{ID: "FF-003", Kind: domain.KindFreeform, Stage: domain.StageOpen}},
	}
	for _, i := range []int{0, 1} {
		if got := m.groupOf(m.rows[i], true); got != "RETIRED" {
			t.Errorf("%s: group = %q, want RETIRED", m.rows[i].F.ID, got)
		}
		if m.archived(m.rows[i]) {
			t.Errorf("%s: a retired row was folded into the archive", m.rows[i].F.ID)
		}
	}
	if got := m.groupOf(m.rows[2], true); got != "OPEN" {
		t.Errorf("an open session's group = %q, want OPEN", got)
	}
	// open first, retired last
	if order := m.displayOrder(); len(order) != 3 || order[0] != 2 {
		t.Errorf("order = %v, want the open session first and the retired rows after", order)
	}
	if got := m.workspaceCounts(); got != "1 open · 2 retired" {
		t.Errorf("counts = %q, want 1 open · 2 retired", got)
	}
}
