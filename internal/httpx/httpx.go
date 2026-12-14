// Package httpx holds HTTP / WebSocket helpers shared by the panel shell and every module.
package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"dashbord/internal/store"

	"github.com/gorilla/websocket"
)

func WriteJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func WriteErr(w http.ResponseWriter, code int, err error) {
	if errors.Is(err, store.ErrNotFound) {
		code = http.StatusNotFound
	}
	WriteJSON(w, code, map[string]string{"error": err.Error()})
}

// CheckSameOrigin verifies that browser Origin / Sec-Fetch-Site headers match the target server host,
// blocking Cross-Site Request Forgery (CSRF) and Cross-Site WebSocket Hijacking (CSWSH) against 127.0.0.1.
func CheckSameOrigin(r *http.Request) bool {
	if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
		return false
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	// Allow localhost <-> 127.0.0.1 equivalence ONLY when on the exact same port (e.g. Vite dev proxy or localhost URL)
	oHost, oPort, oErr := splitHostPortDefault(u.Host, u.Scheme)
	rHost, rPort, rErr := splitHostPortDefault(r.Host, "http")
	if oErr == nil && rErr == nil && oPort == rPort && IsLoopbackHost(oHost) && IsLoopbackHost(rHost) {
		return true
	}
	return false
}

func splitHostPortDefault(hostport, scheme string) (string, string, error) {
	if h, p, err := net.SplitHostPort(hostport); err == nil {
		return h, p, nil
	}
	defPort := "80"
	if strings.EqualFold(scheme, "https") || strings.EqualFold(scheme, "wss") {
		defPort = "443"
	}
	return hostport, defPort, nil
}

func IsLoopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(h, "[]"))
	return ip != nil && ip.IsLoopback()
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

type viaTokenKey struct{}

// MarkViaToken records on ctx that the request is authorized by a scoped API token (dbt_…) rather
// than the panel session, so handlers open to tokens can narrow what such requests may do.
func MarkViaToken(ctx context.Context) context.Context {
	return context.WithValue(ctx, viaTokenKey{}, true)
}

// ViaToken reports whether r is authorized by a scoped API token.
func ViaToken(r *http.Request) bool {
	v, _ := r.Context().Value(viaTokenKey{}).(bool)
	return v
}
