package ui

import (
	"encoding/json"

	"github.com/morphis/gummi/internal/threadfold"
	"github.com/morphis/gummi/internal/webapi"
)

// webDiff is an edit / write / patch call's change for the web page: the
// TUI's own diff builder, put on the wire. nil for any other call.
func webDiff(tool, detail string, input json.RawMessage) []webapi.DiffFile {
	files := buildToolDiff(tool, threadfold.Sanitize(detail), input)
	var out []webapi.DiffFile
	for _, f := range files {
		wf := webapi.DiffFile{Path: threadfold.Sanitize(f.path)}
		for _, l := range f.lines {
			k := "ctx"
			switch l.kind {
			case diffAdd:
				k = "add"
			case diffDel:
				k = "del"
			case diffHunk:
				k = "hunk"
			}
			wf.Lines = append(wf.Lines, webapi.DiffLine{Kind: k, Text: threadfold.Sanitize(l.text)})
		}
		out = append(out, wf)
	}
	return out
}

// webTodos is the todo panel's list for the web page, or nil when the
// panel is hidden (the TUI's rule: todoVisible).
func webTodos(todos []threadfold.Todo, busy bool) *webapi.TodoList {
	if !todoVisible(todos, busy) {
		return nil
	}
	done, total := threadfold.TodoCounts(todos)
	out := &webapi.TodoList{Done: done, Total: total}
	for _, t := range todos {
		st := "pending"
		switch t.Status {
		case threadfold.TodoInProgress:
			st = "active"
		case threadfold.TodoDone:
			st = "done"
		}
		out.Items = append(out.Items, webapi.TodoItem{Text: threadfold.Sanitize(t.Text), Active: threadfold.Sanitize(t.Active), Status: st})
	}
	return out
}
