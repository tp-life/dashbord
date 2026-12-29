package assets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/objstore"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const (
	maxSingleUploadBytes = 64 << 20 // 64 MB for single-shot upload; larger files use multipart
	defaultPartSizeBytes = 8 << 20  // 8 MB per multipart chunk (>= S3 5 MB minimum)
	multipartSessionTTL  = 24 * time.Hour
)

var (
	prefixSanitizeRe = regexp.MustCompile(`[\x00-\x1f\x7f]+`)
	fileSafeRe       = regexp.MustCompile(`[^\p{L}\p{N}._\- ]+`)
)

type multipartSession struct {
	SessionID   string
	SourceID    string
	SourceKind  string
	ObjectKey   string
	Filename    string
	ContentType string
	TotalSize   int64
	S3UploadID  string
	LocalDir    string
	TagIDs      []string
	Collection  string
	LicenseType string
	Parts       map[int]string
	PartSizes   map[int]int64
	Completing  bool
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func expandUploadPrefix(tpl string, now time.Time) string {
	p := prefixSanitizeRe.ReplaceAllString(strings.ReplaceAll(strings.TrimSpace(tpl), "\\", "/"), "")
	p = strings.NewReplacer(
		"{yyyy}", now.Format("2006"),
		"{mm}", now.Format("01"),
		"{dd}", now.Format("02"),
	).Replace(p)
	p = strings.Trim(path.Clean("/"+p), "/")
	if p == "" || p == "." {
		return ""
	}
	return p + "/"
}

func sanitizeUploadFilename(name string) string {
	base := path.Base(strings.ReplaceAll(strings.TrimSpace(name), "\\", "/"))
	if base == "" || base == "." || base == "/" {
		return "asset-" + uuid.NewString()[:8]
	}
	ext := strings.ToLower(path.Ext(base))
	stem := strings.TrimSuffix(base, path.Ext(base))
	stem = strings.TrimSpace(fileSafeRe.ReplaceAllString(stem, "_"))
	if stem == "" {
		stem = "asset"
	}
	return truncateStem(stem) + ext
}

// truncateStem limits a name to 80 characters and 200 bytes (file systems allow 255 including the hash
// and extension) without cutting a character in half.
func truncateStem(stem string) string {
	n := 0
	for i, r := range stem {
		if n == 80 || i+utf8.RuneLen(r) > 200 {
			return strings.TrimSpace(stem[:i])
		}
		n++
	}
	return stem
}

// buildTargetObjectKey places a file under the upload prefix of a source. The start of hash goes into
// the name, unless the name already ends with it.
func buildTargetObjectKey(src AssetSource, prefixOverride, filename string, shaPrefix string) string {
	p := strings.TrimSpace(prefixOverride)
	if p == "" {
		p = src.UploadPrefix
	}
	dir := expandUploadPrefix(p, time.Now().UTC())
	safe := sanitizeUploadFilename(filename)
	if shaPrefix != "" {
		ext := path.Ext(safe)
		stem := strings.TrimSuffix(safe, ext)
		stem = strings.TrimSuffix(stem, "-"+shaPrefix[:8])
		return NormalizeAssetObjectKey(dir + stem + "-" + shaPrefix[:8] + ext)
	}
	return NormalizeAssetObjectKey(dir + safe)
}

func detectMime(filename string, head []byte) string {
	if ext := strings.ToLower(path.Ext(filename)); ext != "" {
		switch ext {
		case ".tif", ".tiff":
			return "image/tiff"
		case ".webp":
			return "image/webp"
		case ".heic":
			return "image/heic"
		case ".heif":
			return "image/heif"
		case ".avif":
			return "image/avif"
		}
		if m := mime.TypeByExtension(ext); m != "" {
			return strings.Split(m, ";")[0]
		}
	}
	if len(head) >= 4 && ((head[0] == 'I' && head[1] == 'I' && head[2] == 42 && head[3] == 0) || (head[0] == 'M' && head[1] == 'M' && head[2] == 0 && head[3] == 42)) {
		return "image/tiff"
	}
	if len(head) > 0 {
		return strings.Split(http.DetectContentType(head), ";")[0]
	}
	return "application/octet-stream"
}

// handleUpload 接收 r 的整文件表单，向 w 返回已入库的素材，无其他返回值。
// 表单或存储源无效返回 4xx，写入及入库失败返回 5xx。进度仅存于请求期间，所有退出路径均释放。
func (m *Module) handleUpload(w http.ResponseWriter, r *http.Request) {
	progress, release := m.trackUpload(r)
	defer release()
	r.Body = http.MaxBytesReader(w, r.Body, maxSingleUploadBytes+2<<20)
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("解析上传表单失败（单次上传上限 64 MB，大文件请走分片上传）: %w", err))
		return
	}
	sourceID := strings.TrimSpace(r.FormValue("source_id"))
	if sourceID == "" {
		// Fall back to default source if set.
		if srcs, err := m.st.ListAssetSources(); err == nil {
			for _, s := range srcs {
				if s.IsDefault && !s.ReadOnly {
					sourceID = s.ID
					break
				}
			}
			if sourceID == "" && len(srcs) > 0 {
				for _, s := range srcs {
					if !s.ReadOnly {
						sourceID = s.ID
						break
					}
				}
			}
		}
	}
	if sourceID == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请先配置一个可写的存储源"))
		return
	}
	src, err := m.st.GetAssetSource(sourceID, true)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("存储源不存在"))
		return
	}
	if src.ReadOnly {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("该存储源已设为只读，禁止上传"))
		return
	}

	f, fh, err := r.FormFile("file")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("缺少上传文件: %w", err))
		return
	}
	defer f.Close()

	// Spool into temp file while computing SHA-256 and sniffing MIME.
	tmp, err := os.CreateTemp("", "dashbord-asset-*")
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	h := sha256.New()
	var headBuf [512]byte
	headN := 0
	mw := io.MultiWriter(tmp, h)
	buf := make([]byte, 32*1024)
	var total int64
	for {
		n, rErr := f.Read(buf)
		if n > 0 {
			if headN < len(headBuf) {
				copied := copy(headBuf[headN:], buf[:n])
				headN += copied
			}
			if _, wErr := mw.Write(buf[:n]); wErr != nil {
				_ = tmp.Close()
				httpx.WriteErr(w, http.StatusInternalServerError, wErr)
				return
			}
			total += int64(n)
			if total > maxSingleUploadBytes {
				_ = tmp.Close()
				httpx.WriteErr(w, http.StatusRequestEntityTooLarge, errors.New("单次上传不能超过 64 MB，请使用分片上传"))
				return
			}
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			_ = tmp.Close()
			httpx.WriteErr(w, http.StatusBadRequest, rErr)
			return
		}
	}
	if err := tmp.Close(); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}

	shaHex := hex.EncodeToString(h.Sum(nil))
	filename := fh.Filename
	mimeType := detectMime(filename, headBuf[:headN])
	kind := InferAssetKind(filename, mimeType)

	prefixOverride := strings.TrimSpace(r.FormValue("prefix"))
	objectKey := buildTargetObjectKey(src, prefixOverride, filename, shaHex)
	if !src.AllowsKey(objectKey) {
		httpx.WriteErr(w, http.StatusForbidden, fmt.Errorf("目标路径 %q 不在存储源允许的前缀白名单内", objectKey))
		return
	}

	var etag string
	switch src.Kind {
	case AssetSourceS3:
		cli, err := s3ClientFromSource(src)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		rf, err := os.Open(tmpPath)
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		reader := &uploadReader{SectionReader: io.NewSectionReader(rf, 0, total), progress: progress}
		etag, err = cli.PutStream(progress.trace(r.Context()), objectKey, reader, total, mimeType, src.PublicACL)
		_ = rf.Close()
		if err != nil {
			httpx.WriteErr(w, http.StatusBadGateway, err)
			return
		}
	case AssetSourceLocal:
		if !m.localAllowed() {
			httpx.WriteErr(w, http.StatusForbidden, errors.New("当前服务端运行模式不支持本机目录写入"))
			return
		}
		dstPath, err := m.resolveLocalAssetPathForWrite(src, objectKey)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		if err := copyFile(tmpPath, dstPath); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
	default:
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("不支持的存储源类型"))
		return
	}

	// 远端写入已确认，后续沿用原有入库和预览流程；进度查询不读取数据库或持有事务。
	progress.setStage("processing")
	var tagIDs []string
	if rawTags := strings.TrimSpace(r.FormValue("tag_ids")); rawTags != "" {
		_ = json.Unmarshal([]byte(rawTags), &tagIDs)
	}
	licenseType := strings.TrimSpace(r.FormValue("license_type"))
	if licenseType == "" {
		licenseType = AssetLicenseOwned
	}
	now := time.Now().UTC().Truncate(time.Second)
	asset, _, err := m.st.UpsertAsset(Asset{
		SourceID:         src.ID,
		ObjectKey:        objectKey,
		Kind:             kind,
		Title:            strings.TrimSpace(r.FormValue("title")),
		Filename:         path.Base(objectKey),
		MimeType:         mimeType,
		SizeBytes:        total,
		SHA256:           shaHex,
		ETag:             etag,
		RemoteModifiedAt: &now,
		LicenseType:      licenseType,
		Note:             strings.TrimSpace(r.FormValue("note")),
		Origin:           "upload",
	}, tagIDs)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	if collID := strings.TrimSpace(r.FormValue("collection_id")); collID != "" {
		_ = m.st.AddAssetsToCollection(collID, []string{asset.ID})
	}

	// Probe & generate thumbnails/sprites/waveforms right now using the local temp file (zero extra OSS egress!).
	if probed, err := m.probeAndCacheAsset(r.Context(), asset, tmpPath); err == nil {
		asset = probed
	}

	m.changed("上传素材「" + asset.Title + "」")
	httpx.WriteJSON(w, http.StatusOK, m.decorateAsset(asset, src))
}

// ---------- Multipart Upload (Large Videos / Files, S3 & Local) ----------

func (m *Module) multipartUploadRoot() string {
	return filepath.Join(m.cacheRoot(), "uploads")
}

func (m *Module) handleMultipartInit(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SourceID    string   `json:"source_id"`
		Filename    string   `json:"filename"`
		ContentType string   `json:"content_type"`
		SizeBytes   int64    `json:"size_bytes"`
		Prefix      string   `json:"prefix"`
		TagIDs      []string `json:"tag_ids"`
		Collection  string   `json:"collection_id"`
		LicenseType string   `json:"license_type"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	src, err := m.st.GetAssetSource(req.SourceID, true)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("存储源不存在"))
		return
	}
	if src.ReadOnly {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("该存储源已设为只读"))
		return
	}
	ct := strings.TrimSpace(req.ContentType)
	if ct == "" {
		ct = detectMime(req.Filename, nil)
	}
	objectKey := buildTargetObjectKey(src, req.Prefix, req.Filename, uuid.NewString()[:8])
	if !src.AllowsKey(objectKey) {
		httpx.WriteErr(w, http.StatusForbidden, fmt.Errorf("目标路径 %q 不在存储源允许的前缀白名单内", objectKey))
		return
	}

	sessID := uuid.NewString()
	var s3UID, localDir string
	switch src.Kind {
	case AssetSourceS3:
		cli, err := s3ClientFromSource(src)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		s3UID, err = cli.CreateMultipartUpload(r.Context(), objectKey, ct, src.PublicACL)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadGateway, err)
			return
		}
	case AssetSourceLocal:
		if !m.localAllowed() {
			httpx.WriteErr(w, http.StatusForbidden, errors.New("当前服务端运行模式不支持本机目录写入"))
			return
		}
		if _, err := m.resolveLocalAssetPathForWrite(src, objectKey); err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		localDir = filepath.Join(m.multipartUploadRoot(), sessID)
		if err := os.MkdirAll(localDir, 0o700); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
	default:
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("不支持的存储源类型"))
		return
	}

	now := time.Now()
	m.mpMu.Lock()
	m.mpSessions[sessID] = &multipartSession{
		SessionID:   sessID,
		SourceID:    src.ID,
		SourceKind:  src.Kind,
		ObjectKey:   objectKey,
		Filename:    path.Base(objectKey),
		ContentType: ct,
		TotalSize:   req.SizeBytes,
		S3UploadID:  s3UID,
		LocalDir:    localDir,
		TagIDs:      req.TagIDs,
		Collection:  strings.TrimSpace(req.Collection),
		LicenseType: strings.TrimSpace(req.LicenseType),
		Parts:       map[int]string{},
		PartSizes:   map[int]int64{},
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	m.mpMu.Unlock()

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"upload_id":  sessID,
		"object_key": objectKey,
		"part_size":  defaultPartSizeBytes,
	})
}

func (m *Module) handleMultipartPart(w http.ResponseWriter, r *http.Request) {
	sessID := chi.URLParam(r, "uploadId")
	partNum, err := strconv.Atoi(chi.URLParam(r, "partNum"))
	if err != nil || partNum < 1 || partNum > 10000 {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("无效分片编号"))
		return
	}
	m.mpMu.Lock()
	sess, ok := m.mpSessions[sessID]
	m.mpMu.Unlock()
	if !ok {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("分片上传会话不存在或已过期"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}

	var etag string
	switch sess.SourceKind {
	case AssetSourceS3:
		src, err := m.st.GetAssetSource(sess.SourceID, true)
		if err != nil {
			httpx.WriteErr(w, http.StatusNotFound, err)
			return
		}
		cli, err := s3ClientFromSource(src)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		etag, err = cli.UploadPart(r.Context(), sess.ObjectKey, sess.S3UploadID, partNum, data)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadGateway, err)
			return
		}
	case AssetSourceLocal:
		if !m.localAllowed() {
			httpx.WriteErr(w, http.StatusForbidden, errors.New("当前服务端运行模式不支持本机目录写入"))
			return
		}
		partPath := filepath.Join(sess.LocalDir, fmt.Sprintf("part-%05d", partNum))
		if err := writeFileAtomic(partPath, data); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		sum := sha256.Sum256(data)
		etag = hex.EncodeToString(sum[:8])
	default:
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("不支持的存储源类型"))
		return
	}

	m.mpMu.Lock()
	// Re-check session still exists (not aborted while part was uploading).
	if cur, still := m.mpSessions[sessID]; still && cur == sess {
		sess.Parts[partNum] = etag
		sess.PartSizes[partNum] = int64(len(data))
		sess.UpdatedAt = time.Now()
	}
	m.mpMu.Unlock()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"part_number": partNum, "etag": etag, "size": len(data)})
}

// validateMultipartParts checks that parts are contiguous 1..N and sum to expectedSize (when > 0).
func validateMultipartParts(parts map[int]string, sizes map[int]int64, expectedSize int64) ([]int, int64, error) {
	if len(parts) == 0 {
		return nil, 0, errors.New("没有已上传的分片")
	}
	nums := make([]int, 0, len(parts))
	for n := range parts {
		nums = append(nums, n)
	}
	sort.Ints(nums)
	var sum int64
	for i, n := range nums {
		want := i + 1
		if n != want {
			return nil, 0, fmt.Errorf("缺少第 %d 片，请补传后再合并", want)
		}
		sum += sizes[n]
	}
	if expectedSize > 0 && sum != expectedSize {
		return nil, sum, fmt.Errorf("已上传分片总大小（%d 字节）与文件声明大小（%d 字节）不一致", sum, expectedSize)
	}
	return nums, sum, nil
}

func (m *Module) handleMultipartComplete(w http.ResponseWriter, r *http.Request) {
	sessID := chi.URLParam(r, "uploadId")
	m.mpMu.Lock()
	sess, ok := m.mpSessions[sessID]
	if !ok {
		m.mpMu.Unlock()
		httpx.WriteErr(w, http.StatusNotFound, errors.New("分片上传会话不存在或已过期"))
		return
	}
	if sess.Completing {
		m.mpMu.Unlock()
		httpx.WriteErr(w, http.StatusConflict, errors.New("该分片上传正在合并中，请稍候"))
		return
	}
	partNums, uploadedBytes, valErr := validateMultipartParts(sess.Parts, sess.PartSizes, sess.TotalSize)
	if valErr != nil {
		m.mpMu.Unlock()
		httpx.WriteErr(w, http.StatusBadRequest, valErr)
		return
	}
	// Snapshot parts & mark completing; keep session alive until complete succeeds so failures can retry.
	partsCopy := make(map[int]string, len(sess.Parts))
	for k, v := range sess.Parts {
		partsCopy[k] = v
	}
	sess.Completing = true
	m.mpMu.Unlock()

	releaseOnError := func() {
		m.mpMu.Lock()
		if cur, still := m.mpSessions[sessID]; still && cur == sess {
			sess.Completing = false
		}
		m.mpMu.Unlock()
	}

	src, err := m.st.GetAssetSource(sess.SourceID, true)
	if err != nil {
		releaseOnError()
		httpx.WriteErr(w, http.StatusNotFound, err)
		return
	}

	var finalETag, shaHex, localProbePath string
	var finalSize int64 = uploadedBytes
	if finalSize == 0 {
		finalSize = sess.TotalSize
	}

	switch sess.SourceKind {
	case AssetSourceS3:
		cli, err := s3ClientFromSource(src)
		if err != nil {
			releaseOnError()
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		parts := make([]objstore.CompletedPart, 0, len(partNums))
		for _, num := range partNums {
			parts = append(parts, objstore.CompletedPart{PartNumber: num, ETag: partsCopy[num]})
		}
		finalETag, err = cli.CompleteMultipartUpload(r.Context(), sess.ObjectKey, sess.S3UploadID, parts)
		if err != nil {
			releaseOnError()
			httpx.WriteErr(w, http.StatusBadGateway, err)
			return
		}
	case AssetSourceLocal:
		if !m.localAllowed() {
			releaseOnError()
			httpx.WriteErr(w, http.StatusForbidden, errors.New("当前服务端运行模式不支持本机目录写入"))
			return
		}
		dstPath, err := m.resolveLocalAssetPathForWrite(src, sess.ObjectKey)
		if err != nil {
			releaseOnError()
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
			releaseOnError()
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		tmpOut, err := os.CreateTemp(filepath.Dir(dstPath), ".dashbord-merge-*")
		if err != nil {
			releaseOnError()
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		tmpOutPath := tmpOut.Name()
		h := sha256.New()
		mw := io.MultiWriter(tmpOut, h)
		var written int64
		mergeErr := func() error {
			for _, num := range partNums {
				pp := filepath.Join(sess.LocalDir, fmt.Sprintf("part-%05d", num))
				pf, oErr := os.Open(pp)
				if oErr != nil {
					return fmt.Errorf("读取第 %d 片失败: %w", num, oErr)
				}
				n, cErr := io.Copy(mw, pf)
				_ = pf.Close()
				if cErr != nil {
					return cErr
				}
				written += n
			}
			return tmpOut.Close()
		}()
		if mergeErr != nil {
			_ = tmpOut.Close()
			_ = os.Remove(tmpOutPath)
			releaseOnError()
			httpx.WriteErr(w, http.StatusInternalServerError, mergeErr)
			return
		}
		if sess.TotalSize > 0 && written != sess.TotalSize {
			_ = os.Remove(tmpOutPath)
			releaseOnError()
			httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("合并后文件大小（%d）与声明大小（%d）不一致", written, sess.TotalSize))
			return
		}
		if err := os.Rename(tmpOutPath, dstPath); err != nil {
			_ = os.Remove(tmpOutPath)
			releaseOnError()
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		finalSize = written
		shaHex = hex.EncodeToString(h.Sum(nil))
		localProbePath = dstPath
	default:
		releaseOnError()
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("不支持的存储源类型"))
		return
	}

	lic := sess.LicenseType
	if lic == "" {
		lic = AssetLicenseOwned
	}
	now := time.Now().UTC().Truncate(time.Second)
	asset, _, err := m.st.UpsertAsset(Asset{
		SourceID:         src.ID,
		ObjectKey:        sess.ObjectKey,
		Kind:             InferAssetKind(sess.Filename, sess.ContentType),
		Filename:         sess.Filename,
		MimeType:         sess.ContentType,
		SizeBytes:        finalSize,
		SHA256:           shaHex,
		ETag:             finalETag,
		RemoteModifiedAt: &now,
		LicenseType:      lic,
		Origin:           "upload",
	}, sess.TagIDs)
	if err != nil {
		releaseOnError()
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}

	// Success: remove session and clean local temp parts.
	m.mpMu.Lock()
	delete(m.mpSessions, sessID)
	m.mpMu.Unlock()
	if sess.LocalDir != "" {
		_ = os.RemoveAll(sess.LocalDir)
	}
	if localProbePath != "" {
		if info, sErr := os.Stat(localProbePath); sErr == nil {
			_ = m.st.SetAssetLocalFingerprint(asset.ID, fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UTC().Unix()))
		}
	}
	if sess.Collection != "" {
		_ = m.st.AddAssetsToCollection(sess.Collection, []string{asset.ID})
	}
	// Kick off async background probe for large uploaded videos so the HTTP response returns immediately.
	go func(a Asset, lp string) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		if _, pErr := m.probeAndCacheAsset(ctx, a, lp); pErr == nil {
			m.changed("素材元信息提取完成「" + a.Title + "」")
		}
	}(asset, localProbePath)

	m.changed("分片上传完成「" + asset.Title + "」")
	httpx.WriteJSON(w, http.StatusOK, m.decorateAsset(asset, src))
}

func (m *Module) abortMultipartSession(ctx context.Context, sess *multipartSession) {
	if sess == nil {
		return
	}
	if sess.LocalDir != "" {
		_ = os.RemoveAll(sess.LocalDir)
	}
	if sess.SourceKind == AssetSourceS3 && sess.S3UploadID != "" {
		if src, err := m.st.GetAssetSource(sess.SourceID, true); err == nil {
			if cli, err := s3ClientFromSource(src); err == nil {
				_ = cli.AbortMultipartUpload(ctx, sess.ObjectKey, sess.S3UploadID)
			}
		}
	}
}

func (m *Module) handleMultipartAbort(w http.ResponseWriter, r *http.Request) {
	sessID := chi.URLParam(r, "uploadId")
	m.mpMu.Lock()
	sess, ok := m.mpSessions[sessID]
	if ok {
		delete(m.mpSessions, sessID)
	}
	m.mpMu.Unlock()
	if !ok {
		httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	m.abortMultipartSession(r.Context(), sess)
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// cleanupExpiredMultipartSessions aborts in-memory multipart sessions inactive for >24h and removes
// orphaned local upload staging folders older than 24h.
func (m *Module) cleanupExpiredMultipartSessions(now time.Time) int {
	var expired []*multipartSession
	m.mpMu.Lock()
	activeDirs := map[string]bool{}
	for id, s := range m.mpSessions {
		ref := s.UpdatedAt
		if ref.IsZero() {
			ref = s.CreatedAt
		}
		if !s.Completing && now.Sub(ref) > multipartSessionTTL {
			expired = append(expired, s)
			delete(m.mpSessions, id)
		} else if s.LocalDir != "" {
			activeDirs[filepath.Base(s.LocalDir)] = true
		}
	}
	m.mpMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, s := range expired {
		m.abortMultipartSession(ctx, s)
	}

	removedOrphans := 0
	if entries, err := os.ReadDir(m.multipartUploadRoot()); err == nil {
		for _, e := range entries {
			if !e.IsDir() || activeDirs[e.Name()] {
				continue
			}
			if info, iErr := e.Info(); iErr == nil && now.Sub(info.ModTime()) > multipartSessionTTL {
				if os.RemoveAll(filepath.Join(m.multipartUploadRoot(), e.Name())) == nil {
					removedOrphans++
				}
			}
		}
	}
	return len(expired) + removedOrphans
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}
