package domain

import (
	"crypto/sha1" // #nosec G505 -- names a slug, secures nothing
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/morphis/gummi/internal/gummidir"
)

// Gate approval modes: who crossed a workflow session's gates — a person at
// each one (GateAttended, also the empty default) or nobody until the
// branch was verified (GateAutopilot). Workflow sessions are retired; the
// spellings survive because a legacy session's log still records its mode
// changes, and the thread renders them (threadfold.ModeLine).
const (
	GateAttended  = "attended"
	GateAutopilot = "autopilot"
)

// NormalizeGateApproval resolves a gate-approval mode as given by a
// caller (CLI flag, MCP tool argument, a persisted row written by an
// older version) to its canonical stored form, reporting false when s is
// not a recognized mode or alias. It is the ONE place a retired spelling
// is resolved, which is what lets the three-mode era migrate without a
// separate migration: every old value has an unambiguous new meaning.
//
// "off" and "caller" were "stop at every gate", which is attended.
// "gates" and "auto" were "cross design gates but stop for a question";
// they map to attended too, and that is the one place this collapse
// loses something — a session stored at "gates" will now stop where it used
// to walk. That is the deliberate default change, not an accident of the
// mapping. "full" was "stop at nothing until the branch is verified",
// which is autopilot exactly.
//
// "" passes through unchanged — the empty string carries no default
// here; the caller decides what empty means for it.
func NormalizeGateApproval(s string) (string, bool) {
	switch s {
	case "":
		return "", true
	case "off", "caller", "gates", "auto", GateAttended:
		return GateAttended, true
	case "full", GateAutopilot:
		return GateAutopilot, true
	default:
		return "", false
	}
}

// Kind distinguishes the units of work gummi has tracked. Every session
// gummi makes now is KindFreeform; the other kinds are retired workflow
// kinds, read from an old database and shown, never run. An empty Kind
// reads as a feature, so rows written before bugs existed need no
// backfill.
type Kind string

const (
	// KindFeature is design-driven work: brainstorm → spec → plan → …
	KindFeature Kind = "feature"
	// KindBug is diagnosis-driven work: triage → diagnose → fix → …
	KindBug Kind = "bug"
	// KindResearch is question-driven work on the shared graph: the
	// design stage shapes the research question and direction, the build
	// stage surveys and writes the document up. It is a third kind with
	// a dedicated artifact home and no quick one-pass route.
	KindResearch Kind = "research"
	// KindFreeform is the session: a coding agent's conversation in the
	// workspace (DESIGN §29, §30), the one kind gummi makes and runs. It
	// gets an id, an envelope and a thread, and none of the retired
	// graph: no stages, no gates. It holds StageOpen from mint until it
	// closes at StageDone.
	KindFreeform Kind = "freeform"
	// KindGoal is outcome-driven work: a session whose work is other sessions.
	// The design stage agrees the objective and what "done" means; the
	// build stage is conducted rather than written — the goal's sessions run
	// on a shared goal branch and land there one commit each — and verify
	// checks the combined branch. It walks the same graph as every kind.
	KindGoal Kind = "goal"
)

// prefix is the ID prefix for a kind: FD for features, BG for bugs,
// RS for research.
func (k Kind) prefix() string {
	switch k {
	case KindBug:
		return "BG"
	case KindResearch:
		return "RS"
	case KindGoal:
		return "GL"
	case KindFreeform:
		return "FF"
	}
	return "FD" // KindFeature and the empty default
}

// ArtifactNoun names the design artifact this kind of work item carries,
// in the word the rest of that kind uses for it: a bug's report, a
// research session's research document, a feature's spec. It lives here,
// rather than in whichever package needs it, because both the agent's
// stage kickoff and every surface the reader sees must call the document
// the same thing — a document renamed between the instruction sent to
// the agent and the line the reader opens it from is the same defect in
// two places (BG-079, BG-081).
//
// The default is deliberately the feature wording rather than a generic
// one: "spec" is what a feature session's own template, gates and hints
// say, and a neutral word here would make every one of those surfaces
// disagree with the artifact itself.
func (k Kind) ArtifactNoun() string {
	switch k {
	case KindBug:
		return "bug report"
	case KindResearch:
		return "research document"
	case KindFreeform:
		// The one kind with no artifact: a freeform session's record is its
		// thread, so there is no document for a surface to name or for a
		// stage to be told to go and read. Empty is the answer, not an
		// oversight — see TestArtifactNounNamesEveryKind, which pins the
		// exception rather than letting a new kind silently inherit
		// "spec".
		return ""
	case KindGoal:
		return "goal doc"
	}
	return "spec" // KindFeature and the empty default
}

// Valid reports whether k is a recognized kind (empty is not — callers
// that accept a default normalize it before validating).
func (k Kind) Valid() bool {
	return k == KindFeature || k == KindBug || k == KindResearch ||
		k == KindGoal || k == KindFreeform
}

// FeatureID is a work item's identifier, e.g. "FD-042" (feature),
// "BG-007" (bug), "RS-003" (research), "GL-004" (goal), or "FF-012"
// (freeform). IDs are minted from the
// monotonic counter in .gummi/seq — shared across kinds, so numbers
// never collide — and zero-padded to three digits.
type SessionID string

var sessionIDRe = regexp.MustCompile(`^(FD|BG|RS|GL|FF)-[0-9]{3,}$`)

// Kind reports the work kind an ID's prefix encodes.
func (id SessionID) Kind() Kind {
	switch {
	case strings.HasPrefix(string(id), "BG-"):
		return KindBug
	case strings.HasPrefix(string(id), "RS-"):
		return KindResearch
	case strings.HasPrefix(string(id), "GL-"):
		return KindGoal
	case strings.HasPrefix(string(id), "FF-"):
		return KindFreeform
	default:
		return KindFeature
	}
}

// Num is the sequence number an ID carries, 0 when it carries none. It is
// the whole of a session's identity to a person: numbers are minted from one
// counter across kinds, so no two sessions share one.
func (id SessionID) Num() int {
	_, digits, ok := strings.Cut(string(id), "-")
	if !ok {
		return 0
	}
	n, err := strconv.Atoi(digits)
	if err != nil || n < 1 {
		return 0
	}
	return n
}

// Ref is how a session is named where a person reads it: its number alone,
// "#178". What kind of session it is belongs beside its title (TypeName), not
// in a code in front of its number. An ID with no number reads as itself.
//
// Never write a Ref into anything bound for a forge — a commit message, a
// pull request — where "#178" names somebody else's issue.
func (id SessionID) Ref() string {
	n := id.Num()
	if n == 0 {
		return string(id)
	}
	return "#" + strconv.Itoa(n)
}

// ParseRef reads a session's number as a person types it: "178" or "#178".
// It is the typed half of Ref; a canonical ID still goes through
// ParseFeatureID.
func ParseRef(s string) (int, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if s == "" || len(s) > 9 {
		return 0, false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	return n, err == nil && n >= 1
}

// NewID builds the canonical ID for kind and sequence number n (n >= 1).
func NewID(kind Kind, n int) (SessionID, error) {
	if n < 1 {
		return "", fmt.Errorf("work item number must be >= 1, got %d", n)
	}
	return SessionID(fmt.Sprintf("%s-%03d", kind.prefix(), n)), nil
}

// ParseFeatureID validates s as a canonical work-item ID (feature, bug,
// research, or goal).
func ParseSessionID(s string) (SessionID, error) {
	if !sessionIDRe.MatchString(s) {
		return "", fmt.Errorf("invalid work item ID %q (want FD-NNN, BG-NNN, RS-NNN, GL-NNN, or FF-NNN)", s)
	}
	return SessionID(s), nil
}

// Budget is a session's spend envelope in credits (1 credit = $0.01):
// one pool its conversation draws from until it runs dry and the person
// is offered a top-up. See Remaining and RaisedEnvelope (plan.go) for the
// budget math.
type Budget struct {
	Envelope int // credits allotted for the whole session; 0 = no cap
}

// Spend is a session's metered cost, accumulated across its agent
// conversations. Credits meter Copilot-hosted usage; tokens meter BYOK
// (each convertible to display dollars in a later milestone).
// EstimatedCredits is the portion of Credits that was derived from token
// counts (a usage event that carried no provider-reported cost) rather
// than metered by the provider — displays label such figures as estimates
// instead of presenting them as real cost.
type Spend struct {
	Credits          float64
	EstimatedCredits float64 // token-derived subset of Credits
	InputTokens      int64
	OutputTokens     int64

	// Decompose* are the part of Credits/InputTokens/OutputTokens a
	// research session's decompose pass spent, read back from rows written
	// before decomposition was retired; nothing books them any more.
	DecomposeCredits      float64
	DecomposeInputTokens  int64
	DecomposeOutputTokens int64
}

// Add accumulates another usage sample.
func (s *Spend) Add(credits float64, in, out int64) {
	s.Credits += credits
	s.InputTokens += in
	s.OutputTokens += out
}

// Estimated reports whether any of the credit figure is token-derived
// rather than provider-metered.
func (s Spend) Estimated() bool { return s.EstimatedCredits > 0 }

// Zero reports whether nothing has been metered.
func (s Spend) Zero() bool {
	return s.Credits == 0 && s.InputTokens == 0 && s.OutputTokens == 0
}

// Session is one unit of work in the workspace: a freeform session, or the
// read-only row of a retired workflow kind.
type Session struct {
	ID   SessionID
	Num  int  // numeric part of ID, unique
	Kind Kind // freeform for every session gummi makes; feature (the empty default), bug, research or goal on an old row
	// Mode refines KindResearch into the survey (empty) or the diagnosis
	// contract — see ResearchMode. Always empty for every other kind:
	// nothing else has a second contract to choose between, and a mode
	// stored on a feature would be a value readers have to ignore.
	Mode     ResearchMode
	Title    string // human title, free text
	OneLiner string // short description from the creation form
	Slug     string // allowlist-sanitized Slugify(Title); a retired kind's artifact path reads it
	Stage    Stage
	// SessionBackend and SessionModel are the agent and model a session's
	// conversation runs on, chosen by the person (DESIGN §19.8, §29.8).
	// Both empty means the workspace's default agent and model. A retired
	// workflow row never carries either, and Validate refuses one that
	// does.
	SessionBackend string
	SessionModel   string
	// ParentID is the session (a freeform session) this one belongs to: an
	// old hidden child's (Child), or a legacy row created under the retired
	// delegation. Empty for every other session.
	ParentID SessionID
	// Child marks a session's hidden child: a workflow step's session, or an
	// old crew's (ChildLink). Zero on every session a person works.
	Child  ChildLink
	Budget Budget
	Spend  Spend // metered cost across the session's conversations
	// ExternalRef ties a bug back to its source (e.g. a GitHub issue URL),
	// so re-ingesting the same source skips items already imported. Empty
	// for manually created features and bugs.
	ExternalRef string
	// Severity is the bug's impact level; empty for features and
	// unclassified bugs. It is a bug-only field (features created through
	// normal channels never carry one) but lives on the session so the workspace
	// can badge and sort by it without a join.
	Severity  Severity
	CreatedAt time.Time
	UpdatedAt time.Time
	// VerifiedAt is stamped when the item's verify gate passes and its
	// branch becomes ready to land — the headless driver's stop-at-verified
	// terminal state (DESIGN §12). Zero until then. Distinct from reaching
	// StageDone, which a merge sets: a verified branch is ready to land, not
	// yet landed.
	VerifiedAt time.Time
	// HandedOffAt is stamped when someone ends a session WITHOUT landing it:
	// the session moves to done and its branch stays where it is, theirs to
	// push, PR, cherry-pick or sit on. Zero on every other session.
	//
	// It is one stored fact rather than an ending enum because the other
	// endings already have their own records: a local landing is
	// LandedSHA, a PR landing is PullRequest plus whatever main says, and
	// a session that was simply dropped carries none of the three. Together
	// they answer "how did this end" for any done session, which is the
	// question a done session could not answer at all while Done and "the
	// squash merge happened" were the same event.
	HandedOffAt time.Time
	// LandedSHA is the squash commit SquashMerge created when this
	// feature's branch actually landed on main, persisted at merge time.
	// Empty until gummi performs that merge. It is the lineage record
	// Landed's squash route tests ancestry against, so a branch whose
	// content merely coincides with main by some other route (a sibling
	// session, a cherry-pick, an independently identical fix) is never
	// misread as landed.
	LandedSHA string
	// FoundBy names the SESSION this one was filed from — provenance, not
	// dependency: nothing about it blocks, schedules or orders work.
	//
	// A finished session's follow-up is filed from it, and it means exactly
	// that — this came out of that.
	FoundBy SessionID
}

// kind returns the feature's kind, treating the empty default as a
// feature so items predating bugs read correctly.
func (f *Session) kind() Kind {
	switch f.Kind {
	case KindBug:
		return KindBug
	case KindResearch:
		return KindResearch
	case KindGoal:
		return KindGoal
	case KindFreeform:
		return KindFreeform
	default:
		return KindFeature
	}
}

// IsFreeform reports whether the session is a freeform session: one that is not
// in the workflow at all (KindFreeform). It is the question every graph
// reader asks before assuming a session has a stage to advance, and every
// artifact reader asks before assuming there is a document.
func (f *Session) IsFreeform() bool { return f.kind() == KindFreeform }

// TypeName is what kind of session this is in a person's words, said beside
// its title on every face: Feature, Bug, Research, Goal or Session.
// It is not Kind: a session is never called "freeform" where a person
// reads.
func (f *Session) TypeName() string {
	switch f.kind() {
	case KindBug:
		return "Bug"
	case KindResearch:
		return "Research"
	case KindGoal:
		return "Goal"
	case KindFreeform:
		return "Session"
	}
	return "Feature"
}

// nameWidth is how much of a title a sentence about a session carries.
const nameWidth = 40

// Name is how a sentence names a session where a person reads it: its title
// in quotes, cut to nameWidth. A person recognises a session by what it is
// about; its number (Ref) is for typing one and for the session's own head,
// and is only what Name falls back to for a session with no title.
func (f *Session) Name() string {
	t := strings.Join(strings.Fields(f.Title), " ")
	if t == "" {
		return f.ID.Ref()
	}
	if r := []rune(t); len(r) > nameWidth {
		t = strings.TrimRight(string(r[:nameWidth-1]), " ") + "…"
	}
	return "“" + t + "”"
}

// ShortRev is a commit id cut to the length a sentence quotes it at.
func ShortRev(rev string) string {
	if len(rev) > 7 {
		return rev[:7]
	}
	return rev
}

// HandedOff reports whether the session was ended by hand-off — closed with
// its branch deliberately left unlanded. It is the predicate every
// surface asks (the workspace badge, the clean-up refusal, Advance's fourth
// skip), phrased once so none of them tests the timestamp by hand.
func (f *Session) HandedOff() bool { return !f.HandedOffAt.IsZero() }

// Ending names how a session left gummi. It is the one word every surface
// uses for that — the workspace badge, `gummi status`, `status --json`, the
// session's own closing block — so that a reader never has to combine flags
// to name one fact.
//
// It is derived, never stored: each ending already has its own record
// (LandedSHA, HandedOffAt), and a second field naming what
// those two already say is a field that can disagree with them.
type Ending string

const (
	// EndingLanded: the branch reached the base branch — gummi's own
	// squash merge, or any other route that put the work there.
	EndingLanded Ending = "landed"
	// EndingHandedOff: closed with the branch deliberately kept.
	EndingHandedOff Ending = "handed_off"
	// EndingNone: the session has not ended. Every open session, and a done session
	// whose ending predates the records above.
	EndingNone Ending = ""
)

// Ending reports how the session ended.
//
// landedOnBase is the one fact the record cannot hold on its own: a
// branch that reached the base branch by a route gummi did not perform —
// a merged PR, a hand merge, a cherry-pick — leaves no LandedSHA, because
// nothing here did the merging. Callers holding that answer (the workspace
// row, `status`) pass it; callers that only have the record pass false
// and get the ending the session can prove.
//
// The order is the workspace's own badge order, so no two surfaces resolve a
// session carrying more than one stamp differently.
func (f *Session) Ending(landedOnBase bool) Ending {
	switch {
	case landedOnBase || f.LandedSHA != "":
		return EndingLanded
	case f.HandedOff():
		return EndingHandedOff
	}
	return EndingNone
}

// SpecPath is the feature's spec file relative to the repo root:
// .gummi/specs/FD-042-slug.md.
func (f *Session) SpecPath() string {
	return path.Join(".gummi", "specs", string(f.ID)+"-"+f.Slug+".md")
}

// ArtifactPath is a retired workflow row's durable design artifact,
// relative to the workspace root: a feature's spec (.gummi/specs/…), a
// bug's report (.gummi/bugs/…), or a research item's artifact
// (.gummi/research/…). A session has none and reads "".
func (f *Session) ArtifactPath() string {
	switch f.kind() {
	case KindBug:
		return path.Join(".gummi", "bugs", string(f.ID)+"-"+f.Slug+".md")
	case KindResearch:
		return path.Join(".gummi", "research", string(f.ID)+"-"+f.Slug+".md")
	case KindGoal:
		return path.Join(".gummi", "goals", string(f.ID)+"-"+f.Slug+".md")
	case KindFreeform:
		// No artifact, so no path: a freeform session's record is its thread
		// (ArtifactNoun says the same). Callers that would read or write
		// one must ask IsFreeform first rather than joining this onto a
		// root and landing on the directory itself.
		return ""
	default:
		return f.SpecPath()
	}
}

// ArtifactFile resolves the session's artifact under root, reporting false
// when the session has none.
//
// EVERY caller that would read, write or REMOVE the artifact must go
// through this rather than joining ArtifactPath onto a root itself. A
// freeform session's ArtifactPath is empty (its record is its thread), and
// filepath.Join(root, "") is root — so the bare join turns "this session has
// no document" into "operate on the whole workspace". A pty drive of a
// freeform session found it the expensive way: deleting one ran
// os.RemoveAll over the repository.
func (f *Session) ArtifactFile(root string) (string, bool) {
	p := f.ArtifactPath()
	if p == "" {
		return "", false
	}
	return gummidir.FromRel(root, p), true
}

// Validate checks the invariants every stored feature must satisfy.
func (f *Session) Validate() error {
	if _, err := ParseSessionID(string(f.ID)); err != nil {
		return err
	}
	if f.Kind != "" && !f.Kind.Valid() {
		return fmt.Errorf("feature %s: unknown kind %q", f.ID, f.Kind)
	}
	want, err := NewID(f.kind(), f.Num)
	if err != nil {
		return fmt.Errorf("feature %s: %w", f.ID, err)
	}
	if want != f.ID {
		return fmt.Errorf("feature %s: ID %s does not match kind %s / number %d", f.ID, f.ID, f.kind(), f.Num)
	}
	if strings.TrimSpace(f.Title) == "" {
		return fmt.Errorf("feature %s: title is empty", f.ID)
	}
	if err := ValidateSlug(f.Slug); err != nil {
		return fmt.Errorf("feature %s: %w", f.ID, err)
	}
	if !f.Stage.Valid() {
		return fmt.Errorf("feature %s: unknown stage %q", f.ID, f.Stage)
	}
	// StageOpen and KindFreeform imply each other, and storing one
	// without the other is what a session half-way between the graph and
	// outside it would look like. A freeform session holds StageOpen until
	// it closes at StageDone; nothing else may hold StageOpen at all,
	// because a workflow stage with no outgoing edge would park a session in
	// the graph with nothing able to move it.
	if f.kind() == KindFreeform && f.Stage != StageOpen && f.Stage != StageDone {
		return fmt.Errorf("feature %s: a freeform session is at %s or %s, never %q", f.ID, StageOpen, StageDone, f.Stage)
	}
	if f.Stage == StageOpen && f.kind() != KindFreeform {
		return fmt.Errorf("feature %s: stage %s is a freeform session's, not a %s's", f.ID, StageOpen, f.kind())
	}
	if (f.SessionBackend != "" || f.SessionModel != "") && f.kind() != KindFreeform {
		return fmt.Errorf("feature %s: a %s takes its agents from its profile, not a session model", f.ID, f.kind())
	}
	if f.Budget.Envelope < 0 {
		return fmt.Errorf("feature %s: negative budget", f.ID)
	}
	if !f.Mode.Valid() {
		return fmt.Errorf("feature %s: unknown research mode %q", f.ID, f.Mode)
	}
	// A mode on anything but a research session is a mint that lost track of
	// what it was making. Refuse it here rather than storing a field the
	// reader of a feature or a bug has to know to ignore.
	if f.Mode != ModeSurvey && f.kind() != KindResearch {
		return fmt.Errorf("feature %s: research mode %q on a %s session", f.ID, f.Mode, f.kind())
	}
	if err := f.validateParent(); err != nil {
		return err
	}
	if f.FoundBy != "" {
		// Any session id: the field means "this came out of that" (its doc
		// comment above).
		if _, err := ParseSessionID(string(f.FoundBy)); err != nil {
			return fmt.Errorf("feature %s: found-by %q is not a session id", f.ID, f.FoundBy)
		}
		// Filed from itself is a mint that lost track of its parent, and
		// it would read as a session that is its own provenance.
		if f.FoundBy == f.ID {
			return fmt.Errorf("feature %s: found-by names the session itself", f.ID)
		}
	}
	return nil
}

const maxSlugLen = 40

// maxTitleLen bounds a derived session title so a long description doesn't
// become the whole title (the full text is kept in OneLiner).
//
// It was 60, which is under a git subject line and well under what people
// actually type. The new-session dialog says "Describe it. The first line is
// the title", and round 3 typed a perfectly ordinary 64-character bug
// title under that promise — "ledger sum -category food reports nothing
// when the file says Food" — and got it cut, ellipsis and all, into the
// features row, the workspace, the session header, the notices, and the H1 of the
// committed bug report, which then quoted the full title two lines below
// its own mangled heading. The cut is permanent and there is no way to
// decline it.
//
// 100 covers a hand-written one-liner (git's own soft subject limit is 50,
// GitHub issue titles routinely run past 80) while still bounding someone
// who pastes a paragraph into the first line. The BRANCH name is not
// affected either way: maxSlugLen caps that separately at 40.
const maxTitleLen = 100

// DeriveTitle reduces a free-text description to a concise session title:
// its first sentence, or the first maxTitleLen characters on a word
// boundary if that runs long, whichever is shorter. The full description
// is preserved separately (a feature's OneLiner). A short description is
// returned unchanged, so it is its own title with no OneLiner needed
// (SplitDescription reports when the two differ).
func DeriveTitle(desc string) string {
	desc = strings.TrimSpace(strings.Join(strings.Fields(desc), " "))
	if desc == "" {
		return ""
	}
	// first sentence: cut at the first ., !, or ? followed by space or end
	if i := firstSentenceEnd(desc); i > 0 && i < len(desc) {
		desc = strings.TrimRight(strings.TrimSpace(desc[:i]), ".!?")
	}
	if len(desc) <= maxTitleLen {
		return desc
	}
	// too long: truncate on a word boundary within the budget, adding an
	// ellipsis so the cut is visible
	cut := desc[:maxTitleLen]
	if sp := strings.LastIndexByte(cut, ' '); sp > maxTitleLen/2 {
		cut = cut[:sp]
	}
	return strings.TrimRight(cut, " ,;:-") + "…"
}

// SplitDescription derives a session title and reports the full description
// as a one-liner only when it carries more than the title does — so a
// short, single-sentence description isn't stored twice.
func SplitDescription(desc string) (title, oneLiner string) {
	desc = strings.TrimSpace(strings.Join(strings.Fields(desc), " "))
	title = DeriveTitle(desc)
	if title != desc {
		oneLiner = desc
	}
	return title, oneLiner
}

// SplitFreeform splits a free-form, possibly multi-line description
// into a session title, a session one-liner, and a draft seed. The title and
// one-liner derive from the first non-blank line exactly as
// SplitDescription derives them from a single-line description. When
// the description carries anything beyond that line, the full text —
// verbatim, newlines intact — is returned as seed so creation can
// pre-fill the draft's Problem section: the session stores only
// line-sized text, the paragraphs live in the artifact.
func SplitFreeform(desc string) (title, oneLiner, seed string) {
	desc = strings.ReplaceAll(desc, "\r\n", "\n")
	desc = strings.ReplaceAll(desc, "\r", "\n")
	desc = strings.TrimSpace(desc)
	first, rest, _ := strings.Cut(desc, "\n")
	title, oneLiner = SplitDescription(first)
	if strings.TrimSpace(rest) != "" {
		seed = desc
	}
	return title, oneLiner, seed
}

// firstSentenceEnd returns the index just past the first sentence
// terminator (., !, ?) that is followed by whitespace or the string end,
// or -1 when there is none. A terminator glued to the next character
// (a decimal, a version, "e.g.") does not end the sentence.
func firstSentenceEnd(s string) int {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '.', '!', '?':
			if i+1 == len(s) || s[i+1] == ' ' {
				return i + 1
			}
		}
	}
	return -1
}

var (
	slugRe      = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	nonSlugRune = regexp.MustCompile(`[^a-z0-9]+`)
)

// Slugify derives a filename-safe slug from a session's title: lowercase,
// [a-z0-9-] only, single dashes, max 40 chars.
//
// Latin letters with marks fold to their plain letters ("Café résumé" is
// cafe-resume, not caf-r-sum). A title written in a script with no such
// folding (Cyrillic, CJK, …) still slugs: "session-" and a short hash of
// the title. Only a title with no letter or digit in any script is an
// error — there is nothing in "!!!" to name one after.
func Slugify(title string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(title))
	s = foldMarks(s)
	s = nonSlugRune.ReplaceAllString(s, "-")
	s = cutSlug(strings.Trim(s, "-"), maxSlugLen)
	if s == "" {
		if !strings.ContainsFunc(title, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
			return "", fmt.Errorf("title %q yields an empty slug; use at least one letter or digit", title)
		}
		sum := sha1.Sum([]byte(strings.TrimSpace(title))) // #nosec G401 -- a name, not a secret
		return "session-" + hex.EncodeToString(sum[:4]), nil
	}
	return s, nil
}

// cutSlug cuts s to max bytes, at the last dash when the cut would land
// inside a word and that dash keeps at least half of s, so a slug does
// not end on half a word ("…-the-sentenc").
func cutSlug(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := s[:max]
	if s[max] != '-' {
		if i := strings.LastIndexByte(cut, '-'); i > max/2 {
			cut = cut[:i]
		}
	}
	return strings.Trim(cut, "-")
}

// markFolds are the Latin letters with marks (and the ligatures) a title
// is likely to carry, as the plain letters a slug keeps.
var markFolds = strings.NewReplacer(
	"à", "a", "á", "a", "â", "a", "ã", "a", "ä", "a", "å", "a", "ā", "a", "ă", "a", "ą", "a",
	"ç", "c", "ć", "c", "č", "c", "ĉ", "c", "ċ", "c",
	"ď", "d", "đ", "d", "ð", "d",
	"è", "e", "é", "e", "ê", "e", "ë", "e", "ē", "e", "ė", "e", "ę", "e", "ě", "e",
	"ğ", "g", "ģ", "g", "ĝ", "g",
	"ì", "i", "í", "i", "î", "i", "ï", "i", "ī", "i", "į", "i", "ı", "i",
	"ķ", "k", "ł", "l", "ľ", "l", "ļ", "l", "ĺ", "l",
	"ñ", "n", "ń", "n", "ň", "n", "ņ", "n",
	"ò", "o", "ó", "o", "ô", "o", "õ", "o", "ö", "o", "ø", "o", "ō", "o", "ő", "o",
	"ŕ", "r", "ř", "r", "ś", "s", "š", "s", "ş", "s", "ș", "s", "ß", "ss",
	"ť", "t", "ţ", "t", "ț", "t", "þ", "th",
	"ù", "u", "ú", "u", "û", "u", "ü", "u", "ū", "u", "ů", "u", "ű", "u", "ų", "u",
	"ý", "y", "ÿ", "y", "ź", "z", "ż", "z", "ž", "z",
	"æ", "ae", "œ", "oe",
)

func foldMarks(s string) string { return markFolds.Replace(s) }

// ValidateSlug enforces the slug allowlist ([a-z0-9] with single
// dashes). Everything that reaches a file name must pass this.
func ValidateSlug(s string) error {
	if s == "" {
		return fmt.Errorf("slug is empty")
	}
	if len(s) > maxSlugLen {
		return fmt.Errorf("slug %q exceeds %d chars", s, maxSlugLen)
	}
	if !slugRe.MatchString(s) {
		return fmt.Errorf("slug %q contains characters outside [a-z0-9-]", s)
	}
	return nil
}
