package engine

import (
	"context"
	"testing"
)

// TestRenameCommandRetitlesTheSession: /rename alone says the session's
// name; with a title it retitles the session and keeps the words it was
// opened with.
func TestRenameCommandRetitlesTheSession(t *testing.T) {
	ctx := context.Background()
	ff, e, _, _ := triageSessionTitled(t, false, "", "add spec states")
	say(t, ff, "/rename")
	if out := lastToolOutput(ff); out != `Titled "add spec states".` {
		t.Fatalf("/rename alone says %q", out)
	}
	if err := e.RenameCommand(ctx, ff.id, "Session spec states"); err != nil {
		t.Fatal(err)
	}
	f, err := e.session(ctx, ff.id)
	if err != nil {
		t.Fatal(err)
	}
	if f.Title != "Session spec states" || f.Slug != "session-spec-states" || f.OneLiner != "add spec states" {
		t.Fatalf("the session is %q, slug %q (one-liner %q)", f.Title, f.Slug, f.OneLiner)
	}
	if out := lastToolOutput(ff); out != `Titled "Session spec states".` {
		t.Fatalf("/rename says %q", out)
	}
}

// lastToolOutput is what the session's last tool line on the thread says.
func lastToolOutput(ff *FreeformSession) string {
	tr := ff.Snapshot().Transcript
	for i := len(tr) - 1; i >= 0; i-- {
		if tr[i].Author == AuthorTool {
			return tr[i].ToolOutput
		}
	}
	return ""
}
