package web

import (
	"net/http"
	"slices"
	"time"

	"github.com/morphis/gummi/internal/webapi"
)

func (h *cardBoard) waitBoard(what string, ok func(webapi.Board) bool) webapi.Board {
	h.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		var b webapi.Board
		if h.call(http.MethodGet, "/api/board", nil, &b) == http.StatusOK && ok(b) {
			return b
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("the board never showed %s: %+v", what, b)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func rowOf(b webapi.Board, id string) (webapi.Row, bool) {
	i := slices.IndexFunc(b.Rows, func(r webapi.Row) bool { return r.ID == id })
	if i < 0 {
		return webapi.Row{}, false
	}
	return b.Rows[i], true
}
