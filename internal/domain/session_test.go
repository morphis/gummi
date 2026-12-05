package domain

import (
	"strings"
	"testing"
	"time"
)

func TestNewSessionID(t *testing.T) {
	cases := []struct {
		n    int
		want SessionID
		err  bool
	}{
		{1, "FD-001", false},
		{42, "FD-042", false},
		{999, "FD-999", false},
		{1000, "FD-1000", false},
		{0, "", true},
		{-3, "", true},
	}
	for _, c := range cases {
		got, err := NewSessionID(c.n)
		if (err != nil) != c.err {
			t.Errorf("NewFeatureID(%d) error = %v, want err=%v", c.n, err, c.err)
			continue
		}
		if got != c.want {
			t.Errorf("NewFeatureID(%d) = %q, want %q", c.n, got, c.want)
		}
	}
}

func TestParseSessionID(t *testing.T) {
	valid := []string{"FD-001", "FD-042", "FD-1234", "RS-007", "RS-1234"}
	for _, s := range valid {
		if _, err := ParseSessionID(s); err != nil {
			t.Errorf("ParseFeatureID(%q) = %v, want nil", s, err)
		}
	}
	id, err := ParseSessionID("RS-007")
	if err != nil {
		t.Fatalf("ParseFeatureID(\"RS-007\") errored: %v", err)
	}
	if id.Kind() != KindResearch {
		t.Error("ParseFeatureID(\"RS-007\").Kind() should be KindResearch")
	}
	invalid := []string{
		"", "FD-", "FD-42", "fd-042", "FD-04a", "FD-042 ", " FD-042",
		"FD--042", "FD-042/../evil", "XX-042", "FD-042\n",
		"rs-007", "RS-42", "RS-",
	}
	for _, s := range invalid {
		if _, err := ParseSessionID(s); err == nil {
			t.Errorf("ParseFeatureID(%q) = nil error, want error", s)
		}
	}
}

func TestSlugify(t *testing.T) {
	cases := []struct {
		title string
		want  string
		err   bool
	}{
		{"Dark mode toggle", "dark-mode-toggle", false},
		{"  CSV   export!!  ", "csv-export", false},
		{"Fix: auth/session bug #42", "fix-auth-session-bug-42", false},
		{"UPPER lower 123", "upper-lower-123", false},
		{"../../etc/passwd", "etc-passwd", false},
		{"$(rm -rf /)", "rm-rf", false},
		{"`touch pwned`; git push --force", "touch-pwned-git-push-force", false},
		{"---", "", true},
		{"", "", true},
		// a title in a script that does not fold still names a session
		{"日本語のみ", "session-81ae33d4", false},
		{"Café résumé", "cafe-resume", false},
		{"Übergröße prüfen", "ubergrosse-prufen", false},
		{"¿¡…!?", "", true},
		// cut on a word boundary, never inside a word
		{strings.Repeat("very long title ", 10), "very-long-title-very-long-title-very", false},
		// one word longer than the cap has no boundary to cut at
		{strings.Repeat("x", 50), strings.Repeat("x", 40), false},
	}
	for _, c := range cases {
		got, err := Slugify(c.title)
		if (err != nil) != c.err {
			t.Errorf("Slugify(%q) error = %v, want err=%v", c.title, err, c.err)
			continue
		}
		if got != c.want {
			t.Errorf("Slugify(%q) = %q, want %q", c.title, got, c.want)
		}
		if got != "" {
			if verr := ValidateSlug(got); verr != nil {
				t.Errorf("Slugify(%q) = %q fails its own validation: %v", c.title, got, verr)
			}
		}
	}
}

func TestValidateSlug(t *testing.T) {
	bad := []string{"", "-lead", "trail-", "a--b", "UPPER", "sp ace", "sl/ash", "dot.dot", "a" + strings.Repeat("b", 41)}
	for _, s := range bad {
		if err := ValidateSlug(s); err == nil {
			t.Errorf("ValidateSlug(%q) = nil, want error", s)
		}
	}
	good := []string{"a", "dark-mode", "x1-y2-z3"}
	for _, s := range good {
		if err := ValidateSlug(s); err != nil {
			t.Errorf("ValidateSlug(%q) = %v, want nil", s, err)
		}
	}
}

func testSession() Session {
	now := time.Now()
	return Session{
		ID: "FD-042", Num: 42, Title: "Dark mode", OneLiner: "toggle",
		Slug: "dark-mode", Stage: StageTodo,
		CreatedAt: now, UpdatedAt: now,
	}
}

func TestSessionValidate(t *testing.T) {
	f := testSession()
	if err := f.Validate(); err != nil {
		t.Fatalf("valid feature rejected: %v", err)
	}
	mutations := map[string]func(*Session){
		"bad id":          func(f *Session) { f.ID = "FD-42" },
		"id/num mismatch": func(f *Session) { f.Num = 7 },
		"empty title":     func(f *Session) { f.Title = "  " },
		"bad slug":        func(f *Session) { f.Slug = "../evil" },
		"bad stage":       func(f *Session) { f.Stage = "shipping" },
		"neg envelope":    func(f *Session) { f.Budget.Envelope = -1 },
	}
	for name, mut := range mutations {
		g := testSession()
		mut(&g)
		if err := g.Validate(); err == nil {
			t.Errorf("%s: Validate() = nil, want error", name)
		}
	}
}

func TestNormalizeGateApproval(t *testing.T) {
	cases := []struct {
		in     string
		want   string
		wantOK bool
	}{
		{"", "", true},
		{"auto", GateAttended, true},
		{"caller", GateAttended, true},
		{GateAttended, GateAttended, true},
		{GateAttended, GateAttended, true},
		{GateAutopilot, GateAutopilot, true},
		{"bogus", "", false},
	}
	for _, c := range cases {
		got, ok := NormalizeGateApproval(c.in)
		if got != c.want || ok != c.wantOK {
			t.Errorf("NormalizeGateApproval(%q) = (%q, %v), want (%q, %v)", c.in, got, ok, c.want, c.wantOK)
		}
	}
}

// The gate-approval constants are stored verbatim in the features table,
// so their spellings are data, not just identifiers: changing one
// silently strands every row already written with the old value. Pin
// them here so that has to be a deliberate edit with a migration behind
// it.
func TestGateApprovalStoredSpellings(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{GateAttended, "attended"},
		{GateAutopilot, "autopilot"},
	} {
		if c.got != c.want {
			t.Errorf("stored gate-approval spelling = %q, want %q", c.got, c.want)
		}
	}
}

// TestGateApprovalRetiredSpellingsMigrate: every value the three-mode era
// could have stored resolves to one of the two, so a workspace written by
// an older gummi needs no migration of its own. "gates" and "auto" are
// the lossy pair — they auto-crossed design gates and now stop at them —
// and that is the deliberate default change, not an accident.
func TestGateApprovalRetiredSpellingsMigrate(t *testing.T) {
	for in, want := range map[string]string{
		"off": GateAttended, "caller": GateAttended,
		"gates": GateAttended, "auto": GateAttended,
		"full":       GateAutopilot,
		GateAttended: GateAttended, GateAutopilot: GateAutopilot,
		"": "",
	} {
		got, ok := NormalizeGateApproval(in)
		if !ok || got != want {
			t.Errorf("NormalizeGateApproval(%q) = %q, %v; want %q, true", in, got, ok, want)
		}
	}
	if _, ok := NormalizeGateApproval("sometimes"); ok {
		t.Error("an unknown mode was accepted")
	}
}

func TestDerivedPaths(t *testing.T) {
	f := testSession()
	if got, want := f.SpecPath(), ".gummi/specs/FD-042-dark-mode.md"; got != want {
		t.Errorf("SpecPath() = %q, want %q", got, want)
	}
}

func TestStageSuperState(t *testing.T) {
	want := map[Stage]SuperState{
		StageTodo:      SuperTodo,
		StagePlan:      SuperInProgress,
		StageImplement: SuperInProgress,
		StageVerify:    SuperReviewVerify,
		StageDone:      SuperDone,
	}
	if len(want) != len(Stages) {
		t.Fatalf("test table covers %d stages, domain has %d", len(want), len(Stages))
	}
	for s, ss := range want {
		if got := s.SuperState(); got != ss {
			t.Errorf("%s.SuperState() = %q, want %q", s, got, ss)
		}
	}
	if Stage("bogus").Valid() {
		t.Error(`Stage("bogus").Valid() = true, want false`)
	}
}

func TestDeriveTitle(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Dark mode toggle", "Dark mode toggle"},
		{"Add a healthz endpoint. It returns status and version.", "Add a healthz endpoint"},
		{"  spaced   out   words  ", "spaced out words"},
		// an ordinary hand-written one-liner survives whole now: the cap
		// was 60, which cut titles this shape in half (round 3 §3.3).
		{"Support idempotency keys on transfers so retried requests never double-charge the account", "Support idempotency keys on transfers so retried requests never double-charge the account"},
		// past the cap it still truncates on a word boundary, visibly
		{"Support idempotency keys on transfers so retried requests never double-charge the account even when the upstream gateway replays them", "Support idempotency keys on transfers so retried requests never double-charge the account even when…"},
		{"Bump to v1.2.3 across the workspace", "Bump to v1.2.3 across the workspace"},
		{"", ""},
	}
	for _, c := range cases {
		if got := DeriveTitle(c.in); got != c.want {
			t.Errorf("DeriveTitle(%q) = %q, want %q", c.in, got, c.want)
		}
		if len(DeriveTitle(c.in)) > maxTitleLen+len("…") {
			t.Errorf("DeriveTitle(%q) too long: %q", c.in, DeriveTitle(c.in))
		}
	}
}

func TestSplitDescription(t *testing.T) {
	// a short description is its own title with no separate one-liner
	title, oneLiner := SplitDescription("Dark mode toggle")
	if title != "Dark mode toggle" || oneLiner != "" {
		t.Errorf("short desc split = (%q, %q)", title, oneLiner)
	}
	// a long one keeps the full text as the one-liner
	full := "Add a healthz endpoint. It returns status and version for the load balancer."
	title, oneLiner = SplitDescription(full)
	if title != "Add a healthz endpoint" || oneLiner != full {
		t.Errorf("long desc split = (%q, %q)", title, oneLiner)
	}
}

func TestSplitFreeform(t *testing.T) {
	// a single line splits exactly as SplitDescription and seeds nothing
	full := "Add a healthz endpoint. It returns status and version for the load balancer."
	title, oneLiner, seed := SplitFreeform(full)
	if title != "Add a healthz endpoint" || oneLiner != full || seed != "" {
		t.Errorf("single-line split = (%q, %q, %q)", title, oneLiner, seed)
	}

	// more lines: title from the first, the whole text as seed, verbatim
	desc := "Dark mode toggle\n\nRespect the OS preference by default.\nPersist an explicit override in config."
	title, oneLiner, seed = SplitFreeform(desc)
	if title != "Dark mode toggle" || oneLiner != "" {
		t.Errorf("multi-line split = (%q, %q)", title, oneLiner)
	}
	if seed != desc {
		t.Errorf("seed = %q, want the description verbatim", seed)
	}

	// CRLF paste normalizes to plain newlines
	_, _, seed = SplitFreeform("Title line\r\nBody line\r\n")
	if seed != "Title line\nBody line" {
		t.Errorf("CRLF seed = %q", seed)
	}

	// trailing blank lines after the first are not a body
	if _, _, seed := SplitFreeform("Dark mode toggle\n\n  \n"); seed != "" {
		t.Errorf("whitespace-only body seeded %q", seed)
	}
}

// A session's branch names the work, not the sentence that asked for it:
// filler goes, the words are capped, and nothing ends on half a word.
func TestBranchSlug(t *testing.T) {
	cases := []struct{ title, want string }{
		{"Dark mode toggle", "dark-mode-toggle"},
		{"Can we make the workspace load faster?", "make-workspace-load-faster"},
		{"I want to add a CSV export to the stats tab", "add-csv-export-stats-tab"},
		{
			"Creating a new session takes the sentence opening it as the branch name",
			"creating-new-session-takes-sentence",
		},
		{"Don't retry when the token is not valid", "dont-retry-token-not-valid"},
		{"Fix: auth/session bug #42", "fix-auth-session-bug-42"},
		{"Café résumé", "cafe-resume"},
		// nothing but filler, or nothing Latin: Slugify's answer
		{"What is this?", "what-is-this"},
		{"日本語のみ", "session-81ae33d4"},
	}
	for _, c := range cases {
		got, err := BranchSlug(c.title)
		if err != nil || got != c.want {
			t.Errorf("BranchSlug(%q) = %q, %v; want %q", c.title, got, err, c.want)
		}
		if err == nil {
			if verr := ValidateSlug(got); verr != nil {
				t.Errorf("BranchSlug(%q) = %q fails validation: %v", c.title, got, verr)
			}
		}
	}
	if _, err := BranchSlug("!!!"); err == nil {
		t.Error(`BranchSlug("!!!") named a branch`)
	}
}

// A person reads and types a session by its number alone; what kind of session
// it is is said in a word, and an agent is not called a session.
func TestASessionIsNamedByItsNumberAndItsType(t *testing.T) {
	for id, want := range map[SessionID]string{
		"FD-042": "#42", "FF-178": "#178", "GL-1204": "#1204", "": "", "main": "main", "FD-000": "FD-000",
	} {
		if got := id.Ref(); got != want {
			t.Errorf("%q.Ref() = %q, want %q", id, got, want)
		}
	}
	for in, want := range map[string]int{"178": 178, "#178": 178, " 042 ": 42} {
		if n, ok := ParseRef(in); !ok || n != want {
			t.Errorf("ParseRef(%q) = %d, %v; want %d", in, n, ok, want)
		}
	}
	for _, in := range []string{"", "#", "0", "-1", "FD-042", "12a", "1 2", "99999999999999999999"} {
		if n, ok := ParseRef(in); ok {
			t.Errorf("ParseRef(%q) = %d, want it refused", in, n)
		}
	}
	for want, f := range map[string]Session{
		"Feature":  {},
		"Bug":      {Kind: KindBug},
		"Research": {Kind: KindResearch},
		"Goal":     {Kind: KindGoal},
		"Session":  {Kind: KindFreeform},
	} {
		if got := f.TypeName(); got != want {
			t.Errorf("TypeName() = %q, want %q", got, want)
		}
	}
}
