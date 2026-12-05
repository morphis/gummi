package domain

// Stage is where a stored session stands. A session (KindFreeform) holds
// StageOpen from mint until it closes at StageDone, and nothing moves it
// anywhere else. The other stages are the retired workflow's: a row of a
// retired kind left in an old database may still hold one, and its log
// may still name them, so they still parse — but nothing runs a session
// through them, and nothing draws them.
type Stage string

const (
	// StageTodo, StagePlan, StageImplement and StageVerify are the
	// retired workflow's stages, kept so an old row loads.
	StageTodo      Stage = "todo"
	StagePlan      Stage = "plan"
	StageImplement Stage = "implement"
	StageVerify    Stage = "verify"
	// StageDone is a closed session's: done with, whatever it was.
	StageDone Stage = "done"
	// StageOpen is a session's for its whole working life, from mint
	// until it closes at StageDone.
	StageOpen Stage = "open"
)

// Valid reports whether s is a stage a stored session may hold: StageOpen,
// StageDone, or one an old row of a retired kind was left at.
func (s Stage) Valid() bool {
	switch s {
	case StageOpen, StageDone, StageTodo, StagePlan, StageImplement, StageVerify:
		return true
	}
	return false
}
