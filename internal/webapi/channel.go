package webapi

import "time"

// ChannelSummary is one channel in the left rail (GET /api/workspace and
// GET /api/channels).
type ChannelSummary struct {
	ID          string  `json:"id"`
	Topic       string  `json:"topic,omitempty"`
	Needs       int     `json:"needs,omitempty"`
	Running     int     `json:"running,omitempty"`
	ThreadCount int     `json:"threadCount,omitempty"`
	Spent       float64 `json:"spent,omitempty"`
	Pool        int     `json:"pool,omitempty"`
}

// ChannelDetail is GET /api/channels/{id}: the channel's metadata, flat
// message stream, threads directory, and channel-bound routines.
type ChannelDetail struct {
	ID              string           `json:"id"`
	Topic           string           `json:"topic,omitempty"`
	Instructions    string           `json:"instructions,omitempty"`
	Pool            int              `json:"pool"`
	Spent           float64          `json:"spent"`
	DefaultEnvelope int              `json:"defaultEnvelope"`
	AutoSpawn       bool             `json:"autoSpawn"`
	AmbientMode     bool             `json:"ambientMode"`
	RollupPosts     bool             `json:"rollupPosts"`
	MaxConcurrent   int              `json:"maxConcurrent"`
	DefaultBackend  string           `json:"defaultBackend,omitempty"`
	DefaultModel    string           `json:"defaultModel,omitempty"`
	DefaultEffort   string           `json:"defaultEffort,omitempty"`
	Memory          string           `json:"memory,omitempty"`
	Messages        []ChannelMessage `json:"messages"`
	Threads         []ChannelThread  `json:"threads"`
	Routines        []Schedule       `json:"routines,omitempty"`
}

// ChannelMessage is one top-level message in a channel's flat chat stream.
type ChannelMessage struct {
	ID           int64                 `json:"id"`
	AuthorType   string                `json:"authorType"`
	AuthorName   string                `json:"authorName"`
	SessionID    string                `json:"sessionId,omitempty"`
	IsThreadRoot bool                  `json:"isThreadRoot,omitempty"`
	Body         string                `json:"body"`
	Attachments  []string              `json:"attachments,omitempty"`
	CreatedAt    time.Time             `json:"createdAt"`
	Thread       *ChannelThreadSummary `json:"thread,omitempty"`
}

// ChannelThreadSummary is the compact Slack-style reply bar attached to a
// thread-root message in the main stream.
type ChannelThreadSummary struct {
	SessionID   string    `json:"sessionId"`
	Ref         string    `json:"ref"`
	Title       string    `json:"title"`
	Status      RowStatus `json:"status"`
	ReplyCount  int       `json:"replyCount"`
	LastReplyAt time.Time `json:"lastReplyAt,omitzero"`
	Line        string    `json:"line,omitempty"`
}

// ChannelThread is one row in the channel's Threads directory sidebar.
type ChannelThread struct {
	SessionID     string    `json:"sessionId"`
	Ref           string    `json:"ref"`
	RootMessageID int64     `json:"rootMessageId,omitempty"`
	Title         string    `json:"title"`
	Snippet       string    `json:"snippet,omitempty"`
	AuthorName    string    `json:"authorName,omitempty"`
	Status        RowStatus `json:"status"`
	ReplyCount    int       `json:"replyCount"`
	Spend         float64   `json:"spend"`
	Envelope      int       `json:"envelope"`
	UpdatedAt     time.Time `json:"updatedAt,omitzero"`
}

// CreateChannelRequest is POST /api/channels.
type CreateChannelRequest struct {
	Name  string `json:"name"`
	Brief string `json:"brief,omitempty"`
}

// UpdateChannelRequest is PATCH /api/channels/{id}. Nil pointer fields are
// left unchanged.
type UpdateChannelRequest struct {
	Topic           *string `json:"topic,omitempty"`
	Instructions    *string `json:"instructions,omitempty"`
	Pool            *int    `json:"pool,omitempty"`
	DefaultEnvelope *int    `json:"defaultEnvelope,omitempty"`
	AutoSpawn       *bool   `json:"autoSpawn,omitempty"`
	AmbientMode     *bool   `json:"ambientMode,omitempty"`
	RollupPosts     *bool   `json:"rollupPosts,omitempty"`
	MaxConcurrent   *int    `json:"maxConcurrent,omitempty"`
	DefaultBackend  *string `json:"defaultBackend,omitempty"`
	DefaultModel    *string `json:"defaultModel,omitempty"`
	DefaultEffort   *string `json:"defaultEffort,omitempty"`
	Memory          *string `json:"memory,omitempty"`
}

// PostChannelMessageRequest is POST /api/channels/{id}/messages.
type PostChannelMessageRequest struct {
	Body        string   `json:"body"`
	Attachments []string `json:"attachments,omitempty"`
	StartThread bool     `json:"startThread,omitempty"`
	Backend     string   `json:"backend,omitempty"`
	Model       string   `json:"model,omitempty"`
	Effort      string   `json:"effort,omitempty"`
}

// PostChannelMessageResponse is the 201 response to POST /api/channels/{id}/messages.
type PostChannelMessageResponse struct {
	Message ChannelMessage `json:"message"`
	Thread  *ChannelThread `json:"thread,omitempty"`
}

// StartChannelThreadRequest is POST /api/channels/{id}/messages/{msgId}/thread.
type StartChannelThreadRequest struct {
	Prompt  string `json:"prompt,omitempty"`
	Backend string `json:"backend,omitempty"`
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty"`
}

// ChannelCatchup is GET /api/channels/{id}/catchup: a zero-cost live digest of
// decisions waiting on the person, active threads, recent completions, and
// recent top-level channel posts.
type ChannelCatchup struct {
	ChannelID   string               `json:"channelId"`
	GeneratedAt time.Time            `json:"generatedAt"`
	Needs       []ChannelCatchupItem `json:"needs"`
	Working     []ChannelCatchupItem `json:"working"`
	Recent      []ChannelCatchupItem `json:"recent"`
	Posts       []ChannelMessage     `json:"posts"`
}

// ChannelCatchupItem is one thread entry in ChannelCatchup.
type ChannelCatchupItem struct {
	SessionID string    `json:"sessionId"`
	Ref       string    `json:"ref"`
	Title     string    `json:"title"`
	Status    RowStatus `json:"status"`
	Summary   string    `json:"summary,omitempty"`
	UpdatedAt time.Time `json:"updatedAt,omitzero"`
}

// CreateChannelWatcherRequest is POST /api/channels/{id}/watcher.
type CreateChannelWatcherRequest struct {
	Cron string `json:"cron,omitempty"`
}
