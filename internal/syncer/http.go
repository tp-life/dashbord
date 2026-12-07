package syncer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"dashbord/internal/httpx"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

// Mount registers all /api/sync/* routes.
func (e *Engine) Mount(r chi.Router) {
	r.Get("/sync/settings", e.handleGetSettings)
	r.Put("/sync/settings", e.handleSaveSettings)
	r.Post("/sync/test", e.handleTest)
	r.Post("/sync/init-passphrase", e.handleInitPassphrase)
	r.Get("/sync/status", e.handleStatus)
	r.Post("/sync/run", e.handleRun)
	r.Get("/sync/conflicts", e.handleListConflicts)
	r.Get("/sync/conflicts/{id}", e.handleGetConflict)
	r.Post("/sync/conflicts/{id}/resolve", e.handleResolveConflict)
	r.Get("/sync/proxyd/pending", e.handleProxydPending)
	r.Post("/sync/proxyd/apply", e.handleProxydApply)
	r.Post("/sync/proxyd/dismiss", e.handleProxydDismiss)
	r.Get("/sync/snapshots", e.handleListSnapshots)
	r.Post("/sync/snapshots/restore", e.handleRestoreSnapshot)
	r.Get("/sync/backups", e.handleListBackups)
	r.Post("/sync/backups", e.handleCreateBackup)
	r.Post("/sync/backups/restore", e.handleRestoreBackup)
	r.Post("/sync/gc", e.handleGC)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(dst); err != nil {
		return fmt.Errorf("请求格式错误: %w", err)
	}
	return nil
}

func (e *Engine) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	cfg, err := e.st.GetSyncSettings()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, cfg.Redacted())
}

func (e *Engine) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	var in store.SyncSettings
	if err := decodeJSON(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	saved, err := e.st.SaveSyncSettings(in)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, saved.Redacted())
}

func (e *Engine) handleTest(w http.ResponseWriter, r *http.Request) {
	var in store.SyncSettings
	var override *store.SyncSettings
	if r.Body != nil && r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err == nil {
			override = &in
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	res, err := e.TestConnection(ctx, override)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (e *Engine) handleInitPassphrase(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Passphrase string `json:"passphrase"`
		Rotate     bool   `json:"rotate"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	res, err := e.InitOrVerifyPassphrase(ctx, in.Passphrase, in.Rotate)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (e *Engine) handleStatus(w http.ResponseWriter, r *http.Request) {
	refresh := r.URL.Query().Get("refresh") == "1"
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	st, err := e.Status(ctx, refresh)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, st)
}

func (e *Engine) handleRun(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Modules []string `json:"modules"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	rep, err := e.RunSync(ctx, in.Modules)
	if err != nil {
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "report": rep})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, rep)
}

func (e *Engine) handleListConflicts(w http.ResponseWriter, r *http.Request) {
	onlyOpen := r.URL.Query().Get("all") != "1"
	mod := strings.TrimSpace(r.URL.Query().Get("module"))
	list, err := e.ListConflictsForUI(r.Context(), onlyOpen, mod)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"conflicts": list})
}

func (e *Engine) handleGetConflict(w http.ResponseWriter, r *http.Request) {
	detail, err := e.GetConflictDetailForUI(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("冲突记录不存在"))
			return
		}
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, detail)
}

func (e *Engine) handleResolveConflict(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action     string `json:"action"`
		DeleteCopy bool   `json:"delete_copy"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
			httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("请求格式错误: %w", err))
			return
		}
	}
	res, err := e.ResolveConflict(r.Context(), chi.URLParam(r, "id"), in.Action, in.DeleteCopy)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("冲突记录不存在"))
			return
		}
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (e *Engine) handleProxydPending(w http.ResponseWriter, r *http.Request) {
	if e.ProxydPendingFn == nil {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"pending": false})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	res, err := e.ProxydPendingFn(ctx)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (e *Engine) handleProxydApply(w http.ResponseWriter, r *http.Request) {
	if e.ProxydApplyFn == nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("没有待应用的 proxyd 变更"))
		return
	}
	var in struct {
		ExpectedDigest string `json:"expected_digest"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
			httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("请求格式错误: %w", err))
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	res, err := e.ProxydApplyFn(ctx, strings.TrimSpace(in.ExpectedDigest))
	if err != nil {
		if errors.Is(err, ErrProxydPreviewStale) {
			httpx.WriteErr(w, http.StatusConflict, err)
			return
		}
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (e *Engine) handleProxydDismiss(w http.ResponseWriter, r *http.Request) {
	if e.ProxydDismissFn != nil {
		if err := e.ProxydDismissFn(r.Context()); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (e *Engine) handleListSnapshots(w http.ResponseWriter, r *http.Request) {
	mod := r.URL.Query().Get("module")
	if mod == "" {
		mod = store.SyncModNotes
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	list, err := e.ListSnapshots(ctx, mod)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"snapshots": list})
}

func (e *Engine) handleRestoreSnapshot(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Module string `json:"module"`
		Key    string `json:"key"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if in.Module == "" || in.Key == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请指定模块和快照"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	res, err := e.RestoreModuleSnapshot(ctx, in.Module, in.Key)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (e *Engine) handleListBackups(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	list, err := e.ListDeviceBackups(ctx)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"backups": list})
}

func (e *Engine) handleCreateBackup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Force bool `json:"force"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	res, err := e.CreateDeviceBackup(ctx, in.Force)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (e *Engine) handleRestoreBackup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Key     string   `json:"key"`
		Modules []string `json:"modules"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if in.Key == "" || len(in.Modules) == 0 {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请指定备份文件与要恢复的模块"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	res, err := e.RestoreDeviceBackup(ctx, in.Key, in.Modules)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "results": res})
}

func (e *Engine) handleGC(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	rep, err := e.ManualGC(ctx)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, rep)
}
