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

	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/objstore"
)

const storageAnalyticsCacheTTL = 30 * time.Second

func (m *Module) handleAnalyticsStorage(w http.ResponseWriter, r *http.Request) {
	m.analyticsMu.Lock()
	gen := m.analyticsGen
	if !m.analyticsAt.IsZero() && time.Since(m.analyticsAt) < storageAnalyticsCacheTTL {
		stats := m.analyticsVal
		m.analyticsMu.Unlock()
		httpx.WriteJSON(w, http.StatusOK, stats)
		return
	}
	m.analyticsMu.Unlock()

	stats, err := m.st.GetAssetStorageAnalytics()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.analyticsMu.Lock()
	if m.analyticsGen == gen {
		m.analyticsVal = stats
		m.analyticsAt = time.Now()
	}
	m.analyticsMu.Unlock()
	httpx.WriteJSON(w, http.StatusOK, stats)
}

func (m *Module) handleAnalyticsDuplicates(w http.ResponseWriter, r *http.Request) {
	rawGroups, err := m.st.ListAssetDuplicates()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	sources, _ := m.st.ListAssetSources()
	srcByID := map[string]AssetSource{}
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

	keepAsset, err := m.st.GetAsset(req.KeepID)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("保留的主素材不存在"))
		return
	}
	failed := []itemFailure{}
	removeIDs := req.RemoveIDs
	var targets []remoteDuplicate
	if req.DeleteRemote {
		var fErr *scanError
		targets, failed, err = m.verifyRemoteDuplicates(r.Context(), keepAsset, req.RemoveIDs)
		if errors.As(err, &fErr) {
			httpx.WriteErr(w, fErr.code, fErr)
			return
		}
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		removeIDs = removeIDs[:0:0]
		for _, t := range targets {
			removeIDs = append(removeIDs, t.asset.ID)
		}
	}

	// Everything goes to the trash first. An entry is only dropped for good once its file is gone.
	keep, removed, err := m.st.MergeDuplicateAssets(req.KeepID, removeIDs)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	remoteDeleted := 0
	for _, t := range targets {
		if err := t.cli.Delete(r.Context(), t.asset.ObjectKey); err != nil {
			failed = append(failed, itemFailure{ID: t.asset.ID, Title: t.asset.Title, Error: "远端文件删除失败，已移入回收站: " + err.Error()})
			continue
		}
		remoteDeleted++
		if err := m.st.HardDeleteAsset(t.asset.ID, false); err != nil {
			failed = append(failed, itemFailure{ID: t.asset.ID, Title: t.asset.Title, Error: "远端文件已删除，但索引清理失败: " + err.Error()})
			continue
		}
		m.dropMediaCacheFiles(t.asset.ID)
	}

	src, _ := m.st.GetAssetSource(keep.SourceID, false)
	m.changed(fmt.Sprintf("合并去重素材（保留「%s」，归并 %d 项）", keep.Title, len(removed)))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"item":           m.decorateAsset(keep, src),
		"merged":         len(removed),
		"remote_deleted": remoteDeleted,
		"failed":         failed,
	})
}

// remoteDuplicate is an object that was verified to be a spare copy of the kept asset.
type remoteDuplicate struct {
	asset Asset
	cli   *objstore.Client
}

// verifyRemoteDuplicates decides which objects may be deleted. The kept file must exist and match its
// index entry, and so must each copy: hashes in the index describe the file as it was last read.
// Copies that fail this are returned as failures and stay untouched.
func (m *Module) verifyRemoteDuplicates(ctx context.Context, keep Asset, ids []string) ([]remoteDuplicate, []itemFailure, error) {
	keepSrc, err := m.st.GetAssetSource(keep.SourceID, true)
	if err != nil {
		return nil, nil, scanFail(http.StatusConflict, "保留项所属的存储源不存在，没有删除任何文件")
	}
	type candidate struct {
		asset Asset
		src   AssetSource
	}
	var candidates []candidate
	seen := map[string]bool{keep.ID: true}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		a, err := m.st.GetAsset(id)
		if err != nil {
			continue
		}
		src, err := m.st.GetAssetSource(a.SourceID, true)
		if err != nil {
			return nil, nil, scanFail(http.StatusBadRequest, "无法加载「%s」所属的存储源", a.Title)
		}
		// Files on a local volume can never be deleted from disk through the web UI.
		if src.Kind != AssetSourceS3 {
			return nil, nil, scanFail(http.StatusForbidden, "安全限制：本机素材卷文件不允许通过界面直接删除磁盘原文件（请取消勾选删除远端文件）")
		}
		if src.ReadOnly {
			return nil, nil, scanFail(http.StatusForbidden, "存储源「%s」为只读模式，不能删除远端文件", src.Name)
		}
		if !src.AllowsKey(a.ObjectKey) {
			return nil, nil, scanFail(http.StatusForbidden, "对象 %q 不在存储源前缀白名单内", a.ObjectKey)
		}
		candidates = append(candidates, candidate{a, src})
	}

	if keep.SHA256 == "" || keep.TrashedAt != nil {
		return nil, nil, scanFail(http.StatusConflict, "保留项没有 SHA-256 指纹或已在回收站，没有删除任何文件")
	}
	if _, certain, err := m.checkStored(ctx, keep, keepSrc); err != nil || !certain {
		if err == nil {
			err = errors.New("索引里没有可核对的指纹，请先重新扫描该存储源")
		}
		return nil, nil, scanFail(http.StatusConflict, "无法确认保留项「%s」的文件完好，没有删除任何文件: %v", keep.Title, err)
	}

	var ok []remoteDuplicate
	failed := []itemFailure{}
	for _, c := range candidates {
		err := func() error {
			if c.asset.SHA256 != keep.SHA256 {
				return errors.New("内容指纹与保留项不同，不是重复文件")
			}
			if sameObject(keepSrc, keep.ObjectKey, c.src, c.asset.ObjectKey) {
				return errors.New("与保留项是同一个桶里的同一个文件，删除会丢失原文件")
			}
			_, certain, err := m.checkStored(ctx, c.asset, c.src)
			if err == nil && !certain {
				err = errors.New("索引里没有可核对的指纹，请先重新扫描该存储源")
			}
			return err
		}()
		var cli *objstore.Client
		if err == nil {
			cli, err = s3ClientFromSource(c.src)
		}
		if err != nil {
			failed = append(failed, itemFailure{ID: c.asset.ID, Title: c.asset.Title, Error: err.Error()})
			continue
		}
		ok = append(ok, remoteDuplicate{c.asset, cli})
	}
	if len(ok) == 0 {
		if len(failed) > 0 {
			return nil, nil, scanFail(http.StatusConflict, "没有删除任何文件。「%s」: %s", failed[0].Title, failed[0].Error)
		}
		return nil, nil, scanFail(http.StatusBadRequest, "待合并的重复素材不存在")
	}
	return ok, failed, nil
}

const maxRemoteSHA256Bytes = 32 << 20 // cap per-object S3 backfill to 32 MB to protect user egress

func (m *Module) backfillSHA256One(ctx context.Context, a Asset, src AssetSource) (string, error) {
	var shaHex string
	if src.Kind == AssetSourceLocal {
		if !m.localAllowed() {
			return "skipped", nil
		}
		abs, pErr := m.resolveLocalAssetPath(src, a.ObjectKey)
		if pErr != nil {
			return "failed", pErr
		}
		f, oErr := os.Open(abs)
		if oErr != nil {
			return "failed", oErr
		}
		h := sha256.New()
		_, cErr := io.Copy(h, f)
		_ = f.Close()
		if cErr != nil {
			return "failed", cErr
		}
		shaHex = hex.EncodeToString(h.Sum(nil))
	} else {
		if a.SizeBytes > maxRemoteSHA256Bytes {
			return "skipped", nil
		}
		cli, cErr := s3ClientFromSource(src)
		if cErr != nil {
			return "failed", cErr
		}
		dlCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		resp, gErr := cli.GetStream(dlCtx, a.ObjectKey, "")
		if gErr != nil {
			cancel()
			return "failed", gErr
		}
		h := sha256.New()
		_, cErr = io.Copy(h, io.LimitReader(resp.Body, maxRemoteSHA256Bytes+1))
		_ = resp.Body.Close()
		cancel()
		if cErr != nil {
			return "failed", cErr
		}
		shaHex = hex.EncodeToString(h.Sum(nil))
	}
	if shaHex == "" {
		return "failed", nil
	}
	if _, uErr := m.st.UpdateAssetProbe(a.ID, AssetProbeUpdate{SHA256: shaHex}); uErr != nil {
		return "failed", uErr
	}
	return "updated", nil
}

func (m *Module) handleBackfillSHA256(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SourceID string `json:"source_id"`
		Limit    int    `json:"limit"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if r.URL.Query().Get("async") == "1" {
		job, err := m.startBackfillSHA256Job(strings.TrimSpace(req.SourceID), req.Limit)
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		httpx.WriteJSON(w, http.StatusAccepted, job)
		return
	}
	if req.Limit <= 0 || req.Limit > 100 {
		req.Limit = 30
	}

	list, err := m.st.ListAssetsMissingSHA256(req.SourceID, req.Limit)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}

	srcCache := map[string]AssetSource{}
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
		switch st, _ := m.backfillSHA256One(r.Context(), a, src); st {
		case "updated":
			updated++
		case "skipped":
			skipped++
		default:
			failed++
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
