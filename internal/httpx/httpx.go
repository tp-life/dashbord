// Package httpx aliases pkg/workbench/httpx and adds Dashbord's WebSocket helpers and
// internal/store.ErrNotFound status mapping.
package httpx

import (
	"errors"
	"net/http"
	"sync"
	"time"
	"unicode/utf8"

	"dashbord/internal/store"

	"github.com/gorilla/websocket"
	wbhttpx "github.com/tp-life/dashbord/pkg/workbench/httpx"
)

// Re-export kernel HTTP & SSRF helpers so context keys and guards are shared with modules/*.
var (
	WriteJSON         = wbhttpx.WriteJSON
	CheckSameOrigin   = wbhttpx.CheckSameOrigin
	IsLoopbackHost    = wbhttpx.IsLoopbackHost
	MarkViaToken      = wbhttpx.MarkViaToken
	ViaToken          = wbhttpx.ViaToken
	ErrPrivateAddress = wbhttpx.ErrPrivateAddress
	BlockedIP         = wbhttpx.BlockedIP
	PublicOnlyControl = wbhttpx.PublicOnlyControl
)

func WriteErr(w http.ResponseWriter, code int, err error) {
	if errors.Is(err, store.ErrNotFound) {
		code = http.StatusNotFound
	}
	wbhttpx.WriteErr(w, code, err)
}

// WSUpgrader is the shared WebSocket upgrader; it enforces the same-origin policy.
var WSUpgrader = websocket.Upgrader{
	CheckOrigin: CheckSameOrigin,
}

// WSWriter serialises concurrent JSON writes onto a single WebSocket connection.
type WSWriter struct {
	Conn *websocket.Conn
	mu   sync.Mutex
}

func NewWSWriter(c *websocket.Conn) *WSWriter { return &WSWriter{Conn: c} }

func (w *WSWriter) SendJSON(v any) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = w.Conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return w.Conn.WriteJSON(v)
}

// SplitIncompleteUTF8 splits b into a prefix that does not end inside a multi-byte UTF-8 sequence and the
// incomplete trailing bytes (at most 3) that should be prepended to the next read.
func SplitIncompleteUTF8(b []byte) ([]byte, []byte) {
	for i := len(b) - 1; i >= 0 && i >= len(b)-utf8.UTFMax+1; i-- {
		if utf8.RuneStart(b[i]) {
			if !utf8.FullRune(b[i:]) {
				return b[:i], b[i:]
			}
			break
		}
	}
	return b, nil
}
