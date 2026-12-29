package ui

import (
	"context"
	"os/exec"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/morphis/gummi/internal/webapi"
)

// mentionMax bounds how many files one "@word" offers: a picker, not a
// listing of the tree.
const mentionMax = 10

// mentionTimeout bounds the ls-files a keystroke waits on.
const mentionTimeout = 2 * time.Second

// mentionCacheTTL caches git ls-files results per directory so typing "@foo"
// filters in memory on subsequent keystrokes instead of spawning git per char.
const mentionCacheTTL = 5 * time.Second

type fileListCacheEntry struct {
	files []string
	at    time.Time
}

var (
	fileListCacheMu sync.Mutex
	fileListCache   = map[string]fileListCacheEntry{}
)

func cachedRepoFiles(dir string) []string {
	now := time.Now()
	fileListCacheMu.Lock()
	if entry, ok := fileListCache[dir]; ok && now.Sub(entry.at) < mentionCacheTTL {
		files := entry.files
		fileListCacheMu.Unlock()
		return files
	}
	fileListCacheMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), mentionTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	raw := strings.Split(string(out), "\x00")
	files := make([]string, 0, len(raw))
	for _, p := range raw {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		files = append(files, p)
	}
	fileListCacheMu.Lock()
	fileListCache[dir] = fileListCacheEntry{files: files, at: time.Now()}
	fileListCacheMu.Unlock()
	return files
}

// mentionWord is the "@word" a line ends with, without its "@", and
// whether it ends with one at all: the token after the last blank, so a
// mention can sit anywhere in a sentence the person is still typing.
func mentionWord(text string) (string, bool) {
	w, _, _, ok := mentionWordAt(text, len(text))
	return w, ok
}

// mentionWordAt finds the "@word" token containing (or ending at) byte offset
// cursor in text. It returns the word without its "@", the token's [start, end)
// byte offsets in text, and whether that token starts with "@".
func mentionWordAt(text string, cursor int) (word string, start, end int, ok bool) {
	if cursor < 0 {
		cursor = 0
	}
	if cursor > len(text) {
		cursor = len(text)
	}
	start = cursor
	for start > 0 && !isMentionBoundary(text[start-1]) {
		start--
	}
	end = cursor
	for end < len(text) && !isMentionBoundary(text[end]) {
		end++
	}
	tok := text[start:end]
	word, ok = strings.CutPrefix(tok, "@")
	if !ok {
		return "", 0, 0, false
	}
	return word, start, end, true
}

func isMentionBoundary(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

// composerCursorOffset returns the byte offset inside m.threadInput.Value()
// corresponding to the textarea's current (Line, Column).
func (m *Shell) composerCursorOffset() int {
	val := m.threadInput.Value()
	targetLine := m.threadInput.Line()
	targetCol := m.threadInput.Column()
	line := 0
	col := 0
	for i, r := range val {
		if line == targetLine && col == targetCol {
			return i
		}
		if r == '\n' {
			if line == targetLine {
				return i
			}
			line++
			col = 0
			continue
		}
		col++
	}
	return len(val)
}

// setComposerCursorOffset moves m.threadInput's cursor to the given byte
// offset in val.
func (m *Shell) setComposerCursorOffset(val string, offset int) {
	if offset < 0 {
		offset = 0
	}
	if offset > len(val) {
		offset = len(val)
	}
	targetLine := 0
	targetCol := 0
	for _, r := range val[:offset] {
		if r == '\n' {
			targetLine++
			targetCol = 0
			continue
		}
		targetCol++
	}
	m.threadInput.CursorStart()
	for m.threadInput.Line() > 0 {
		m.threadInput.CursorUp()
	}
	for range targetLine {
		m.threadInput.CursorDown()
	}
	m.threadInput.SetCursorColumn(targetCol)
}

// fileCompletions offers the worktree's files a partly typed "@word"
// could name — tracked and untracked alike, ignored ones never — best
// first: a file whose name starts with the word, then one whose path
// does, then one whose path merely holds it. Picking one puts "@<path> "
// in place of the word.
func fileCompletions(dir, word string) []webapi.Completion {
	if dir == "" {
		return nil
	}
	files := cachedRepoFiles(dir)
	if len(files) == 0 {
		return nil
	}
	lower := strings.ToLower(word)
	type hit struct {
		p    string
		rank int
	}
	var hits []hit
	for _, p := range files {
		lp := strings.ToLower(p)
		switch {
		case strings.HasPrefix(strings.ToLower(path.Base(p)), lower):
			hits = append(hits, hit{p, 0})
		case strings.HasPrefix(lp, lower):
			hits = append(hits, hit{p, 1})
		case strings.Contains(lp, lower):
			hits = append(hits, hit{p, 2})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].rank != hits[j].rank {
			return hits[i].rank < hits[j].rank
		}
		if len(hits[i].p) != len(hits[j].p) {
			return len(hits[i].p) < len(hits[j].p)
		}
		return hits[i].p < hits[j].p
	})
	if len(hits) > mentionMax {
		hits = hits[:mentionMax]
	}
	res := make([]webapi.Completion, 0, len(hits))
	for _, h := range hits {
		res = append(res, webapi.Completion{Text: "@" + h.p + " ", Detail: "file", Group: "file"})
	}
	return res
}
