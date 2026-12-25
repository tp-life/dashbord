// Package assets implements the 素材中心 module:
// multi-OSS bucket management + optional local media volumes, grouped tags, project collections,
// video/audio preview pipelines (ffprobe/ffmpeg poster, hover sprite sheet, waveform),
// S3 multipart uploads, presigned playback, and safe deletion.
//
// Multi-device sync (AGENTS.md 1.1-2): own sync module "assets" (internal/syncer/adapters/assets.go).
package assets

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	collectcontract "dashbord/modules/collect/contract"
	notescontract "dashbord/modules/notes/contract"
	projectscontract "dashbord/modules/projects/contract"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/objstore"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"

	"github.com/go-chi/chi/v5"
)

// AssetView wraps Asset with computed URLs for frontend rendering and copy buttons.
type AssetView struct {
	Asset
	SourceName string            `json:"source_name,omitempty"`
	SourceKind string            `json:"source_kind,omitempty"`
	ReadOnly   bool              `json:"read_only,omitempty"`
	PublicURL  string            `json:"public_url,omitempty"`
	ThumbURL   string            `json:"thumb_url,omitempty"`
	PreviewURL string            `json:"preview_url,omitempty"`
	SpriteURL  string            `json:"sprite_url,omitempty"`
	PresetURLs map[string]string `json:"preset_urls,omitempty"`
}

// Module implements module.Module, module.Lifecycle, and module.Summarizer.
type Module struct {
	st      *Store
	Events  *events.Bus
	AI      LLMStreamer
	DataDir string
	// Broker reaches collect for /api/assets/from-collect/{id} (collect.get_item.v1 and
	// collect.local_file.v1); without one, collected files are read from DataDir/collect/blobs.
	Broker       *broker.Broker
	LocalAllowed func() bool // false in server-only deployments where host filesystem access is disabled

	ffmpegPath  string
	ffprobePath string
	magickPath  string
	sipsPath    string

	mpMu       sync.Mutex
	mpSessions map[string]*multipartSession

	mediaSemOnce  sync.Once
	mediaSem      chan struct{}
	probeFlight   inflightGroup[Asset]
	previewFlight inflightGroup[[]byte]

	jobsOnce sync.Once
	jobs     *jobManager

	stopMu sync.Mutex
	stop   chan struct{}
}

// New creates the assets module bound to the host kernel's *wbstore.Store.
func New(wb *wbstore.Store, dataDir string) *Module {
	return NewWithStore(NewStore(wb), dataDir)
}

// NewWithStore creates the assets module with a pre-configured *Store.
func NewWithStore(st *Store, dataDir string) *Module {
	ff, fp := detectFFTools()
	mk, sp := detectImageTools()
	return &Module{
		st:          st,
		DataDir:     dataDir,
		ffmpegPath:  ff,
		ffprobePath: fp,
		magickPath:  mk,
		sipsPath:    sp,
		mpSessions:  map[string]*multipartSession{},
	}
}

// Store returns the assets module's store.
func (m *Module) Store() *Store { return m.st }

// Migrations declares the SQLite schema for standalone workbench hosts.
func (m *Module) Migrations() []module.Migration { return Migrations() }

// SyncAdapter returns the assets module's multi-device sync adapter.
func (m *Module) SyncAdapter() syncer.Adapter { return NewAssetsAdapter(m.st) }

func (m *Module) ID() string { return "assets" }

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ID:          m.ID(),
		Title:       "素材中心",
		Description: "多 OSS 与本机多媒体素材库：图片、视频、音频标签检索、预览与项目素材包",
		Kind:        module.KindBuiltin,
		Enabled:     true,
		State:       "ok",
		Consumes: []module.ConsumedCapability{
			{ID: collectcontract.GetItemV1.ID, Optional: true},
			{ID: collectcontract.LocalFileV1.ID, Optional: true},
			{ID: notescontract.ScanContentV1.ID, Optional: true},
			{ID: notescontract.MetaV1.ID, Optional: true},
			{ID: notescontract.ListV1.ID, Optional: true},
			{ID: projectscontract.LocalRefsV1.ID, Optional: true},
		},
	}
}

func (m *Module) Start() {
	m.stopMu.Lock()
	if m.stop != nil {
		m.stopMu.Unlock()
		return
	}
	ch := make(chan struct{})
	m.stop = ch
	m.stopMu.Unlock()
	_ = m.st.EnsureDefaultAssetTagGroups()
	go m.backgroundLoop(ch)
}

func (m *Module) backgroundLoop(stop <-chan struct{}) {
	// Clean orphaned upload staging dirs left from a previous run.
	m.cleanupExpiredMultipartSessions(time.Now())
	cleanupTicker := time.NewTicker(30 * time.Minute)
	autoScanTicker := time.NewTicker(time.Minute)
	defer cleanupTicker.Stop()
	defer autoScanTicker.Stop()
	for {
		select {
		case <-stop:
			return
		case now := <-cleanupTicker.C:
			m.cleanupExpiredMultipartSessions(now)
		case now := <-autoScanTicker.C:
			m.runDueAutoScans(now)
		}
	}
}

func (m *Module) Stop() {
	m.stopMu.Lock()
	ch := m.stop
	m.stop = nil
	m.stopMu.Unlock()
	if ch != nil {
		close(ch)
	}
	m.cancelAllJobs()
}

func (m *Module) Close() error {
	m.Stop()
	return nil
}

func (m *Module) localAllowed() bool {
	if m.LocalAllowed == nil {
		return true
	}
	return m.LocalAllowed()
}

func (m *Module) changed(summary string) {
	if m.Events != nil {
		m.Events.Publish(events.Event{Type: TypeAssetsChanged, Source: m.ID(), Summary: summary})
	}
}

// Summary reports counts for the workbench.
func (m *Module) Summary(_ context.Context) (module.Summary, error) {
	c, err := m.st.GetAssetCounts()
	if err != nil {
		return module.Summary{}, err
	}
	srcs, _ := m.st.ListAssetSources()
	headline := "还没有纳管素材"
	if c.All > 0 {
		headline = fmt.Sprintf("共 %d 份素材（图 %d · 视 %d · 音 %d）", c.All, c.ByKind[AssetKindImage], c.ByKind[AssetKindVideo], c.ByKind[AssetKindAudio])
	}
	return module.Summary{
		ModuleID:  m.ID(),
		Title:     "素材中心",
		Kind:      module.KindBuiltin,
		State:     module.ToneOK,
		Headline:  headline,
		UpdatedAt: time.Now().UTC(),
		Metrics: []module.Metric{
			{Key: "all", Label: "全部", Value: strconv.Itoa(c.All)},
			{Key: "sources", Label: "存储源", Value: strconv.Itoa(len(srcs))},
			{Key: "untagged", Label: "待打标", Value: strconv.Itoa(c.Untagged)},
		},
	}, nil
}

// Mount registers all /assets routes (mounted under /api by core).
func (m *Module) Mount(r chi.Router) {
	r.Route("/assets", func(r chi.Router) {
		r.Get("/capabilities", m.handleCapabilities)
		r.Get("/counts", m.handleCounts)

		// Storage sources
		r.Get("/sources", m.handleListSources)
		r.Post("/sources", m.handleCreateSource)
		r.Patch("/sources/{id}", m.handleUpdateSource)
		r.Delete("/sources/{id}", m.handleDeleteSource)
		r.Post("/sources/{id}/test", m.handleTestSource)
		r.Put("/sources/{id}/local-binding", m.handleLocalBinding)
		r.Post("/sources/{id}/scan", m.handleScanSource)
		r.Get("/sources/{id}/browse", m.handleBrowseSource)
		r.Get("/sources/{id}/ignored", m.handleListIgnored)
		r.Post("/sources/{id}/ignored/restore", m.handleRestoreIgnored)

		// Items
		r.Get("/items", m.handleListItems)
		r.Post("/items/upload", m.handleUpload)
		r.Post("/items/batch", m.handleBatchItems)
		r.Post("/items/batch-ai-tag", m.handleBatchAITag)
		r.Get("/items/{id}", m.handleGetItem)
		r.Patch("/items/{id}", m.handleUpdateItem)
		r.Delete("/items/{id}", m.handleDeleteItem)
		r.Post("/items/{id}/restore", m.handleRestoreItem)
		r.Post("/items/{id}/play-url", m.handlePlayURL)
		r.Get("/items/{id}/stream", m.handleStreamItem)
		r.Get("/items/{id}/thumb", m.handleItemThumb)
		r.Get("/items/{id}/preview", m.handleItemPreview)
		r.Get("/items/{id}/sprite", m.handleItemSprite)
		r.Get("/items/{id}/waveform", m.handleItemWaveform)
		r.Post("/items/{id}/probe", m.handleProbeItem)
		r.Patch("/items/{id}/probe-client", m.handleProbeClient)
		r.Post("/items/{id}/ai-tag", m.handleAITagItem)
		r.Get("/items/{id}/usages", m.handleItemUsages)
		r.Get("/items/{id}/similar", m.handleFindSimilarItem)

		// Multipart upload
		r.Post("/uploads/multipart/init", m.handleMultipartInit)
		r.Put("/uploads/multipart/{uploadId}/part/{partNum}", m.handleMultipartPart)
		r.Post("/uploads/multipart/{uploadId}/complete", m.handleMultipartComplete)
		r.Delete("/uploads/multipart/{uploadId}", m.handleMultipartAbort)

		// Tag groups & tags
		r.Get("/tag-groups", m.handleListTagGroups)
		r.Post("/tag-groups", m.handleCreateTagGroup)
		r.Patch("/tag-groups/{id}", m.handleUpdateTagGroup)
		r.Delete("/tag-groups/{id}", m.handleDeleteTagGroup)

		r.Get("/tags", m.handleListTags)
		r.Post("/tags", m.handleCreateTag)
		r.Patch("/tags/{id}", m.handleUpdateTag)
		r.Delete("/tags/{id}", m.handleDeleteTag)

		// Collections
		r.Get("/collections", m.handleListCollections)
		r.Post("/collections", m.handleCreateCollection)
		r.Patch("/collections/{id}", m.handleUpdateCollection)
		r.Delete("/collections/{id}", m.handleDeleteCollection)
		r.Post("/collections/{id}/move", m.handleMoveCollection)
		r.Post("/collections/{id}/items", m.handleCollectionAddItems)
		r.Post("/collections/{id}/items/move", m.handleMoveCollectionItems)
		r.Delete("/collections/{id}/items", m.handleCollectionRemoveItems)
		r.Get("/collections/{id}/credits", m.handleCollectionCredits)
		r.Get("/collections/{id}/manifest", m.handleCollectionManifest)
		r.Post("/collections/{id}/export-local", m.handleCollectionExportLocal)

		// Markers
		r.Get("/items/{id}/markers", m.handleListMarkers)
		r.Post("/items/{id}/markers", m.handleCreateMarker)
		r.Patch("/markers/{markerId}", m.handleUpdateMarker)
		r.Delete("/markers/{markerId}", m.handleDeleteMarker)

		// Saved filters
		r.Get("/saved-filters", m.handleListSavedFilters)
		r.Post("/saved-filters", m.handleCreateSavedFilter)
		r.Patch("/saved-filters/{id}", m.handleUpdateSavedFilter)
		r.Delete("/saved-filters/{id}", m.handleDeleteSavedFilter)

		// Cross-module integrations
		r.Post("/from-collect/{collectItemId}", m.handleImportFromCollect)

		// Storage analytics, SHA-256 deduplication & perceptual similarity
		r.Get("/analytics/storage", m.handleAnalyticsStorage)
		r.Get("/analytics/duplicates", m.handleAnalyticsDuplicates)
		r.Post("/analytics/duplicates/merge", m.handleMergeDuplicates)
		r.Post("/analytics/backfill-sha256", m.handleBackfillSHA256)
		r.Get("/analytics/similar", m.handleAnalyticsSimilar)
		r.Post("/analytics/similar/backfill", m.handleBackfillSimilarHashes)

		// Background jobs
		r.Get("/jobs", m.handleListJobs)
		r.Get("/jobs/{jobId}", m.handleGetJob)
		r.Post("/jobs/{jobId}/cancel", m.handleCancelJob)
		r.Post("/jobs/scan", m.handleStartScanJob)
		r.Post("/jobs/ai-tag", m.handleStartAITagJob)
		r.Post("/jobs/probe", m.handleStartProbeJob)
		r.Post("/jobs/backfill-sha256", m.handleStartBackfillSHA256Job)

		// Cache maintenance
		r.Delete("/cache", m.handleClearCache)
	})
}

// ---------- Helpers ----------

func s3ClientFromSource(src AssetSource) (*objstore.Client, error) {
	if src.Kind != AssetSourceS3 {
		return nil, errors.New("该存储源不是 S3/OSS 类型")
	}
	return objstore.New(objstore.Config{
		Endpoint:   src.Endpoint,
		Region:     src.Region,
		Bucket:     src.Bucket,
		AccessKey:  src.AccessKey,
		SecretKey:  src.SecretKey,
		PathStyle:  src.PathStyle,
		PublicACL:  src.PublicACL,
		PublicBase: src.PublicBase,
	})
}

func expandHome(p string) string {
	p = strings.TrimSpace(p)
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func (m *Module) resolveLocalAssetPath(src AssetSource, objectKey string) (string, error) {
	root := expandHome(src.LocalRootPath)
	if root == "" {
		return "", errors.New("本机尚未绑定该素材卷的目录路径")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", fmt.Errorf("本机目录不存在或不可访问: %w", err)
	}
	cleanKey := NormalizeAssetObjectKey(objectKey)
	candidate := filepath.Join(realRoot, filepath.FromSlash(cleanKey))
	realTarget, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(realRoot, realTarget)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return "", errors.New("非法路径：越出本机素材卷根目录")
	}
	return realTarget, nil
}

func (m *Module) resolveLocalAssetPathForWrite(src AssetSource, objectKey string) (string, error) {
	root := expandHome(src.LocalRootPath)
	if root == "" {
		return "", errors.New("本机尚未绑定该素材卷的目录路径")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	cleanKey := NormalizeAssetObjectKey(objectKey)
	target := filepath.Join(absRoot, filepath.FromSlash(cleanKey))
	rel, err := filepath.Rel(absRoot, target)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return "", errors.New("非法写入路径")
	}
	return target, nil
}

func applyCDNPreset(baseURL, objectKey string, p AssetCDNPreset) string {
	suf := strings.TrimSpace(p.Suffix)
	if suf == "" {
		return baseURL
	}
	if strings.Contains(suf, "{key}") {
		return strings.ReplaceAll(suf, "{key}", objectKey)
	}
	if strings.HasPrefix(suf, "?") || strings.HasPrefix(suf, "!") || strings.HasPrefix(suf, "/") {
		return baseURL + suf
	}
	return baseURL + "?" + suf
}

// publiclyReadable reports whether object URLs of a source open without a signature, as far as its settings
// tell. Other addresses would only work for the owner, so none are handed out.
func publiclyReadable(src AssetSource) bool {
	return src.PublicACL || strings.TrimSpace(src.PublicBase) != ""
}

func (m *Module) decorateAsset(a Asset, src AssetSource) AssetView {
	v := AssetView{
		Asset:      a,
		SourceName: src.Name,
		SourceKind: src.Kind,
		ReadOnly:   src.ReadOnly,
		PresetURLs: map[string]string{},
	}
	transcodePreview := a.Kind == AssetKindImage && needsWebPreviewTranscode(a.Filename, a.MimeType)
	if src.Kind == AssetSourceS3 {
		if cli, err := objstore.New(objstore.Config{
			Endpoint: src.Endpoint, Region: src.Region, Bucket: src.Bucket,
			AccessKey: "x", SecretKey: "x", PathStyle: src.PathStyle, PublicBase: src.PublicBase,
		}); err == nil {
			public := publiclyReadable(src)
			objectURL := cli.PublicURL(a.ObjectKey)
			if public {
				v.PublicURL = objectURL
			}
			for _, p := range src.CDNPresets {
				if p.KindFilter != "" && p.KindFilter != a.Kind {
					continue
				}
				if !public && !strings.Contains(p.Suffix, "{key}") { // a {key} template has an address of its own
					continue
				}
				u := applyCDNPreset(objectURL, a.ObjectKey, p)
				v.PresetURLs[p.ID] = u
				if p.IsThumb && a.Kind == AssetKindImage && !transcodePreview && v.ThumbURL == "" && public {
					v.ThumbURL = u
				}
			}
		}
	}
	vTag := mediaCacheVersionTag(a)
	if transcodePreview {
		v.ThumbURL = fmt.Sprintf("/api/assets/items/%s/thumb?v=%s", a.ID, vTag)
		v.PreviewURL = fmt.Sprintf("/api/assets/items/%s/preview?v=%s", a.ID, vTag)
	}
	if v.ThumbURL == "" && (a.HasThumb || a.Kind == AssetKindImage) {
		v.ThumbURL = fmt.Sprintf("/api/assets/items/%s/thumb?v=%s", a.ID, vTag)
	}
	if a.HasSprite {
		v.SpriteURL = fmt.Sprintf("/api/assets/items/%s/sprite?v=%s", a.ID, vTag)
	}
	return v
}

func (m *Module) decorateAssets(items []Asset) []AssetView {
	srcs, _ := m.st.ListAssetSources()
	byID := map[string]AssetSource{}
	for _, s := range srcs {
		byID[s.ID] = s
	}
	out := make([]AssetView, len(items))
	for i, it := range items {
		out[i] = m.decorateAsset(it, byID[it.SourceID])
	}
	return out
}

// ---------- Handlers ----------

func (m *Module) handleCapabilities(w http.ResponseWriter, r *http.Request) {
	cnt, bytes := m.st.AssetMediaCacheStats()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"ffmpeg":          m.ffmpegPath != "",
		"ffprobe":         m.ffprobePath != "",
		"local_allowed":   m.localAllowed(),
		"ai_configured":   m.AI != nil && m.AI.Configured(),
		"cache_items":     cnt,
		"cache_bytes":     bytes,
		"cache_max_bytes": defaultMediaCacheMaxBytes,
	})
}

func (m *Module) handleCounts(w http.ResponseWriter, r *http.Request) {
	c, err := m.st.GetAssetCounts()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, c)
}

func (m *Module) handleListSources(w http.ResponseWriter, r *http.Request) {
	list, err := m.st.ListAssetSources()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, list)
}

func (m *Module) handleCreateSource(w http.ResponseWriter, r *http.Request) {
	var in AssetSource
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if in.Kind == AssetSourceLocal && !m.localAllowed() {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("当前服务端运行模式不支持挂载本机目录"))
		return
	}
	out, err := m.st.CreateAssetSource(in)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("新增存储源「" + out.Name + "」")
	httpx.WriteJSON(w, http.StatusCreated, out)
}

func (m *Module) handleUpdateSource(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var raw map[string]json.RawMessage
	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	var in AssetSource
	if err := json.Unmarshal(bodyBytes, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	_ = json.Unmarshal(bodyBytes, &raw)
	_, hasAutoScan := raw["auto_scan_minutes"]
	// The path, export folder, and auto-scan interval live in a machine-local row (NEVER synced).
	binding, err := m.st.GetAssetLocalBinding(id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	autoMins := binding.AutoScanMinutes
	if hasAutoScan {
		autoMins = in.AutoScanMinutes
		if autoMins < 0 {
			autoMins = 0
		}
	}
	next := AssetLocalBinding{
		SourceID:         id,
		LocalRootPath:    cmp.Or(strings.TrimSpace(in.LocalRootPath), binding.LocalRootPath),
		DefaultExportDir: cmp.Or(strings.TrimSpace(in.DefaultExportDir), binding.DefaultExportDir),
		AutoScanMinutes:  autoMins,
	}
	rebindPath := next.LocalRootPath != binding.LocalRootPath || next.DefaultExportDir != binding.DefaultExportDir
	if rebindPath && !m.localAllowed() {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("当前服务端运行模式不支持本机目录绑定"))
		return
	}
	rebind := rebindPath || (hasAutoScan && next.AutoScanMinutes != binding.AutoScanMinutes)
	out, err := m.st.UpdateAssetSource(id, in)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("存储源不存在"))
			return
		}
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if rebind {
		if err := m.st.SaveAssetLocalBinding(next); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		if out, err = m.st.GetAssetSource(id, false); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	m.changed("更新存储源「" + out.Name + "」")
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (m *Module) handleDeleteSource(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	purge := r.URL.Query().Get("purge_index") == "true" || r.URL.Query().Get("purge_index") == "1"
	var purged map[string]AssetScanEntry
	if purge {
		purged, _ = m.st.ListAssetScanIndex(id) // only to clean up cached previews afterwards
	}
	if err := m.st.DeleteAssetSource(id, purge); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("存储源不存在"))
			return
		}
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	for _, e := range purged {
		m.dropMediaCacheFiles(e.ID)
	}
	m.changed("删除存储源")
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleTestSource(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	src, err := m.st.GetAssetSource(id, true)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("存储源不存在"))
		return
	}
	if src.Kind == AssetSourceLocal {
		root := expandHome(src.LocalRootPath)
		if root == "" {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("请先绑定本机目录路径"))
			return
		}
		st, err := os.Stat(root)
		if err != nil || !st.IsDir() {
			httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("目录不存在或不可访问: %s", root))
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "本机目录可正常访问"})
		return
	}
	cli, err := s3ClientFromSource(src)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	probePrefix := ""
	if len(src.AllowedPrefixes) > 0 {
		probePrefix = src.AllowedPrefixes[0]
	}
	checkWrite := !src.ReadOnly && r.URL.Query().Get("check_write") == "1"
	if err := cli.TestConnection(r.Context(), checkWrite, probePrefix); err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	msg := "连接成功，具备列举权限"
	if checkWrite {
		msg = "连接成功，读写与清理探针均通过"
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "message": msg})
}

func (m *Module) handleLocalBinding(w http.ResponseWriter, r *http.Request) {
	if !m.localAllowed() {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("当前服务端运行模式不支持本机目录绑定"))
		return
	}
	id := chi.URLParam(r, "id")
	var req struct {
		LocalRootPath    string `json:"local_root_path"`
		DefaultExportDir string `json:"default_export_dir"`
		AutoScanMinutes  *int   `json:"auto_scan_minutes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if req.LocalRootPath != "" {
		expanded := expandHome(req.LocalRootPath)
		if st, err := os.Stat(expanded); err != nil || !st.IsDir() {
			httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("目录不存在或不是文件夹: %s", req.LocalRootPath))
			return
		}
	}
	existing, _ := m.st.GetAssetLocalBinding(id)
	autoMins := existing.AutoScanMinutes
	if req.AutoScanMinutes != nil {
		autoMins = *req.AutoScanMinutes
		if autoMins < 0 {
			autoMins = 0
		}
	}
	if err := m.st.SaveAssetLocalBinding(AssetLocalBinding{
		SourceID:         id,
		LocalRootPath:    req.LocalRootPath,
		DefaultExportDir: req.DefaultExportDir,
		AutoScanMinutes:  autoMins,
	}); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	src, err := m.st.GetAssetSource(id, false)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, src)
}

// handleBrowseSource lists the virtual folders under a prefix. Their files come from the items list
// (source_id + prefix + direct=1), so search, filters, sorting and paging work the same everywhere.
func (m *Module) handleBrowseSource(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	src, err := m.st.GetAssetSource(id, true)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("存储源不存在"))
		return
	}
	prefix := strings.TrimLeft(r.URL.Query().Get("prefix"), "/")
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}

	// Compute subfolders from indexed assets (instant & zero S3 API cost, works identically for S3 & local!).
	keys, err := m.st.ListAssetKeysBySource(src.ID)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	folderCounts := map[string]int{}
	for k := range keys {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		rest := strings.TrimPrefix(k, prefix)
		if idx := strings.IndexByte(rest, '/'); idx >= 0 {
			sub := prefix + rest[:idx+1]
			folderCounts[sub]++
		}
	}
	type folderItem struct {
		Prefix string `json:"prefix"`
		Name   string `json:"name"`
		Count  int    `json:"count"`
	}
	folders := make([]folderItem, 0, len(folderCounts))
	for fp, cnt := range folderCounts {
		name := strings.TrimSuffix(strings.TrimPrefix(fp, prefix), "/")
		folders = append(folders, folderItem{Prefix: fp, Name: name, Count: cnt})
	}
	sort.Slice(folders, func(i, j int) bool { return folders[i].Name < folders[j].Name })

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"prefix":  prefix,
		"folders": folders,
	})
}

func (m *Module) handleListItems(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var tagIDs []string
	if raw := strings.TrimSpace(q.Get("tag_ids")); raw != "" {
		for _, p := range strings.Split(raw, ",") {
			if p = strings.TrimSpace(p); p != "" {
				tagIDs = append(tagIDs, p)
			}
		}
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	durMin, _ := strconv.ParseInt(q.Get("dur_min"), 10, 64)
	durMax, _ := strconv.ParseInt(q.Get("dur_max"), 10, 64)
	minRating, _ := strconv.Atoi(q.Get("min_rating"))
	var exactRating *int
	if raw := strings.TrimSpace(q.Get("rating")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 0 && v <= 5 {
			exactRating = &v
		}
	}

	items, total, err := m.st.ListAssets(AssetQuery{
		Q:            q.Get("q"),
		Kind:         q.Get("kind"),
		SourceID:     q.Get("source_id"),
		Prefix:       q.Get("prefix"),
		DirectOnly:   q.Get("direct") == "1",
		TagIDs:       tagIDs,
		CollectionID: q.Get("collection_id"),
		AspectRatio:  q.Get("aspect"),
		Color:        q.Get("color"),
		LicenseType:  q.Get("license"),
		Rating:       exactRating,
		MinRating:    minRating,
		DurMinMs:     durMin,
		DurMaxMs:     durMax,
		Untagged:     q.Get("untagged") == "1" || q.Get("untagged") == "true",
		Favorite:     q.Get("favorite") == "1" || q.Get("favorite") == "true",
		Trashed:      q.Get("trashed") == "1" || q.Get("trashed") == "true",
		Missing:      q.Get("missing") == "1",
		Sort:         q.Get("sort"),
		Limit:        max(limit, 0), // only internal callers may ask for everything
		Offset:       offset,
	})
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"items": m.decorateAssets(items),
		"total": total,
	})
}

func (m *Module) handleGetItem(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	a, err := m.st.GetAsset(id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("素材不存在"))
			return
		}
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	src, _ := m.st.GetAssetSource(a.SourceID, false)
	markers, _ := m.st.ListAssetMarkers(a.ID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"item":    m.decorateAsset(a, src),
		"markers": markers,
	})
}

func (m *Module) handleUpdateItem(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var patch AssetPatch
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	a, err := m.st.UpdateAsset(id, patch)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("素材不存在"))
			return
		}
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	src, _ := m.st.GetAssetSource(a.SourceID, false)
	m.changed("更新素材「" + a.Title + "」")
	httpx.WriteJSON(w, http.StatusOK, m.decorateAsset(a, src))
}

func (m *Module) handleDeleteItem(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	permanent := r.URL.Query().Get("permanent") == "1" || r.URL.Query().Get("permanent") == "true"
	deleteRemote := r.URL.Query().Get("delete_remote") == "1" || r.URL.Query().Get("delete_remote") == "true"

	a, err := m.st.GetAsset(id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("素材不存在"))
			return
		}
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}

	if !permanent && !deleteRemote {
		if err := m.st.TrashAsset(id); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		m.changed("移入素材回收站")
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "trashed": true})
		return
	}

	if deleteRemote {
		src, err := m.st.GetAssetSource(a.SourceID, true)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("无法加载所属存储源，取消远端删除"))
			return
		}
		if err := remoteDeleteBlocked(src, a.ObjectKey); err != nil {
			httpx.WriteErr(w, http.StatusForbidden, err)
			return
		}
		if err := m.deleteStoredObject(r.Context(), a, src); err != nil {
			code := http.StatusBadGateway
			if errors.Is(err, errSharedObject) {
				code = http.StatusConflict
			}
			httpx.WriteErr(w, code, err)
			return
		}
	}

	// A file that stays in storage goes on the ignore list. One that a scan already missed does not: if
	// that path shows up again it is a new file.
	if err := m.st.HardDeleteAsset(id, !deleteRemote && !a.RemoteMissing); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.dropMediaCacheFiles(id)
	m.changed("彻底删除素材")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted_remote": deleteRemote})
}

func (m *Module) handleRestoreItem(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := m.st.RestoreAsset(id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("素材不存在"))
			return
		}
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed("还原素材")
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleBatchItems(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs            []string `json:"ids"`
		Action         string   `json:"action"` // add_tags | remove_tags | add_collection | remove_collection | set_license | favorite | unfavorite | trash | restore | delete | probe | copy_to_source
		TagIDs         []string `json:"tag_ids"`
		CollectionID   string   `json:"collection_id"`
		LicenseType    string   `json:"license_type"`
		TargetSourceID string   `json:"target_source_id"`
		TargetPrefix   string   `json:"target_prefix"`
		DeleteRemote   bool     `json:"delete_remote"` // delete: also delete the stored files
		Only           string   `json:"only"`          // delete: "trashed" or "missing" skips anything else
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if req.Action == "delete" {
		res, err := m.purgeAssets(r.Context(), req.IDs, req.DeleteRemote, req.Only)
		if res.Affected > 0 || len(res.Failed) > 0 { // a failure can have cleared a missing flag
			m.changed(fmt.Sprintf("彻底删除 %d 项素材", res.Affected))
		}
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, res)
		return
	}
	if req.Action == "probe" {
		probed := 0
		for _, id := range req.IDs {
			if a, err := m.st.GetAsset(id); err == nil {
				if _, pErr := m.probeAndCacheAsset(r.Context(), a, ""); pErr == nil {
					probed++
				}
			}
		}
		if probed > 0 {
			m.changed(fmt.Sprintf("补全 %d 项素材元信息", probed))
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]int{"affected": probed})
		return
	}
	if req.Action == "copy_to_source" {
		affected, failed, err := m.batchCopyToSource(r.Context(), req.IDs, req.TargetSourceID, req.TargetPrefix)
		if affected > 0 {
			m.changed(fmt.Sprintf("跨源复制 %d 项素材", affected))
		}
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"affected": affected, "failed": failed})
		return
	}

	n, err := m.st.BatchUpdateAssets(req.IDs, req.Action, req.TagIDs, req.CollectionID, req.LicenseType)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if n > 0 {
		m.changed("批量操作素材")
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]int{"affected": n})
}

// handlePlayURL returns a playback or temporary share URL (presigned for S3, or local /stream for local volume).
func (m *Module) handlePlayURL(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req struct {
		ExpiresSeconds int  `json:"expires_seconds"`
		Download       bool `json:"download"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.ExpiresSeconds <= 0 {
		req.ExpiresSeconds = 1800
	}
	if req.ExpiresSeconds > 604800 {
		req.ExpiresSeconds = 604800
	}

	a, err := m.st.GetAsset(id)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("素材不存在"))
		return
	}
	src, err := m.st.GetAssetSource(a.SourceID, true)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("存储源不存在"))
		return
	}
	if src.Kind == AssetSourceLocal {
		u := fmt.Sprintf("/api/assets/items/%s/stream", a.ID)
		if req.Download {
			u += "?download=1"
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"url": u, "kind": "local"})
		return
	}
	cli, err := s3ClientFromSource(src)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	disp := ""
	if req.Download {
		disp = fmt.Sprintf(`attachment; filename="%s"`, strings.ReplaceAll(a.Filename, `"`, ""))
	}
	u, err := cli.PresignGet(a.ObjectKey, time.Duration(req.ExpiresSeconds)*time.Second, disp)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	out := map[string]any{"url": u, "expires_in": req.ExpiresSeconds, "kind": "presigned"}
	if publiclyReadable(src) {
		out["public_url"] = cli.PublicURL(a.ObjectKey)
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// setStreamHeaders keeps stored files from scripting this origin: everything a browser could run
// (SVG, HTML, ...) opens in a sandbox. <img>, <video> and <audio> are not affected by it.
func setStreamHeaders(h http.Header, contentType string) {
	h.Set("X-Content-Type-Options", "nosniff")
	ct := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	switch {
	case strings.HasPrefix(ct, "image/") && !strings.Contains(ct, "svg"),
		strings.HasPrefix(ct, "video/"), strings.HasPrefix(ct, "audio/"), ct == "application/pdf":
	default:
		h.Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self' data:; media-src 'self'; style-src 'unsafe-inline'")
	}
}

// handleStreamItem streams a local-volume file (with HTTP Range support) or proxies an S3 object.
func (m *Module) handleStreamItem(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	a, err := m.st.GetAsset(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	src, err := m.st.GetAssetSource(a.SourceID, true)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if src.Kind == AssetSourceLocal {
		if !m.localAllowed() {
			http.Error(w, "local volume unavailable", http.StatusForbidden)
			return
		}
		abs, err := m.resolveLocalAssetPath(src, a.ObjectKey)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		f, err := os.Open(abs)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			http.NotFound(w, r)
			return
		}
		ct := a.MimeType
		if ct == "" {
			ct = detectMime(a.Filename, nil)
		}
		w.Header().Set("Content-Type", ct)
		setStreamHeaders(w.Header(), ct)
		if r.URL.Query().Get("download") == "1" {
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, strings.ReplaceAll(a.Filename, `"`, "")))
		}
		http.ServeContent(w, r, a.Filename, st.ModTime(), f)
		return
	}
	cli, err := s3ClientFromSource(src)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	resp, err := cli.GetStream(r.Context(), a.ObjectKey, r.Header.Get("Range"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer resp.Body.Close()
	for _, h := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	setStreamHeaders(w.Header(), resp.Header.Get("Content-Type"))
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (m *Module) handleItemThumb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	a, err := m.st.GetAsset(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	wantFP := mediaCacheFingerprint(a)
	if c, err := m.st.GetAssetMediaCache(id); err == nil && c.ThumbRel != "" && c.Fingerprint == wantFP {
		abs := filepath.Join(m.cacheRoot(), c.ThumbRel)
		if data, rErr := os.ReadFile(abs); rErr == nil {
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("Cache-Control", "private, max-age=86400")
			_, _ = w.Write(data)
			return
		}
	}
	// Lazy-generate (or regenerate on stale fingerprint) thumbnail for images and local volumes.
	// Videos on remote OSS wait for explicit probe unless they already had a cached thumb being refreshed.
	src, err := m.st.GetAssetSource(a.SourceID, false)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if a.Kind == AssetKindImage || src.Kind == AssetSourceLocal {
		if _, err := m.probeAndCacheAsset(r.Context(), a, ""); err == nil {
			if c, err := m.st.GetAssetMediaCache(id); err == nil && c.ThumbRel != "" {
				if data, rErr := os.ReadFile(filepath.Join(m.cacheRoot(), c.ThumbRel)); rErr == nil {
					w.Header().Set("Content-Type", "image/jpeg")
					w.Header().Set("Cache-Control", "private, max-age=86400")
					_, _ = w.Write(data)
					return
				}
			}
		}
	}
	http.NotFound(w, r)
}

// handleItemPreview serves a browser-renderable high-res JPEG preview (max 2400px, cached on disk)
// for image formats browsers cannot natively decode (e.g., TIFF, HEIC, HEIF).
func (m *Module) handleItemPreview(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	a, err := m.st.GetAsset(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	src, err := m.st.GetAssetSource(a.SourceID, true)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if a.Kind != AssetKindImage {
		http.NotFound(w, r)
		return
	}
	if !needsWebPreviewTranscode(a.Filename, a.MimeType) {
		m.handleStreamItem(w, r)
		return
	}
	data, err := m.getOrBuildImagePreview(r.Context(), a, src)
	if err != nil {
		// Fall back to thumbnail if high-res preview failed.
		m.handleItemThumb(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}

func (m *Module) handleItemSprite(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	a, err := m.st.GetAsset(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	wantFP := mediaCacheFingerprint(a)
	c, err := m.st.GetAssetMediaCache(id)
	if err != nil || c.SpriteRel == "" || c.Fingerprint != wantFP {
		if src, sErr := m.st.GetAssetSource(a.SourceID, false); sErr == nil && src.Kind == AssetSourceLocal {
			if _, pErr := m.probeAndCacheAsset(r.Context(), a, ""); pErr == nil {
				c, err = m.st.GetAssetMediaCache(id)
			}
		}
	}
	if err != nil || c.SpriteRel == "" || c.Fingerprint != wantFP {
		http.NotFound(w, r)
		return
	}
	data, err := os.ReadFile(filepath.Join(m.cacheRoot(), c.SpriteRel))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	_, _ = w.Write(data)
}

func (m *Module) handleItemWaveform(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	a, err := m.st.GetAsset(id)
	if err != nil {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"peaks": []float64{}})
		return
	}
	wantFP := mediaCacheFingerprint(a)
	c, err := m.st.GetAssetMediaCache(id)
	if err != nil || c.WaveformJSON == "" || c.Fingerprint != wantFP {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"peaks": []float64{}})
		return
	}
	var peaks []float64
	_ = json.Unmarshal([]byte(c.WaveformJSON), &peaks)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"peaks": peaks})
}

func (m *Module) handleProbeItem(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	a, err := m.st.GetAsset(id)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("素材不存在"))
		return
	}
	updated, err := m.probeAndCacheAsset(r.Context(), a, "")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	src, _ := m.st.GetAssetSource(updated.SourceID, false)
	m.changed("补全素材元信息")
	httpx.WriteJSON(w, http.StatusOK, m.decorateAsset(updated, src))
}

func (m *Module) handleProbeClient(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req struct {
		Width      int   `json:"width"`
		Height     int   `json:"height"`
		DurationMs int64 `json:"duration_ms"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	updated, err := m.st.UpdateAssetProbe(id, AssetProbeUpdate{
		Width:      req.Width,
		Height:     req.Height,
		DurationMs: req.DurationMs,
		MetaStatus: AssetMetaReady,
	})
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	src, _ := m.st.GetAssetSource(updated.SourceID, false)
	httpx.WriteJSON(w, http.StatusOK, m.decorateAsset(updated, src))
}

// ---------- Tag Groups & Tags ----------

func (m *Module) handleListTagGroups(w http.ResponseWriter, r *http.Request) {
	_ = m.st.EnsureDefaultAssetTagGroups()
	list, err := m.st.ListAssetTagGroups()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, list)
}

func (m *Module) handleCreateTagGroup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name      string `json:"name"`
		Color     string `json:"color"`
		SortOrder int    `json:"sort_order"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	out, err := m.st.CreateAssetTagGroup(req.Name, req.Color, req.SortOrder)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("新增标签分组「" + out.Name + "」")
	httpx.WriteJSON(w, http.StatusCreated, out)
}

func (m *Module) handleUpdateTagGroup(w http.ResponseWriter, r *http.Request) {
	cur, err := m.st.GetAssetTagGroup(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("标签分组不存在，可能已被删除或改名"))
		return
	}
	// PATCH: fields missing from the body keep their value.
	in := cur
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	out, err := m.st.UpdateAssetTagGroup(cur.ID, in.Name, in.Color, in.SortOrder)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("更新标签分组")
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (m *Module) handleDeleteTagGroup(w http.ResponseWriter, r *http.Request) {
	if err := m.st.DeleteAssetTagGroup(chi.URLParam(r, "id")); err != nil {
		httpx.WriteErr(w, http.StatusNotFound, err)
		return
	}
	m.changed("删除标签分组")
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleListTags(w http.ResponseWriter, r *http.Request) {
	list, err := m.st.ListAssetTags()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, list)
}

func (m *Module) handleCreateTag(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name      string `json:"name"`
		GroupID   string `json:"group_id"`
		Color     string `json:"color"`
		SortOrder int    `json:"sort_order"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	out, err := m.st.CreateAssetTag(req.Name, req.GroupID, req.Color, req.SortOrder)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("新增标签「" + out.Name + "」")
	httpx.WriteJSON(w, http.StatusCreated, out)
}

func (m *Module) handleUpdateTag(w http.ResponseWriter, r *http.Request) {
	cur, err := m.st.GetAssetTag(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("标签不存在，可能已被删除或改名"))
		return
	}
	// PATCH: fields missing from the body keep their value.
	in := cur
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	out, err := m.st.UpdateAssetTag(cur.ID, in.Name, in.GroupID, in.Color, in.SortOrder)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("更新标签")
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (m *Module) handleDeleteTag(w http.ResponseWriter, r *http.Request) {
	if err := m.st.DeleteAssetTag(chi.URLParam(r, "id")); err != nil {
		httpx.WriteErr(w, http.StatusNotFound, err)
		return
	}
	m.changed("删除标签")
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---------- Collections ----------

func (m *Module) handleListCollections(w http.ResponseWriter, r *http.Request) {
	var (
		list []AssetCollection
		err  error
	)
	if pid := strings.TrimSpace(r.URL.Query().Get("project_id")); pid != "" {
		list, err = m.st.ListAssetCollectionsByProject(pid)
	} else {
		list, err = m.st.ListAssetCollections()
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, list)
}

func (m *Module) handleCreateCollection(w http.ResponseWriter, r *http.Request) {
	var in AssetCollection
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	out, err := m.st.CreateAssetCollection(in)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("新建素材集「" + out.Name + "」")
	httpx.WriteJSON(w, http.StatusCreated, out)
}

func (m *Module) handleUpdateCollection(w http.ResponseWriter, r *http.Request) {
	cur, err := m.st.GetAssetCollection(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("素材集不存在，可能已被删除或改名"))
		return
	}
	// PATCH: fields missing from the body keep their value.
	in := cur
	in.ExportProfile = nil // the decoder would merge into the existing map
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if in.ExportProfile == nil {
		in.ExportProfile = cur.ExportProfile
	}
	out, err := m.st.UpdateAssetCollection(cur.ID, in)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("更新素材集")
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (m *Module) handleDeleteCollection(w http.ResponseWriter, r *http.Request) {
	if err := m.st.DeleteAssetCollection(chi.URLParam(r, "id")); err != nil {
		httpx.WriteErr(w, http.StatusNotFound, err)
		return
	}
	m.changed("删除素材集")
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleMoveCollection changes the sidebar order: {"before": "<collection id>"}, empty for the end.
func (m *Module) handleMoveCollection(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Before string `json:"before"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := m.st.MoveAssetCollection(chi.URLParam(r, "id"), req.Before); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("调整素材集顺序")
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleMoveCollectionItems reorders members: before is an asset ID, "first", or empty for the end.
func (m *Module) handleMoveCollectionItems(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AssetIDs []string `json:"asset_ids"`
		Before   string   `json:"before"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := m.st.MoveCollectionItems(chi.URLParam(r, "id"), req.AssetIDs, req.Before); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("调整素材集内顺序")
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleCollectionAddItems(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req struct {
		AssetIDs []string `json:"asset_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := m.st.AddAssetsToCollection(id, req.AssetIDs); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed("素材加入素材集")
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleCollectionRemoveItems(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req struct {
		AssetIDs []string `json:"asset_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := m.st.RemoveAssetsFromCollection(id, req.AssetIDs); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed("素材移出素材集")
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleCollectionCredits(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	items, _, err := m.st.ListAssets(AssetQuery{CollectionID: id, Limit: AllAssets})
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	var lines []string
	var warnings []string
	for _, a := range items {
		if a.LicenseType == AssetLicensePersonal {
			warnings = append(warnings, fmt.Sprintf("「%s」标记为仅个人学习/非商用，公开发布前请替换", a.Title))
		}
		if a.AttributionText != "" {
			lines = append(lines, "- "+a.AttributionText)
		} else if a.LicenseType == AssetLicenseAttribution || a.LicenseSourceName != "" {
			line := fmt.Sprintf("- %s", a.Title)
			if a.LicenseSourceName != "" {
				line += " · " + a.LicenseSourceName
			}
			if a.LicenseSourceURL != "" {
				line += " (" + a.LicenseSourceURL + ")"
			}
			lines = append(lines, line)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"text":     strings.Join(lines, "\n"),
		"count":    len(lines),
		"warnings": warnings,
	})
}

// ---------- Markers ----------

func (m *Module) handleListMarkers(w http.ResponseWriter, r *http.Request) {
	list, err := m.st.ListAssetMarkers(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, list)
}

func (m *Module) handleCreateMarker(w http.ResponseWriter, r *http.Request) {
	var in AssetMarker
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	in.AssetID = chi.URLParam(r, "id")
	out, err := m.st.CreateAssetMarker(in)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("添加时间码打点")
	httpx.WriteJSON(w, http.StatusCreated, out)
}

func (m *Module) handleUpdateMarker(w http.ResponseWriter, r *http.Request) {
	var in AssetMarker
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	out, err := m.st.UpdateAssetMarker(chi.URLParam(r, "markerId"), in)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("更新时间码打点")
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (m *Module) handleDeleteMarker(w http.ResponseWriter, r *http.Request) {
	if err := m.st.DeleteAssetMarker(chi.URLParam(r, "markerId")); err != nil {
		httpx.WriteErr(w, http.StatusNotFound, err)
		return
	}
	m.changed("删除时间码打点")
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---------- Saved Filters & Cache ----------

func (m *Module) handleListSavedFilters(w http.ResponseWriter, r *http.Request) {
	list, err := m.st.ListAssetSavedFilters()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, list)
}

func (m *Module) handleCreateSavedFilter(w http.ResponseWriter, r *http.Request) {
	var in AssetSavedFilter
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	out, err := m.st.CreateAssetSavedFilter(in)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("保存智能筛选「" + out.Name + "」")
	httpx.WriteJSON(w, http.StatusCreated, out)
}

func (m *Module) handleUpdateSavedFilter(w http.ResponseWriter, r *http.Request) {
	var patch AssetSavedFilterPatch
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	out, err := m.st.UpdateAssetSavedFilter(chi.URLParam(r, "id"), patch)
	if errors.Is(err, sql.ErrNoRows) {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("智能筛选不存在，可能已被删除"))
		return
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("更新智能筛选「" + out.Name + "」")
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (m *Module) handleDeleteSavedFilter(w http.ResponseWriter, r *http.Request) {
	if err := m.st.DeleteAssetSavedFilter(chi.URLParam(r, "id")); err != nil {
		httpx.WriteErr(w, http.StatusNotFound, err)
		return
	}
	m.changed("删除智能筛选")
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleClearCache(w http.ResponseWriter, r *http.Request) {
	_ = os.RemoveAll(m.cacheRoot())
	files, _ := m.st.EvictAssetMediaCacheLRU(1)
	_ = files
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
