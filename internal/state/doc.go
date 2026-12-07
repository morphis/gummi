// Package state persists gummi's machinery: session records, each session's
// event log, conversations, decisions, dispatches, allowances, schedules,
// and the session sequence counter (legacy workflow/spec/stack tables remain
// in place for read-only history). Backed by SQLite (modernc.org/sqlite, no
// cgo) under .gummi/state/.
package state
