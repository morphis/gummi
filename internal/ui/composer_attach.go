package ui

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/attachment"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
	"github.com/morphis/gummi/internal/webclient"
)

// attachmentAddedMsg delivers the result of storing a local image file in
// .gummi/attachments via internal/attachment.Store.
type attachmentAddedMsg struct {
	session domain.SessionID
	name    string
	ref     engine.AttachmentRef
	err     error
}

func isImageExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return true
	}
	return false
}

func resolveExistingImageFile(raw, wsRoot string) (string, bool) {
	p := strings.TrimSpace(raw)
	if p == "" || strings.ContainsAny(p, "\n\r") {
		return "", false
	}
	if !isImageExt(p) {
		return "", false
	}
	candidates := []string{p}
	if !filepath.IsAbs(p) && wsRoot != "" {
		candidates = append(candidates, filepath.Join(wsRoot, p))
	}
	for _, c := range candidates {
		fi, err := os.Stat(c)
		if err == nil && !fi.IsDir() {
			return c, true
		}
	}
	return "", false
}

// parseImagePastePath checks whether a bracketed paste payload is a path to an
// existing local image file (supporting plain paths, quoted paths, file://
// URIs, and backslash-escaped spaces).
func parseImagePastePath(raw, wsRoot string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, "\n\r") {
		return "", false
	}
	if len(s) >= 2 && ((s[0] == '\'' && s[len(s)-1] == '\'') || (s[0] == '"' && s[len(s)-1] == '"')) {
		s = s[1 : len(s)-1]
	}
	if cut, ok := strings.CutPrefix(s, "file://"); ok {
		s = cut
	}
	if p, ok := resolveExistingImageFile(s, wsRoot); ok {
		return p, true
	}
	if strings.Contains(s, `\ `) {
		unescaped := strings.ReplaceAll(s, `\ `, " ")
		if p, ok := resolveExistingImageFile(unescaped, wsRoot); ok {
			return p, true
		}
	}
	return "", false
}

// resolveImageMention checks whether a @path token refers to an existing local
// image file.
func resolveImageMention(token, wsRoot string) (string, bool) {
	p, ok := strings.CutPrefix(token, "@")
	if !ok || p == "" {
		return "", false
	}
	return resolveExistingImageFile(p, wsRoot)
}

func (m *Shell) attachmentStore() *attachment.Store {
	if m.engine != nil {
		return m.engine.Attachments()
	}
	if m.ws.Root != "" {
		return &attachment.Store{Dir: m.ws.AttachmentsDir()}
	}
	return nil
}

// remoteUploadTimeout bounds one image upload to a gummi web host.
const remoteUploadTimeout = 60 * time.Second

// uploadRemoteImage sends the local image at path through the web API the
// browser uses (POST /api/attachments), so the host stores it and a later
// send can name its id.
func (m *Shell) uploadRemoteImage(path string) (engine.AttachmentRef, error) {
	f, err := os.Open(path)
	if err != nil {
		return engine.AttachmentRef{}, err
	}
	defer f.Close()
	ctx, cancel := context.WithTimeout(m.remote.ctx, remoteUploadTimeout)
	defer cancel()
	ref, err := m.remote.client.PutAttachment(ctx, f, filepath.Base(path), mime.TypeByExtension(strings.ToLower(filepath.Ext(path))))
	if err != nil {
		return engine.AttachmentRef{}, err
	}
	return engine.AttachmentRef{ID: ref.ID, Name: ref.Name, MediaType: ref.MediaType, Size: ref.Size}, nil
}

// putImage stores the image at path wherever this shell's attachments live:
// the host's store when attached to a running gummi web, else the local one.
func (m *Shell) putImage(store *attachment.Store, path string) (engine.AttachmentRef, error) {
	if m.remote != nil {
		return m.uploadRemoteImage(path)
	}
	return m.putLocalImage(store, path)
}

func (m *Shell) putLocalImage(store *attachment.Store, path string) (engine.AttachmentRef, error) {
	f, err := os.Open(path)
	if err != nil {
		return engine.AttachmentRef{}, err
	}
	defer f.Close()
	ref, err := store.Put(f, filepath.Base(path))
	if err != nil {
		return engine.AttachmentRef{}, err
	}
	return engine.AttachmentRef{
		ID:        ref.ID,
		Name:      ref.Name,
		MediaType: ref.MediaType,
		Size:      ref.Size,
	}, nil
}

func formatAttachErr(name string, err error) string {
	switch {
	case errors.Is(err, attachment.ErrTooLarge):
		return fmt.Sprintf("%s: image too large (max %d MiB)", name, attachment.MaxSize/(1024*1024))
	case errors.Is(err, attachment.ErrNotImage):
		return fmt.Sprintf("%s: not a valid image file", name)
	case errors.Is(err, attachment.ErrTooMany):
		return fmt.Sprintf("at most %d images per message", attachment.MaxPerRequest)
	default:
		return fmt.Sprintf("%s: %s", name, sanitize(err.Error()))
	}
}

// attachImageCmd validates limits and returns a command that stores path in
// the workspace's internal/attachment.Store.
func (m *Shell) attachImageCmd(session domain.SessionID, path string) tea.Cmd {
	store := m.attachmentStore()
	if store == nil && m.remote == nil {
		m.notice = noticeMsg{text: "no workspace attachment store available", isErr: true, id: session}
		return nil
	}
	if len(m.threadAttachments[session]) >= attachment.MaxPerRequest {
		m.notice = noticeMsg{text: fmt.Sprintf("at most %d images per message", attachment.MaxPerRequest), isErr: true, id: session}
		return nil
	}
	name := filepath.Base(path)
	return func() tea.Msg {
		ref, err := m.putImage(store, path)
		return attachmentAddedMsg{session: session, name: name, ref: ref, err: err}
	}
}

func (m *Shell) applyAttachmentAdded(msg attachmentAddedMsg) {
	if msg.err != nil {
		m.notice = noticeMsg{text: formatAttachErr(msg.name, msg.err), isErr: true, id: msg.session}
		return
	}
	if m.threadAttachments == nil {
		m.threadAttachments = map[domain.SessionID][]engine.AttachmentRef{}
	}
	cur := m.threadAttachments[msg.session]
	if len(cur) >= attachment.MaxPerRequest {
		m.notice = noticeMsg{text: fmt.Sprintf("at most %d images per message", attachment.MaxPerRequest), isErr: true, id: msg.session}
		return
	}
	if slices.ContainsFunc(cur, func(r engine.AttachmentRef) bool { return r.ID == msg.ref.ID }) {
		return
	}
	m.threadAttachments[msg.session] = append(cur, msg.ref)
}

func (m *Shell) popThreadAttachment(session domain.SessionID) bool {
	cur := m.threadAttachments[session]
	if len(cur) == 0 {
		return false
	}
	if len(cur) == 1 {
		delete(m.threadAttachments, session)
	} else {
		m.threadAttachments[session] = cur[:len(cur)-1]
	}
	return true
}

func (m *Shell) takeThreadAttachments(session domain.SessionID) []engine.AttachmentRef {
	cur := m.threadAttachments[session]
	if len(cur) == 0 {
		return nil
	}
	delete(m.threadAttachments, session)
	return cur
}

// tryAttachTrailingMention checks whether the @path token ending at (or
// containing) the cursor points to an existing local image file. If so, it
// removes that token from the composer, preserves text after the cursor, and
// returns an attach command.
func (m *Shell) tryAttachTrailingMention(session domain.SessionID) (tea.Cmd, bool) {
	val := m.threadInput.Value()
	cursor := m.composerCursorOffset()
	before := val[:cursor]
	trimmedRight := strings.TrimRight(before, " \t")
	if trimmedRight == "" {
		return nil, false
	}
	var prefix, token string
	if idx := strings.LastIndexAny(trimmedRight, " \t\n"); idx >= 0 {
		prefix = trimmedRight[:idx+1]
		token = trimmedRight[idx+1:]
	} else {
		token = trimmedRight
	}
	path, ok := resolveImageMention(token, m.ws.Root)
	if !ok {
		return nil, false
	}
	left := strings.TrimRight(prefix, " \t")
	right := val[cursor:]
	next := left + right
	m.threadInput.SetValue(next)
	m.setComposerCursorOffset(next, len(left))
	m.resetCompletions()
	return m.attachImageCmd(session, path), true
}

// extractInlineImagePaths scans text for @path tokens pointing to existing
// local image files, returning the text with those tokens removed while
// preserving newlines and indentation, along with the resolved file paths.
func extractInlineImagePaths(text, wsRoot string) (cleaned string, imagePaths []string) {
	if !strings.Contains(text, "@") {
		return text, nil
	}
	var out strings.Builder
	i := 0
	for i < len(text) {
		// Copy newlines directly.
		if text[i] == '\n' || text[i] == '\r' {
			out.WriteByte(text[i])
			i++
			continue
		}
		// Copy horizontal whitespace run.
		wsStart := i
		for i < len(text) && (text[i] == ' ' || text[i] == '\t') {
			i++
		}
		ws := text[wsStart:i]
		if i >= len(text) || text[i] == '\n' || text[i] == '\r' {
			out.WriteString(ws)
			continue
		}
		// Read non-whitespace token.
		tokStart := i
		for i < len(text) && text[i] != ' ' && text[i] != '\t' && text[i] != '\n' && text[i] != '\r' {
			i++
		}
		tok := text[tokStart:i]
		if path, isImg := resolveImageMention(tok, wsRoot); isImg {
			imagePaths = append(imagePaths, path)
			// Only keep ws when it is leading indentation on a line that still
			// has content after this token. In the middle of a line, drop the
			// whitespace before the removed token so adjacent words keep a
			// single separator instead of becoming two spaces.
			atLineStart := out.Len() == 0 || out.String()[out.Len()-1] == '\n' || out.String()[out.Len()-1] == '\r'
			hasMoreOnLine := i < len(text) && text[i] != '\n' && text[i] != '\r'
			if atLineStart && hasMoreOnLine {
				out.WriteString(ws)
			}
			continue
		}
		out.WriteString(ws)
		out.WriteString(tok)
	}
	if len(imagePaths) == 0 {
		return text, nil
	}
	return out.String(), imagePaths
}

// extractInlineImageMentions scans text on submit for any remaining @path
// tokens pointing to existing local image files, stores them via
// internal/attachment.Store, appends them to the session's pending
// attachments, and returns the text with those tokens removed while
// preserving newlines and indentation.
func (m *Shell) extractInlineImageMentions(session domain.SessionID, text string) (cleaned string, ok bool) {
	cleaned, imagePaths := extractInlineImagePaths(text, m.ws.Root)
	if len(imagePaths) == 0 {
		return text, true
	}
	store := m.attachmentStore()
	if store == nil && m.remote == nil {
		m.notice = noticeMsg{text: "no workspace attachment store available", isErr: true, id: session}
		return text, false
	}
	if m.threadAttachments == nil {
		m.threadAttachments = map[domain.SessionID][]engine.AttachmentRef{}
	}
	cur := m.threadAttachments[session]
	for _, path := range imagePaths {
		if len(cur) >= attachment.MaxPerRequest {
			m.notice = noticeMsg{text: fmt.Sprintf("at most %d images per message", attachment.MaxPerRequest), isErr: true, id: session}
			return text, false
		}
		ref, err := m.putImage(store, path)
		if err != nil {
			m.notice = noticeMsg{text: formatAttachErr(filepath.Base(path), err), isErr: true, id: session}
			return text, false
		}
		if !slices.ContainsFunc(cur, func(r engine.AttachmentRef) bool { return r.ID == ref.ID }) {
			cur = append(cur, ref)
		}
	}
	m.threadAttachments[session] = cur
	return cleaned, true
}

// remoteSendWithInlineImages uploads inline @image paths asynchronously off
// Bubble Tea's Update loop and then sends the turn with all attachment IDs.
func (m *Shell) remoteSendWithInlineImages(f domain.Session, text string, existing []engine.AttachmentRef, imagePaths []string) tea.Cmd {
	m.threadInput.Reset()
	if m.turnSending == nil {
		m.turnSending = map[domain.SessionID]string{}
	}
	m.turnSending[f.ID] = text
	id := f.ID
	client := m.remote.client
	ctx := m.remote.ctx
	against := m.remoteAgainstToken(id)
	refs := append([]engine.AttachmentRef(nil), existing...)
	paths := append([]string(nil), imagePaths...)
	return func() tea.Msg {
		for _, p := range paths {
			ref, err := m.uploadRemoteImage(p)
			if err != nil {
				return turnSentMsg{id: id, err: errors.New(formatAttachErr(filepath.Base(p), err))}
			}
			if !slices.ContainsFunc(refs, func(r engine.AttachmentRef) bool { return r.ID == ref.ID }) {
				refs = append(refs, ref)
			}
		}
		var attachments []string
		for _, im := range refs {
			attachments = append(attachments, im.ID)
		}
		_, err := client.Send(ctx, string(id), webapi.SendRequest{
			Text:        text,
			Against:     against,
			Attachments: attachments,
		})
		if err != nil {
			var apiErr *webclient.APIError
			if errors.As(err, &apiErr) && apiErr.Body.Error == webapi.ConflictBusy && apiErr.Body.Text != "" {
				return noticeMsg{text: "agent is busy — line returned to composer", restore: apiErr.Body.Text, id: id}
			}
			return turnSentMsg{id: id, err: errors.New(formatRemoteErr(err))}
		}
		return turnSentMsg{id: id}
	}
}

// attachmentChipLines renders the attached image chips ("[image: name.png]")
// shown directly above the session composer.
func (m *Shell) attachmentChipLines(s *theme.Styles, session domain.SessionID, w int) []string {
	refs := m.threadAttachments[session]
	if len(refs) == 0 {
		return nil
	}
	chips := make([]string, 0, len(refs))
	for _, ref := range refs {
		name := sanitize(ref.Name)
		if name == "" {
			name = ref.ID
		}
		chips = append(chips, s.TagOpen.Render("[image: "+name+"]"))
	}
	hint := s.Faint.Render("alt+x remove")
	line := strings.Join(chips, " ")
	if ansi.StringWidth(line)+1+ansi.StringWidth(hint) <= w {
		line += " " + hint
	}
	return []string{ansi.Truncate(line, w, "…")}
}
