// Package wsx holds the WebSocket helpers shared by host modules (terminals, log tails, frp/local
// service consoles): a same-origin upgrader, a write-serialising JSON writer and a UTF-8 safe splitter.
package wsx

import (
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"
	"github.com/tp-life/dashbord/pkg/workbench/httpx"
)

// WSUpgrader is the shared WebSocket upgrader; it enforces the same-origin policy.
var WSUpgrader = websocket.Upgrader{
	CheckOrigin: httpx.CheckSameOrigin,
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
