// Command live-board is the iframe-mode example of a Dashbord dynamic external connector
// (docs/connectors.md §7): a shared message board whose own web page Dashbord embeds in a
// sandboxed iframe, with live updates over a WebSocket.
//
//	go run ./examples/connectors/live-board --addr 127.0.0.1:9091 --token secret
//
// Then in Dashbord: 扩展中心 › 外部连接器 › 添加外部连接器, address http://127.0.0.1:9091, Bearer
// token "secret".
//
// What makes a program embeddable (manifest ui.iframe_base_path_aware: true): Dashbord serves the
// page under /connectors-embed/<id>/<token>/, so every URL in the page is relative ("app.js",
// "api/messages", new URL("api/ws", location.href)) and nothing assumes it lives at "/". The page
// runs in an opaque-origin sandbox: no cookies, no localStorage; the panel authenticates to this
// program with the injected Bearer token instead. The same page also works opened directly.
package main

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
)

//go:embed web
var webFiles embed.FS

const version = "1.0.0"

// Message is one board entry.
type Message struct {
	ID   int64     `json:"id"`
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

type board struct {
	mu    sync.Mutex
	next  int64
	msgs  []Message
	conns map[*websocket.Conn]*sync.Mutex
}

func (b *board) add(text string) Message {
	b.mu.Lock()
	b.next++
	m := Message{ID: b.next, Text: text, At: time.Now()}
	b.msgs = append(b.msgs, m)
	if len(b.msgs) > 200 {
		b.msgs = b.msgs[len(b.msgs)-200:]
	}
	conns := make(map[*websocket.Conn]*sync.Mutex, len(b.conns))
	for c, mu := range b.conns {
		conns[c] = mu
	}
	b.mu.Unlock()
	for c, mu := range conns {
		mu.Lock()
		_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
		_ = c.WriteJSON(map[string]any{"type": "message", "message": m})
		mu.Unlock()
	}
	return m
}

func manifest() map[string]any {
	return map[string]any{
		"manifest_version": 1,
		"id":               "live-board",
		"name":             "Live Board",
		"version":          version,
		"description":      "iframe 模式示例：嵌入自己的页面，经 WebSocket 实时刷新",
		"health_path":      "/healthz",
		"api_prefix":       "/api",
		"ui": map[string]any{
			"mode":                   "iframe",
			"iframe_path":            "/",
			"iframe_base_path_aware": true,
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
