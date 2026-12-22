package ui

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/webapi"
)

// webChannels projects every non-archived channel into its rail summary,
// aggregating needs-you, running, thread count, and spend from the already-
// projected workspace rows so status precedence never diverges.
func (m *Shell) webChannels(rows []webapi.Row) []webapi.ChannelSummary {
	if m.store == nil {
		return nil
	}
	channels, err := m.store.ListChannels(context.Background())
	if err != nil || len(channels) == 0 {
		return nil
	}
	byID := make(map[string]*webapi.ChannelSummary, len(channels))
	out := make([]webapi.ChannelSummary, 0, len(channels))
	for _, ch := range channels {
		out = append(out, webapi.ChannelSummary{
			ID:    string(ch.ID),
			Topic: ch.Topic,
			Pool:  ch.Pool,
		})
	}
	for i := range out {
		byID[out[i].ID] = &out[i]
	}
	for _, r := range rows {
		if r.ChannelID == "" {
			continue
		}
		sum, ok := byID[r.ChannelID]
		if !ok {
			continue
		}
		sum.ThreadCount++
		sum.Spent += r.Spend
		switch r.Status {
		case webapi.StatusNeeds:
			sum.Needs++
		case webapi.StatusRunning:
			sum.Running++
		}
	}
	return out
}

// Channels lists every non-archived channel summary for GET /api/channels.
func (b *Bridge) Channels(ctx context.Context) ([]webapi.ChannelSummary, error) {
	var out []webapi.ChannelSummary
	if err := b.Do(ctx, func(m *Shell) tea.Cmd {
		ws := m.WebWorkspace()
		out = ws.Channels
		if out == nil {
			out = []webapi.ChannelSummary{}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return out, nil
}

// Channel returns GET /api/channels/{id}: channel metadata, flat message stream,
// threads directory, channel memory, and bound routines.
func (b *Bridge) Channel(ctx context.Context, rawID string) (webapi.ChannelDetail, error) {
	cid, err := domain.ParseChannelID(rawID)
	if err != nil {
		return webapi.ChannelDetail{}, webErr(WebBadRequest, "%s", err.Error())
	}
	var (
		store *state.Store
		eng   *engine.Engine
		rows  map[string]webapi.Row
	)
	if err := b.Do(ctx, func(m *Shell) tea.Cmd {
		store = m.store
		eng = m.engine
		ws := m.WebWorkspace()
		rows = make(map[string]webapi.Row, len(ws.Rows))
		for _, r := range ws.Rows {
			rows[r.ID] = r
		}
		return nil
	}); err != nil {
		return webapi.ChannelDetail{}, err
	}
	if store == nil {
		return webapi.ChannelDetail{}, webErr(WebUnavailable, "this workspace has no store")
	}
	return buildChannelDetail(ctx, store, eng, cid, rows)
}

func buildChannelDetail(ctx context.Context, store *state.Store, eng *engine.Engine, cid domain.ChannelID, rows map[string]webapi.Row) (webapi.ChannelDetail, error) {
	ch, err := store.GetChannel(ctx, cid)
	if err != nil {
		if errors.Is(err, state.ErrChannelNotFound) {
			return webapi.ChannelDetail{}, webErr(WebNotFound, "channel #%s not found", cid)
		}
		return webapi.ChannelDetail{}, err
	}
	msgs, err := store.ListChannelMessages(ctx, cid, 200)
	if err != nil {
		return webapi.ChannelDetail{}, err
	}
	sessions, err := store.ListChannelSessions(ctx, cid)
	if err != nil {
		return webapi.ChannelDetail{}, err
	}

	sessByID := make(map[domain.SessionID]domain.Session, len(sessions))
	var totalSpent float64
	for _, s := range sessions {
		sessByID[s.ID] = s
		if r, ok := rows[string(s.ID)]; ok {
			totalSpent += r.Spend
		} else {
			totalSpent += s.Spend.CreditEquivalent()
		}
	}

	// Count visible user/assistant turns per session so thread links show real reply counts.
	replyCounts := make(map[domain.SessionID]int, len(sessions))
	for _, s := range sessions {
		n := 0
		if eng != nil {
			if ff := eng.Freeform(s.ID); ff != nil {
				if conv := ff.Conversation(); conv != nil {
					for _, m := range conv.Snapshot().Transcript {
						if m.Author != "tool" && m.Author != "thinking" && m.Author != "gummi" && strings.TrimSpace(m.Content) != "" {
							n++
						}
					}
				}
			}
		}
		if n > 0 {
			replyCounts[s.ID] = n
		}
	}

	msgByID := make(map[int64]domain.ChannelMessage, len(msgs))
	apiMsgs := make([]webapi.ChannelMessage, 0, len(msgs))
	for _, m := range msgs {
		msgByID[m.ID] = m
		am := webapi.ChannelMessage{
			ID:           m.ID,
			AuthorType:   m.AuthorType,
			AuthorName:   m.AuthorName,
			SessionID:    string(m.SessionID),
			IsThreadRoot: m.IsThreadRoot,
			Body:         m.Body,
			Attachments:  m.Attachments,
			CreatedAt:    m.CreatedAt,
		}
		if m.IsThreadRoot && m.SessionID != "" {
			if s, ok := sessByID[m.SessionID]; ok {
				st := webapi.StatusIdle
				line := ""
				lastAt := s.UpdatedAt
				if r, rok := rows[string(s.ID)]; rok {
					st = r.Status
					line = r.Line
					if !r.ActiveAt.IsZero() {
						lastAt = r.ActiveAt
					}
				} else if s.Stage == domain.StageDone {
					st = webapi.StatusDone
				}
				am.Thread = &webapi.ChannelThreadSummary{
					SessionID:   string(s.ID),
					Ref:         s.ID.Ref(),
					Title:       s.Title,
					Status:      st,
					ReplyCount:  replyCounts[s.ID],
					LastReplyAt: lastAt,
					Line:        line,
				}
			}
		}
		apiMsgs = append(apiMsgs, am)
	}

	apiThreads := make([]webapi.ChannelThread, 0, len(sessions))
	for _, s := range sessions {
		st := webapi.StatusIdle
		spend := s.Spend.CreditEquivalent()
		updated := s.UpdatedAt
		if r, rok := rows[string(s.ID)]; rok {
			st = r.Status
			spend = r.Spend
			if !r.ActiveAt.IsZero() {
				updated = r.ActiveAt
			}
		} else if s.Stage == domain.StageDone {
			st = webapi.StatusDone
		}
		snippet := s.Title
		author := ""
		if root, ok := msgByID[s.RootMessageID]; ok {
			if root.Body != "" {
				snippet = root.Body
			}
			author = root.AuthorName
		}
		apiThreads = append(apiThreads, webapi.ChannelThread{
			SessionID:     string(s.ID),
			Ref:           s.ID.Ref(),
			RootMessageID: s.RootMessageID,
			Title:         s.Title,
			Snippet:       snippet,
			AuthorName:    author,
			Status:        st,
			ReplyCount:    replyCounts[s.ID],
			Spend:         spend,
			Envelope:      s.Budget.Envelope,
			UpdatedAt:     updated,
		})
	}
	// Sort threads: needs -> running -> open/idle -> done, then newest first.
	sort.SliceStable(apiThreads, func(i, j int) bool {
		pi, pj := threadStatusRank(apiThreads[i].Status), threadStatusRank(apiThreads[j].Status)
		if pi != pj {
			return pi < pj
		}
		return apiThreads[i].UpdatedAt.After(apiThreads[j].UpdatedAt)
	})

	var mem string
	if eng != nil {
		mem, _ = eng.ReadChannelMemory(cid)
	}

	var routines []webapi.Schedule
	if scheds, err := store.ListChannelSchedules(ctx, cid); err == nil && len(scheds) > 0 {
		for _, sc := range scheds {
			routines = append(routines, webapi.Schedule{
				ID:       string(sc.ID),
				Name:     sc.Name,
				Kind:     string(sc.Kind),
				Target:   string(sc.Target),
				Cron:     sc.Cron,
				Timezone: sc.Timezone,
				Prompt:   sc.Prompt,
				Backend:  sc.Backend,
				Model:    sc.Model,
				Envelope: sc.Envelope,
				Enabled:  sc.Enabled,
			})
		}
	}

	return webapi.ChannelDetail{
		ID:              string(ch.ID),
		Topic:           ch.Topic,
		Instructions:    ch.Instructions,
		Pool:            ch.Pool,
		Spent:           totalSpent,
		DefaultEnvelope: ch.DefaultEnvelope,
		AutoSpawn:       ch.AutoSpawn,
		AmbientMode:     ch.AmbientMode,
		RollupPosts:     ch.RollupPosts,
		MaxConcurrent:   ch.MaxConcurrent,
		DefaultBackend:  ch.DefaultBackend,
		DefaultModel:    ch.DefaultModel,
		DefaultEffort:   ch.DefaultEffort,
		Memory:          mem,
		Messages:        apiMsgs,
		Threads:         apiThreads,
		Routines:        routines,
	}, nil
}

func threadStatusRank(st webapi.RowStatus) int {
	switch st {
	case webapi.StatusNeeds:
		return 0
	case webapi.StatusRunning:
		return 1
	case webapi.StatusPaused, webapi.StatusWatching, webapi.StatusIdle:
		return 2
	default:
		return 3
	}
}

// CreateChannel handles POST /api/channels.
func (b *Bridge) CreateChannel(ctx context.Context, req webapi.CreateChannelRequest) (webapi.ChannelDetail, error) {
	cid, err := domain.ParseChannelID(req.Name)
	if err != nil {
		return webapi.ChannelDetail{}, webErr(WebBadRequest, "%s", err.Error())
	}
	var (
		store *state.Store
		eng   *engine.Engine
	)
	if err := b.Do(ctx, func(m *Shell) tea.Cmd {
		store = m.store
		eng = m.engine
		return nil
	}); err != nil {
		return webapi.ChannelDetail{}, err
	}
	if store == nil {
		return webapi.ChannelDetail{}, webErr(WebUnavailable, "this workspace has no store")
	}
	if _, err := store.GetChannel(ctx, cid); err == nil {
		return webapi.ChannelDetail{}, webErr(WebConflict, "channel #%s already exists", cid)
	}
	ch := domain.Channel{
		ID:              cid,
		Instructions:    strings.TrimSpace(req.Brief),
		Pool:            domain.DefaultChannelPool,
		DefaultEnvelope: domain.DefaultChannelThreadEnv,
		AutoSpawn:       true,
		MaxConcurrent:   domain.DefaultChannelMaxConcurrent,
		CreatedAt:       time.Now().UTC(),
	}
	if err := store.CreateChannel(ctx, &ch); err != nil {
		return webapi.ChannelDetail{}, err
	}
	return buildChannelDetail(ctx, store, eng, cid, nil)
}

// UpdateChannel handles PATCH /api/channels/{id}.
func (b *Bridge) UpdateChannel(ctx context.Context, rawID string, req webapi.UpdateChannelRequest) (webapi.ChannelDetail, error) {
	cid, err := domain.ParseChannelID(rawID)
	if err != nil {
		return webapi.ChannelDetail{}, webErr(WebBadRequest, "%s", err.Error())
	}
	var (
		store *state.Store
		eng   *engine.Engine
		rows  map[string]webapi.Row
	)
	if err := b.Do(ctx, func(m *Shell) tea.Cmd {
		store = m.store
		eng = m.engine
		ws := m.WebWorkspace()
		rows = make(map[string]webapi.Row, len(ws.Rows))
		for _, r := range ws.Rows {
			rows[r.ID] = r
		}
		return nil
	}); err != nil {
		return webapi.ChannelDetail{}, err
	}
	if store == nil {
		return webapi.ChannelDetail{}, webErr(WebUnavailable, "this workspace has no store")
	}
	ch, err := store.GetChannel(ctx, cid)
	if err != nil {
		if errors.Is(err, state.ErrChannelNotFound) {
			return webapi.ChannelDetail{}, webErr(WebNotFound, "channel #%s not found", cid)
		}
		return webapi.ChannelDetail{}, err
	}
	if req.Topic != nil {
		ch.Topic = strings.TrimSpace(*req.Topic)
	}
	if req.Instructions != nil {
		ch.Instructions = strings.TrimSpace(*req.Instructions)
	}
	if req.Pool != nil {
		ch.Pool = *req.Pool
	}
	if req.DefaultEnvelope != nil {
		ch.DefaultEnvelope = *req.DefaultEnvelope
	}
	if req.AutoSpawn != nil {
		ch.AutoSpawn = *req.AutoSpawn
	}
	if req.AmbientMode != nil {
		ch.AmbientMode = *req.AmbientMode
	}
	if req.RollupPosts != nil {
		ch.RollupPosts = *req.RollupPosts
	}
	if req.MaxConcurrent != nil {
		ch.MaxConcurrent = *req.MaxConcurrent
	}
	if req.DefaultBackend != nil {
		ch.DefaultBackend = strings.TrimSpace(*req.DefaultBackend)
	}
	if req.DefaultModel != nil {
		ch.DefaultModel = strings.TrimSpace(*req.DefaultModel)
	}
	if req.DefaultEffort != nil {
		ch.DefaultEffort = strings.TrimSpace(*req.DefaultEffort)
	}
	if err := store.UpdateChannel(ctx, &ch); err != nil {
		return webapi.ChannelDetail{}, webErr(WebBadRequest, "%s", err.Error())
	}
	if req.Memory != nil && eng != nil {
		if err := eng.WriteChannelMemory(cid, *req.Memory, false); err != nil {
			return webapi.ChannelDetail{}, webErr(WebBadRequest, "%s", err.Error())
		}
	}
	return buildChannelDetail(ctx, store, eng, cid, rows)
}

// ArchiveChannel handles DELETE /api/channels/{id}.
func (b *Bridge) ArchiveChannel(ctx context.Context, rawID string) error {
	cid, err := domain.ParseChannelID(rawID)
	if err != nil {
		return webErr(WebBadRequest, "%s", err.Error())
	}
	var store *state.Store
	if err := b.Do(ctx, func(m *Shell) tea.Cmd {
		store = m.store
		return nil
	}); err != nil {
		return err
	}
	if store == nil {
		return webErr(WebUnavailable, "this workspace has no store")
	}
	if err := store.ArchiveChannel(ctx, cid); err != nil {
		if errors.Is(err, state.ErrChannelNotFound) {
			return webErr(WebNotFound, "channel #%s not found", cid)
		}
		return err
	}
	return nil
}

// PostChannelMessage handles POST /api/channels/{id}/messages.
func (b *Bridge) PostChannelMessage(ctx context.Context, rawID, authorName string, req webapi.PostChannelMessageRequest) (webapi.PostChannelMessageResponse, error) {
	cid, err := domain.ParseChannelID(rawID)
	if err != nil {
		return webapi.PostChannelMessageResponse{}, webErr(WebBadRequest, "%s", err.Error())
	}
	var eng *engine.Engine
	if err := b.Do(ctx, func(m *Shell) tea.Cmd {
		eng = m.engine
		return nil
	}); err != nil {
		return webapi.PostChannelMessageResponse{}, err
	}
	if eng == nil {
		return webapi.PostChannelMessageResponse{}, webErr(WebUnavailable, "this workspace has no engine")
	}
	msg, sess, err := eng.PostChannelMessage(ctx, cid, req.Body, engine.ChannelPostOpts{
		AuthorType:  domain.ChannelAuthorHuman,
		AuthorName:  authorName,
		Attachments: req.Attachments,
		StartThread: req.StartThread,
		Backend:     req.Backend,
		Model:       req.Model,
		Effort:      req.Effort,
	})
	if err != nil {
		if errors.Is(err, state.ErrChannelNotFound) {
			return webapi.PostChannelMessageResponse{}, webErr(WebNotFound, "channel #%s not found", cid)
		}
		return webapi.PostChannelMessageResponse{}, webErr(WebBadRequest, "%s", err.Error())
	}

	// Refresh the shell's row list if a thread session was minted so SSE and
	// subsequent GET /api/workspace calls see it immediately.
	if sess != nil {
		_ = b.Do(ctx, func(m *Shell) tea.Cmd {
			return m.loadRows
		})
	}

	resp := webapi.PostChannelMessageResponse{
		Message: webapi.ChannelMessage{
			ID:           msg.ID,
			AuthorType:   msg.AuthorType,
			AuthorName:   msg.AuthorName,
			SessionID:    string(msg.SessionID),
			IsThreadRoot: msg.IsThreadRoot,
			Body:         msg.Body,
			Attachments:  msg.Attachments,
			CreatedAt:    msg.CreatedAt,
		},
	}
	if sess != nil {
		resp.Message.Thread = &webapi.ChannelThreadSummary{
			SessionID:   string(sess.ID),
			Ref:         sess.ID.Ref(),
			Title:       sess.Title,
			Status:      webapi.StatusRunning,
			ReplyCount:  1,
			LastReplyAt: sess.CreatedAt,
		}
		resp.Thread = &webapi.ChannelThread{
			SessionID:     string(sess.ID),
			Ref:           sess.ID.Ref(),
			RootMessageID: msg.ID,
			Title:         sess.Title,
			Snippet:       msg.Body,
			AuthorName:    msg.AuthorName,
			Status:        webapi.StatusRunning,
			ReplyCount:    1,
			Envelope:      sess.Budget.Envelope,
			UpdatedAt:     sess.CreatedAt,
		}
	}
	return resp, nil
}

// StartChannelThread handles POST /api/channels/{id}/messages/{msgId}/thread.
func (b *Bridge) StartChannelThread(ctx context.Context, rawID string, msgID int64, req webapi.StartChannelThreadRequest) (webapi.PostChannelMessageResponse, error) {
	cid, err := domain.ParseChannelID(rawID)
	if err != nil {
		return webapi.PostChannelMessageResponse{}, webErr(WebBadRequest, "%s", err.Error())
	}
	var eng *engine.Engine
	if err := b.Do(ctx, func(m *Shell) tea.Cmd {
		eng = m.engine
		return nil
	}); err != nil {
		return webapi.PostChannelMessageResponse{}, err
	}
	if eng == nil {
		return webapi.PostChannelMessageResponse{}, webErr(WebUnavailable, "this workspace has no engine")
	}
	msg, sess, err := eng.StartThreadOnMessage(ctx, cid, msgID, engine.ChannelPostOpts{
		Prompt:  req.Prompt,
		Backend: req.Backend,
		Model:   req.Model,
		Effort:  req.Effort,
	})
	if err != nil {
		if errors.Is(err, state.ErrChannelNotFound) || errors.Is(err, state.ErrNotFound) {
			return webapi.PostChannelMessageResponse{}, webErr(WebNotFound, "%s", err.Error())
		}
		return webapi.PostChannelMessageResponse{}, webErr(WebBadRequest, "%s", err.Error())
	}
	if sess != nil {
		_ = b.Do(ctx, func(m *Shell) tea.Cmd {
			return m.loadRows
		})
	}
	resp := webapi.PostChannelMessageResponse{
		Message: webapi.ChannelMessage{
			ID:           msg.ID,
			AuthorType:   msg.AuthorType,
			AuthorName:   msg.AuthorName,
			SessionID:    string(msg.SessionID),
			IsThreadRoot: msg.IsThreadRoot,
			Body:         msg.Body,
			Attachments:  msg.Attachments,
			CreatedAt:    msg.CreatedAt,
		},
	}
	if sess != nil {
		resp.Message.Thread = &webapi.ChannelThreadSummary{
			SessionID:   string(sess.ID),
			Ref:         sess.ID.Ref(),
			Title:       sess.Title,
			Status:      webapi.StatusRunning,
			ReplyCount:  1,
			LastReplyAt: sess.CreatedAt,
		}
		resp.Thread = &webapi.ChannelThread{
			SessionID:     string(sess.ID),
			Ref:           sess.ID.Ref(),
			RootMessageID: msg.ID,
			Title:         sess.Title,
			Snippet:       msg.Body,
			AuthorName:    msg.AuthorName,
			Status:        webapi.StatusRunning,
			ReplyCount:    1,
			Envelope:      sess.Budget.Envelope,
			UpdatedAt:     sess.CreatedAt,
		}
	}
	return resp, nil
}

// ChannelCatchup handles GET /api/channels/{id}/catchup.
func (b *Bridge) ChannelCatchup(ctx context.Context, rawID string) (webapi.ChannelCatchup, error) {
	cid, err := domain.ParseChannelID(rawID)
	if err != nil {
		return webapi.ChannelCatchup{}, webErr(WebBadRequest, "%s", err.Error())
	}
	var (
		store *state.Store
		eng   *engine.Engine
		rows  map[string]webapi.Row
	)
	if err := b.Do(ctx, func(m *Shell) tea.Cmd {
		store = m.store
		eng = m.engine
		ws := m.WebWorkspace()
		rows = make(map[string]webapi.Row, len(ws.Rows))
		for _, r := range ws.Rows {
			rows[r.ID] = r
		}
		return nil
	}); err != nil {
		return webapi.ChannelCatchup{}, err
	}
	if store == nil {
		return webapi.ChannelCatchup{}, webErr(WebUnavailable, "this workspace has no store")
	}
	if _, err := store.GetChannel(ctx, cid); err != nil {
		if errors.Is(err, state.ErrChannelNotFound) {
			return webapi.ChannelCatchup{}, webErr(WebNotFound, "channel #%s not found", cid)
		}
		return webapi.ChannelCatchup{}, err
	}
	sessions, err := store.ListChannelSessions(ctx, cid)
	if err != nil {
		return webapi.ChannelCatchup{}, err
	}
	msgs, err := store.ListChannelMessages(ctx, cid, 40)
	if err != nil {
		return webapi.ChannelCatchup{}, err
	}

	out := webapi.ChannelCatchup{
		ChannelID:   string(cid),
		GeneratedAt: time.Now().UTC(),
		Needs:       []webapi.ChannelCatchupItem{},
		Working:     []webapi.ChannelCatchupItem{},
		Recent:      []webapi.ChannelCatchupItem{},
		Posts:       []webapi.ChannelMessage{},
	}

	for _, s := range sessions {
		st := webapi.StatusIdle
		line := ""
		updated := s.UpdatedAt
		if r, ok := rows[string(s.ID)]; ok {
			st = r.Status
			line = r.Line
			if !r.ActiveAt.IsZero() {
				updated = r.ActiveAt
			}
		} else if s.Stage == domain.StageDone {
			st = webapi.StatusDone
		}
		summary := strings.TrimSpace(line)
		if summary == "" && eng != nil {
			summary = strings.TrimSpace(eng.LastReply(s.ID))
		}
		if len(summary) > 220 {
			summary = strings.TrimSpace(summary[:220]) + "…"
		}
		item := webapi.ChannelCatchupItem{
			SessionID: string(s.ID),
			Ref:       s.ID.Ref(),
			Title:     s.Title,
			Status:    st,
			Summary:   summary,
			UpdatedAt: updated,
		}
		switch st {
		case webapi.StatusNeeds:
			out.Needs = append(out.Needs, item)
		case webapi.StatusRunning:
			out.Working = append(out.Working, item)
		default:
			if len(out.Recent) < 8 {
				out.Recent = append(out.Recent, item)
			}
		}
	}

	// Collect up to 6 recent non-root updates / routine posts (newest first).
	for i := len(msgs) - 1; i >= 0 && len(out.Posts) < 6; i-- {
		m := msgs[i]
		if !m.IsThreadRoot && (m.AuthorType == domain.ChannelAuthorAgent || m.AuthorType == domain.ChannelAuthorRoutine) {
			out.Posts = append(out.Posts, webapi.ChannelMessage{
				ID:           m.ID,
				AuthorType:   m.AuthorType,
				AuthorName:   m.AuthorName,
				SessionID:    string(m.SessionID),
				IsThreadRoot: m.IsThreadRoot,
				Body:         m.Body,
				CreatedAt:    m.CreatedAt,
			})
		}
	}
	return out, nil
}

// CreateChannelWatcher handles POST /api/channels/{id}/watcher.
func (b *Bridge) CreateChannelWatcher(ctx context.Context, rawID string, req webapi.CreateChannelWatcherRequest) (webapi.Schedule, error) {
	cid, err := domain.ParseChannelID(rawID)
	if err != nil {
		return webapi.Schedule{}, webErr(WebBadRequest, "%s", err.Error())
	}
	var eng *engine.Engine
	if err := b.Do(ctx, func(m *Shell) tea.Cmd {
		eng = m.engine
		return nil
	}); err != nil {
		return webapi.Schedule{}, err
	}
	if eng == nil {
		return webapi.Schedule{}, webErr(WebUnavailable, "this workspace has no engine")
	}
	sc, err := eng.CreateChannelWatcherRoutine(ctx, cid, req.Cron)
	if err != nil {
		if errors.Is(err, state.ErrChannelNotFound) {
			return webapi.Schedule{}, webErr(WebNotFound, "channel #%s not found", cid)
		}
		return webapi.Schedule{}, webErr(WebBadRequest, "%s", err.Error())
	}
	return webapi.Schedule{
		ID:       string(sc.ID),
		Name:     sc.Name,
		Kind:     string(sc.Kind),
		Target:   string(sc.Target),
		Cron:     sc.Cron,
		Timezone: sc.Timezone,
		Prompt:   sc.Prompt,
		Backend:  sc.Backend,
		Model:    sc.Model,
		Envelope: sc.Envelope,
		Enabled:  sc.Enabled,
	}, nil
}
