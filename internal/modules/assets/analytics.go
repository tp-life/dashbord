package assets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"dashbord/internal/httpx"
	"dashbord/internal/store"
)

func (m *Module) handleAnalyticsStorage(w http.ResponseWriter, r *http.Request) {
	stats, err := m.st.GetAssetStorageAnalytics()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, stats)
}

func (m *Module) handleAnalyticsDuplicates(w http.ResponseWriter, r *http.Request) {
	rawGroups, err := m.st.ListAssetDuplicates()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	sources, _ := m.st.ListAssetSources()
	srcByID := map[string]store.AssetSource{}
	for _, s := range sources {
		srcByID[s.ID] = s
	}

	type viewGroup struct {
		SHA256           string      `json:"sha256"`
		Count            int         `json:"count"`
		SizeBytes        int64       `json:"size_bytes"`
		ReclaimableBytes int64       `json:"reclaimable_bytes"`
		CrossSource      bool        `json:"cross_source"`
		Items            []AssetView `json:"items"`
	}
	out := make([]viewGroup, 0, len(rawGroups))
	var totalReclaim int64
	for _, g := range rawGroups {
		views := make([]AssetView, 0, len(g.Items))
		for _, a := range g.Items {
			views = append(views, m.decorateAsset(a, srcByID[a.SourceID]))
		}
		totalReclaim += g.ReclaimableBytes
		out = append(out, viewGroup{
			SHA256:           g.SHA256,
			Count:            g.Count,
			SizeBytes:        g.SizeBytes,
			ReclaimableBytes: g.ReclaimableBytes,
			CrossSource:      g.CrossSource,
			Items:            views,
		})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"groups":            out,
		"total_groups":      len(out),
		"reclaimable_bytes": totalReclaim,
	})
}

func (m *Module) handleMergeDuplicates(w http.ResponseWriter, r *http.Request) {
	var req struct {
		KeepID       string   `json:"keep_id"`
		RemoveIDs    []string `json:"remove_ids"`
		DeleteRemote bool     `json:"delete_remote"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	req.KeepID = strings.TrimSpace(req.KeepID)
	if req.KeepID == "" || len(req.RemoveIDs) == 0 {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请指定保留的主素材与要合并移除的重复项"))
		return
	}

	// Safety: if delete_remote is requested, validate every target before mutating DB;
	// local volume files can NEVER be deleted from disk via web UI.
	var remoteTargets []struct {
		src store.AssetSource
		key string
	}
	if req.DeleteRemote {
		for _, rid := range req.RemoveIDs {
			if rid == req.KeepID {
				continue
			}
			a, err := m.st.GetAsset(rid)
			if err != nil {
				continue
			}
			src, err := m.st.GetAssetSource(a.SourceID, true)
			if err != nil {
				continue
			}
			if src.Kind == store.AssetSourceLocal {
				httpx.WriteErr(w, http.StatusForbidden, errors.New("安全限制：本机素材卷文件不允许通过界面直接删除磁盘原文件（请取消勾选删除远端文件）"))
				return
			}
			if src.ReadOnly {
				httpx.WriteErr(w, http.StatusForbidden, fmt.Errorf("存储源「%s」为只读模式，不能删除远端文件", src.Name))
				return
			}
			if !src.AllowsKey(a.ObjectKey) {
				httpx.WriteErr(w, http.StatusForbidden, fmt.Errorf("对象 %q 不在存储源前缀白名单内", a.ObjectKey))
				return
			}
			remoteTargets = append(remoteTargets, struct {
				src store.AssetSource
				key string
			}{src: src, key: a.ObjectKey})
		}
	}

	keep, removed, err := m.st.MergeDuplicateAssets(req.KeepID, req.RemoveIDs, req.DeleteRemote)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}

	remoteDeleted := 0
	for _, rt := range remoteTargets {
		if cli, cErr := s3ClientFromSource(rt.src); cErr == nil {
			if dErr := cli.Delete(r.Context(), rt.key); dErr == nil {
				remoteDeleted++
			}
		}
	}

	src, _ := m.st.GetAssetSource(keep.SourceID, false)
	m.changed(fmt.Sprintf("合并去重素材（保留「%s」，归并 %d 项）", keep.Title, len(removed)))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"item":           m.decorateAsset(keep, src),
		"merged":         len(removed),
		"remote_deleted": remoteDeleted,
	})
}

const maxRemoteSHA256Bytes = 32 << 20 // cap per-object S3 backfill to 32 MB to protect user egress

func (m *Module) handleBackfillSHA256(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SourceID string `json:"source_id"`
		Limit    int    `json:"limit"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.Limit <= 0 || req.Limit > 100 {
		req.Limit = 30
	}

	list, err := m.st.ListAssetsMissingSHA256(req.SourceID, req.Limit)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}

	srcCache := map[string]store.AssetSource{}
	updated, skipped, failed := 0, 0, 0

	for _, a := range list {
		src, ok := srcCache[a.SourceID]
		if !ok {
			s, sErr := m.st.GetAssetSource(a.SourceID, true)
			if sErr != nil {
				failed++
				continue
			}
			srcCache[a.SourceID] = s
			src = s
		}

		var shaHex string
		if src.Kind == store.AssetSourceLocal {
			if !m.localAllowed() {
				skipped++
				continue
			}
			abs, pErr := m.resolveLocalAssetPath(src, a.ObjectKey)
			if pErr != nil {
				failed++
				continue
			}
			f, oErr := os.Open(abs)
			if oErr != nil {
				failed++
				continue
			}
			h := sha256.New()
			_, cErr := io.Copy(h, f)
			_ = f.Close()
			if cErr != nil {
				failed++
				continue
			}
			shaHex = hex.EncodeToString(h.Sum(nil))
		} else {
			if a.SizeBytes > maxRemoteSHA256Bytes {
				skipped++
				continue
			}
			cli, cErr := s3ClientFromSource(src)
			if cErr != nil {
				failed++
				continue
			}
			dlCtx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
			resp, gErr := cli.GetStream(dlCtx, a.ObjectKey, "")
			if gErr != nil {
				cancel()
				failed++
				continue
			}
			h := sha256.New()
			_, cErr = io.Copy(h, io.LimitReader(resp.Body, maxRemoteSHA256Bytes+1))
			_ = resp.Body.Close()
			cancel()
			if cErr != nil {
				failed++
				continue
			}
			shaHex = hex.EncodeToString(h.Sum(nil))
		}

		if shaHex != "" {
			if _, uErr := m.st.UpdateAssetProbe(a.ID, store.AssetProbeUpdate{SHA256: shaHex}); uErr == nil {
				updated++
			} else {
				failed++
			}
		}
	}

	if updated > 0 {
		m.changed(fmt.Sprintf("已补全 %d 份素材的 SHA-256 指纹", updated))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]int{
		"updated": updated,
		"skipped": skipped,
		"failed":  failed,
	})
}
