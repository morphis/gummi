package firstrun

import (
	"slices"
	"testing"

	"github.com/morphis/gummi/internal/agentcli"
)

func det(copilot, claude, opencode bool) []agentcli.AgentCLI {
	return []agentcli.AgentCLI{
		{Name: "copilot", Bin: "copilot", Installed: copilot},
		{Name: "claude", Bin: "claude", Installed: claude},
		{Name: "opencode", Bin: "opencode", Installed: opencode},
	}
}

func TestFirstRunAgents(t *testing.T) {
	out := func(names ...string) func(string) bool {
		return func(n string) bool { return slices.Contains(names, n) }
	}
	for _, tc := range []struct {
		name      string
		d         []agentcli.AgentCLI
		signedOut func(string) bool
		status    []Status
		pre       string
		ask       bool
	}{
		{"all usable", det(true, true, true), out(), []Status{Usable, Usable, Usable}, "copilot", true},
		{"one usable", det(false, true, false), out(), []Status{NotInstalled, Usable, NotInstalled}, "claude", false},
		{"signed out skipped", det(true, true, false), out("copilot"), []Status{SignedOut, Usable, NotInstalled}, "claude", false},
		{"none usable", det(false, true, false), out("claude"), []Status{NotInstalled, SignedOut, NotInstalled}, "", true},
		{"nil predicate", det(false, false, true), nil, []Status{NotInstalled, NotInstalled, Usable}, "opencode", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			as := Agents(tc.d, tc.signedOut)
			for i, a := range as {
				if a.Name != tc.d[i].Name || a.Status != tc.status[i] {
					t.Errorf("agent %d = %s/%s, want %s/%s", i, a.Name, a.Status, tc.d[i].Name, tc.status[i])
				}
				if (a.Status == Usable) != (a.Hint == "") {
					t.Errorf("%s hint %q for status %s", a.Name, a.Hint, a.Status)
				}
			}
			if got := Preselected(as, ""); got != tc.pre {
				t.Errorf("Preselected = %q, want %q", got, tc.pre)
			}
			if got := AskAgent(as); got != tc.ask {
				t.Errorf("AskAgent = %v, want %v", got, tc.ask)
			}
		})
	}
	as := Agents(det(false, true, true), out("claude"))
	if as[0].Hint != "install the copilot CLI — \"copilot\" is not on PATH" {
		t.Errorf("not installed hint = %q", as[0].Hint)
	}
	if as[1].Hint != "sign in to claude — run \"claude\" once and log in" {
		t.Errorf("signed out hint = %q", as[1].Hint)
	}
}

func TestFirstRunPreselect(t *testing.T) {
	for _, tc := range []struct {
		backend string
		models  []string
		want    string
	}{
		{"claude", []string{"haiku", "opus", "sonnet"}, "sonnet"},
		{"claude", []string{"x-1", "x-2"}, "x-1"},
		{"copilot", []string{"gpt-5", "gpt-5-mini", "claude-sonnet-5"}, "claude-sonnet-5"},
		{"opencode", []string{"z/a", "z/b"}, "z/a"},
	} {
		list, got := Preselect(tc.backend, tc.models)
		if got != tc.want || !slices.Equal(list, tc.models) {
			t.Errorf("%s %v = %v %q, want %q", tc.backend, tc.models, list, got, tc.want)
		}
	}
	if list, got := Preselect("claude", nil); got != "sonnet" || !slices.Contains(list, "sonnet") {
		t.Errorf("empty list claude = %v %q", list, got)
	}
	if list, got := Preselect("nowhere", nil); list != nil || got != "" {
		t.Errorf("unknown backend, no models = %v %q", list, got)
	}
}

func TestFirstRunCheck(t *testing.T) {
	w := Build(det(false, true, true), func(n string) bool { return n == "opencode" }, map[string][]string{"claude": {"opus", "haiku"}}, "")
	if w.Agent != "claude" || w.AskAgent {
		t.Fatalf("wizard = %+v", w)
	}
	for _, a := range []Answer{{Skip: true}, {Backend: "claude", Model: "opus"}} {
		if err := w.Check(a); err != nil {
			t.Errorf("%+v: %v", a, err)
		}
	}
	for _, a := range []Answer{{Backend: "opencode", Model: "a"}, {Backend: "nope"}, {Backend: "claude", Model: "gpt"}} {
		if err := w.Check(a); err == nil {
			t.Errorf("%+v passed", a)
		}
	}
}
