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
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"dashbord/internal/httpx"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

type exportLocalReq struct {
	TargetDir       string `json:"target_dir"`
	Layout          string `json:"layout"`           // "by_kind" (default) | "flat_numbered"
	LocalMode       string `json:"local_mode"`       // "symlink" (default) | "copy"
	IncludeManifest *bool  `json:"include_manifest"` // default true
}

type exportItemResult struct {
	AssetID string `json:"asset_id"`
	Title   string `json:"title"`
	RelPath string `json:"rel_path"`
	Status  string `json:"status"` // "exported" | "linked" | "skipped" | "failed"
	Error   string `json:"error,omitempty"`
}

type exportLocalResult struct {
	TargetDir    string             `json:"target_dir"`
	Exported     int                `json:"exported"`
	Linked       int                `json:"linked"`
	Skipped      int                `json:"skipped"`
	Failed       int                `json:"failed"`
	ManifestPath string             `json:"manifest_path,omitempty"`
	Items        []exportItemResult `json:"items"`
}

func validateExportTargetDir(raw string) (string, error) {
	p := expandHome(raw)
	if p == "" {
		return "", errors.New("请填写本机导出目标目录")
	}
	abs, err := filepath.Abs(filepath.Clean(p))
	if err != nil {
		return "", fmt.Errorf("无效的目标目录: %w", err)
	}
	if abs == string(filepath.Separator) || abs == filepath.VolumeName(abs)+string(filepath.Separator) {
		return "", errors.New("不能直接导出到系统根目录")
	}
	lower := strings.ToLower(abs)
	forbidden := []string{"/etc", "/usr", "/bin", "/sbin", "/proc", "/sys", "/dev", "/boot", "/system"}
	for _, f := range forbidden {
		if lower == f || strings.HasPrefix(lower, f+"/") {
			return "", fmt.Errorf("出于安全限制，不允许导出到系统目录 %s", abs)
		}
	}
	return abs, nil
}

func sanitizeExportFilename(name string) string {
	name = strings.TrimSpace(filepath.Base(name))
	if name == "" || name == "." || name == ".." {
		return "asset"
	}
	repl := strings.NewReplacer("/", "_", "\\", "_", "\x00", "", ":", "_")
	out := repl.Replace(name)
	if out == "" {
		return "asset"
	}
	return out
}

func kindSubdir(kind string) string {
	switch kind {
	case store.AssetKindVideo:
		return "01_video"
	case store.AssetKindAudio:
		return "02_audio"
	case store.AssetKindImage:
		return "03_image"
	default:
		return "04_files"
	}
}

func formatTimecodeMs(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	totalSec := ms / 1000
	h := totalSec / 3600
	m := (totalSec % 3600) / 60
	s := totalSec % 60
	if h > 0 {
		return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

func fileMatchesExisting(path string, expectedSize int64, expectedSHA256 string) bool {
	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
		return false
	}
	if expectedSize > 0 && st.Size() != expectedSize {
		return false
	}
	if expectedSHA256 == "" {
		return expectedSize > 0
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false
	}
	return strings.EqualFold(hex.EncodeToString(h.Sum(nil)), expectedSHA256)
}

func copyFileAtomic(srcPath, dstPath string) error {
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeReaderAtomic(in, dstPath)
}

func writeReaderAtomic(r io.Reader, dstPath string) error {
	dir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".dashbord-export-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := io.Copy(tmp, r); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, dstPath); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

type plannedExportItem struct {
	index   int
	asset   store.Asset
	note    string
	relPath string
}

func (m *Module) planCollectionExport(collID, layout string) (store.AssetCollection, []plannedExportItem, error) {
	coll, err := m.st.GetAssetCollection(collID)
	if err != nil {
		return store.AssetCollection{}, nil, errors.New("素材集不存在")
	}
	refs, err := m.st.ListAssetCollectionItems(collID)
	if err != nil {
		return store.AssetCollection{}, nil, err
	}
	noteByAsset := map[string]string{}
	orderByAsset := map[string]int{}
	for idx, ref := range refs {
		noteByAsset[ref.AssetID] = ref.Note
		orderByAsset[ref.AssetID] = idx
	}
	items, _, err := m.st.ListAssets(store.AssetQuery{CollectionID: collID, Limit: 500})
	if err != nil {
		return store.AssetCollection{}, nil, err
	}
	// Preserve collection item sort order
	type orderedAsset struct {
		order int
		asset store.Asset
	}
	ordered := make([]orderedAsset, 0, len(items))
	for _, a := range items {
		ord, ok := orderByAsset[a.ID]
		if !ok {
			ord = 1_000_000
		}
		ordered = append(ordered, orderedAsset{order: ord, asset: a})
	}
	// Simple stable insertion sort (small slices, avoids extra imports)
	for i := 1; i < len(ordered); i++ {
		cur := ordered[i]
		j := i - 1
		for j >= 0 && ordered[j].order > cur.order {
			ordered[j+1] = ordered[j]
			j--
		}
		ordered[j+1] = cur
	}

	usedPaths := map[string]int{}
	planned := make([]plannedExportItem, 0, len(ordered))
	for i, oa := range ordered {
		a := oa.asset
		fname := sanitizeExportFilename(a.Filename)
		if fname == "asset" && a.Title != "" {
			fname = sanitizeExportFilename(a.Title)
		}
		var rel string
		if layout == "flat_numbered" {
			rel = fmt.Sprintf("%02d_%s", i+1, fname)
		} else {
			rel = filepath.Join(kindSubdir(a.Kind), fname)
		}
		// Deduplicate collisions
		key := strings.ToLower(rel)
		if n := usedPaths[key]; n > 0 {
			ext := filepath.Ext(rel)
			base := strings.TrimSuffix(rel, ext)
			rel = fmt.Sprintf("%s_%d%s", base, n+1, ext)
		}
		usedPaths[key]++
		planned = append(planned, plannedExportItem{
			index:   i + 1,
			asset:   a,
			note:    noteByAsset[a.ID],
			relPath: filepath.ToSlash(rel),
		})
	}
	return coll, planned, nil
}

func (m *Module) buildCollectionManifest(coll store.AssetCollection, planned []plannedExportItem) string {
	tags, _ := m.st.ListAssetTags()
	tagNameByID := map[string]string{}
	for _, t := range tags {
		tagNameByID[t.ID] = t.Name
	}

	var b strings.Builder
	fmt.Fprintf(&b, "# %s — 剪辑素材清单 (MANIFEST)\n\n", coll.Name)
	if coll.Description != "" {
		fmt.Fprintf(&b, "> %s\n\n", coll.Description)
	}
	fmt.Fprintf(&b, "- 导出时间：%s\n", time.Now().Format("2006-01-02 15:04:05"))
	fmt.Fprintf(&b, "- 素材总数：%d 项\n\n", len(planned))

	b.WriteString("## 素材清单\n\n")
	b.WriteString("| # | 导出路径 | 标题 | 类型 | 规格 / 时长 | 标签 | 版权 | 备注 |\n")
	b.WriteString("|---:|---|---|---|---|---|---|---|\n")

	var creditLines []string
	var warnings []string
	type itemMarkers struct {
		title   string
		relPath string
		markers []store.AssetMarker
	}
	var allMarkers []itemMarkers

	for _, p := range planned {
		a := p.asset
		var specs []string
		if a.Width > 0 && a.Height > 0 {
			specs = append(specs, fmt.Sprintf("%dx%d", a.Width, a.Height))
		}
		if a.FPS > 0 {
			specs = append(specs, fmt.Sprintf("%.0ffps", a.FPS))
		}
		if a.DurationMs > 0 {
			specs = append(specs, formatTimecodeMs(a.DurationMs))
		}
		var tNames []string
		for _, tid := range a.TagIDs {
			if n := tagNameByID[tid]; n != "" {
				tNames = append(tNames, "#"+n)
			}
		}
		noteText := strings.TrimSpace(p.note)
		if noteText == "" {
			noteText = strings.TrimSpace(a.Note)
		}
		escapeCell := func(s string) string {
			return strings.ReplaceAll(strings.ReplaceAll(s, "|", "\\|"), "\n", " ")
		}
		fmt.Fprintf(&b, "| %d | `%s` | %s | %s | %s | %s | %s | %s |\n",
			p.index,
			escapeCell(p.relPath),
			escapeCell(a.Title),
			a.Kind,
			escapeCell(strings.Join(specs, " · ")),
			escapeCell(strings.Join(tNames, " ")),
			escapeCell(a.LicenseType),
			escapeCell(noteText),
		)

		if a.LicenseType == store.AssetLicensePersonal {
			warnings = append(warnings, fmt.Sprintf("「%s」标记为仅个人学习/非商用，公开发布前请替换", a.Title))
		}
		if a.AttributionText != "" {
			creditLines = append(creditLines, "- "+a.AttributionText)
		} else if a.LicenseType == store.AssetLicenseAttribution || a.LicenseSourceName != "" {
			line := "- " + a.Title
			if a.LicenseSourceName != "" {
				line += " · " + a.LicenseSourceName
			}
			if a.LicenseSourceURL != "" {
				line += " (" + a.LicenseSourceURL + ")"
			}
			creditLines = append(creditLines, line)
		}

		if ms, err := m.st.ListAssetMarkers(a.ID); err == nil && len(ms) > 0 {
			allMarkers = append(allMarkers, itemMarkers{title: a.Title, relPath: p.relPath, markers: ms})
		}
	}

	if len(allMarkers) > 0 {
		b.WriteString("\n## 音视频时间码打点\n\n")
		for _, im := range allMarkers {
			fmt.Fprintf(&b, "### %s (`%s`)\n\n", im.title, im.relPath)
			for _, mk := range im.markers {
				tc := formatTimecodeMs(mk.StartMs)
				if mk.EndMs > mk.StartMs {
					tc += " - " + formatTimecodeMs(mk.EndMs)
				}
				line := fmt.Sprintf("- `%s`", tc)
				if mk.Label != "" {
					line += " **" + mk.Label + "**"
				}
				if mk.Note != "" {
					line += " — " + mk.Note
				}
				b.WriteString(line + "\n")
			}
			b.WriteString("\n")
		}
	}

	b.WriteString("\n## 版权与署名清单\n\n")
	if len(warnings) > 0 {
		for _, w := range warnings {
			fmt.Fprintf(&b, "> ⚠️ %s\n", w)
		}
		b.WriteString("\n")
	}
	if len(creditLines) > 0 {
		b.WriteString(strings.Join(creditLines, "\n") + "\n")
	} else {
		b.WriteString("_当前素材集中没有需要额外署名的条目。_\n")
	}

	return b.String()
}

// handleCollectionManifest returns MANIFEST.md text (works in both desktop and server modes).
func (m *Module) handleCollectionManifest(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	layout := r.URL.Query().Get("layout")
	if layout != "flat_numbered" {
		layout = "by_kind"
	}
	coll, planned, err := m.planCollectionExport(id, layout)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, err)
		return
	}
	md := m.buildCollectionManifest(coll, planned)
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="MANIFEST.md"`)
		_, _ = io.WriteString(w, md)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"collection": coll.Name,
		"markdown":   md,
		"count":      len(planned),
	})
}

// handleCollectionExportLocal exports a collection to a local editing directory:
// - local-volume items: symlink (or copy) with strict EvalSymlinks traversal guard
// - S3/OSS items: concurrent download (4 workers) skipping identical existing files
// - generates MANIFEST.md with tags, markers, notes, and attribution credits
func (m *Module) handleCollectionExportLocal(w http.ResponseWriter, r *http.Request) {
	if !m.localAllowed() {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("当前为服务器部署模式，不支持直接写入本机剪辑目录（请使用导出 MANIFEST 清单）"))
		return
	}
	id := chi.URLParam(r, "id")
	var req exportLocalReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	targetDir, err := validateExportTargetDir(req.TargetDir)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	layout := req.Layout
	if layout != "flat_numbered" {
		layout = "by_kind"
	}
	localMode := req.LocalMode
	if localMode != "copy" {
		localMode = "symlink"
	}
	includeManifest := true
	if req.IncludeManifest != nil {
		includeManifest = *req.IncludeManifest
	}

	coll, planned, err := m.planCollectionExport(id, layout)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, err)
		return
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("无法创建目标目录: %w", err))
		return
	}

	// Pre-load sources with secrets to avoid concurrent SQLite queries on MaxOpenConns(1).
	srcCache := map[string]store.AssetSource{}
	for _, p := range planned {
		if _, ok := srcCache[p.asset.SourceID]; ok {
			continue
		}
		if s, sErr := m.st.GetAssetSource(p.asset.SourceID, true); sErr == nil {
			srcCache[p.asset.SourceID] = s
		}
	}

	results := make([]exportItemResult, len(planned))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup

	for idx, p := range planned {
		wg.Add(1)
		go func(i int, item plannedExportItem) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			res := exportItemResult{
				AssetID: item.asset.ID,
				Title:   item.asset.Title,
				RelPath: item.relPath,
			}
			dstAbs := filepath.Join(targetDir, filepath.FromSlash(item.relPath))
			src, ok := srcCache[item.asset.SourceID]
			if !ok {
				res.Status = "failed"
				res.Error = "存储源不存在"
				results[i] = res
				return
			}

			if err := os.MkdirAll(filepath.Dir(dstAbs), 0o755); err != nil {
				res.Status = "failed"
				res.Error = err.Error()
				results[i] = res
				return
			}

			if src.Kind == store.AssetSourceLocal {
				srcAbs, rErr := m.resolveLocalAssetPath(src, item.asset.ObjectKey)
				if rErr != nil {
					res.Status = "failed"
					res.Error = rErr.Error()
					results[i] = res
					return
				}
				if localMode == "symlink" && runtime.GOOS != "windows" {
					// If symlink already points to srcAbs, skip cleanly
					if target, lErr := os.Readlink(dstAbs); lErr == nil && target == srcAbs {
						res.Status = "skipped"
						results[i] = res
						return
					}
					_ = os.Remove(dstAbs)
					if sErr := os.Symlink(srcAbs, dstAbs); sErr != nil {
						// Fallback to copy if symlink fails (e.g., FAT32/exFAT external drive)
						if cErr := copyFileAtomic(srcAbs, dstAbs); cErr != nil {
							res.Status = "failed"
							res.Error = cErr.Error()
							results[i] = res
							return
						}
						res.Status = "exported"
						results[i] = res
						return
					}
					res.Status = "linked"
					results[i] = res
					return
				}
				// Copy mode
				if fileMatchesExisting(dstAbs, item.asset.SizeBytes, item.asset.SHA256) {
					res.Status = "skipped"
					results[i] = res
					return
				}
				if cErr := copyFileAtomic(srcAbs, dstAbs); cErr != nil {
					res.Status = "failed"
					res.Error = cErr.Error()
					results[i] = res
					return
				}
				res.Status = "exported"
				results[i] = res
				return
			}

			// S3 / OSS download
			if fileMatchesExisting(dstAbs, item.asset.SizeBytes, item.asset.SHA256) {
				res.Status = "skipped"
				results[i] = res
				return
			}
			cli, cErr := s3ClientFromSource(src)
			if cErr != nil {
				res.Status = "failed"
				res.Error = cErr.Error()
				results[i] = res
				return
			}
			dlCtx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
			resp, gErr := cli.GetStream(dlCtx, item.asset.ObjectKey, "")
			if gErr != nil {
				cancel()
				res.Status = "failed"
				res.Error = gErr.Error()
				results[i] = res
				return
			}
			wErr := writeReaderAtomic(resp.Body, dstAbs)
			_ = resp.Body.Close()
			cancel()
			if wErr != nil {
				res.Status = "failed"
				res.Error = wErr.Error()
				results[i] = res
				return
			}
			res.Status = "exported"
			results[i] = res
		}(idx, p)
	}
	wg.Wait()

	out := exportLocalResult{
		TargetDir: targetDir,
		Items:     results,
	}
	for _, r := range results {
		switch r.Status {
		case "exported":
			out.Exported++
		case "linked":
			out.Linked++
		case "skipped":
			out.Skipped++
		case "failed":
			out.Failed++
		}
	}

	if includeManifest {
		manifestPath := filepath.Join(targetDir, "MANIFEST.md")
		md := m.buildCollectionManifest(coll, planned)
		if wErr := writeReaderAtomic(strings.NewReader(md), manifestPath); wErr == nil {
			out.ManifestPath = manifestPath
		}
	}

	httpx.WriteJSON(w, http.StatusOK, out)
}
