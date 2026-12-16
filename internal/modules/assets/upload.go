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
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"dashbord/internal/httpx"
	"dashbord/internal/objstore"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const (
	maxSingleUploadBytes = 64 << 20 // 64 MB for single-shot upload; larger files use multipart
	defaultPartSizeBytes = 8 << 20  // 8 MB per S3 multipart chunk (>= S3 5 MB minimum)
)

var (
	prefixSanitizeRe = regexp.MustCompile(`[\x00-\x1f\x7f]+`)
	fileSafeRe       = regexp.MustCompile(`[^\p{L}\p{N}._\- ]+`)
)

type multipartSession struct {
	SessionID   string
	SourceID    string
	ObjectKey   string
	Filename    string
	ContentType string
	TotalSize   int64
	S3UploadID  string
	TagIDs      []string
	Collection  string
	LicenseType string
	Parts       map[int]string
	CreatedAt   time.Time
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
func buildTargetObjectKey(src store.AssetSource, prefixOverride, filename string, shaPrefix string) string {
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
		return store.NormalizeAssetObjectKey(dir + stem + "-" + shaPrefix[:8] + ext)
	}
	return store.NormalizeAssetObjectKey(dir + safe)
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

// handleUpload handles single-request multipart/form-data upload for images, audio, small videos, and files.
func (m *Module) handleUpload(w http.ResponseWriter, r *http.Request) {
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
	kind := store.InferAssetKind(filename, mimeType)

	prefixOverride := strings.TrimSpace(r.FormValue("prefix"))
	objectKey := buildTargetObjectKey(src, prefixOverride, filename, shaHex)
	if !src.AllowsKey(objectKey) {
		httpx.WriteErr(w, http.StatusForbidden, fmt.Errorf("目标路径 %q 不在存储源允许的前缀白名单内", objectKey))
		return
	}

	var etag string
	switch src.Kind {
	case store.AssetSourceS3:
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
		etag, err = cli.PutStream(r.Context(), objectKey, rf, total, mimeType, src.PublicACL)
		_ = rf.Close()
		if err != nil {
			httpx.WriteErr(w, http.StatusBadGateway, err)
			return
		}
	case store.AssetSourceLocal:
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

	var tagIDs []string
	if rawTags := strings.TrimSpace(r.FormValue("tag_ids")); rawTags != "" {
		_ = json.Unmarshal([]byte(rawTags), &tagIDs)
	}
	licenseType := strings.TrimSpace(r.FormValue("license_type"))
	if licenseType == "" {
		licenseType = store.AssetLicenseOwned
	}
	now := time.Now().UTC().Truncate(time.Second)
	asset, _, err := m.st.UpsertAsset(store.Asset{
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

// ---------- Multipart Upload (Large Videos / Files) ----------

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
	if src.Kind != store.AssetSourceS3 {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("分片上传仅用于 S3/OSS 存储源"))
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
	cli, err := s3ClientFromSource(src)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	s3UID, err := cli.CreateMultipartUpload(r.Context(), objectKey, ct, src.PublicACL)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	sessID := uuid.NewString()
	m.mpMu.Lock()
	m.mpSessions[sessID] = &multipartSession{
		SessionID:   sessID,
		SourceID:    src.ID,
		ObjectKey:   objectKey,
		Filename:    path.Base(objectKey),
		ContentType: ct,
		TotalSize:   req.SizeBytes,
		S3UploadID:  s3UID,
		TagIDs:      req.TagIDs,
		Collection:  strings.TrimSpace(req.Collection),
		LicenseType: strings.TrimSpace(req.LicenseType),
		Parts:       map[int]string{},
		CreatedAt:   time.Now(),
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
	r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	etag, err := cli.UploadPart(r.Context(), sess.ObjectKey, sess.S3UploadID, partNum, data)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	m.mpMu.Lock()
	sess.Parts[partNum] = etag
	m.mpMu.Unlock()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"part_number": partNum, "etag": etag})
}

func (m *Module) handleMultipartComplete(w http.ResponseWriter, r *http.Request) {
	sessID := chi.URLParam(r, "uploadId")
	m.mpMu.Lock()
	sess, ok := m.mpSessions[sessID]
	if ok {
		delete(m.mpSessions, sessID)
	}
	m.mpMu.Unlock()
	if !ok {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("分片上传会话不存在或已过期"))
		return
	}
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
	parts := make([]objstore.CompletedPart, 0, len(sess.Parts))
	for num, etag := range sess.Parts {
		parts = append(parts, objstore.CompletedPart{PartNumber: num, ETag: etag})
	}
	if len(parts) == 0 {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("没有已上传的分片"))
		return
	}
	finalETag, err := cli.CompleteMultipartUpload(r.Context(), sess.ObjectKey, sess.S3UploadID, parts)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	lic := sess.LicenseType
	if lic == "" {
		lic = store.AssetLicenseOwned
	}
	now := time.Now().UTC().Truncate(time.Second)
	asset, _, err := m.st.UpsertAsset(store.Asset{
		SourceID:         src.ID,
		ObjectKey:        sess.ObjectKey,
		Kind:             store.InferAssetKind(sess.Filename, sess.ContentType),
		Filename:         sess.Filename,
		MimeType:         sess.ContentType,
		SizeBytes:        sess.TotalSize,
		ETag:             finalETag,
		RemoteModifiedAt: &now,
		LicenseType:      lic,
		Origin:           "upload",
	}, sess.TagIDs)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	if sess.Collection != "" {
		_ = m.st.AddAssetsToCollection(sess.Collection, []string{asset.ID})
	}
	// Kick off async background probe for large uploaded videos so the HTTP response returns immediately.
	go func(a store.Asset) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		if _, pErr := m.probeAndCacheAsset(ctx, a, ""); pErr == nil {
			m.changed("素材元信息提取完成「" + a.Title + "」")
		}
	}(asset)

	m.changed("分片上传完成「" + asset.Title + "」")
	httpx.WriteJSON(w, http.StatusOK, m.decorateAsset(asset, src))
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
	if src, err := m.st.GetAssetSource(sess.SourceID, true); err == nil {
		if cli, err := s3ClientFromSource(src); err == nil {
			_ = cli.AbortMultipartUpload(r.Context(), sess.ObjectKey, sess.S3UploadID)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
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
