package assets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/tp-life/workbench/httpx"

	"github.com/go-chi/chi/v5"
)

// scanSummary counts what a scan did.
type scanSummary struct {
	Added   int `json:"added"`
	Updated int `json:"updated"`
	Skipped int `json:"skipped"`
	Missing int `json:"missing"`
	Ignored int `json:"ignored"`
}

// scanError is a scan failure with the HTTP status it maps to.
type scanError struct {
	code int
	err  error
}

func (e *scanError) Error() string { return e.err.Error() }
func (e *scanError) Unwrap() error { return e.err }

func scanFail(code int, format string, args ...any) error {
	return &scanError{code: code, err: fmt.Errorf(format, args...)}
}

// legacyLocalETagPrefix marks size:mtime fingerprints that older versions stored in the synced etag.
const legacyLocalETagPrefix = "local:"

// skippedScanDirs are caches and trash folders of editing software, NAS systems and developers.
var skippedScanDirs = map[string]bool{".git": true, "node_modules": true, "CacheClip": true, "Render Files": true, ".Trash": true, "@eaDir": true}

// handleScanSource performs an incremental scan of an OSS bucket (respecting allowed_prefixes) or a bound local directory.
func (m *Module) handleScanSource(w http.ResponseWriter, r *http.Request) {
	src, err := m.st.GetAssetSource(chi.URLParam(r, "id"), true)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("存储源不存在"))
		return
	}
	var req struct {
		Prefix string `json:"prefix"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	if r.URL.Query().Get("async") == "1" {
		job, err := m.startScanJob(src, req.Prefix)
		if err != nil {
			code := http.StatusInternalServerError
			var se *scanError
			if errors.As(err, &se) {
				code = se.code
			}
			httpx.WriteErr(w, code, err)
			return
		}
		httpx.WriteJSON(w, http.StatusAccepted, job)
		return
	}

	sum, err := m.scanSource(r.Context(), src, req.Prefix)
	if err != nil {
		code := http.StatusInternalServerError
		var se *scanError
		if errors.As(err, &se) {
			code = se.code
		}
		httpx.WriteErr(w, code, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, sum)
}

// scanRun is the state of one scan.
type scanRun struct {
	m     *Module
	src   AssetSource
	index map[string]AssetScanEntry
	// ignored are paths the user removed from the index while keeping the file.
	ignored map[string]bool
	seen    map[string]bool
	// unreadable lists folders (with a trailing slash) and files that could not be read: nothing can be
	// said about what is inside, so it is never reported missing.
	unreadable []string
	sum        scanSummary
	// flagged: a file went missing or came back, which the missing-files view shows.
	flagged bool
}

// scanSource compares a source with the index. prefix limits an S3 scan to one folder; only full scans
// report missing files. A scan that fails leaves the missing flags untouched.
// Only one scan per source may run at a time.
func (m *Module) scanSource(ctx context.Context, src AssetSource, prefix string) (scanSummary, error) {
	release, ok := m.acquireSourceScan(src.ID)
	if !ok {
		return scanSummary{}, scanFail(http.StatusConflict, "该存储源正在扫描中，请等待当前扫描完成")
	}
	defer release()
	return m.scanSourceLocked(ctx, src, prefix)
}

func (m *Module) scanSourceLocked(ctx context.Context, src AssetSource, prefix string) (scanSummary, error) {
	prefix = strings.TrimLeft(strings.TrimSpace(prefix), "/")
	index, err := m.st.ListAssetScanIndex(src.ID)
	if err != nil {
		return scanSummary{}, err
	}
	ignored, err := m.st.ListAssetIgnoredKeys(src.ID)
	if err != nil {
		return scanSummary{}, err
	}
	run := &scanRun{m: m, src: src, index: index, ignored: map[string]bool{}, seen: map[string]bool{}}
	for _, k := range ignored {
		run.ignored[k.ObjectKey] = true
	}
	switch src.Kind {
	case AssetSourceS3:
		err = run.scanS3(ctx, prefix)
	case AssetSourceLocal:
		err = run.scanLocal(ctx)
		prefix = "" // local scans always cover the whole volume
	default:
		err = scanFail(http.StatusBadRequest, "不支持的存储源类型")
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		if ctx.Err() == nil {
			_ = m.st.RecordAssetScanError(src.ID, err.Error())
		}
		return run.sum, err
	}
	if prefix == "" {
		run.markMissing()
	}
	raw, _ := json.Marshal(run.sum)
	_ = m.st.RecordAssetScanTime(src.ID, string(raw))
	if run.sum.Added > 0 || run.sum.Updated > 0 || run.flagged {
		m.changed(fmt.Sprintf("扫描「%s」新增 %d 更新 %d", src.Name, run.sum.Added, run.sum.Updated))
	}
	return run.sum, nil
}

func (run *scanRun) markMissing() {
	for key, e := range run.index {
		// Keys outside the whitelist are not looked at, so they are not missing either.
		if e.Trashed || run.seen[key] || !run.src.AllowsKey(key) || run.isUnreadable(key) {
			continue
		}
		run.sum.Missing++
		if !e.Missing {
			_ = run.m.st.SetAssetRemoteMissing(e.ID, true)
			run.flagged = true
		}
	}
}

func (run *scanRun) isUnreadable(key string) bool {
	for _, p := range run.unreadable {
		if key == p || strings.HasSuffix(p, "/") && strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
}

// unchanged counts an asset whose file is still there and the same.
func (run *scanRun) unchanged(e AssetScanEntry) {
	run.sum.Skipped++
	if e.Missing {
		_ = run.m.st.SetAssetRemoteMissing(e.ID, false)
		run.flagged = true
	}
}

func (run *scanRun) add(key string, size int64, etag string, modified *time.Time) (Asset, bool) {
	a, created, err := run.m.st.UpsertAsset(Asset{
		SourceID:         run.src.ID,
		ObjectKey:        key,
		Kind:             InferAssetKind(key, ""),
		Filename:         path.Base(key),
		MimeType:         detectMime(key, nil),
		SizeBytes:        size,
		ETag:             etag,
		RemoteModifiedAt: modified,
		MetaStatus:       AssetMetaPending,
		Origin:           "scan",
	}, nil)
	if err != nil {
		return a, false
	}
	if created {
		run.sum.Added++
	} else {
		run.sum.Updated++
	}
	return a, true
}

// replace records new content for an indexed asset.
func (run *scanRun) replace(e AssetScanEntry, key string, size int64, etag string, modified *time.Time) (Asset, bool) {
	a, err := run.m.st.ReplaceAssetContent(e.ID, size, etag, detectMime(key, nil), modified)
	if err != nil {
		return a, false
	}
	run.m.dropMediaCacheFiles(e.ID)
	if e.Missing {
		_ = run.m.st.SetAssetRemoteMissing(e.ID, false)
	}
	run.sum.Updated++
	return a, true
}

func (run *scanRun) scanS3(ctx context.Context, prefix string) error {
	src := run.src
	cli, err := s3ClientFromSource(src)
	if err != nil {
		return &scanError{http.StatusBadRequest, err}
	}
	prefixes := src.AllowedPrefixes
	if prefix != "" {
		if !src.AllowsKey(prefix) {
			return scanFail(http.StatusForbidden, "扫描前缀不在该存储源的白名单内")
		}
		prefixes = []string{prefix}
	}
	if len(prefixes) == 0 {
		prefixes = []string{""}
	}
	for _, pref := range prefixes {
		objs, err := cli.List(ctx, pref, "")
		if err != nil {
			return &scanError{http.StatusBadGateway, err}
		}
		for _, o := range objs {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			key := NormalizeAssetObjectKey(o.Key)
			if strings.HasSuffix(o.Key, "/") || key == "" || run.seen[key] || !src.AllowsKey(key) || strings.HasPrefix(path.Base(key), ".") {
				continue
			}
			run.seen[key] = true
			e, known := run.index[key]
			modified := o.LastModified.UTC()
			switch {
			case known && e.Trashed, o.Size == 0:
				// The trash keeps what the user deleted; empty objects are placeholders.
			case !known && run.ignored[key]:
				run.sum.Ignored++
			case !known:
				run.add(key, o.Size, o.ETag, &modified)
			case e.ETag == o.ETag && e.Size == o.Size:
				run.unchanged(e)
			case e.Size == o.Size && (e.ETag == "" || strings.HasPrefix(e.ETag, legacyLocalETagPrefix)):
				// Uploaded by another path (notes, cross-source copy) that did not know the ETag.
				_ = run.m.st.SetAssetETag(e.ID, o.ETag)
				run.unchanged(e)
			default:
				run.replace(e, key, o.Size, o.ETag, &modified)
			}
		}
	}
	return nil
}

// resolveScanRoot returns the real path of a bound directory. WalkDir does not follow a symlinked root.
func (run *scanRun) resolveScanRoot() (string, error) {
	if !run.m.localAllowed() {
		return "", scanFail(http.StatusForbidden, "当前服务端运行模式不支持扫描本机目录")
	}
	root := expandHome(run.src.LocalRootPath)
	if root == "" {
		return "", scanFail(http.StatusBadRequest, "请先绑定本机目录路径")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", &scanError{http.StatusBadRequest, err}
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", scanFail(http.StatusBadRequest, "目录不存在或不可访问（磁盘可能没有挂载）: %s", root)
	}
	if _, err := os.ReadDir(real); err != nil {
		return "", scanFail(http.StatusBadRequest, "目录不可读取: %s", root)
	}
	return real, nil
}

func (run *scanRun) scanLocal(ctx context.Context) error {
	root, err := run.resolveScanRoot()
	if err != nil {
		return err
	}
	relKey := func(p string) string {
		rel, err := filepath.Rel(root, p)
		if err != nil || rel == "." {
			return ""
		}
		return NormalizeAssetObjectKey(filepath.ToSlash(rel))
	}
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		key := relKey(p)
		if walkErr != nil {
			if key == "" {
				return walkErr
			}
			run.unreadable = append(run.unreadable, key, key+"/")
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if key != "" && (strings.HasPrefix(name, ".") || skippedScanDirs[name]) {
				return filepath.SkipDir
			}
			return nil
		}
		if key == "" || strings.HasPrefix(name, ".") || !run.src.AllowsKey(key) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				run.unreadable = append(run.unreadable, key)
			}
			return nil
		}
		run.seen[key] = true
		if info.Size() > 0 {
			run.localFile(ctx, p, key, info)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(run.seen) == 0 && len(run.unreadable) == 0 {
		// An unmounted disk leaves an empty mount point behind.
		n := 0
		for _, e := range run.index {
			if !e.Trashed {
				n++
			}
		}
		if n > 0 {
			return scanFail(http.StatusConflict, "目录里没有任何文件，但索引中有 %d 份素材。磁盘可能没有挂载，本次没有改动索引: %s", n, run.src.LocalRootPath)
		}
	}
	return nil
}

// localFile compares one file. Its mtime differs between machines holding the same volume, so it only
// goes into the machine-local fingerprint, never into the synced etag / remote_modified_at.
func (run *scanRun) localFile(ctx context.Context, p, key string, info fs.FileInfo) {
	fp := localFingerprint(info)
	st := run.m.st
	e, known := run.index[key]

	var a Asset
	ok := false
	switch {
	case known && e.Trashed:
		return
	case !known && run.ignored[key]:
		run.sum.Ignored++
		return
	case !known:
		a, ok = run.add(key, info.Size(), "", nil)
	case e.LocalFP == fp:
		run.unchanged(e)
		return
	case e.Size != info.Size():
		a, ok = run.replace(e, key, info.Size(), "", nil)
	case e.LocalFP != "" && !run.sameContent(e, p):
		a, ok = run.replace(e, key, info.Size(), "", nil)
	default:
		// First look at this copy, or only the mtime moved.
		_ = st.SetAssetLocalFingerprint(e.ID, fp)
		run.unchanged(e)
		return
	}
	if !ok {
		return
	}
	_ = st.SetAssetLocalFingerprint(a.ID, fp)
	// Extract header dimensions of images right away if they are small enough.
	if a.Kind == AssetKindImage && info.Size() <= 20<<20 {
		_, _ = run.m.probeAndCacheAsset(ctx, a, p)
	}
}

// sameContent reports whether a file whose mtime moved (same size) still has the indexed bytes. Without
// a known hash that cannot be told: the asset keeps its data, only its previews are rebuilt.
func (run *scanRun) sameContent(e AssetScanEntry, p string) bool {
	if e.SHA256 == "" {
		_ = run.m.st.DeleteAssetMediaCache(e.ID)
		run.m.dropMediaCacheFiles(e.ID)
		return true
	}
	sum, err := computeFileSHA256(p)
	return err != nil || sum == e.SHA256
}

// dropMediaCacheFiles deletes the preview files of an asset; its cache row is removed by the
func (m *Module) dropMediaCacheFiles(assetID string) {
	m.removePreviewCacheFiles(assetID)
	for _, dir := range []string{"thumbs", "sprites"} {
		_ = os.Remove(filepath.Join(m.cacheRoot(), dir, assetID+".jpg"))
	}
}

// handleListIgnored lists what scans of a source skip.
func (m *Module) handleListIgnored(w http.ResponseWriter, r *http.Request) {
	list, err := m.st.ListAssetIgnoredKeys(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, list)
}

// handleRestoreIgnored takes paths off the ignore list; the next scan indexes them again.
func (m *Module) handleRestoreIgnored(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	n, err := m.st.UnignoreAssetKeys(chi.URLParam(r, "id"), req.IDs)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	if n > 0 {
		m.changed(fmt.Sprintf("恢复 %d 项已忽略的素材", n))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]int{"restored": n})
}

// runDueAutoScans checks all sources with machine-local auto_scan_minutes > 0 and kicks off a background
// scan for any source whose interval has elapsed. Unavailable local directories record their error and skip.
func (m *Module) runDueAutoScans(now time.Time) int {
	srcs, err := m.st.ListAssetSources()
	if err != nil {
		return 0
	}
	started := 0
	for _, s := range srcs {
		if s.AutoScanMinutes <= 0 || m.isSourceScanning(s.ID) {
			continue
		}
		interval := time.Duration(s.AutoScanMinutes) * time.Minute
		if s.LastScanAt != nil && now.Sub(*s.LastScanAt) < interval {
			continue
		}
		// Avoid tight retry loops when a previous auto-scan recently errored.
		if s.LastScanError != "" {
			if b, bErr := m.st.GetAssetLocalBinding(s.ID); bErr == nil && now.Sub(b.UpdatedAt) < interval {
				continue
			}
		}
		if s.Kind == AssetSourceLocal {
			if !m.localAllowed() {
				continue
			}
			root := expandHome(s.LocalRootPath)
			if root == "" {
				_ = m.st.RecordAssetScanError(s.ID, "本机尚未绑定该素材卷的目录路径")
				continue
			}
			if st, statErr := os.Stat(root); statErr != nil || !st.IsDir() {
				_ = m.st.RecordAssetScanError(s.ID, "本机目录不可用或未挂载")
				continue
			}
		}
		full, gErr := m.st.GetAssetSource(s.ID, true)
		if gErr != nil {
			continue
		}
		if _, jErr := m.startScanJob(full, ""); jErr == nil {
			started++
		}
	}
	return started
}
