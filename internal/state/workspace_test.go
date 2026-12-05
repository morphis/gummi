package state

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInitHonoursGummiDir(t *testing.T) {
	ws := t.TempDir()
	custom := filepath.Join(t.TempDir(), "elsewhere")
	t.Setenv("GUMMI_DIR", custom)
	w, err := Init(ws)
	if err != nil {
		t.Fatalf("Init with GUMMI_DIR: %v", err)
	}
	if w.GummiDir() != custom {
		t.Fatalf("GummiDir = %q, want %q", w.GummiDir(), custom)
	}
	for _, p := range []string{w.StateDir(), w.SeqFile()} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(ws, ".gummi")); !os.IsNotExist(err) {
		t.Errorf("a .gummi was created under the workspace root despite GUMMI_DIR: %v", err)
	}
	if _, err := Open(ws); err != nil {
		t.Errorf("Open with GUMMI_DIR: %v", err)
	}
}

// EventsFile lives inside the state dir, so the gitignore rules on
// state/ keep it out of commits.
func TestEventsFilePath(t *testing.T) {
	w := Workspace{Root: "/repo"}
	if got, want := w.EventsFile(), "/repo/.gummi/state/events.jsonl"; got != want {
		t.Fatalf("EventsFile = %q, want %q", got, want)
	}
}
