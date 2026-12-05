package webapi

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/charmbracelet/x/exp/golden"
)

var at = time.Date(2026, 9, 27, 9, 12, 0, 0, time.UTC)

func marshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(b, '\n')
}

// The page reads these field names; a rename is a broken page, so it has
// to show up here as a golden diff first.
func TestWorkspaceShape(t *testing.T) {
	golden.RequireEqual(t, marshal(t, Workspace{
		Repo:    "gummi",
		Name:    "east",
		Today:   Today{Spent: 41.5},
		Counts:  Counts{Needs: 1, Running: 1},
		Viewers: []Viewer{{Person: "Simon", Device: "iPhone · Safari", DeviceID: "a1b2c3d4", Since: at}},
		Rows: []Row{
			{
				ID: "FF-012", Kind: "freeform", Type: "Session", Title: "Dark mode", Status: StatusNeeds,
				Needs: &RowNeeds{Kind: NeedsQuestion, Color: "info", Question: "Persist where?", Word: "question"},
				Spend: 12.3, Envelope: 2000,
			},
			{
				ID: "FF-003", Kind: "freeform", Type: "Session", Title: "Crash on empty workspace", Status: StatusRunning,
				Running: &RowRunning{Verb: "editing workspace.go"},
				Spend:   3, Envelope: 500,
			},
			{ID: "FF-004", Kind: "freeform", Type: "Session", Title: "Closed thing", Status: StatusDone},
			{ID: "FD-001", Kind: "feature", Type: "Feature", Title: "Landed thing", Status: StatusRetired},
			{ID: "FF-020", Kind: "freeform", Type: "Agent", Title: "Watch the nightly CI", Status: StatusIdle, Dispatched: 2, MayStartSessions: true},
		},
		EventID: "1760000000000042",
	}))
}

func TestSessionShape(t *testing.T) {
	golden.RequireEqual(t, marshal(t, Session{
		Row: Row{ID: "FF-012", Kind: "freeform", Type: "Session", Title: "Dark mode", Status: StatusNeeds, Spend: 12.3, Envelope: 2000},
		Decision: &Decision{
			Ref: "ask:d-41", Kind: DecisionAsk, Question: "Persist where?", Word: "question", Tone: "info", Anchor: AnchorThread,
			Against: Against{Token: "ask:d-41", Label: "the agent's question"},
			Options: []Option{
				{ID: "0", Label: "per-device", Words: false},
				{ID: "chat", Label: "Chat about this", Words: true, Chat: true},
			},
		},
		DecisionsMore: 1,
		Actions: []Action{
			{ID: "pause", Label: "Pause", Key: "p"},
			{ID: "topup", Label: "Raise the envelope", Needs: ActionNeedsNumber, Default: "2000"},
			{ID: "delete", Label: "Delete the session", Danger: true, Needs: ActionNeedsConfirm},
		},
		Composer: Composer{Says: "a turn for this session's agent — it works in the workspace", Route: RouteFreeform},
		Files:    &Files{Dir: "/repo", URL: "/files/FF-012/k3y/"},
	}))
}

func TestThreadShape(t *testing.T) {
	golden.RequireEqual(t, marshal(t, Thread{
		Items: []Item{
			{Key: "act:tools-3", Seq: 4, T: ItemActivity, Time: at, Items: []Item{
				{Key: "tools-3", Seq: 4, T: ItemTools, Time: at, Tools: []ToolCall{{Tool: "read", Label: "read workspace.go", Status: "ok", Ms: 12}}},
			}},
			{Key: "msg-5", Seq: 5, T: ItemMessage, Time: at, Author: "agent", Text: "The plan is **ready**."},
			{Key: "you-6", Seq: 6, T: ItemYou, Time: at, Author: "you", By: "Simon", Via: "answer", Text: "per-device"},
			{Key: "note-7", Seq: 7, T: ItemNote, Time: at, Text: "Simon parked it"},
		},
		Live:    &Live{Busy: true, Verb: "asking"},
		LastSeq: 7,
	}))
}

// TestAttachmentShapes pins the fields the page reads for images: an
// AttachmentRef's own shape, and where it (or just its id) rides on every
// other request/response that carries one.
func TestAttachmentShapes(t *testing.T) {
	golden.RequireEqual(t, marshal(t, struct {
		Ref           AttachmentRef
		Send          SendRequest
		CreateSession CreateSessionRequest
		Composer      Composer
		ThreadItem    Item
	}{
		Ref:  AttachmentRef{ID: "ab12ef34", Name: "shot.png", MediaType: "image/png", Size: 4096},
		Send: SendRequest{Text: "look at this", Attachments: []string{"ab12ef34"}},
		CreateSession: CreateSessionRequest{
			Kind: "freeform", Title: "Dark mode", Attachments: []string{"ab12ef34"},
		},
		Composer: Composer{Says: "steers the implementer mid-turn", Route: RouteSteer, Images: true},
		ThreadItem: Item{
			Key: "you-7", Seq: 7, T: ItemYou, Time: at, Author: "you", Text: "look at this",
			Attachments: []AttachmentRef{{ID: "ab12ef34", Name: "shot.png", MediaType: "image/png", Size: 4096}},
		},
	}))
}

func TestComposerCompletionShapes(t *testing.T) {
	golden.RequireEqual(t, marshal(t, Composer{
		Says: "opens the session's menu — or finish a project command: /review /release", Route: RouteMenu,
		Completions: []Completion{
			{Text: "/review ", Detail: "review the diff"},
			{Text: "/release "},
		},
	}))
}

func TestChangeShapes(t *testing.T) {
	golden.RequireEqual(t, marshal(t, []Change{
		{Kind: ChangeWorkspace},
		{Kind: ChangeSession, ID: "FD-012"},
		{Kind: ChangeSession, ID: "FD-013", Gone: true},
		{Kind: ChangeLive, ID: "FD-012"},
		{Kind: ChangeLive, ID: "FD-012", Live: &Live{Busy: true, Verb: "writing"}},
		{Kind: ChangeToast, ID: "FD-012", Text: "FD-012: paused", Err: false},
		{Kind: ChangeViewers, Viewers: []Viewer{{Person: "Simon", Device: "Mac · Firefox", DeviceID: "a1b2c3d4", Since: at}}},
	}))
}

// A stream's hello and the focus a page sets on it.
func TestStreamFocusShapes(t *testing.T) {
	golden.RequireEqual(t, marshal(t, map[string]any{
		"hello": StreamHello{Stream: "9f2c41d0a7b3e815"},
		"focus": FocusRequest{Stream: "9f2c41d0a7b3e815", Session: "FD-012"},
		"none":  FocusRequest{Stream: "9f2c41d0a7b3e815"},
	}))
}

// Pairing and letting a device in: what a waiting browser is told about
// itself, and what a page at the workspace is shown to decide on.
func TestPairingShapes(t *testing.T) {
	golden.RequireEqual(t, marshal(t, map[string]any{
		"sessionAtTheBoard": Identity{Authed: true, Person: "Simon", Device: "Mac · Firefox", DeviceID: "a1b2c3d4", Version: "v1", Repo: "gummi", Host: "box"},
		"sessionWaiting":    Identity{Approval: ApprovalPending, ExpiresInSecs: 598, Person: "Ana", Device: "iPhone · Safari", DeviceID: "e5f6a7b8"},
		"pairWaiting":       PairResponse{Person: "Ana", Device: "iPhone · Safari", DeviceID: "e5f6a7b8", Pending: true, ExpiresInSecs: 600},
		"pending": PendingDevices{Devices: []PendingDevice{{
			ID: "e5f6a7b8", Person: "Ana", Device: "iPhone · Safari",
			UserAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Safari/604.1",
			Source:    "100.64.0.9", Code: "cli", Via: "via the local CLI (`gummi web pair`)",
			Origin: "gummi.tail1234.ts.net", RequestedAt: at, ExpiresInSecs: 540,
		}}},
		"refusedWaiting": Error{Error: "waiting for approval on a paired device", Approval: ApprovalPending},
		"change":         Change{Kind: ChangePairing, ID: "e5f6a7b8"},
	}))
}

func TestChangeKey(t *testing.T) {
	for _, tc := range []struct {
		c    Change
		want string
	}{
		{Change{Kind: ChangeWorkspace}, "workspace"},
		{Change{Kind: ChangeSession, ID: "FD-1"}, "session:FD-1"},
		{Change{Kind: ChangeLive, ID: "FD-1"}, "live:FD-1"},
		{Change{Kind: ChangeViewers}, "viewers"},
		{Change{Kind: ChangeToast, Text: "x"}, ""},
		{Change{Kind: ChangePairing, ID: "e5f6"}, "pairing:e5f6"},
	} {
		if got := tc.c.Key(); got != tc.want {
			t.Errorf("%+v.Key() = %q, want %q", tc.c, got, tc.want)
		}
	}
}

// TestMemoryShape pins the fields the page reads for a freeform session's
// project memory: the three documents, each a path and its content, and
// the none-answer a workflow session gets.
func TestMemoryShape(t *testing.T) {
	golden.RequireEqual(t, marshal(t, struct {
		Populated Memory
		None      Memory
	}{
		Populated: Memory{
			Dir:      ".gummi/memory",
			Global:   MemoryDoc{Path: ".gummi/memory/global.md", Text: "The repo's checks are make ci."},
			Memory:   MemoryDoc{Path: ".gummi/memory/FF-002/memory.md", Text: "# Plan\n- split the parser"},
			DeadEnds: MemoryDoc{},
		},
		None: Memory{
			None: true,
			Why:  "memory is a freeform session's; this session's documents are its stages'",
		},
	}))
}

// TestFormShape: the new-session form's choices.
func TestFormShape(t *testing.T) {
	golden.RequireEqual(t, marshal(t, Form{
		Envelope: 2000,
		Models:   SessionModels{Default: SessionModel{Backend: "copilot", Model: "gpt-5"}, Agents: []SessionAgent{}, Recent: []SessionModel{}},
	}))
}

func TestSettingsShape(t *testing.T) {
	golden.RequireEqual(t, marshal(t, Settings{
		Name: "east", Repo: "gummi", MaxName: 40,
		CoAuthors: []string{"Grace Hopper <grace@example.com>"}, MaxCoAuthors: 10, Agent: SessionModel{Backend: "claude", Model: "sonnet"},
	}))
}

func TestCoAuthorsRequestShape(t *testing.T) {
	golden.RequireEqual(t, marshal(t, CoAuthorsRequest{CoAuthors: []string{"Grace Hopper <grace@example.com>"}}))
}

func TestAgentRequestShape(t *testing.T) {
	golden.RequireEqual(t, marshal(t, AgentRequest{Backend: "claude", Model: "sonnet"}))
}

// The bodies a write sends and the answers it gets: an answer, a line, an
// action and a new session, and the words a refusal or a question carries.
// A refusal is a 409; a question (IsQuestion) is the same Error body
// answered with StatusQuestion, and the two lists pin which word is which.
func TestWriteShapes(t *testing.T) {
	n := 750
	refusals := []Error{
		{Error: ConflictAnswered, Text: "Simon answered first", By: "Simon", Receipt: "Simon picked “per device”"},
		{Error: ConflictMoved, Text: "the session moved since you read it"},
		{Error: ConflictBusy, Text: "use the system theme"},
	}
	questions := []Error{
		{Error: ConflictConfirm, Needs: ActionNeedsConfirm, Text: "delete “Dark mode”?", Confirm: "c1a2b3c4d5e6f7a8b9c0d1e2"},
		{Error: ConflictNeeds, Needs: ActionNeedsNumber, Text: "how many credits?"},
		{Error: ConflictNewSession, Text: "the export needs a CSV mode too"},
	}
	for _, e := range refusals {
		if IsQuestion(e.Error) {
			t.Errorf("%q is a refusal (409), not a question", e.Error)
		}
	}
	for _, e := range questions {
		if !IsQuestion(e.Error) {
			t.Errorf("%q is a question (%d), not a refusal", e.Error, StatusQuestion)
		}
	}
	golden.RequireEqual(t, marshal(t, struct {
		Answer    AnswerRequest        `json:"answer"`
		Send      SendResponse         `json:"send"`
		Action    ActionRequest        `json:"action"`
		Refusals  []Error              `json:"refusals"`
		Questions []Error              `json:"questions"`
		Create    CreateSessionRequest `json:"create"`
	}{
		Answer: AnswerRequest{Ref: "d-41", Option: "0", Against: "d-41#0de111d3", Confirm: "c1a2b3c4d5e6f7a8b9c0d1e2"},
		Send: SendResponse{Route: RouteMenu, Session: Session{
			Row: Row{ID: "FF-012", Kind: "freeform", Type: "Session", Title: "Dark mode", Status: StatusNeeds},
			Decision: &Decision{
				Ref: "d-41", Kind: DecisionAsk, Question: "Store the theme per device?",
				Anchor: AnchorThread, Against: Against{Token: "d-41#0de111d3"},
				Options: []Option{
					{ID: "0", Label: "per device"},
					{ID: "chat", Label: "chat about this", Chat: true},
				},
			},
			Actions: []Action{
				{ID: "model", Label: "model", Needs: ActionNeedsModel, Default: "copilot · gpt-5"},
				{ID: "allow-sessions", Label: "allow it to start sessions"},
			},
			Composer: Composer{Says: "“envelope” is in the session's menu, not one of the answers above", Route: RouteMenu},
		}},
		Action:    ActionRequest{Number: &n, Backend: "copilot", Model: "gpt-5", Confirm: "c1a2b3c4d5e6f7a8b9c0d1e2 c9f8e7d6c5b4a3f2e1d0c9b8", Against: "d-41#0de111d3"},
		Refusals:  refusals,
		Questions: questions,
		Create:    CreateSessionRequest{Kind: "freeform", Title: "Slow workspace"},
	}))
}
