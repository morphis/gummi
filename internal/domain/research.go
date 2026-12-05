package domain

// Research sessions were the third kind of work item (KindResearch), now
// retired: one left in an old database is read and shown, never run. Its
// mode is still read off the row.

// ResearchMode selects which contract a research session runs under. It is a
// mode rather than a fifth Kind because everything structural about the
// two is identical — no branch, no worktree, the scratch tree, the
// read-only build stage, the agent-free document verify, the decompose
// gate — and a kind buys only an ID prefix at the cost of a
// `== KindResearch` site in every one of those places. What differs is
// the contract: which sections the document carries, which of them the
// gates demand, what the stages are told to do, and what the slices mint.
//
// The empty mode is the survey — the original research session — so every
// row written before diagnosis existed reads correctly with no backfill.
type ResearchMode string

const (
	// ModeSurvey is question-driven: an open ask, grounded into findings
	// and a recommended direction, decomposing into features to build.
	ModeSurvey ResearchMode = ""
	// ModeDiagnosis is symptom-driven: something already behaves wrong,
	// and the work is to explain WHY before anything is fixed. It differs
	// from a bug session in the two ways that matter — it never writes a
	// fix, and it may find more than one cause — and from a survey in
	// that its evidence is a reproduction rather than a reading, and its
	// slices mint bugs rather than features.
	ModeDiagnosis ResearchMode = "diagnosis"
)

// Valid reports whether m is a storable research mode.
func (m ResearchMode) Valid() bool { return m == ModeSurvey || m == ModeDiagnosis }

// String names the mode for a reader. The survey's name is "research",
// not "survey": that is what every existing surface, template and CLI
// verb already calls it, and renaming the default to make the pair
// symmetric would rename the thing people already use.
func (m ResearchMode) String() string {
	if m == ModeDiagnosis {
		return "diagnosis"
	}
	return "research"
}

// IsDiagnosis reports whether f is a research session running the diagnosis
// contract. Every caller that only cares "is this read-only, branchless
// research?" keeps asking about the Kind; this is for the ones that
// choose a contract.
func (f *Session) IsDiagnosis() bool {
	return f.kind() == KindResearch && f.Mode == ModeDiagnosis
}
