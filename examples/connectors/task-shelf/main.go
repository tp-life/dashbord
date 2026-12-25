// Command task-shelf is the official example of a Dashbord dynamic external connector
// (docs/connectors.md): a tiny bookmark / snippet shelf that keeps its data in its own JSON file
// and serves a native-ESM UI that Dashbord injects into the panel. It runs two ways:
//
//   - managed (workbench-managed-v1, the default for users): package it with ./pack.sh and install
//     the archive in 扩展中心 › 添加外部连接器 › 导入本地压缩包 (or from a GitHub release). The
//     panel then runs it itself: it reads WORKBENCH_LISTEN_UNIX / WORKBENCH_LISTEN_ADDR,
//     WORKBENCH_AUTH_TOKEN and WORKBENCH_DATA_DIR from its environment and exits with the panel;
//
//   - external: run it yourself and connect the address,
//
//     go run ./examples/connectors/task-shelf --addr 127.0.0.1:9090 --token secret
//
// then 扩展中心 › 添加外部连接器 › 接入远程地址, http://127.0.0.1:9090, Bearer token "secret".
// Only the Go standard library is used.
package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed ui
var uiFiles embed.FS

const version = "1.1.0"

// managedProtocol is the launch protocol of connectors the panel runs itself.
const managedProtocol = "workbench-managed-v1"

// Item is one shelf entry.
type Item struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	URL       string    `json:"url,omitempty"`
	Note      string    `json:"note,omitempty"`
	Starred   bool      `json:"starred"`
	CreatedAt time.Time `json:"created_at"`
}

type shelf struct {
	path string

	mu    sync.Mutex
	items []Item
	subs  map[chan string]struct{}
}

func (s *shelf) load() error {
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(b, &s.items)
}

// save writes atomically (temp file + rename); callers hold s.mu.
func (s *shelf) save() error {
	b, err := json.MarshalIndent(s.items, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// broadcast tells every SSE subscriber that the list changed; callers hold s.mu.
func (s *shelf) broadcast(event string) {
	for ch := range s.subs {
		select {
		case ch <- event:
		default: // slow subscriber: it will catch up on the next event
		}
	}
}

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func manifest() map[string]any {
	return map[string]any{
		"manifest_version": 2,
		"id":               "task-shelf",
		"name":             "Task Shelf",
		"version":          version,
		"description":      "轻量书签 / 片段库：数据保存在程序自己的 JSON 文件里",
		"author":           "dashbord",
		"homepage":         "https://github.com/tp-life/dashbord/tree/main/examples/connectors/task-shelf",
		"health_path":      "/healthz",
		"api_prefix":       "/api",
		"ui":               map[string]any{"mode": "esm", "base_path": "/dashbord-ui", "entry": "index.js", "style": "style.css", "revision": version},
		"contributes": map[string]any{
			"page":    map[string]any{"title": "书签架", "icon": "book-open", "sub": "外部程序 · 书签与片段"},
			"widgets": []any{map[string]any{"id": "recent", "title": "最近收藏", "default_span": 4, "allow_side": true}},
		},
		"permissions":      []string{"notify"},
		"host_permissions": []string{},
		"services":         []any{map[string]any{"kind": "systemd", "scope": "user", "ref": "task-shelf.service", "name": "Task Shelf"}},
		"install": map[string]any{
			"docs":    "https://github.com/tp-life/dashbord/blob/main/docs/connectors.md",
			"methods": []any{map[string]any{"kind": "github_release", "repo": "tp-life/dashbord", "asset": "task-shelf_{version}_{os}_{arch}.tar.gz", "bin": "task-shelf", "args": []string{"--addr", "127.0.0.1:9090"}}},
		},
		// Managed connector (workbench-managed-v1): the panel installs the package and runs it.
		"runtime": map[string]any{
			"protocol":             managedProtocol,
			"repo":                 "tp-life/dashbord",
			"asset":                "task-shelf_{version}_{os}_{arch}.tar.gz",
			"bin":                  "task-shelf",
			"transports":           []string{"unix", "tcp"},
			"preferred_transport":  "unix",
			"graceful_timeout_sec": 5,
		},
	}
}

// managedEnv is the panel's launch environment when it runs this program itself.
type managedEnv struct {
	transport, unix, addr, token, dataDir string
	parent                                int
}

func readManagedEnv() *managedEnv {
	if os.Getenv("WORKBENCH_PROTOCOL") != managedProtocol {
		return nil
	}
	e := &managedEnv{
		transport: os.Getenv("WORKBENCH_TRANSPORT"), unix: os.Getenv("WORKBENCH_LISTEN_UNIX"), addr: os.Getenv("WORKBENCH_LISTEN_ADDR"),
		token: os.Getenv("WORKBENCH_AUTH_TOKEN"), dataDir: os.Getenv("WORKBENCH_DATA_DIR"),
	}
	fmt.Sscan(os.Getenv("WORKBENCH_PARENT_PID"), &e.parent)
	return e
}

// watchParent exits when the panel that started us is gone (platforms without a parent-death
// signal; on Linux the panel also sets one).
func watchParent(parent int, stop func()) {
	if parent <= 0 {
		return
	}
	for range time.Tick(2 * time.Second) {
		if os.Getppid() != parent {
			log.Printf("面板进程 %d 已退出，Task Shelf 随之退出", parent)
			stop()
			return
		}
	}
}

func main() {
	addr := flag.String("addr", "127.0.0.1:9090", "listen address")
	token := flag.String("token", os.Getenv("TASK_SHELF_TOKEN"), "require this Bearer token (empty = no auth)")
	data := flag.String("data", "", "data file (default ~/.task-shelf/items.json)")
	uiDir := flag.String("ui-dir", "", "serve the UI from this directory instead of the embedded copy (development: edit and Dashbord's dev mode reloads it)")
	printManifest := flag.Bool("print-manifest", false, "print the offline manifest (workbench-connector.json) and exit")
	flag.Parse()
	if *printManifest {
		out := json.NewEncoder(os.Stdout)
		out.SetIndent("", "  ")
		_ = out.Encode(manifest())
		return
	}

	managed := readManagedEnv()
	if managed != nil {
		// Launched by the panel: its token, its address, its data directory.
		*token = managed.token
		if *data == "" && managed.dataDir != "" {
			*data = filepath.Join(managed.dataDir, "items.json")
		}
	}

	path := *data
	if path == "" {
		home, _ := os.UserHomeDir()
		path = filepath.Join(home, ".task-shelf", "items.json")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		log.Fatal(err)
	}
	s := &shelf{path: path, subs: map[chan string]struct{}{}}
	if err := s.load(); err != nil {
		log.Fatalf("读取数据失败: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/dashbord-connector.json", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, manifest())
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": version})
	})
	mux.HandleFunc("GET /api/items", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		out := append([]Item{}, s.items...)
		s.mu.Unlock()
		q := strings.ToLower(r.URL.Query().Get("q"))
		starred := r.URL.Query().Get("starred") == "1"
		filtered := out[:0]
		for _, it := range out {
			if starred && !it.Starred {
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(it.Title+" "+it.URL+" "+it.Note), q) {
				continue
			}
			filtered = append(filtered, it)
		}
		sort.Slice(filtered, func(i, j int) bool { return filtered[i].CreatedAt.After(filtered[j].CreatedAt) })
		writeJSON(w, http.StatusOK, map[string]any{"items": filtered})
	})
	mux.HandleFunc("POST /api/items", func(w http.ResponseWriter, r *http.Request) {
		var in Item
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求格式错误"})
			return
		}
		in.Title = strings.TrimSpace(in.Title)
		if in.Title == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "标题不能为空"})
			return
		}
		in.ID, in.CreatedAt = newID(), time.Now().UTC()
		s.mu.Lock()
		s.items = append(s.items, in)
		err := s.save()
		s.broadcast("items")
		s.mu.Unlock()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, in)
	})
	mux.HandleFunc("PATCH /api/items/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Starred *bool `json:"starred"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求格式错误"})
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		for i := range s.items {
			if s.items[i].ID == r.PathValue("id") {
				if in.Starred != nil {
					s.items[i].Starred = *in.Starred
				}
				if err := s.save(); err != nil {
					writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
					return
				}
				s.broadcast("items")
				writeJSON(w, http.StatusOK, s.items[i])
				return
			}
		}
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "条目不存在"})
	})
	mux.HandleFunc("DELETE /api/items/{id}", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		for i := range s.items {
			if s.items[i].ID == r.PathValue("id") {
				s.items = append(s.items[:i], s.items[i+1:]...)
				if err := s.save(); err != nil {
					writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
					return
				}
				s.broadcast("items")
				writeJSON(w, http.StatusOK, map[string]any{"ok": true})
				return
			}
		}
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "条目不存在"})
	})
	// SSE: one "items" event per change (Dashbord's proxy flushes each event through).
	mux.HandleFunc("GET /api/events", func(w http.ResponseWriter, r *http.Request) {
		fl, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		ch := make(chan string, 8)
		s.mu.Lock()
		s.subs[ch] = struct{}{}
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			delete(s.subs, ch)
			s.mu.Unlock()
		}()
		fmt.Fprint(w, ": connected\n\n")
		fl.Flush()
		ping := time.NewTicker(25 * time.Second)
		defer ping.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case ev := <-ch:
				fmt.Fprintf(w, "event: %s\ndata: {}\n\n", ev)
				fl.Flush()
			case <-ping.C:
				fmt.Fprint(w, ": ping\n\n")
				fl.Flush()
			}
		}
	})
	ui, _ := fs.Sub(uiFiles, "ui")
	if *uiDir != "" {
		ui = os.DirFS(*uiDir)
	}
	mux.Handle("GET /dashbord-ui/", http.StripPrefix("/dashbord-ui/", http.FileServerFS(ui)))

	var h http.Handler = mux
	if *token != "" {
		want := []byte("Bearer " + *token)
		h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
				writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
				return
			}
			mux.ServeHTTP(w, r)
		})
	}

	// Run in the foreground and exit cleanly on SIGTERM, so a systemd / launchd unit can own the
	// process; open event streams end with the signal (their context derives from ctx).
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	network, listen := "tcp", *addr
	if managed != nil {
		go watchParent(managed.parent, stop)
		if managed.transport == "unix" && managed.unix != "" {
			network, listen = "unix", managed.unix
		} else if managed.addr != "" {
			listen = managed.addr
		}
	}
	ln, err := net.Listen(network, listen)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("Task Shelf %s 监听 %s %s（数据文件 %s，认证 %v，托管 %v）", version, network, listen, path, *token != "", managed != nil)
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
