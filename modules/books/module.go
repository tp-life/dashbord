// Package books implements the 书架 part of 阅读: local EPUB / PDF books with
// per-device reading progress, multi-color highlights and notes, bookmarks, reading statistics, note
// export and an encrypted file channel with manual download.
//
// Multi-device sync (AGENTS.md 1.1-2): own sync module "books" (internal/syncer/adapters/books.go).
// Machine-local state (book_files, BooksLocalKey: watched folder path, upload switch) is excluded.
// Lifecycle follows the rss feature switch (main.go binds it to "rss").
package books

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"

	collectcontract "dashbord/modules/collect/contract"
	notescontract "dashbord/modules/notes/contract"
	rsscontract "dashbord/modules/rss/contract"
)

// Module implements module.Module and module.Lifecycle.
type Module struct {
	st      *Store
	DataDir string
	Events  *events.Bus
	Blobs   BlobChannel
	// Broker reaches notes (export annotations, notes.create.v1) and collect (import a collected
	// file, collect.get_item.v1 / collect.local_file.v1); nil disables both.
	Broker *broker.Broker
	Chats  ChatStore
	AI     LLMStreamer
	// DeviceInfo optionally supplies (deviceID, deviceName) from host sync settings.
	DeviceInfo func() (id, name string)
	// PublicOnly reports whether URL imports must refuse private addresses (server mode).
	PublicOnly func() bool
	// LocalFS reports whether a watched library folder on this host may be read (the file-browser
	// capability; off in server mode unless exec is allowed). Nil means allowed.
	LocalFS func() bool
	// ClientFor returns the reader's proxy-aware client (optional).
	ClientFor func(ctx context.Context, rawURL string) *http.Client

	stopMu       sync.Mutex
	stop, done   chan struct{}
	kick         chan struct{}
	pullMu       sync.Mutex
	pulling      map[string]chan struct{}
	watchMu      sync.Mutex
	watchCache   map[string]watchEntry
	orphanMu     sync.Mutex
	orphanSince  map[string]time.Time
	quotaSkipped map[string]bool
	lastGC       time.Time
}

type watchEntry struct{ sig, sha string }

// New creates the books module bound to the host kernel's *wbstore.Store.
func New(wb *wbstore.Store, dataDir string) *Module {
	return NewWithStore(NewStore(wb), dataDir)
}

// NewWithStore creates the books module with a pre-configured *Store.
func NewWithStore(st *Store, dataDir string) *Module {
	return &Module{
		st: st, DataDir: dataDir, kick: make(chan struct{}, 1), pulling: map[string]chan struct{}{},
		watchCache: map[string]watchEntry{}, orphanSince: map[string]time.Time{}, quotaSkipped: map[string]bool{},
	}
}

// Store returns the books module's store.
func (m *Module) Store() *Store { return m.st }

// Migrations declares the SQLite schema for standalone workbench hosts.
func (m *Module) Migrations() []module.Migration { return Migrations() }

// SyncAdapter returns the books module's multi-device sync adapter.
func (m *Module) SyncAdapter() syncer.Adapter { return NewBooksAdapter(m.st) }

func (m *Module) ID() string { return "books" }

// FeatureID implements module.FeatureBinder: 书架 lives in 阅读 and follows the rss switch.
func (m *Module) FeatureID() string { return "rss" }

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{ID: m.ID(), Title: "书架", Description: "本地 EPUB/PDF 电子书阅读、多端进度与划线笔记", Kind: module.KindBuiltin, Enabled: true, State: "ok",
		Consumes: []module.ConsumedCapability{
			{ID: notescontract.CreateV1.ID, Optional: true},
			{ID: collectcontract.GetItemV1.ID, Optional: true},
			{ID: collectcontract.LocalFileV1.ID, Optional: true},
			{ID: rsscontract.GetChatV1.ID, Optional: true},
			{ID: rsscontract.SaveChatV1.ID, Optional: true},
			{ID: rsscontract.HTTPClientV1, Optional: true},
		}}
}

func (m *Module) Close() error {
	m.Stop()
	return nil
}

func (m *Module) changed(summary string) {
	if m.Events != nil {
		m.Events.Publish(events.Event{Type: TypeBooksChanged, Source: m.ID(), Summary: summary})
	}
}

func (m *Module) device() (id, name string) {
	if m.DeviceInfo != nil {
		id, name = m.DeviceInfo()
	}
	if name == "" {
		name, _ = os.Hostname()
	}
	return id, name
}

func (m *Module) deviceName() string {
	_, n := m.device()
	return n
}

// Mount registers /api/books routes.
func (m *Module) Mount(r chi.Router) {
	r.Route("/books", func(r chi.Router) {
		r.Get("/", m.handleList)
		r.Post("/import", m.handleImport)
		r.Post("/import-url", m.handleImportURL)
		r.Post("/from-collect/{itemID}", m.handleFromCollect)
		r.Get("/files", m.handleFiles)
		r.Get("/stats", m.handleStats)
		r.Get("/settings", m.handleGetSettings)
		r.Put("/settings", m.handlePutSettings)
		r.Post("/scan", m.handleScan)
		r.Patch("/annotations/{aid}", m.handleUpdateAnnotation)
		r.Delete("/annotations/{aid}", m.handleDeleteAnnotation)
		r.Get("/{id}", m.handleGet)
		r.Patch("/{id}", m.handleUpdate)
		r.Delete("/{id}", m.handleDelete)
		r.Get("/{id}/file", m.handleFile)
		r.Get("/{id}/cover", m.handleCover)
		r.Post("/{id}/download", m.handleDownload)
		r.Put("/{id}/progress", m.handleProgress)
		r.Post("/{id}/reading", m.handleReading)
		r.Get("/{id}/annotations", m.handleAnnotations)
		r.Post("/{id}/annotations", m.handleCreateAnnotation)
		r.Get("/{id}/export.md", m.handleExportMarkdown)
		r.Post("/{id}/export-note", m.handleExportNote)
		r.Post("/{id}/chat", m.handleChat)
		r.Get("/{id}/chat-log", m.handleGetChat)
		r.Put("/{id}/chat-log", m.handleSaveChat)
	})
}

func decode(w http.ResponseWriter, r *http.Request, dest any) error {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(dest); err != nil {
		return fmt.Errorf("%w: 请求格式错误", ErrBookInvalid)
	}
	return nil
}

func writeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		httpx.WriteErr(w, http.StatusNotFound, errors.New("书籍或标注不存在"))
	case errors.Is(err, ErrBookInvalid):
		httpx.WriteErr(w, http.StatusBadRequest, errors.New(strings.TrimPrefix(err.Error(), ErrBookInvalid.Error()+": ")))
	case errors.Is(err, module.ErrModuleDisabled):
		httpx.WriteErr(w, http.StatusConflict, errors.New("笔记模块已停用"))
	default:
		httpx.WriteErr(w, http.StatusInternalServerError, err)
	}
}

// fileState is what the shelf shows for a book's file on this device.
func (m *Module) fileState(b *Book) string {
	if _, ok := m.localPath(b.FileSHA256); ok {
		return "local"
	}
	if b.File != nil && b.File.Remote {
		return "remote"
	}
	return "missing"
}

type bookView struct {
	Book
	FileState string `json:"file_state"` // local | remote (download available) | missing (only on another device)
	ReadSecs  int    `json:"read_seconds"`
	// CoverURL replaces the inline cover, which would make the shelf's JSON megabytes large.
	CoverURL string `json:"cover_url,omitempty"`
}

func (m *Module) view(b *Book) bookView {
	if b.File != nil {
		f := *b.File
		f.LocalPath = "" // never needed by the browser
		b.File = &f
	}
	v := bookView{Book: *b, FileState: m.fileState(b), ReadSecs: m.st.BookReadingSeconds(b.ID)}
	if v.Cover != "" {
		sum := sha256.Sum256([]byte(v.Cover))
		v.CoverURL = "/api/books/" + b.ID + "/cover?v=" + hex.EncodeToString(sum[:6])
		v.Cover = ""
	}
	return v
}

func (m *Module) handleList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	books, err := m.st.ListBooks(BookFilter{Status: q.Get("status"), Query: q.Get("q"), Tag: q.Get("tag")})
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]bookView, 0, len(books))
	for i := range books {
		out = append(out, m.view(&books[i]))
	}
	devID, _ := m.device()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"books": out, "device_id": devID})
}

func (m *Module) handleGet(w http.ResponseWriter, r *http.Request) {
	b, err := m.st.GetBook(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	devID, _ := m.device()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"book": m.view(b), "device_id": devID})
}

// handleCover serves the small synced cover (a data URL in the books row). The URL carries a content
// hash, so the browser may keep it for good.
func (m *Module) handleCover(w http.ResponseWriter, r *http.Request) {
	b, err := m.st.GetBook(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	head, data, ok := strings.Cut(b.Cover, ";base64,")
	mimeType := strings.TrimPrefix(head, "data:")
	raw, err := base64.StdEncoding.DecodeString(data)
	switch mimeType {
	case "image/jpeg", "image/png", "image/webp", "image/gif":
	default:
		ok = false
	}
	if !ok || err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", mimeType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	_, _ = w.Write(raw)
}

func (m *Module) handleUpdate(w http.ResponseWriter, r *http.Request) {
	var p BookPatch
	if err := decode(w, r, &p); err != nil {
		writeErr(w, err)
		return
	}
	b, err := m.st.UpdateBook(chi.URLParam(r, "id"), p)
	if err != nil {
		writeErr(w, err)
		return
	}
	m.changed("更新书籍")
	httpx.WriteJSON(w, http.StatusOK, m.view(b))
}

func (m *Module) handleDelete(w http.ResponseWriter, r *http.Request) {
	if err := m.st.DeleteBook(chi.URLParam(r, "id")); err != nil {
		writeErr(w, err)
		return
	}
	m.changed("移除书籍")
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------- import

func (m *Module) handleImport(w http.ResponseWriter, r *http.Request) {
	mr, err := r.MultipartReader()
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请以 multipart 上传文件"))
		return
	}
	type result struct {
		Name    string    `json:"name"`
		Book    *bookView `json:"book,omitempty"`
		Created bool      `json:"created"`
		Error   string    `json:"error,omitempty"`
	}
	var out []result
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		if part.FileName() == "" {
			continue
		}
		name := path.Base(strings.ReplaceAll(part.FileName(), `\`, "/"))
		b, created, err := m.importReader(part, name, "upload")
		res := result{Name: name, Created: created}
		if err != nil {
			res.Error = strings.TrimPrefix(err.Error(), ErrBookInvalid.Error()+": ")
		} else {
			v := m.view(b)
			res.Book = &v
		}
		out = append(out, res)
	}
	if len(out) == 0 {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("没有收到文件"))
		return
	}
	m.changed("导入书籍")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"results": out})
}

func (m *Module) handleFromCollect(w http.ResponseWriter, r *http.Request) {
	res, err := collectcontract.GetItemV1.Invoke(r.Context(), m.Broker, m.ID(), collectcontract.GetItemReq{ID: chi.URLParam(r, "itemID")})
	if broker.IsUnavailable(err) || errors.Is(err, module.ErrModuleDisabled) {
		httpx.WriteErr(w, http.StatusConflict, errors.New("收藏模块不可用"))
		return
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	if !res.Found || res.Item == nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("收藏条目不存在"))
		return
	}
	it := res.Item
	if it.FileSHA256 == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("这条收藏没有文件"))
		return
	}
	lf, err := collectcontract.LocalFileV1.Invoke(r.Context(), m.Broker, m.ID(), collectcontract.LocalFileReq{SHA: it.FileSHA256})
	if err != nil {
		httpx.WriteErr(w, http.StatusConflict, errors.New("收藏模块不可用"))
		return
	}
	if !lf.Found {
		httpx.WriteErr(w, http.StatusConflict, errors.New("这个收藏文件不在本机，请先在收藏中下载"))
		return
	}
	p := lf.Path
	name := it.Title
	if it.FileName != "" {
		name = it.FileName
	}
	b, created, err := m.importLocalCopy(p, name, "collect")
	if err != nil {
		writeErr(w, err)
		return
	}
	m.changed("从收藏转入书架")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"book": m.view(b), "created": created})
}

var errPrivateTarget = errors.New("不允许访问内网地址")

func (m *Module) publicOnly() bool { return m.PublicOnly != nil && m.PublicOnly() }

func (m *Module) checkFetchable(ctx context.Context, raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return errors.New("只支持 http/https 链接")
	}
	if !m.publicOnly() {
		return nil
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil {
		if httpx.BlockedIP(ip) {
			return errPrivateTarget
		}
		return nil
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname())
	if err != nil {
		return fmt.Errorf("无法解析域名: %w", err)
	}
	for _, a := range addrs {
		if httpx.BlockedIP(a) {
			return errPrivateTarget
		}
	}
	return nil
}

func (m *Module) client(ctx context.Context, raw string) *http.Client {
	if m.ClientFor != nil && !m.publicOnly() {
		c := *m.ClientFor(ctx, raw)
		c.Timeout = 10 * time.Minute
		return &c
	}
	tr := &http.Transport{TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 30 * time.Second}
	if m.publicOnly() {
		tr.DialContext = (&net.Dialer{Timeout: 10 * time.Second, Control: httpx.PublicOnlyControl(errPrivateTarget)}).DialContext
	}
	return &http.Client{Transport: tr, Timeout: 10 * time.Minute}
}

// handleImportURL downloads an EPUB / PDF the browser extension found (e.g. a PDF tab).
func (m *Module) handleImportURL(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL  string `json:"url"`
		Name string `json:"name"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if err := m.checkFetchable(r.Context(), req.URL); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	hreq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, req.URL, nil)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	hreq.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130 Safari/537.36")
	resp, err := m.client(r.Context(), req.URL).Do(hreq)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, fmt.Errorf("下载失败: %w", err))
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		httpx.WriteErr(w, http.StatusBadGateway, fmt.Errorf("下载失败: HTTP %d", resp.StatusCode))
		return
	}
	name := strings.TrimSpace(req.Name)
	if _, params, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition")); err == nil && params["filename"] != "" && name == "" {
		name = params["filename"]
	}
	if name == "" {
		if u, err := url.Parse(req.URL); err == nil {
			name, _ = url.PathUnescape(path.Base(u.Path))
		}
	}
	b, created, err := m.importReader(resp.Body, path.Base(name), "url")
	if err != nil {
		writeErr(w, err)
		return
	}
	m.changed("导入书籍")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"book": m.view(b), "created": created})
}

// ---------------------------------------------------------------- files

func (m *Module) handleFile(w http.ResponseWriter, r *http.Request) {
	b, err := m.st.GetBook(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	p, ok := m.localPath(b.FileSHA256)
	if !ok {
		httpx.WriteJSON(w, http.StatusNotFound, map[string]any{"error": "这本书的文件不在本机", "file_state": m.fileState(b)})
		return
	}
	f, err := os.Open(p)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer f.Close()
	st, _ := f.Stat()
	ctype := "application/epub+zip"
	if b.Format == BookFormatPDF {
		ctype = "application/pdf"
	}
	// Book content is untrusted and only parsed by the reader's scripts: never render it directly.
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", ctype)
	disp := "inline"
	if r.URL.Query().Get("download") == "1" {
		disp = "attachment"
	}
	name := b.FileName
	if name == "" {
		name = b.Title + "." + b.Format
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": name}))
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	http.ServeContent(w, r, "", st.ModTime(), f)
}

func (m *Module) handleDownload(w http.ResponseWriter, r *http.Request) {
	b, err := m.st.GetBook(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
	defer cancel()
	if err := m.pull(ctx, b.FileSHA256, b.OriginDevice); err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	b, _ = m.st.GetBook(b.ID)
	m.changed("下载书籍文件")
	httpx.WriteJSON(w, http.StatusOK, m.view(b))
}

// handleFiles is the 书籍文件 overview for the sync settings panel.
func (m *Module) handleFiles(w http.ResponseWriter, _ *http.Request) {
	books, err := m.st.ListBooks(BookFilter{})
	if err != nil {
		writeErr(w, err)
		return
	}
	type row struct {
		ID           string `json:"id"`
		Title        string `json:"title"`
		Format       string `json:"format"`
		Size         int64  `json:"size"`
		State        string `json:"state"` // local | remote | missing
		Uploaded     bool   `json:"uploaded"`
		QuotaSkipped bool   `json:"quota_skipped,omitempty"`
		OriginDevice string `json:"origin_device"`
	}
	cfg := m.st.GetBooksLocalSettings()
	chErr := m.channelHint()
	m.orphanMu.Lock()
	skipped := m.quotaSkipped
	m.orphanMu.Unlock()
	rows := make([]row, 0, len(books))
	var localBytes, remoteBytes int64
	var nLocal, nRemoteOnly, nMissing, nUploaded int
	for i := range books {
		b := &books[i]
		st := m.fileState(b)
		up := b.File != nil && b.File.Remote
		rows = append(rows, row{ID: b.ID, Title: b.Title, Format: b.Format, Size: b.Size, State: st, Uploaded: up, QuotaSkipped: skipped[b.FileSHA256], OriginDevice: b.OriginDevice})
		switch st {
		case "local":
			nLocal++
			localBytes += b.Size
		case "remote":
			nRemoteOnly++
		default:
			nMissing++
		}
		if up {
			nUploaded++
			remoteBytes += b.Size
		}
	}
	chStatus := chErr
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"files": rows, "local": nLocal, "local_bytes": localBytes, "remote_only": nRemoteOnly, "missing": nMissing,
		"uploaded": nUploaded, "remote_bytes": remoteBytes, "upload_enabled": cfg.UploadFiles, "channel_error": chStatus,
	})
}

// channelHint explains (without deriving keys) why files cannot sync, or "" when they can.
func (m *Module) channelHint() string {
	if m.Blobs == nil {
		return "多端同步不可用"
	}
	return m.Blobs.BooksChannelHint()
}

func (m *Module) localFSAllowed() bool { return m.LocalFS == nil || m.LocalFS() }

type settingsView struct {
	BooksLocalSettings
	WatchAllowed bool `json:"watch_allowed"`
}

func (m *Module) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, settingsView{m.st.GetBooksLocalSettings(), m.localFSAllowed()})
}

func (m *Module) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var c BooksLocalSettings
	if err := decode(w, r, &c); err != nil {
		writeErr(w, err)
		return
	}
	if c.WatchDir != "" && !m.localFSAllowed() {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("服务器模式下不能监听本机书库目录（需要开启本机文件浏览能力）"))
		return
	}
	if c.WatchDir != "" {
		dir := c.WatchDir
		if strings.HasPrefix(dir, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				dir = home + dir[1:]
			}
		}
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("书库目录不存在或不是文件夹"))
			return
		}
	}
	out, err := m.st.SaveBooksLocalSettings(c)
	if err != nil {
		writeErr(w, err)
		return
	}
	m.kickWorker()
	httpx.WriteJSON(w, http.StatusOK, settingsView{out, m.localFSAllowed()})
}

func (m *Module) handleScan(w http.ResponseWriter, r *http.Request) {
	n := m.scanWatchDir(r.Context())
	if n > 0 {
		m.changed("书库目录新增书籍")
	}
	m.kickWorker()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"added": n})
}

// ---------------------------------------------------------------- progress & stats

func (m *Module) handleProgress(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Locator string  `json:"locator"`
		Percent float64 `json:"percent"`
		Chapter string  `json:"chapter"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	devID, devName := m.device()
	p, err := m.st.SaveBookProgress(chi.URLParam(r, "id"), devID, devName, req.Locator, req.Percent, req.Chapter)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, p)
}

func (m *Module) handleReading(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Date    string `json:"date"`
		Seconds int    `json:"seconds"`
		Pages   int    `json:"pages"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.Date == "" {
		req.Date = time.Now().Format("2006-01-02")
	}
	devID, _ := m.device()
	if err := m.st.AddBookReading(req.Date, devID, chi.URLParam(r, "id"), req.Seconds, req.Pages); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleStats returns per-day totals for the last N days (client date), today and the streak.
func (m *Module) handleStats(w http.ResponseWriter, r *http.Request) {
	today := r.URL.Query().Get("today")
	if _, err := time.Parse("2006-01-02", today); err != nil {
		today = time.Now().Format("2006-01-02")
	}
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	if days <= 0 || days > 366 {
		days = 30
	}
	t0, _ := time.Parse("2006-01-02", today)
	since := t0.AddDate(0, 0, -(days - 1)).Format("2006-01-02")
	streakSince := t0.AddDate(0, 0, -365).Format("2006-01-02")
	all, err := m.st.ListBookReadingTotals(streakSince)
	if err != nil {
		writeErr(w, err)
		return
	}
	byDate := map[string]BookDayTotal{}
	for _, d := range all {
		byDate[d.Date] = d
	}
	// Streak counts back from today (or yesterday when nothing was read yet today).
	streak := 0
	day := t0
	if byDate[today].Seconds < 60 {
		day = day.AddDate(0, 0, -1)
	}
	for byDate[day.Format("2006-01-02")].Seconds >= 60 {
		streak++
		day = day.AddDate(0, 0, -1)
	}
	out := []BookDayTotal{}
	week := 0
	weekSince := t0.AddDate(0, 0, -6).Format("2006-01-02")
	for _, d := range all {
		if d.Date >= since && d.Date <= today {
			out = append(out, d)
		}
		if d.Date >= weekSince && d.Date <= today {
			week += d.Seconds
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"days": out, "today_seconds": byDate[today].Seconds, "week_seconds": week, "streak": streak,
	})
}

// ---------------------------------------------------------------- annotations

func (m *Module) handleAnnotations(w http.ResponseWriter, r *http.Request) {
	anns, err := m.st.ListBookAnnotations(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"annotations": anns})
}

func (m *Module) handleCreateAnnotation(w http.ResponseWriter, r *http.Request) {
	var a BookAnnotation
	if err := decode(w, r, &a); err != nil {
		writeErr(w, err)
		return
	}
	a.BookID = chi.URLParam(r, "id")
	out, err := m.st.CreateBookAnnotation(a)
	if err != nil {
		writeErr(w, err)
		return
	}
	m.changed("新增书籍标注")
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (m *Module) handleUpdateAnnotation(w http.ResponseWriter, r *http.Request) {
	var p BookAnnotationPatch
	if err := decode(w, r, &p); err != nil {
		writeErr(w, err)
		return
	}
	out, err := m.st.UpdateBookAnnotation(chi.URLParam(r, "aid"), p)
	if err != nil {
		writeErr(w, err)
		return
	}
	m.changed("更新书籍标注")
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (m *Module) handleDeleteAnnotation(w http.ResponseWriter, r *http.Request) {
	if err := m.st.DeleteBookAnnotation(chi.URLParam(r, "aid")); err != nil {
		writeErr(w, err)
		return
	}
	m.changed("删除书籍标注")
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------- export

var colorMark = map[string]string{"yellow": "🟡", "green": "🟢", "blue": "🔵", "purple": "🟣", "red": "🔴"}

// ExportNoteID is the deterministic ID of a book's exported annotations note (re-export updates it,
// and two devices exporting offline converge to one note).
func ExportNoteID(bookID string) string {
	return wbstore.SyncDeterministicUUID5("books", "export", bookID)
}

func quoteLines(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i, l := range lines {
		lines[i] = "> " + strings.TrimRight(l, " \t")
	}
	return strings.Join(lines, "\n")
}

// RenderAnnotationsMarkdown renders a book's highlights, notes and bookmarks grouped by chapter.
func RenderAnnotationsMarkdown(b *Book, anns []BookAnnotation, colors []string) string {
	keep := map[string]bool{}
	for _, c := range colors {
		keep[c] = true
	}
	var sb strings.Builder
	meta := []string{}
	if b.Author != "" {
		meta = append(meta, b.Author)
	}
	meta = append(meta, "导出于 "+time.Now().Format("2006-01-02 15:04"))
	sb.WriteString("> 《" + b.Title + "》 · " + strings.Join(meta, " · ") + "\n")
	sb.WriteString("> 图例：🟡 黄 🟢 绿 🔵 蓝 🟣 紫 🔴 红\n")
	chapter := "\x00"
	n := 0
	for _, a := range anns {
		if a.Kind == BookAnnBookmark {
			continue
		}
		if len(keep) > 0 && !keep[a.Color] {
			continue
		}
		if a.Chapter != chapter {
			chapter = a.Chapter
			title := chapter
			if title == "" {
				title = "未分章节"
			}
			sb.WriteString("\n## " + title + "\n")
		}
		sb.WriteString("\n")
		where := ""
		if a.PageLabel != "" {
			where = "（第 " + a.PageLabel + " 页）"
		}
		if a.Exact != "" {
			sb.WriteString(colorMark[a.Color] + where + "\n\n" + quoteLines(a.Exact) + "\n")
		}
		if a.Note != "" {
			sb.WriteString("\n" + strings.TrimSpace(a.Note) + "\n")
		}
		n++
	}
	marks := 0
	for _, a := range anns {
		if a.Kind == BookAnnBookmark {
			if marks == 0 {
				sb.WriteString("\n## 书签\n\n")
			}
			label := a.Chapter
			if a.PageLabel != "" {
				label += "（第 " + a.PageLabel + " 页）"
			}
			if a.Note != "" {
				label += " — " + a.Note
			}
			if strings.TrimSpace(label) == "" {
				label = fmt.Sprintf("%.0f%%", a.Pos*100)
			}
			sb.WriteString("- " + label + "\n")
			marks++
		}
	}
	if n == 0 && marks == 0 {
		sb.WriteString("\n（还没有标注）\n")
	}
	return sb.String()
}

func parseColors(r *http.Request) []string {
	var out []string
	for _, c := range strings.Split(r.URL.Query().Get("colors"), ",") {
		if c = strings.TrimSpace(c); c != "" {
			out = append(out, c)
		}
	}
	return out
}

func (m *Module) handleExportMarkdown(w http.ResponseWriter, r *http.Request) {
	b, err := m.st.GetBook(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	anns, _ := m.st.ListBookAnnotations(b.ID)
	md := "# 《" + b.Title + "》读书笔记\n\n" + RenderAnnotationsMarkdown(b, anns, parseColors(r))
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": b.Title + " 读书笔记.md"}))
	_, _ = io.WriteString(w, md)
}

func (m *Module) handleExportNote(w http.ResponseWriter, r *http.Request) {
	b, err := m.st.GetBook(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	if m.Broker == nil {
		httpx.WriteErr(w, http.StatusConflict, errors.New("笔记模块不可用"))
		return
	}
	anns, _ := m.st.ListBookAnnotations(b.ID)
	n, err := notescontract.CreateV1.Invoke(r.Context(), m.Broker, m.ID(), notescontract.CreateReq{
		ID:        ExportNoteID(b.ID),
		Title:     "《" + b.Title + "》读书笔记",
		Markdown:  RenderAnnotationsMarkdown(b, anns, parseColors(r)),
		Overwrite: true,
		Source:    "书架导出标注",
	})
	if errors.Is(err, module.ErrModuleDisabled) || broker.IsUnavailable(err) {
		httpx.WriteErr(w, http.StatusConflict, errors.New("笔记模块不可用"))
		return
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"note_id": n.ID, "title": n.Title})
}
