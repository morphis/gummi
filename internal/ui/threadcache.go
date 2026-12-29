package ui

import (
	"encoding/binary"
	"hash/fnv"
	"time"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui/theme"
)

// threadCache caches rendered thread lines for the active session so scrolling,
// spinner ticks, typing, and streaming deltas reuse settled turns instead of
// re-folding JSON events, re-parsing markdown, and re-wrapping prose on every
// frame.
type threadCache struct {
	// History block cache (stored session events -> rendered inner lines).
	histKey   historyCacheKey
	histValid bool
	histLines []string
	histAt    []int

	// Live transcript per-block cache (settled turns reused verbatim; only the
	// streaming tail or changing activity run re-renders).
	trKey    transcriptCacheKey
	trValid  bool
	trBlocks []cachedTranscriptBlock
}

type historyCacheKey struct {
	session    domain.SessionID
	styles     *theme.Styles
	width      int
	outputs    bool
	count      int
	firstSeq   int64
	lastSeq    int64
	lastPayLen int
	lastStatus string
	lastOutLen int
	lastHash   uint64
	allHash    uint64
}

type transcriptCacheKey struct {
	session    domain.SessionID
	styles     *theme.Styles
	width      int
	outputs    bool
	toggleKey  string
	shortModel string
}

type cachedTranscriptBlock struct {
	sig   transcriptBlockSig
	lines []string
}

type transcriptBlockSig struct {
	activity   bool
	author     engine.Author
	by         string
	contentLen int
	hash       uint64
	atUnix     int64
	clampedNow int64 // non-zero only if msg.At was clamped to now
	images     int
	streaming  bool
	// Activity-run fields (when activity == true):
	runLen     int
	live       bool
	lastStatus engine.ToolStatus
	lastOutLen int
}

func eventsCacheHash(events []state.SessionEvent) uint64 {
	h := fnv.New64a()
	var buf [32]byte
	for _, ev := range events {
		binary.LittleEndian.PutUint64(buf[0:8], uint64(ev.Seq)) //nolint:gosec // hash mixing
		binary.LittleEndian.PutUint64(buf[8:16], uint64(len(ev.Payload)))
		binary.LittleEndian.PutUint64(buf[16:24], uint64(len(ev.Output)))
		binary.LittleEndian.PutUint64(buf[24:32], quickStringHash(ev.Payload))
		_, _ = h.Write(buf[:])
		_, _ = h.Write([]byte(ev.Status))
		_, _ = h.Write([]byte{0})
	}
	return h.Sum64()
}

func makeHistoryKey(id domain.SessionID, s *theme.Styles, w int, outputs bool, events []state.SessionEvent) historyCacheKey {
	k := historyCacheKey{
		session: id,
		styles:  s,
		width:   w,
		outputs: outputs,
		count:   len(events),
	}
	if len(events) > 0 {
		first := events[0]
		last := events[len(events)-1]
		k.firstSeq = first.Seq
		k.lastSeq = last.Seq
		k.lastPayLen = len(last.Payload)
		k.lastStatus = last.Status
		k.lastOutLen = len(last.Output)
		k.lastHash = quickStringHash(last.Payload)
		k.allHash = eventsCacheHash(events)
	}
	return k
}

func quickStringHash(s string) uint64 {
	h := fnv.New64a()
	// For very long strings (e.g. multi-KB assistant replies or tool outputs),
	// hashing head + middle + tail + length is O(1) while catching edits at
	// streaming appends or in-place mutations.
	const sample = 256
	if len(s) <= sample*3 {
		_, _ = h.Write([]byte(s))
		return h.Sum64()
	}
	_, _ = h.Write([]byte(s[:sample]))
	mid := len(s) / 2
	_, _ = h.Write([]byte(s[mid-sample/2 : mid+sample/2]))
	_, _ = h.Write([]byte(s[len(s)-sample:]))
	return h.Sum64()
}

func msgBlockSig(msg engine.Message, now time.Time) transcriptBlockSig {
	clamped := int64(0)
	atUnix := msg.At.UnixNano()
	if !now.IsZero() && msg.At.After(now) {
		clamped = now.Truncate(time.Minute).UnixNano()
	}
	return transcriptBlockSig{
		author:     msg.Author,
		by:         msg.By,
		contentLen: len(msg.Content),
		hash:       quickStringHash(msg.Content),
		atUnix:     atUnix,
		clampedNow: clamped,
		images:     len(msg.Images),
		streaming:  msg.Streaming,
	}
}

func activityBlockSig(run []engine.Message, live bool) transcriptBlockSig {
	h := fnv.New64a()
	var totalOut int
	var lastSt engine.ToolStatus
	for _, msg := range run {
		lastSt = msg.ToolStatus
		totalOut += len(msg.ToolOutput)
		_, _ = h.Write([]byte(msg.Author))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(msg.ToolStatus))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(msg.Tool))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(msg.Parent))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(msg.Detail))
		_, _ = h.Write([]byte{0})
		// Mix lengths + bounded samples + timestamps (second precision).
		ch := quickStringHash(msg.Content)
		oh := quickStringHash(msg.ToolOutput)
		ih := quickStringHash(string(msg.ToolInput))
		dh := quickStringHash(msg.Detail)
		var buf [64]byte
		binary.LittleEndian.PutUint64(buf[0:8], ch)
		binary.LittleEndian.PutUint64(buf[8:16], oh)
		binary.LittleEndian.PutUint64(buf[16:24], ih)
		binary.LittleEndian.PutUint64(buf[24:32], dh)
		binary.LittleEndian.PutUint64(buf[32:40], uint64(len(msg.Content)))
		binary.LittleEndian.PutUint64(buf[40:48], uint64(len(msg.ToolOutput)))
		binary.LittleEndian.PutUint64(buf[48:56], uint64(len(msg.ToolInput)))
		binary.LittleEndian.PutUint64(buf[56:64], uint64(msg.At.Unix())) //nolint:gosec // timestamp hash mixing
		_, _ = h.Write(buf[:])
	}
	return transcriptBlockSig{
		activity:   true,
		runLen:     len(run),
		live:       live,
		lastStatus: lastSt,
		lastOutLen: totalOut,
		hash:       h.Sum64(),
	}
}

func (m *Shell) cachedHistoryBlock(id domain.SessionID, s *theme.Styles, events []state.SessionEvent, w int) ([]string, []int) {
	if len(events) == 0 {
		return nil, nil
	}
	key := makeHistoryKey(id, s, w, m.threadOutputs, events)
	if m.tcache.histValid && m.tcache.histKey == key {
		return m.tcache.histLines, m.tcache.histAt
	}
	lines, at := m.historyBlock(s, events, w)
	m.tcache.histKey = key
	m.tcache.histValid = true
	m.tcache.histLines = lines
	m.tcache.histAt = at
	return lines, at
}

func (m *Shell) cachedTranscriptLines(id domain.SessionID, s *theme.Styles, snap engine.Snapshot, w int, showOutput bool, now time.Time, includeQueued bool, toggleKey string) []string {
	shortModel := ""
	if rm := runModel(snap); rm != "" {
		_, _, shortModel = formatModelDisplay("", rm)
	}
	key := transcriptCacheKey{
		session:    id,
		styles:     s,
		width:      w,
		outputs:    showOutput,
		toggleKey:  toggleKey,
		shortModel: shortModel,
	}
	if !m.tcache.trValid || m.tcache.trKey != key {
		m.tcache.trKey = key
		m.tcache.trValid = true
		m.tcache.trBlocks = m.tcache.trBlocks[:0]
	}

	msgTime := func(at time.Time) time.Time {
		if !now.IsZero() && at.After(now) {
			return now
		}
		return at
	}

	var lines []string
	blockIdx := 0
	for i := 0; i < len(snap.Transcript); i++ {
		msg := snap.Transcript[i]
		if isActivityMsg(msg) {
			j := i
			for j < len(snap.Transcript) && isActivityMsg(snap.Transcript[j]) {
				j++
			}
			run := snap.Transcript[i:j]
			live := snap.Busy && j == len(snap.Transcript)
			sig := activityBlockSig(run, live)
			var blkLines []string
			if blockIdx < len(m.tcache.trBlocks) && m.tcache.trBlocks[blockIdx].sig == sig {
				blkLines = m.tcache.trBlocks[blockIdx].lines
			} else {
				blkLines = renderActivityBlock(s, run, w, showOutput, toggleKey)
				if blockIdx < len(m.tcache.trBlocks) {
					m.tcache.trBlocks[blockIdx] = cachedTranscriptBlock{sig: sig, lines: blkLines}
				} else {
					m.tcache.trBlocks = append(m.tcache.trBlocks, cachedTranscriptBlock{sig: sig, lines: blkLines})
				}
			}
			lines = append(lines, blkLines...)
			blockIdx++
			i = j - 1
			continue
		}

		sig := msgBlockSig(msg, now)
		var blkLines []string
		if blockIdx < len(m.tcache.trBlocks) && m.tcache.trBlocks[blockIdx].sig == sig {
			blkLines = m.tcache.trBlocks[blockIdx].lines
		} else {
			blkLines = renderTranscriptMessage(s, msg, shortModel, msgTime(msg.At), w)
			if blockIdx < len(m.tcache.trBlocks) {
				m.tcache.trBlocks[blockIdx] = cachedTranscriptBlock{sig: sig, lines: blkLines}
			} else {
				m.tcache.trBlocks = append(m.tcache.trBlocks, cachedTranscriptBlock{sig: sig, lines: blkLines})
			}
		}
		lines = append(lines, blkLines...)
		blockIdx++
	}
	if blockIdx < len(m.tcache.trBlocks) {
		m.tcache.trBlocks = m.tcache.trBlocks[:blockIdx]
	}

	lines = append(lines, watchLines(s, snap.Watches, w)...)
	lines = append(lines, objectiveLines(s, snap.Objective, w)...)
	if includeQueued {
		lines = append(lines, queuedLines(s, snap.Queued, w)...)
	}
	return lines
}
