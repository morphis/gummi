package ui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/webapi"
)

func TestEffortArgPrefix(t *testing.T) {
	cases := []struct {
		in   string
		arg  string
		want bool
	}{
		{"/effort", "", false},
		{"/effort ", "", true},
		{"/effort h", "h", true},
		{"/EFFORT hi", "hi", true},
		{"  /effort   med", "med", true},
		{"/effort high extra", "", false},
		{"/model high", "", false},
	}
	for _, tc := range cases {
		arg, ok := effortArgPrefix(tc.in)
		if ok != tc.want || arg != tc.arg {
			t.Errorf("effortArgPrefix(%q) = (%q, %v), want (%q, %v)", tc.in, arg, ok, tc.arg, tc.want)
		}
	}
}

func TestDraftEffortSlashAndPicker(t *testing.T) {
	m := populatedShell(120, 34)
	m.modelCatalog = &webapi.SessionModels{
		Default: webapi.SessionModel{Backend: "claude", Model: "claude-opus-5-5"},
		Agents: []webapi.SessionAgent{
			{
				Name:      "claude",
				Installed: true,
				Effort:    true,
				Models:    []string{"claude-opus-5-5", "claude-haiku-5-5"},
				ModelEfforts: map[string][]string{
					"claude-opus-5-5":  {"low", "medium", "high", "max"},
					"claude-haiku-5-5": {},
				},
			},
		},
	}
	m.OpenNewSession()

	// Typing "/effort " shows model's supported effort completions + default.
	m.threadInput.SetValue("/effort ")
	m.refreshCompletions(nil)
	var texts []string
	for _, it := range m.comp.items {
		texts = append(texts, it.Text)
	}
	want := []string{"/effort default", "/effort low", "/effort medium", "/effort high", "/effort max"}
	if !slices.Equal(texts, want) {
		t.Fatalf("draft /effort completions = %v, want %v", texts, want)
	}

	// Submitting "/effort high" sets draftEffort directly.
	if _, handled := m.runDraftSlashBuiltin("/effort high"); !handled {
		t.Fatal("expected /effort high to be handled in draft")
	}
	if m.draftEffort != "high" {
		t.Fatalf("draftEffort = %q, want high", m.draftEffort)
	}

	// Submitting bare "/effort" opens effortPickerDialog.
	if _, handled := m.runDraftSlashBuiltin("/effort"); !handled {
		t.Fatal("expected /effort to be handled in draft")
	}
	ep, ok := m.Overlay.Top().(*effortPickerDialog)
	if !ok {
		t.Fatalf("expected effortPickerDialog on top, got %T", m.Overlay.Top())
	}
	// Current effort ("high") should be pre-selected (index 3: default, low, medium, high).
	if ep.cursor != 3 {
		t.Fatalf("cursor = %d, want 3 (high)", ep.cursor)
	}
	// Move down to "max" and press enter.
	ep.HandleKey(tea.KeyPressMsg{Code: tea.KeyDown})
	closed, _ := ep.HandleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !closed {
		t.Fatal("expected enter to close effortPickerDialog")
	}
	if m.draftEffort != "max" {
		t.Fatalf("draftEffort after picker = %q, want max", m.draftEffort)
	}
	// Rendered draft view shows the active effort beside the model.
	v := m.draftView(100, 30)
	if !strings.Contains(v, "max") {
		t.Errorf("expected draftView to display selected effort 'max'")
	}

	// Unsupported effort is refused cleanly.
	if _, handled := m.runDraftSlashBuiltin("/effort xhigh"); !handled {
		t.Fatal("expected /effort xhigh to be handled in draft")
	}
	if !m.notice.isErr || m.draftEffort != "max" {
		t.Fatalf("expected error notice and unchanged draftEffort, got err=%v effort=%q notice=%q", m.notice.isErr, m.draftEffort, m.notice.text)
	}
}
