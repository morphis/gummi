// Package domain holds gummi's core types: sessions (sessions, agents and a
// session's hidden step sessions), a workflow's recipe and its runs,
// a session's specs, roles, profiles, and the identifiers that tie them
// together. The workflow kinds and stages a session used to walk survive as
// legacy values an old database still holds.
// It has no dependencies on storage, git, or the UI.
package domain
