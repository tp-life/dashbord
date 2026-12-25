// Command live-board is the iframe-mode + Tier 3 sync reference implementation of a Dashbord
// dynamic external connector (Architecture Plan §6.5 & §7 Tier 3):
//
//  1. Embeds its own web page in Dashbord's strict opaque-origin iframe sandbox (`ui.mode: "iframe"`,
//     `ui.iframe_base_path_aware: true`, `ui.bridge: true`) and syncs theme tokens + host Toasts
//     via `/sdk/dashbord-embed-sdk.js` (`postMessage` + one-time `channelNonce`).
//
//  2. Exposes `/dashbord-sync/v1/{export,apply,restore}` (`sync_path: "/dashbord-sync/v1"`) so
//     Dashbord's multi-device sync engine replicates board messages across devices with end-to-end
//     encryption while this external process never touches R2 credentials.
//
//     go run ./examples/connectors/live-board --addr 127.0.0.1:9091 --token secret
package main

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
)

//go:embed web
var webFiles embed.FS

const version = "1.1.0"

// Message is one board entry.
type Message struct {
	ID   int64     `json:"id"`
	Key  string    `json:"key,omitempty"`
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

type syncItem struct {
	Key       string          `json:"key"`
	Data      json.RawMessage `json:"data"`
	UpdatedAt time.Time       `json:"updated_at"`
}

type board struct {
	mu    sync.Mutex
	next  int64
	msgs  []Message
	conns map[*websocket.Conn]*sync.Mutex
}

func (b *board) broadcast(ev map[string]any) {
	b.mu.Lock()
	conns := make(map[*websocket.Conn]*sync.Mutex, len(b.conns))
	for c, mu := range b.conns {
		conns[c] = mu
	}
	b.mu.Unlock()
	for c, mu := range conns {
		mu.Lock()
		_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
		_ = c.WriteJSON(ev)
		mu.Unlock()
	}
}

func (b *board) add(text string) Message {
	b.mu.Lock()
	b.next++
	now := time.Now().UTC()
	m := Message{
		ID:   b.next,
		Key:  fmt.Sprintf("msg-%d-%d", now.UnixMilli(), b.next),
		Text: text,
		At:   now,
	}
	b.msgs = append(b.msgs, m)
	if len(b.msgs) > 200 {
		b.msgs = b.msgs[len(b.msgs)-200:]
	}
	b.mu.Unlock()
	b.broadcast(map[string]any{"type": "message", "message": m})
	return m
}

func (b *board) upsertFromSync(key string, text string, at time.Time) Message {
	b.mu.Lock()
	if at.IsZero() {
		at = time.Now().UTC()
	}
	for i := range b.msgs {
		if b.msgs[i].Key == key {
			b.msgs[i].Text = text
			b.msgs[i].At = at
			m := b.msgs[i]
			b.mu.Unlock()
			b.broadcast(map[string]any{"type": "message", "message": m})
			return m
		}
	}
	b.next++
	m := Message{ID: b.next, Key: key, Text: text, At: at}
	b.msgs = append(b.msgs, m)
	sort.Slice(b.msgs, func(i, j int) bool { return b.msgs[i].At.Before(b.msgs[j].At) })
	if len(b.msgs) > 200 {
		b.msgs = b.msgs[len(b.msgs)-200:]
	}
	b.mu.Unlock()
	b.broadcast(map[string]any{"type": "message", "message": m})
	return m
}

func (b *board) deleteFromSync(key string) {
	b.mu.Lock()
	out := b.msgs[:0]
	for _, m := range b.msgs {
		if m.Key != key {
			out = append(out, m)
		}
	}
	b.msgs = out
	b.mu.Unlock()
}

func (b *board) exportSync() []syncItem {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]syncItem, 0, len(b.msgs))
	for _, m := range b.msgs {
		k := m.Key
		if k == "" {
			k = "msg-" + strconv.FormatInt(m.ID, 10)
		}
		raw, _ := json.Marshal(map[string]any{
			"text": m.Text,
			"at":   m.At.UTC().Format(time.RFC3339Nano),
		})
		out = append(out, syncItem{Key: k, Data: raw, UpdatedAt: m.At.UTC()})
	}
	return out
}

func manifest() map[string]any {
	return map[string]any{
		"manifest_version": 2,
		"id":               "live-board",
		"name":             "Live Board",
		"version":          version,
		"description":      "iframe 沙箱桥接 + Tier 3 同步示例：主题自动对齐、宿主通知与跨端留言同步",
		"health_path":      "/healthz",
		"api_prefix":       "/api",
		"sync_path":        "/dashbord-sync/v1",
		"permissions":      []string{"notify"},
		"ui": map[string]any{
			"mode":                   "iframe",
			"iframe_path":            "/",
			"iframe_base_path_aware": true,
			"bridge":                 true,
		},
		"contributes": map[string]any{"page": map[string]any{"title": "留言板", "icon": "radio"}},
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func main() {
	addr := flag.String("addr", "127.0.0.1:9091", "listen address")
	token := flag.String("token", os.Getenv("LIVE_BOARD_TOKEN"), "require this Bearer token (empty = no auth)")
	flag.Parse()

	b := &board{conns: map[*websocket.Conn]*sync.Mutex{}}
	// Dashbord strips the browser's Origin before tunnelling (it checked it itself); a direct
	// browser visit sends this program's own origin.
	up := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool {
		o := r.Header.Get("Origin")
		return o == "" || strings.HasSuffix(o, "://"+r.Host)
	}}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/dashbord-connector.json", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, manifest())
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) })
	mux.HandleFunc("GET /__dashbord_embed_sdk.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		_, _ = w.Write([]byte("/* standalone mode: Dashbord host embed SDK is injected when embedded */\n"))
	})
	mux.HandleFunc("GET /api/messages", func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		out := append([]Message{}, b.msgs...)
		b.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"messages": out})
	})
	mux.HandleFunc("POST /api/messages", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Text string `json:"text"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in); err != nil || strings.TrimSpace(in.Text) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "text is required"})
			return
		}
		writeJSON(w, http.StatusOK, b.add(strings.TrimSpace(in.Text)))
	})

	// Tier 3 External Connector Sync Protocol (`/dashbord-sync/v1`):
	mux.HandleFunc("GET /dashbord-sync/v1/export", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"items": b.exportSync()})
	})
	mux.HandleFunc("POST /dashbord-sync/v1/apply", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Key     string `json:"key"`
			Deleted bool   `json:"deleted"`
			Data    struct {
				Text string `json:"text"`
				At   string `json:"at"`
			} `json:"data"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil || strings.TrimSpace(in.Key) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid sync apply payload"})
			return
		}
		if in.Deleted {
			b.deleteFromSync(in.Key)
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}
		at, _ := time.Parse(time.RFC3339Nano, in.Data.At)
		b.upsertFromSync(in.Key, in.Data.Text, at)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /dashbord-sync/v1/restore", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Items []struct {
				Key  string `json:"key"`
				Data struct {
					Text string `json:"text"`
					At   string `json:"at"`
				} `json:"data"`
			} `json:"items"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid sync restore payload"})
			return
		}
		for _, it := range in.Items {
			if it.Key == "" || it.Data.Text == "" {
				continue
			}
			at, _ := time.Parse(time.RFC3339Nano, it.Data.At)
			b.upsertFromSync(it.Key, it.Data.Text, at)
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "restored": len(in.Items)})
	})

	mux.HandleFunc("GET /api/ws", func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		mu := &sync.Mutex{}
		b.mu.Lock()
		b.conns[c] = mu
		n := len(b.conns)
		b.mu.Unlock()
		log.Printf("WebSocket 已连接（共 %d 个）", n)
		defer func() {
			b.mu.Lock()
			delete(b.conns, c)
			b.mu.Unlock()
			c.Close()
		}()
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
	})
	sub, _ := fs.Sub(webFiles, "web")
	mux.Handle("GET /", http.FileServerFS(sub))

	var h http.Handler = mux
	if *token != "" {
		want := []byte("Bearer " + *token)
		h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/healthz" && subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			mux.ServeHTTP(w, r)
		})
	}

	srv := &http.Server{Addr: *addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	log.Printf("Live Board %s 监听 http://%s（认证 %v）", version, *addr, *token != "")
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
