package webclient

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/morphis/gummi/internal/webapi"
)

// StreamEvent is one decoded SSE frame from GET /api/events.
type StreamEvent struct {
	ID     string
	Event  string
	Hello  *webapi.StreamHello
	Change *webapi.Change
	Resync bool
}

// EventStream reads server-sent events from GET /api/events.
type EventStream struct {
	body    io.ReadCloser
	scanner *bufio.Scanner
}

// Stream opens GET /api/events, optionally resuming after since.
func (c *Client) Stream(ctx context.Context, since string) (*EventStream, error) {
	path := "/api/events"
	if since != "" {
		path += "?since=" + url.QueryEscape(since)
	}
	req, err := c.newRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "text/event-stream")
	if since != "" {
		req.Header.Set("Last-Event-ID", since)
	}
	res, err := c.streamClient.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		defer func() { _ = res.Body.Close() }()
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		var apiErr webapi.Error
		if json.Unmarshal(raw, &apiErr) != nil {
			apiErr.Error = strings.TrimSpace(string(raw))
		}
		return nil, &APIError{Status: res.StatusCode, Body: apiErr}
	}
	sc := bufio.NewScanner(res.Body)
	// Live snapshots can carry up to LiveTurns turns of transcript; allow
	// generous SSE lines (8 MiB).
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	return &EventStream{body: res.Body, scanner: sc}, nil
}

// Next reads the next event from the stream. Returns io.EOF when the server
// closes the stream cleanly.
func (s *EventStream) Next() (StreamEvent, error) {
	var (
		id      string
		event   string
		dataBuf []string
	)
	for s.scanner.Scan() {
		line := strings.TrimRight(s.scanner.Text(), "\r")
		if line == "" {
			if event == "" && len(dataBuf) == 0 && id == "" {
				continue
			}
			ev, err := decodeSSE(id, event, strings.Join(dataBuf, "\n"))
			if err != nil {
				return StreamEvent{}, err
			}
			return ev, nil
		}
		if strings.HasPrefix(line, ":") {
			continue // heartbeat comment
		}
		field, val, hasColon := strings.Cut(line, ":")
		if hasColon && strings.HasPrefix(val, " ") {
			val = val[1:]
		}
		switch field {
		case "id":
			id = val
		case "event":
			event = val
		case "data":
			dataBuf = append(dataBuf, val)
		}
	}
	if err := s.scanner.Err(); err != nil {
		return StreamEvent{}, err
	}
	if event != "" || len(dataBuf) > 0 {
		return decodeSSE(id, event, strings.Join(dataBuf, "\n"))
	}
	return StreamEvent{}, io.EOF
}

// Close closes the underlying HTTP response body.
func (s *EventStream) Close() error {
	if s == nil || s.body == nil {
		return nil
	}
	return s.body.Close()
}

func decodeSSE(id, event, data string) (StreamEvent, error) {
	out := StreamEvent{ID: id, Event: event}
	switch event {
	case webapi.EventHello:
		var h webapi.StreamHello
		if err := json.Unmarshal([]byte(data), &h); err != nil {
			return StreamEvent{}, fmt.Errorf("decoding hello event: %w", err)
		}
		out.Hello = &h
	case webapi.EventResync:
		out.Resync = true
	default:
		var ch webapi.Change
		if data != "" {
			if err := json.Unmarshal([]byte(data), &ch); err != nil {
				return StreamEvent{}, fmt.Errorf("decoding %q event: %w", event, err)
			}
		}
		if ch.Kind == "" {
			ch.Kind = webapi.ChangeKind(event)
		}
		out.Change = &ch
	}
	return out, nil
}
