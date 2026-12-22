package moduledata

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"dashbord/internal/events"
	"dashbord/internal/httpx"
	"github.com/tp-life/workbench/module"
	"dashbord/internal/store"
	"github.com/tp-life/workbench/syncer"

	"github.com/go-chi/chi/v5"
)

/*
 * Package moduledata exposes the Tier 2 Structured Synced Collections (`module_records`) and
 * Content-Addressed Encrypted Blob Store (`module_blobs`, Architecture Plan §7):
 *
 *   - `/api/module-data/v1/stats`   -> quota & collection overview for Settings Center
 *   - `/api/module-data/v1/records` -> query / put / patch / delete structured records
 *   - `/api/module-data/v1/blobs`   -> content-addressed local + optional encrypted R2 blobs
 *
 * Plugin & dynamic-connector host endpoints (`/api/plugin-host/v1/{id}/db/*` and `/blobs/*`)
 * delegate blob storage and live SSE event broadcasting here while enforcing strict namespace
 * isolation (`module_id = plugin.ID`) and `PermCollections` permission checks.
 */

const MaxBlobBytes = 32 << 20 // 32 MiB per content-addressed blob

var sha256HexRe = regexp.MustCompile(`^[a-f0-9]{64}$`)

// BlobChannelProvider is satisfied by *syncer.Engine (`ModuleBlobChannel`).
type BlobChannelProvider interface {
	ModuleBlobChannel(ctx context.Context, module string) (syncer.Backend, []byte, error)
}

// Module manages `/api/module-data/v1` and content-addressed blobs under `<dataDir>/module-blobs`.
type Module struct {
	st      *store.Store
	blobDir string
	Blobs   BlobChannelProvider
	Events  *events.Bus
}

// New creates the `module_data` system module and initializes the Tier 2 schema idempotently.
func New(st *store.Store, dataDir string, blobs BlobChannelProvider, bus *events.Bus) *Module {
	blobDir := filepath.Join(dataDir, "module-blobs")
	_ = os.MkdirAll(blobDir, 0o700)
	if st != nil {
		_ = st.EnsureModuleRecordsSchema()
	}
	return &Module{
		st:      st,
		blobDir: blobDir,
		Blobs:   blobs,
		Events:  bus,
	}
}

var (
	_ module.Module    = (*Module)(nil)
	_ module.Describer = (*Module)(nil)
)

func (m *Module) ID() string { return "module-data" }

func (m *Module) Close() error { return nil }

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ID:          m.ID(),
		Title:       "结构化模块数据底座",
		Description: "Tier 2 多端字段级 HLC 同步集合与内容寻址加密 Blob 存储",
		Kind:        module.KindSystem,
		Enabled:     true,
		State:       "ok",
	}
}

// NotifyRecordChanged broadcasts a live-only SSE `module_data.changed` event so open tabs and
// `ctx.db.collection(name).onChange(...)` listeners refresh immediately without polling.
func (m *Module) NotifyRecordChanged(r *http.Request, moduleID, collection, recordID string) {
	if m == nil || m.Events == nil {
		return
	}
	origin := ""
	if r != nil {
		origin = r.Header.Get("X-Dashbord-Tab")
	}
	key := collection
	if recordID != "" {
		key = collection + "/" + recordID
	}
	m.Events.Publish(events.Event{
		Type:    events.TypeModuleDataChanged,
		Source:  m.ID(),
		Summary: "更新结构化集合 " + moduleID + "/" + collection,
		Payload: events.PluginChange{
			ID:     moduleID,
			Keys:   []string{key},
			Source: "local",
			Origin: origin,
		},
	})
}

func (m *Module) blobPath(sha string) string {
	return filepath.Join(m.blobDir, sha[:2], sha)
}

func remoteBlobKey(sha string) string {
	return "blobs/module_data/" + sha
}

// PutBlob stores content-addressed bytes locally (verifying SHA-256) and optionally uploads an
// AES-256-GCM sealed copy to `blobs/module_data/<sha256>` when syncRemote is true and sync is active.
func (m *Module) PutBlob(ctx context.Context, moduleID, mime string, r io.Reader, syncRemote bool) (*store.ModuleBlob, error) {
	raw, err := io.ReadAll(io.LimitReader(r, MaxBlobBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxBlobBytes {
		return nil, fmt.Errorf("Blob 超过 %d MiB 上限", MaxBlobBytes>>20)
	}
	sum := sha256.Sum256(raw)
	sha := hex.EncodeToString(sum[:])
	if mime == "" {
		mime = http.DetectContentType(raw)
	}

	dst := m.blobPath(sha)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return nil, err
	}
	if _, err := os.Stat(dst); err != nil {
		tmp := dst + ".tmp"
		if err := os.WriteFile(tmp, raw, 0o600); err != nil {
			return nil, err
		}
		if err := os.Rename(tmp, dst); err != nil {
			_ = os.Remove(tmp)
			return nil, err
		}
	}

	synced := false
	if syncRemote && m.Blobs != nil {
		if be, key, err := m.Blobs.ModuleBlobChannel(ctx, store.SyncModModuleData); err == nil {
			objKey := remoteBlobKey(sha)
			if _, headErr := be.Head(ctx, objKey); headErr == nil {
				synced = true
			} else if sealed, sealErr := syncer.Seal(key, objKey, raw); sealErr == nil {
				if putErr := be.Put(ctx, objKey, sealed, "application/octet-stream"); putErr == nil {
					synced = true
				}
			}
		}
	}

	meta := store.ModuleBlob{
		SHA256:   sha,
		ModuleID: moduleID,
		Size:     int64(len(raw)),
		MIME:     mime,
		Synced:   synced,
	}
	if err := m.st.UpsertModuleBlobMeta(meta); err != nil {
		return nil, err
	}
	stored, err := m.st.GetModuleBlobMeta(sha)
	if err != nil {
		return &meta, nil
	}
	return stored, nil
}

// OpenBlob reads a blob by SHA-256 from local disk, or pulls & verifies it from encrypted R2 sync storage on cache miss.
func (m *Module) OpenBlob(ctx context.Context, sha string) ([]byte, string, error) {
	sha = strings.ToLower(strings.TrimSpace(sha))
	if !sha256HexRe.MatchString(sha) {
		return nil, "", errors.New("sha256 格式不合法")
	}
	meta, _ := m.st.GetModuleBlobMeta(sha)
	mime := "application/octet-stream"
	if meta != nil && meta.MIME != "" {
		mime = meta.MIME
	}

	dst := m.blobPath(sha)
	if raw, err := os.ReadFile(dst); err == nil {
		return raw, mime, nil
	}

	if m.Blobs != nil {
		if be, key, err := m.Blobs.ModuleBlobChannel(ctx, store.SyncModModuleData); err == nil {
			objKey := remoteBlobKey(sha)
			if enc, getErr := be.Get(ctx, objKey); getErr == nil {
				plain, openErr := syncer.Open(key, objKey, enc)
				if openErr != nil {
					return nil, "", openErr
				}
				sum := sha256.Sum256(plain)
				if hex.EncodeToString(sum[:]) != sha {
					return nil, "", errors.New("远端 Blob SHA-256 校验失败")
				}
				_ = os.MkdirAll(filepath.Dir(dst), 0o700)
				_ = os.WriteFile(dst, plain, 0o600)
				if mime == "application/octet-stream" {
					mime = http.DetectContentType(plain)
				}
				_ = m.st.UpsertModuleBlobMeta(store.ModuleBlob{
					SHA256:   sha,
					ModuleID: "synced",
					Size:     int64(len(plain)),
					MIME:     mime,
					Synced:   true,
				})
				return plain, mime, nil
			}
		}
	}
	return nil, "", store.ErrNotFound
}

// HasBlob checks whether a content-addressed blob exists locally (or remotely when checkRemote is true).
func (m *Module) HasBlob(ctx context.Context, sha string, checkRemote bool) (*store.ModuleBlob, bool) {
	sha = strings.ToLower(strings.TrimSpace(sha))
	if !sha256HexRe.MatchString(sha) {
		return nil, false
	}
	if st, err := os.Stat(m.blobPath(sha)); err == nil && st.Mode().IsRegular() {
		if meta, err := m.st.GetModuleBlobMeta(sha); err == nil {
			return meta, true
		}
		return &store.ModuleBlob{SHA256: sha, Size: st.Size(), MIME: "application/octet-stream"}, true
	}
	if checkRemote && m.Blobs != nil {
		if be, _, err := m.Blobs.ModuleBlobChannel(ctx, store.SyncModModuleData); err == nil {
			if info, err := be.Head(ctx, remoteBlobKey(sha)); err == nil {
				return &store.ModuleBlob{SHA256: sha, Size: info.Size, Synced: true}, true
			}
		}
	}
	return nil, false
}

// DeleteBlob removes the local cached copy and metadata row of sha.
func (m *Module) DeleteBlob(sha string) error {
	sha = strings.ToLower(strings.TrimSpace(sha))
	if !sha256HexRe.MatchString(sha) {
		return errors.New("sha256 格式不合法")
	}
	_ = os.Remove(m.blobPath(sha))
	return m.st.DeleteModuleBlobMeta(sha)
}

// Mount registers `/api/module-data/v1/*` panel endpoints.
func (m *Module) Mount(r chi.Router) {
	r.Route("/module-data/v1", func(sub chi.Router) {
		sub.Get("/stats", m.handleStats)
		sub.Get("/records", m.handleQueryRecords)
		sub.Get("/records/{moduleId}/{collection}/{recordId}", m.handleGetRecord)
		sub.Put("/records/{moduleId}/{collection}/{recordId}", m.handlePutRecord)
		sub.Patch("/records/{moduleId}/{collection}/{recordId}", m.handlePatchRecord)
		sub.Delete("/records/{moduleId}/{collection}/{recordId}", m.handleDeleteRecord)

		sub.Post("/blobs", m.handlePutBlob)
		sub.Get("/blobs/{sha}", m.handleGetBlob)
		sub.Head("/blobs/{sha}", m.handleHeadBlob)
		sub.Delete("/blobs/{sha}", m.handleDeleteBlob)
	})
}

func (m *Module) handleStats(w http.ResponseWriter, _ *http.Request) {
	summaries, err := m.st.ModuleRecordsStats()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"summaries":          summaries,
		"synced_quota_bytes": store.ModuleRecordMaxSyncedQuota,
		"local_quota_bytes":  store.ModuleRecordMaxLocalQuota,
		"doc_max_bytes":      store.ModuleRecordMaxDocBytes,
	})
}

func ParseRecordQueryFromHTTP(r *http.Request, forcedModuleID, forcedCollection string, reveal bool) store.ModuleRecordQuery {
	q := r.URL.Query()
	modID := forcedModuleID
	if modID == "" {
		modID = strings.TrimSpace(q.Get("module_id"))
	}
	col := forcedCollection
	if col == "" {
		col = strings.TrimSpace(q.Get("collection"))
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	var minPtr, maxPtr *float64
	if s := strings.TrimSpace(q.Get("num_1_min")); s != "" {
		if v, err := strconv.ParseFloat(s, 64); err == nil {
			minPtr = &v
		}
	}
	if s := strings.TrimSpace(q.Get("num_1_max")); s != "" {
		if v, err := strconv.ParseFloat(s, 64); err == nil {
			maxPtr = &v
		}
	}
	return store.ModuleRecordQuery{
		ModuleID:   modID,
		Collection: col,
		IdxStr1:    q.Get("idx_str_1"),
		IdxStr2:    q.Get("idx_str_2"),
		Num1Min:    minPtr,
		Num1Max:    maxPtr,
		Search:     q.Get("q"),
		OrderBy:    q.Get("order_by"),
		Limit:      limit,
		Offset:     offset,
		Reveal:     reveal,
	}
}

func (m *Module) handleQueryRecords(w http.ResponseWriter, r *http.Request) {
	rq := ParseRecordQueryFromHTTP(r, "", "", false)
	items, total, err := m.st.QueryModuleRecords(rq)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

func (m *Module) handleGetRecord(w http.ResponseWriter, r *http.Request) {
	rec, err := m.st.GetModuleRecord(chi.URLParam(r, "moduleId"), chi.URLParam(r, "collection"), chi.URLParam(r, "recordId"), false)
	if errors.Is(err, store.ErrNotFound) {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("结构化记录不存在"))
		return
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"record": rec})
}

func (m *Module) handlePutRecord(w http.ResponseWriter, r *http.Request) {
	var in store.ModuleRecordInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请求 JSON 格式错误"))
		return
	}
	in.ModuleID = chi.URLParam(r, "moduleId")
	in.Collection = chi.URLParam(r, "collection")
	in.ID = chi.URLParam(r, "recordId")
	rec, err := m.st.PutModuleRecord(in, false)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, store.ErrModuleRecordQuota) || errors.Is(err, store.ErrModuleRecordTooLarge) {
			code = http.StatusRequestEntityTooLarge
		}
		httpx.WriteErr(w, code, err)
		return
	}
	m.NotifyRecordChanged(r, in.ModuleID, in.Collection, in.ID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"record": rec})
}

func (m *Module) handlePatchRecord(w http.ResponseWriter, r *http.Request) {
	var in store.ModuleRecordPatch
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请求 JSON 格式错误"))
		return
	}
	in.ModuleID = chi.URLParam(r, "moduleId")
	in.Collection = chi.URLParam(r, "collection")
	in.ID = chi.URLParam(r, "recordId")
	rec, err := m.st.PatchModuleRecord(in, false)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, store.ErrModuleRecordQuota) || errors.Is(err, store.ErrModuleRecordTooLarge) {
			code = http.StatusRequestEntityTooLarge
		}
		httpx.WriteErr(w, code, err)
		return
	}
	m.NotifyRecordChanged(r, in.ModuleID, in.Collection, in.ID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"record": rec})
}

func (m *Module) handleDeleteRecord(w http.ResponseWriter, r *http.Request) {
	modID := chi.URLParam(r, "moduleId")
	col := chi.URLParam(r, "collection")
	recID := chi.URLParam(r, "recordId")
	deleted, err := m.st.DeleteModuleRecord(modID, col, recID)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if deleted {
		m.NotifyRecordChanged(r, modID, col, recID)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": deleted})
}

// HandleBlobUploadHTTP is shared by `/api/module-data/v1/blobs` and `/api/plugin-host/v1/{id}/blobs`.
func (m *Module) HandleBlobUploadHTTP(w http.ResponseWriter, r *http.Request, forcedModuleID string) {
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "application/json") {
		var in struct {
			ModuleID   string `json:"module_id"`
			MIME       string `json:"mime"`
			DataBase64 string `json:"data_base64"`
			Sync       *bool  `json:"sync"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, (MaxBlobBytes*4)/3+4096)).Decode(&in); err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("Blob JSON 格式错误"))
			return
		}
		raw, err := base64.StdEncoding.DecodeString(in.DataBase64)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("data_base64 解码失败"))
			return
		}
		modID := forcedModuleID
		if modID == "" {
			modID = strings.TrimSpace(in.ModuleID)
		}
		if modID == "" {
			modID = "panel"
		}
		syncRemote := in.Sync == nil || *in.Sync
		blob, err := m.PutBlob(r.Context(), modID, in.MIME, bytes.NewReader(raw), syncRemote)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"blob": blob})
		return
	}

	modID := forcedModuleID
	if modID == "" {
		modID = strings.TrimSpace(r.URL.Query().Get("module_id"))
	}
	if modID == "" {
		modID = "panel"
	}
	syncRemote := r.URL.Query().Get("sync") != "0" && r.URL.Query().Get("sync") != "false"
	mime := r.Header.Get("Content-Type")
	body := http.MaxBytesReader(w, r.Body, MaxBlobBytes+1024)
	blob, err := m.PutBlob(r.Context(), modID, mime, body, syncRemote)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"blob": blob})
}

func (m *Module) handlePutBlob(w http.ResponseWriter, r *http.Request) {
	m.HandleBlobUploadHTTP(w, r, "")
}

// HandleBlobGetHTTP streams a content-addressed blob with immutable cache headers.
func (m *Module) HandleBlobGetHTTP(w http.ResponseWriter, r *http.Request, sha string) {
	raw, mime, err := m.OpenBlob(r.Context(), sha)
	if errors.Is(err, store.ErrNotFound) {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("Blob 不存在"))
		return
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", mime)
	h.Set("Content-Length", strconv.Itoa(len(raw)))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(raw)
	}
}

func (m *Module) handleGetBlob(w http.ResponseWriter, r *http.Request) {
	m.HandleBlobGetHTTP(w, r, chi.URLParam(r, "sha"))
}

func (m *Module) handleHeadBlob(w http.ResponseWriter, r *http.Request) {
	meta, ok := m.HasBlob(r.Context(), chi.URLParam(r, "sha"), r.URL.Query().Get("remote") == "1")
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if meta.MIME != "" {
		w.Header().Set("Content-Type", meta.MIME)
	}
	w.Header().Set("Content-Length", strconv.FormatInt(meta.Size, 10))
	w.WriteHeader(http.StatusOK)
}

func (m *Module) handleDeleteBlob(w http.ResponseWriter, r *http.Request) {
	if err := m.DeleteBlob(chi.URLParam(r, "sha")); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}
