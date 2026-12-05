package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The session exists because a repository that states its rules in AGENTS.md
// was stating them to nobody: the file has to be quoted, not referred to.
func TestRepoInstructionsNoteQuotesTheFile(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "AGENTS.md"), "# Rules\n\nCommit prefixes: see COMMITS.md.\n")

	session := buildRepoInstructionsNote(root)
	if session == "" {
		t.Fatal("a repo with an AGENTS.md produced no instruction session")
	}
	if !strings.Contains(session, "Commit prefixes: see COMMITS.md.") {
		t.Errorf("the session does not carry the file's own words:\n%s", session)
	}
	if !strings.Contains(session, "AGENTS.md") {
		t.Errorf("the session does not name the file it quotes:\n%s", session)
	}
}

// Both entry points are quoted, in a fixed order, so a repo that keeps
// Claude-specific notes beside its agent rules loses neither.
func TestRepoInstructionsNoteQuotesBothEntryPoints(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "AGENTS.md"), "agents-rule\n")
	write(t, filepath.Join(root, "CLAUDE.md"), "claude-rule\n")

	session := buildRepoInstructionsNote(root)
	iAgents := strings.Index(session, "agents-rule")
	iClaude := strings.Index(session, "claude-rule")
	if iAgents < 0 || iClaude < 0 {
		t.Fatalf("a file was dropped from the session:\n%s", session)
	}
	if iAgents > iClaude {
		t.Error("CLAUDE.md was quoted ahead of the file written for this reader")
	}
}

// CONTRIBUTING.md is written for humans opening pull requests. The entry
// points name whatever part of it matters, and quoting it would spend the
// session's budget on process a stage session cannot act on.
func TestRepoInstructionsNoteIgnoresContributing(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "CONTRIBUTING.md"), "how to file an issue\n")

	if session := buildRepoInstructionsNote(root); session != "" {
		t.Errorf("CONTRIBUTING.md alone produced a session:\n%s", session)
	}
}

// A repo that states nothing yields nothing: the session opens exactly as
// it did before the session existed.
func TestRepoInstructionsNoteEmptyWithoutFiles(t *testing.T) {
	if session := buildRepoInstructionsNote(t.TempDir()); session != "" {
		t.Errorf("a repo with no instruction files produced a session:\n%s", session)
	}
	if session := buildRepoInstructionsNote(""); session != "" {
		t.Errorf("an empty root produced a session:\n%s", session)
	}
}

// A long file is cut at a line boundary and says so — a rules document
// truncated mid-sentence can state the opposite of the rule.
func TestRepoInstructionsNoteTruncatesAtALineBoundary(t *testing.T) {
	root := t.TempDir()
	var b strings.Builder
	for i := 0; b.Len() < maxRepoInstructionFile*2; i++ {
		b.WriteString("never commit generated files by hand\n")
	}
	write(t, filepath.Join(root, "AGENTS.md"), b.String())

	session := buildRepoInstructionsNote(root)
	if len(session) > maxRepoInstructions+1024 {
		t.Errorf("session is %d bytes, past its budget", len(session))
	}
	if !strings.Contains(session, "continues — open it in the workspace") {
		t.Errorf("a truncated session does not say it was cut:\n%s", session[len(session)-300:])
	}
	body := session[strings.Index(session, "--- AGENTS.md ---"):]
	if strings.Contains(body, "never commit generated files by han\n") {
		t.Error("the session cut a rule mid-line")
	}
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}
