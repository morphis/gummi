package threadfold

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
)

// cardLog builds a session's event log one row at a time, in the payload
// shapes the engine writes (persist.go's mirrorEvents, the ask tool, the
// gate and park writers), numbering rows the way Store.Events does.
type sessionLog struct {
	evs []state.SessionEvent
	at  time.Time
}

func newLog() *sessionLog { return &sessionLog{at: time.Date(2026, 9, 1, 9, 0, 0, 0, time.UTC)} }

func (l *sessionLog) add(stage domain.Stage, kind, status string, payload any, output string) *sessionLog {
	l.at = l.at.Add(time.Minute)
	raw, _ := json.Marshal(payload)
	l.evs = append(l.evs, state.SessionEvent{
		Seq: int64(len(l.evs) + 1), Session: "FD-001", Stage: stage, Kind: kind,
		Status: status, At: l.at, Payload: string(raw), Output: output,
	})
	return l
}

// enter and exit write an old workflow session's stage boundaries, in the
// payload shapes it stored them in.
func (l *sessionLog) enter(stage domain.Stage, role, flavor string) *sessionLog {
	return l.add(stage, state.EventStageEnter, "", map[string]string{"role": role, "model": "m-1", "flavor": flavor}, "")
}

func (l *sessionLog) exit(stage domain.Stage, verdict string, credits float64) *sessionLog {
	return l.add(stage, state.EventStageExit, "", map[string]any{"verdict": verdict, "credits": credits}, "")
}

func (l *sessionLog) say(stage domain.Stage, author, content string) *sessionLog {
	return l.add(stage, state.EventMessage, "", MessagePayload{Author: author, Content: content}, "")
}

func (l *sessionLog) tool(stage domain.Stage, label, status, output string) *sessionLog {
	return l.add(stage, state.EventTool, status, state.ToolPayload{Label: label}, output)
}

func (l *sessionLog) decision(stage domain.Stage, id, kind, q string) *sessionLog {
	return l.add(stage, state.EventDecisionOpen, "", state.DecisionPayload{ID: id, Kind: kind, Question: q}, "")
}

func (l *sessionLog) gate(stage domain.Stage, from, to domain.Stage, actor, id string) *sessionLog {
	return l.add(stage, state.EventGate, "", map[string]string{"from": string(from), "to": string(to), "actor": actor, "id": id}, "")
}

func (l *sessionLog) ask(stage domain.Stage, id, q, answer, by string) *sessionLog {
	return l.add(stage, state.EventAsk, "", state.AskPayload{Question: q, Answer: answer, Actor: by, By: by, ID: id}, "")
}

func (l *sessionLog) park(stage domain.Stage, reason, detail string) *sessionLog {
	return l.add(stage, state.EventPark, "", state.ParkPayload{Reason: reason, Detail: detail}, "")
}

// brief says an item in one line, so a scenario's whole thread reads as
// a list a person can check against the TUI's own rendering of it.
func brief(it Item) string {
	switch it.T {
	case ItemMessage:
		return "message " + it.Author + ": " + it.Text
	case ItemYou:
		return "you (" + it.Via + "): " + it.Text
	case ItemTools:
		var calls []string
		for _, c := range it.Tools {
			calls = append(calls, c.Tool+"|"+c.Detail+"|"+c.Status)
		}
		return "tools " + strings.Join(calls, ", ")
	default:
		return string(it.T) + " " + it.Text
	}
}

func TestItems(t *testing.T) {
	plan, impl, verify, open := domain.StagePlan, domain.StageImplement, domain.StageVerify, domain.StageOpen
	tests := []struct {
		name string
		log  *sessionLog
		want []string
	}{
		{
			name: "an old plan, its critique and its gate read as plain lines",
			log: newLog().
				enter(plan, "architect", "stage").
				say(plan, "system", "Design this session.").
				say(plan, "assistant", "The repro holds: `DocPath` is empty.").
				add(plan, state.EventTool, state.StatusOK, state.ToolPayload{Label: "Read  internal/domain/delete.go", Tool: "Read", Detail: "internal/domain/delete.go", MS: 12}, "").
				tool(plan, "Bash  go test ./internal/domain", state.StatusFail, "--- FAIL: TestDelete").
				exit(plan, "", 12.04).
				enter(plan, "reviewer", "critique").
				say(plan, "assistant", "Two findings, both addressed.").
				exit(plan, "pass", 3).
				decision(plan, "g1", "gate", "Approve the design?").
				gate(plan, plan, impl, "user", "g1"),
			want: []string{
				"message gummi: Design this session.",
				"message agent: The repro holds: `DocPath` is empty.",
				`tools Read|internal/domain/delete.go|ok, Bash|go test ./internal/domain|fail`,
				"message agent: Two findings, both addressed.",
			},
		},
		{
			name: "an ask answered, its echo, and a steer",
			log: newLog().
				enter(impl, "implementer", "stage").
				decision(impl, "a1", state.DecisionKindAsk, "Persist where?").
				ask(impl, "a1", "Persist where?", "per-device", state.ActorUser).
				say(impl, "user", "per-device").
				say(impl, "user", "also add a regression test").
				say(impl, "assistant", "Done."),
			want: []string{
				"note you answered “Persist where?” — per-device",
				"you (answer): per-device",
				"you (steered): also add a regression test",
				"message agent: Done.",
			},
		},
		{
			name: "an old verify's checks are tool calls, and its park a note",
			log: newLog().
				enter(verify, "reviewer", "stage").
				tool(verify, "check build: pass", state.StatusOK, "ok  all built").
				tool(verify, "check test: FAIL (exit 1)", state.StatusFail, "--- FAIL: TestX").
				exit(verify, "fail", 4).
				decision(verify, "v1", "verify", "Verify failed on 1 of 2 checks.").
				park(verify, state.ParkReasonNeedsYou, "verify failed"),
			want: []string{
				`tools check build: pass||ok, check test: FAIL (exit 1)||fail`,
				"note parked — verify failed",
			},
		},
		{
			name: "an outstanding Monitor watch reads as watching, not unknown",
			log: newLog().
				enter(impl, "implementer", "stage").
				add(impl, state.EventTool, "", state.ToolPayload{Label: "Monitor  tail -f build.log", Tool: "Monitor", Detail: "tail -f build.log"}, "").
				add(impl, state.EventTool, state.StatusOK, state.ToolPayload{Label: "Read  internal/domain/delete.go", Tool: "Read", Detail: "internal/domain/delete.go"}, ""),
			want: []string{
				`tools Monitor|tail -f build.log|watching, Read|internal/domain/delete.go|ok`,
			},
		},
		{
			name: "a session's own asks and parks are its live conversation's, not the fold's",
			log: newLog().
				decision(open, "a2", state.DecisionKindAsk, "Which one?").
				ask(open, "a2", "Which one?", "the first", state.ActorUser).
				park(open, state.ParkReasonNeedsYou, "the backend went away"),
			want: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			items := Items(tt.log.evs)
			var got []string
			for _, it := range items {
				got = append(got, brief(it))
			}
			if strings.Join(got, "\n") != strings.Join(tt.want, "\n") {
				t.Fatalf("items:\n%s\n\nwant:\n%s", strings.Join(got, "\n"), strings.Join(tt.want, "\n"))
			}
			keys := map[string]bool{}
			for _, it := range items {
				if keys[it.Key] {
					t.Errorf("key %q used twice", it.Key)
				}
				keys[it.Key] = true
			}
		})
	}
}

// TestItemsReadTheStoresOwnLog drives the fold through a real store, so a
// tool call and its separately-appended result arrive as one call with
// its outcome and duration, the way a page reads them.
func TestItemsReadTheStoresOwnLog(t *testing.T) {
	ctx := context.Background()
	store, err := state.OpenStore(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	id, _ := domain.NewID(domain.KindFeature, 7)
	now := time.Now().UTC()
	f := &domain.Session{ID: id, Num: 7, Title: "Thread fold", Slug: "thread-fold", Stage: domain.StageImplement, CreatedAt: now, UpdatedAt: now}
	if err := store.CreateSession(ctx, f); err != nil {
		t.Fatal(err)
	}
	impl := domain.StageImplement
	pl := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	if err := store.AppendEvents(ctx, []state.SessionEvent{
		{Session: id, Stage: impl, Kind: state.EventStageEnter, At: now, Payload: pl(map[string]string{"role": "implementer"})},
		{Session: id, Stage: impl, Kind: state.EventTool, At: now, Payload: pl(state.ToolPayload{Label: "Bash  make test", Tool: "Bash", Detail: "make test", Call: "c1"})},
		{Session: id, Stage: impl, Kind: state.EventToolResult, Status: state.StatusFail, At: now, Output: "exit 2", Payload: pl(state.ToolPayload{Call: "c1", MS: 950})},
	}); err != nil {
		t.Fatal(err)
	}
	evs, err := store.Events(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	items := Items(evs)
	if len(items) != 1 || items[0].T != ItemTools {
		t.Fatalf("items = %+v, want one tool group", items)
	}
	call := items[0].Tools[0]
	if call.Tool != "Bash" || call.Detail != "make test" || call.Status != state.StatusFail || call.MS != 950 || call.Output != "exit 2" {
		t.Errorf("call = %+v, want Bash make test, failed in 950ms with its output", call)
	}
}

// A line a named person typed is headed with their name, and the
// terminal's own lines with none, so a shared workspace never shows one
// person's words under another's name (or under the viewer's own).
func TestAYouLineCarriesWhoTypedIt(t *testing.T) {
	plan := domain.StagePlan
	log := newLog().enter(plan, "architect", "stage").
		add(plan, state.EventMessage, "", MessagePayload{Author: "user", Content: "cover the settings page", By: state.PersonActor("Ana")}, "").
		say(plan, "user", "and the footer")
	var got []string
	for _, it := range Items(log.evs) {
		if it.T == ItemYou {
			got = append(got, it.By+"|"+it.Text)
		}
	}
	if want := []string{"Ana|cover the settings page", "|and the footer"}; strings.Join(got, ";") != strings.Join(want, ";") {
		t.Errorf("you lines = %q, want %q", got, want)
	}
}

// TestItemsCarryAttachments asserts that a you line's attachments (a
// steer's images, mirrored onto the session log) reach the folded item.
func TestItemsCarryAttachments(t *testing.T) {
	plan := domain.StagePlan
	ref := state.AttachmentRef{ID: strings.Repeat("a", 64), Name: "shot.png", MediaType: "image/png", Size: 4096}
	log := newLog().enter(plan, "architect", "stage").
		add(plan, state.EventMessage, "", MessagePayload{Author: "user", Content: "look at this", Images: []state.AttachmentRef{ref}}, "")
	var got []engine.AttachmentRef
	for _, it := range Items(log.evs) {
		if it.T == ItemYou {
			got = it.Attachments
		}
	}
	want := []engine.AttachmentRef{{ID: ref.ID, Name: ref.Name, MediaType: ref.MediaType, Size: ref.Size}}
	if len(got) != 1 || got[0] != want[0] {
		t.Errorf("you line attachments = %+v, want %+v", got, want)
	}
}

// TestToolCallCarriesItsSubagentParent: the fold hands a stored call's
// subagent parent on to the faces.
func TestToolCallCarriesItsSubagentParent(t *testing.T) {
	c := toolCall(state.ToolPayload{Label: "Bash  ls /", Tool: "Bash", Call: "toolu_B", Parent: "toolu_A"}, state.SessionEvent{Status: state.StatusOK})
	if c.Parent != "toolu_A" {
		t.Errorf("folded parent = %q, want toolu_A", c.Parent)
	}
}
