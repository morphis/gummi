package domain

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// ChannelID identifies a channel (DESIGN §34): its normalized lowercase slug
// (for example "perf" or "triage"), without the leading "#".
type ChannelID string

var channelSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)

// ChannelAuthorType classifies who wrote a top-level channel message.
const (
	ChannelAuthorHuman   = "human"
	ChannelAuthorAgent   = "agent"
	ChannelAuthorRoutine = "routine"
)

// Default channel budget and concurrency settings applied when a channel is
// created without overriding them (DESIGN §34.1).
const (
	DefaultChannelPool          = 5000 // $50.00 in credits (cents)
	DefaultChannelThreadEnv     = 800  // $8.00 per thread
	DefaultChannelMaxConcurrent = 6
)

// ParseChannelID normalizes a user-typed channel name (trimming whitespace and
// any leading "#") and validates it as a ChannelID.
func ParseChannelID(raw string) (ChannelID, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "#")
	s = strings.ToLower(s)
	s = strings.ReplaceAll(s, " ", "-")
	if !channelSlugRe.MatchString(s) {
		return "", fmt.Errorf("invalid channel name %q: use lowercase letters, digits, '-' or '_'", raw)
	}
	return ChannelID(s), nil
}

// Valid reports whether id is a valid channel slug.
func (id ChannelID) Valid() bool {
	return channelSlugRe.MatchString(string(id))
}

// Channel is a Slack-like shared room for parallel agent threads (DESIGN §34).
type Channel struct {
	ID              ChannelID
	Topic           string
	Instructions    string
	Pool            int // credits (cents); 0 means unlimited/not pooled
	DefaultEnvelope int // credits (cents) carved for new threads
	AutoSpawn       bool
	AmbientMode     bool // when true, plain human messages start/triage threads without @agent
	RollupPosts     bool // when true, thread completions and ask_user escalations post a 1-line rollup to the stream
	MaxConcurrent   int
	DefaultBackend  string
	DefaultModel    string
	DefaultEffort   string
	CreatedAt       time.Time
	UpdatedAt       time.Time
	ArchivedAt      time.Time
}

// Validate checks a channel's invariants before storing it.
func (c Channel) Validate() error {
	if !c.ID.Valid() {
		return fmt.Errorf("invalid channel id %q", c.ID)
	}
	if c.Pool < 0 {
		return errors.New("channel pool must be >= 0")
	}
	if c.DefaultEnvelope < 0 {
		return errors.New("channel default envelope must be >= 0")
	}
	if c.MaxConcurrent < 0 {
		return errors.New("channel max concurrent must be >= 0")
	}
	return nil
}

// ChannelMessage is one top-level entry in a channel's flat chat stream.
type ChannelMessage struct {
	ID           int64
	ChannelID    ChannelID
	AuthorType   string // human, agent, routine
	AuthorName   string
	SessionID    SessionID // bound thread session, or attributing thread for channel_post
	IsThreadRoot bool      // true when this message owns the thread SessionID
	Body         string
	Attachments  []string
	CreatedAt    time.Time
}
