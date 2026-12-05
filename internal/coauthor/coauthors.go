package coauthor

import (
	"slices"
	"sync"
)

// Co-authors are the people a workspace names in a Co-authored-by trailer
// on every commit made in it (the `coauthors` config key, set from the
// settings). A commit-msg hook adds them to every commit made under
// gummi (coauthorhook.go), and MatchesAttribution lets exactly those
// lines through. Any other Co-authored-by line is still what it was: an
// agent signing its own work.
//
// The list is the process's: every gummi
// command reads it once where it opens the workspace, and the settings
// replace it when a person saves.

const coAuthorTrailer = "Co-authored-by: "

var coAuthors struct {
	mu   sync.RWMutex
	list []string
	// the co-author hook: its directory, the workspace root it is scoped
	// to, and whether this process has named it to git
	hooks, root string
	hooked      bool
}

// UseCoAuthors names the co-authors, each "Name <email>", for every commit
// this process makes from here on, and through the co-author hook for
// every commit made under it. An empty list means no trailer. The error is
// the hook's: the commits gummi writes itself carry the trailers either way.
func UseCoAuthors(list []string) error {
	coAuthors.mu.Lock()
	defer coAuthors.mu.Unlock()
	coAuthors.list = slices.Clone(list)
	return syncCoAuthorHook()
}

// CoAuthors is the list UseCoAuthors named.
func CoAuthors() []string {
	coAuthors.mu.RLock()
	defer coAuthors.mu.RUnlock()
	return slices.Clone(coAuthors.list)
}

// CoAuthorTrailers is the configured co-authors as the trailer lines a
// commit message ends with.
func CoAuthorTrailers() []string {
	list := CoAuthors()
	for i, who := range list {
		list[i] = coAuthorTrailer + who
	}
	return list
}
