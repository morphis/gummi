package domain

// Bugs were the second kind of work item (KindBug), now retired: a bug
// left in an old database is read and shown, never run. Its severity is
// still read off the row and drawn as a badge.

// Severity ranks a bug's impact. Empty means the source did not classify it.
type Severity string

const (
	SeverityCritical Severity = "critical"
	SeverityHigh     Severity = "high"
	SeverityMedium   Severity = "medium"
	SeverityLow      Severity = "low"
)
