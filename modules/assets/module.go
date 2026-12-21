// Package assets implements the 素材中心 module:
// multi-OSS bucket management + optional local media volumes, grouped tags, project collections,
// video/audio preview pipelines (ffprobe/ffmpeg poster, hover sprite sheet, waveform),
// S3 multipart uploads, presigned playback, and safe deletion.
//
// Multi-device sync (AGENTS.md 1.1-2): own sync module "assets" (internal/syncer/adapters/assets.go).
package assets

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/events"
	"github.com/tp-life/dashbord/pkg/workbench/httpx"
	"github.com/tp-life/dashbord/pkg/workbench/module"
	"github.com/tp-life/dashbord/pkg/workbench/objstore"
	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
	"github.com/tp-life/dashbord/pkg/workbench/syncer"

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

// CollectFiles resolves cached 收藏 media blobs on this device via `collect.local_file.v1`.
type CollectFiles interface {
	LocalFile(sha string) (string, bool)
}

// CollectItemRef is the minimal collect item metadata needed for importing from 收藏 into 素材中心.
type CollectItemRef struct {
	ID          string
	Title       string
	URL         string
	Note        string
	SourceLabel string
	FileSHA256  string
	FileName    string
	FileMIME    string
}

// CollectItemSource decouples assets' collect-import endpoint from collect's database tables.
type CollectItemSource interface {
	GetCollectItem(id string) (*CollectItemRef, error)
}

// Module implements module.Module, module.Lifecycle, and module.Summarizer.
type Module struct {
	st           *Store
	Events       *events.Bus
	AI           LLMStreamer
	DataDir      string
	Collect      CollectFiles      // wired via CapabilityBroker in main; falls back to DataDir/collect/blobs in standalone tests
	CollectItems CollectItemSource // optional host bridge for /api/assets/from-collect/{id}
	LocalAllowed func() bool       // false in server-only deployments where host filesystem access is disabled

	ffmpegPath  string
	ffprobePath string
	magickPath  string
	sipsPath    string

	mpMu       sync.Mutex
	mpSessions map[string]*multipartSession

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
	}
}

func (m *Module) Start() {
	m.stopMu.Lock()
	if m.stop != nil {
		m.stopMu.Unlock()
		return
	}
	m.stop = make(chan struct{})
	m.stopMu.Unlock()
	_ = m.st.EnsureDefaultAssetTagGroups()
}

func (m *Module) Stop() {
	m.stopMu.Lock()
	ch := m.stop
	m.stop = nil
	m.stopMu.Unlock()
	if ch != nil {
		close(ch)
	}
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
		r.Post("/collections/{id}/items", m.handleCollectionAddItems)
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
		r.Delete("/saved-filters/{id}", m.handleDeleteSavedFilter)

		// Cross-module integrations
		r.Post("/from-collect/{collectItemId}", m.handleImportFromCollect)

		// Storage analytics & SHA-256 deduplication
		r.Get("/analytics/storage", m.handleAnalyticsStorage)
		r.Get("/analytics/duplicates", m.handleAnalyticsDuplicates)
		r.Post("/analytics/duplicates/merge", m.handleMergeDuplicates)
		r.Post("/analytics/backfill-sha256", m.handleBackfillSHA256)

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
			v.PublicURL = cli.PublicURL(a.ObjectKey)
			for _, p := range src.CDNPresets {
				if p.KindFilter != "" && p.KindFilter != a.Kind {
					continue
				}
				u := applyCDNPreset(v.PublicURL, a.ObjectKey, p)
				v.PresetURLs[p.ID] = u
				if p.IsThumb && a.Kind == AssetKindImage && !transcodePreview && v.ThumbURL == "" && (src.PublicACL || src.PublicBase != "") {
					v.ThumbURL = u
				}
			}
		}
	}
	if transcodePreview {
		v.ThumbURL = fmt.Sprintf("/api/assets/items/%s/thumb", a.ID)
		v.PreviewURL = fmt.Sprintf("/api/assets/items/%s/preview", a.ID)
	}
	if v.ThumbURL == "" && (a.HasThumb || a.Kind == AssetKindImage) {
		v.ThumbURL = fmt.Sprintf("/api/assets/items/%s/thumb", a.ID)
	}
	if a.HasSprite {
		v.SpriteURL = fmt.Sprintf("/api/assets/items/%s/sprite", a.ID)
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
	var in AssetSource
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	out, err := m.st.UpdateAssetSource(id, in)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("存储源不存在"))
			return
		}
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if in.LocalRootPath != "" || in.DefaultExportDir != "" {
		_ = m.st.SaveAssetLocalBinding(AssetLocalBinding{
			SourceID:         id,
			LocalRootPath:    in.LocalRootPath,
			DefaultExportDir: in.DefaultExportDir,
		})
		out, _ = m.st.GetAssetSource(id, false)
	}
	m.changed("更新存储源「" + out.Name + "」")
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (m *Module) handleDeleteSource(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	purge := r.URL.Query().Get("purge_index") == "true" || r.URL.Query().Get("purge_index") == "1"
	if err := m.st.DeleteAssetSource(id, purge); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("存储源不存在"))
			return
		}
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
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
	if err := m.st.SaveAssetLocalBinding(AssetLocalBinding{
		SourceID:         id,
		LocalRootPath:    req.LocalRootPath,
		DefaultExportDir: req.DefaultExportDir,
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

// handleScanSource performs an incremental scan of an OSS bucket (respecting allowed_prefixes) or a bound local directory.
func (m *Module) handleScanSource(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	src, err := m.st.GetAssetSource(id, true)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("存储源不存在"))
		return
	}
	var req struct {
		Prefix string `json:"prefix"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	existing, err := m.st.ListAssetKeysBySource(src.ID)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	seenKeys := map[string]bool{}
	var added, updated, skipped, missing int

	if src.Kind == AssetSourceS3 {
		cli, err := s3ClientFromSource(src)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		prefixes := src.AllowedPrefixes
		if p := strings.TrimLeft(strings.TrimSpace(req.Prefix), "/"); p != "" {
			if !src.AllowsKey(p) {
				httpx.WriteErr(w, http.StatusForbidden, errors.New("扫描前缀不在该存储源的白名单内"))
				return
			}
			prefixes = []string{p}
		}
		if len(prefixes) == 0 {
			prefixes = []string{""}
		}
		for _, pref := range prefixes {
			objs, err := cli.List(r.Context(), pref, "")
			if err != nil {
				httpx.WriteErr(w, http.StatusBadGateway, err)
				return
			}
			for _, o := range objs {
				if strings.HasSuffix(o.Key, "/") || o.Size == 0 {
					continue
				}
				normKey := NormalizeAssetObjectKey(o.Key)
				if normKey == "" || !src.AllowsKey(normKey) || strings.HasPrefix(path.Base(normKey), ".") {
					continue
				}
				seenKeys[normKey] = true
				if prev, ok := existing[normKey]; ok && prev.ETag == o.ETag && prev.Size == o.Size {
					skipped++
					_ = m.st.SetAssetRemoteMissing(prev.ID, false)
					continue
				}
				lm := o.LastModified.UTC()
				_, created, uErr := m.st.UpsertAsset(Asset{
					SourceID:         src.ID,
					ObjectKey:        normKey,
					Kind:             InferAssetKind(normKey, ""),
					Filename:         path.Base(normKey),
					MimeType:         detectMime(normKey, nil),
					SizeBytes:        o.Size,
					ETag:             o.ETag,
					RemoteModifiedAt: &lm,
					MetaStatus:       AssetMetaPending,
					Origin:           "scan",
				}, nil)
				if uErr != nil {
					continue
				}
				if created {
					added++
				} else {
					updated++
				}
			}
		}
	} else if src.Kind == AssetSourceLocal {
		if !m.localAllowed() {
			httpx.WriteErr(w, http.StatusForbidden, errors.New("当前服务端运行模式不支持扫描本机目录"))
			return
		}
		root := expandHome(src.LocalRootPath)
		if root == "" {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("请先绑定本机目录路径"))
			return
		}
		absRoot, err := filepath.Abs(root)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		skipDirs := map[string]bool{".git": true, "node_modules": true, "CacheClip": true, "Render Files": true, ".Trash": true, "@eaDir": true}
		err = filepath.WalkDir(absRoot, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			name := d.Name()
			if d.IsDir() {
				if p != absRoot && (strings.HasPrefix(name, ".") || skipDirs[name]) {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasPrefix(name, ".") {
				return nil
			}
			info, iErr := d.Info()
			if iErr != nil || info.Size() == 0 {
				return nil
			}
			rel, rErr := filepath.Rel(absRoot, p)
			if rErr != nil {
				return nil
			}
			normKey := NormalizeAssetObjectKey(filepath.ToSlash(rel))
			if !src.AllowsKey(normKey) {
				return nil
			}
			seenKeys[normKey] = true
			fp := fmt.Sprintf("local:%d:%d", info.Size(), info.ModTime().Unix())
			if prev, ok := existing[normKey]; ok && prev.ETag == fp {
				skipped++
				_ = m.st.SetAssetRemoteMissing(prev.ID, false)
				return nil
			}
			lm := info.ModTime().UTC()
			asset, created, uErr := m.st.UpsertAsset(Asset{
				SourceID:         src.ID,
				ObjectKey:        normKey,
				Kind:             InferAssetKind(normKey, ""),
				Filename:         path.Base(normKey),
				MimeType:         detectMime(normKey, nil),
				SizeBytes:        info.Size(),
				ETag:             fp,
				RemoteModifiedAt: &lm,
				MetaStatus:       AssetMetaPending,
				Origin:           "scan",
			}, nil)
			if uErr == nil {
				if created {
					added++
				} else {
					updated++
				}
				// For local images, extract header dimensions quickly if small enough.
				if asset.Kind == AssetKindImage && info.Size() <= 20<<20 {
					_, _ = m.probeAndCacheAsset(r.Context(), asset, p)
				}
			}
			return nil
		})
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
	}

	// Mark missing only on full-source scan (no sub-prefix override).
	if strings.TrimSpace(req.Prefix) == "" {
		for k, prev := range existing {
			if !seenKeys[k] {
				missing++
				_ = m.st.SetAssetRemoteMissing(prev.ID, true)
			}
		}
	}

	summary := map[string]int{"added": added, "updated": updated, "skipped": skipped, "missing": missing}
	sumRaw, _ := json.Marshal(summary)
	_ = m.st.RecordAssetScanTime(src.ID, string(sumRaw))
	if added > 0 || updated > 0 {
		m.changed(fmt.Sprintf("扫描「%s」新增 %d 更新 %d", src.Name, added, updated))
	}
	httpx.WriteJSON(w, http.StatusOK, summary)
}

// handleBrowseSource lists virtual folders (prefixes) and direct files under a prefix for OSS bucket view.
func (m *Module) handleBrowseSource(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	src, err := m.st.GetAssetSource(id, true)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("存储源不存在"))
		return
	}
	prefix := strings.TrimLeft(strings.TrimSpace(r.URL.Query().Get("prefix")), "/")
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

	// Also fetch direct items at this prefix level (or all under prefix if recursive=1).
	recursive := r.URL.Query().Get("recursive") == "1"
	items, _, err := m.st.ListAssets(AssetQuery{
		SourceID: src.ID,
		Prefix:   prefix,
		Limit:    200,
	})
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	filtered := items
	if !recursive {
		filtered = make([]Asset, 0, len(items))
		for _, it := range items {
			rest := strings.TrimPrefix(it.ObjectKey, prefix)
			if !strings.Contains(rest, "/") {
				filtered = append(filtered, it)
			}
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"prefix":  prefix,
		"folders": folders,
		"items":   m.decorateAssets(filtered),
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
		Sort:         q.Get("sort"),
		Limit:        limit,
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
		if src.Kind != AssetSourceS3 {
			httpx.WriteErr(w, http.StatusForbidden, errors.New("为防止误删原片，本机目录素材不支持从界面删除磁盘原文件（仅支持移出索引）"))
			return
		}
		if src.ReadOnly {
			httpx.WriteErr(w, http.StatusForbidden, errors.New("该存储源已设为只读，禁止删除远端 OSS 原文件"))
			return
		}
		if !src.AllowsKey(a.ObjectKey) {
			httpx.WriteErr(w, http.StatusForbidden, errors.New("对象路径不在白名单内，拒绝删除远端文件"))
			return
		}
		cli, err := s3ClientFromSource(src)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		if err := cli.Delete(r.Context(), a.ObjectKey); err != nil {
			httpx.WriteErr(w, http.StatusBadGateway, err)
			return
		}
	}

	if err := m.st.HardDeleteAsset(id); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.removePreviewCacheFiles(id)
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
		Action         string   `json:"action"` // add_tags | remove_tags | add_collection | remove_collection | set_license | favorite | unfavorite | trash | restore | probe | copy_to_source
		TagIDs         []string `json:"tag_ids"`
		CollectionID   string   `json:"collection_id"`
		LicenseType    string   `json:"license_type"`
		TargetSourceID string   `json:"target_source_id"`
		TargetPrefix   string   `json:"target_prefix"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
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
		affected, err := m.batchCopyToSource(r.Context(), req.IDs, req.TargetSourceID, req.TargetPrefix)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		if affected > 0 {
			m.changed(fmt.Sprintf("跨源复制 %d 项素材", affected))
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]int{"affected": affected})
		return
	}

	n, err := m.st.BatchUpdateAssets(req.IDs, req.Action, req.TagIDs, req.CollectionID, req.LicenseType)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("批量操作素材")
	httpx.WriteJSON(w, http.StatusOK, map[string]int{"affected": n})
}

func (m *Module) batchCopyToSource(ctx context.Context, ids []string, dstSourceID, dstPrefix string) (int, error) {
	dstSrc, err := m.st.GetAssetSource(dstSourceID, true)
	if err != nil {
		return 0, errors.New("目标存储源不存在")
	}
	if dstSrc.ReadOnly {
		return 0, errors.New("目标存储源已设为只读")
	}
	if dstSrc.Kind != AssetSourceS3 {
		return 0, errors.New("目标存储源仅支持 S3/OSS 桶")
	}
	dstCli, err := s3ClientFromSource(dstSrc)
	if err != nil {
		return 0, err
	}
	copied := 0
	for _, id := range ids {
		a, err := m.st.GetAsset(id)
		if err != nil {
			continue
		}
		src, err := m.st.GetAssetSource(a.SourceID, true)
		if err != nil {
			continue
		}
		dstKey := buildTargetObjectKey(dstSrc, dstPrefix, a.Filename, "")
		if !dstSrc.AllowsKey(dstKey) {
			continue
		}
		if src.Kind == AssetSourceS3 && src.Endpoint == dstSrc.Endpoint && src.AccessKey == dstSrc.AccessKey {
			if err := dstCli.CopyObject(ctx, src.Bucket, a.ObjectKey, dstKey, dstSrc.PublicACL); err != nil {
				return copied, err
			}
		} else if src.Kind == AssetSourceS3 {
			srcCli, err := s3ClientFromSource(src)
			if err != nil {
				return copied, err
			}
			data, err := srcCli.Get(ctx, a.ObjectKey)
			if err != nil {
				return copied, err
			}
			if dstSrc.PublicACL {
				if err := dstCli.Put(ctx, dstKey, data, a.MimeType); err != nil {
					return copied, err
				}
			} else {
				if err := dstCli.PutPrivate(ctx, dstKey, data, a.MimeType); err != nil {
					return copied, err
				}
			}
		} else if src.Kind == AssetSourceLocal {
			abs, err := m.resolveLocalAssetPath(src, a.ObjectKey)
			if err != nil {
				return copied, err
			}
			f, err := os.Open(abs)
			if err != nil {
				return copied, err
			}
			_, err = dstCli.PutStream(ctx, dstKey, f, a.SizeBytes, a.MimeType, dstSrc.PublicACL)
			_ = f.Close()
			if err != nil {
				return copied, err
			}
		}
		clone := a
		clone.SourceID = dstSrc.ID
		clone.ObjectKey = dstKey
		clone.Origin = "copy"
		if _, _, err := m.st.UpsertAsset(clone, a.TagIDs); err == nil {
			copied++
		}
	}
	return copied, nil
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
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"url":        u,
		"public_url": cli.PublicURL(a.ObjectKey),
		"expires_in": req.ExpiresSeconds,
		"kind":       "presigned",
	})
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
		if a.MimeType != "" {
			w.Header().Set("Content-Type", a.MimeType)
		}
		if r.URL.Query().Get("download") == "1" {
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, strings.ReplaceAll(a.Filename, `"`, "")))
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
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
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (m *Module) handleItemThumb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if c, err := m.st.GetAssetMediaCache(id); err == nil && c.ThumbRel != "" {
		abs := filepath.Join(m.cacheRoot(), c.ThumbRel)
		if data, rErr := os.ReadFile(abs); rErr == nil {
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("Cache-Control", "private, max-age=86400")
			_, _ = w.Write(data)
			return
		}
	}
	// Lazy-generate thumbnail for images on demand (videos wait for explicit probe to protect OSS bandwidth,
	// unless local volume where disk read is free).
	a, err := m.st.GetAsset(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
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
	c, err := m.st.GetAssetMediaCache(id)
	if err != nil || c.SpriteRel == "" {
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
	c, err := m.st.GetAssetMediaCache(id)
	if err != nil || c.WaveformJSON == "" {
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
	id := chi.URLParam(r, "id")
	var req struct {
		Name      string `json:"name"`
		Color     string `json:"color"`
		SortOrder int    `json:"sort_order"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	out, err := m.st.UpdateAssetTagGroup(id, req.Name, req.Color, req.SortOrder)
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
	id := chi.URLParam(r, "id")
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
	out, err := m.st.UpdateAssetTag(id, req.Name, req.GroupID, req.Color, req.SortOrder)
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
	id := chi.URLParam(r, "id")
	var in AssetCollection
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	out, err := m.st.UpdateAssetCollection(id, in)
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
	items, _, err := m.st.ListAssets(AssetQuery{CollectionID: id, Limit: 200})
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
