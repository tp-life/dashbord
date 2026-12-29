// 本机附件及外部存储适配、上传下载与安全响应。
package notes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/httpx"

	"github.com/go-chi/chi/v5"
)

const (
	maxImageBytes      = 20 << 20
	maxAttachmentBytes = 100 << 20
)

// 普通文件按内容摘要去重。受保护文件的摘要使用随机加密后的字节，防止跨保护范围推断明文。
// 元信息随 notes 同步，原件走用户启用的 Blob 通道。普通外部存储只登记链接，不主动回源。
const localAssetPrefix = "/api/notes/assets/"

var (
	assetNameRe  = regexp.MustCompile(`^(?:prot_)?[a-f0-9]{24}\.[a-z0-9]{1,10}$`)
	localAssetRe = regexp.MustCompile(regexp.QuoteMeta(localAssetPrefix) + `((?:prot_)?[a-f0-9]{24}\.[a-z0-9]{1,10})`)
	prefixSafeRe = regexp.MustCompile(`[^A-Za-z0-9/_.\-{}]+`)
	extSafeRe    = regexp.MustCompile(`^[a-z0-9]{1,10}$`)
)

var imageExt = map[string]string{"image/png": "png", "image/jpeg": "jpg", "image/gif": "gif", "image/webp": "webp"}
var extType = map[string]string{
	"png":  "image/png",
	"jpg":  "image/jpeg",
	"jpeg": "image/jpeg",
	"gif":  "image/gif",
	"webp": "image/webp",
	"mp3":  "audio/mpeg",
	"wav":  "audio/wav",
	"m4a":  "audio/mp4",
	"aac":  "audio/aac",
	"ogg":  "audio/ogg",
	"oga":  "audio/ogg",
	"opus": "audio/opus",
	"flac": "audio/flac",
	"webm": "audio/webm",
	"amr":  "audio/amr",
	"mp4":  "video/mp4",
	"mov":  "video/quicktime",
	"mkv":  "video/x-matroska",
	"pdf":  "application/pdf",
	"txt":  "text/plain; charset=utf-8",
	"md":   "text/markdown; charset=utf-8",
	"csv":  "text/csv; charset=utf-8",
	"json": "application/json; charset=utf-8",
	"yaml": "text/yaml; charset=utf-8",
	"yml":  "text/yaml; charset=utf-8",
	"zip":  "application/zip",
	"tar":  "application/x-tar",
	"gz":   "application/gzip",
	"tgz":  "application/gzip",
	"7z":   "application/x-7z-compressed",
	"rar":  "application/vnd.rar",
	"doc":  "application/msword",
	"docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	"xls":  "application/vnd.ms-excel",
	"xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	"ppt":  "application/vnd.ms-powerpoint",
	"pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
}

var audioExtSet = map[string]bool{
	"mp3": true, "wav": true, "m4a": true, "aac": true, "ogg": true,
	"oga": true, "opus": true, "flac": true, "amr": true, "wma": true,
}

var mimeToExt = map[string]string{
	"image/png":        "png",
	"image/jpeg":       "jpg",
	"image/gif":        "gif",
	"image/webp":       "webp",
	"audio/mpeg":       "mp3",
	"audio/mp3":        "mp3",
	"audio/wav":        "wav",
	"audio/x-wav":      "wav",
	"audio/wave":       "wav",
	"audio/mp4":        "m4a",
	"audio/x-m4a":      "m4a",
	"audio/aac":        "aac",
	"audio/ogg":        "ogg",
	"audio/opus":       "opus",
	"audio/flac":       "flac",
	"audio/webm":       "webm",
	"video/webm":       "webm",
	"video/mp4":        "mp4",
	"application/pdf":  "pdf",
	"application/zip":  "zip",
	"text/plain":       "txt",
	"text/markdown":    "md",
	"application/json": "json",
}

// UploadedAttachment is returned by POST /api/notes/files.
type UploadedAttachment struct {
	URL  string `json:"url"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	MIME string `json:"mime"`
	Kind string `json:"kind"` // "image" | "audio" | "file"
}

func mimeForExt(ext string) string {
	ext = strings.ToLower(strings.TrimPrefix(ext, "."))
	if ct, ok := extType[ext]; ok {
		return ct
	}
	if ct := mime.TypeByExtension("." + ext); ct != "" {
		return ct
	}
	return "application/octet-stream"
}

func baseMIME(ct string) string {
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	return strings.ToLower(strings.TrimSpace(ct))
}

func sanitizeDisplayFilename(name, fallback string) string {
	name = strings.ReplaceAll(strings.TrimSpace(name), "\\", "/")
	name = path.Base(name)
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '"' || r == '<' || r == '>' {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == "/" {
		return fallback
	}
	if runes := []rune(name); len(runes) > 120 {
		ext := filepath.Ext(name)
		if extRunes := []rune(ext); len(extRunes) < 20 {
			stem := []rune(strings.TrimSuffix(name, ext))
			keep := 120 - len(extRunes)
			if keep < 1 {
				keep = 1
			}
			if len(stem) > keep {
				stem = stem[:keep]
			}
			return string(stem) + ext
		}
		return string(runes[:120])
	}
	return name
}

func detectAttachmentMeta(origName, partCT, kindHint string, head []byte) (ext, ct, kind string) {
	pCT := baseMIME(partCT)
	rawExt := strings.ToLower(strings.TrimPrefix(filepath.Ext(origName), "."))
	if extSafeRe.MatchString(rawExt) {
		ext = rawExt
	}
	sniff := baseMIME(http.DetectContentType(head))

	// Resolve MIME type.
	switch {
	case strings.HasPrefix(pCT, "audio/"):
		// Preserve browser MediaRecorder audio/webm even when sniffing says video/webm or octet-stream.
		ct = pCT
	case ext != "" && extType[ext] != "":
		ct = extType[ext]
		// If .webm was explicitly uploaded as video (not audio), preserve video/webm.
		if ext == "webm" && strings.HasPrefix(pCT, "video/") && kindHint != "audio" {
			ct = "video/webm"
		}
	case pCT != "" && pCT != "application/octet-stream":
		ct = pCT
	case ext != "":
		if m := mime.TypeByExtension("." + ext); m != "" {
			ct = m
		}
	}
	if ct == "" {
		if sniff != "" && sniff != "application/octet-stream" {
			ct = sniff
		} else {
			ct = "application/octet-stream"
		}
	}
	bm := baseMIME(ct)

	// Fill extension when missing.
	if ext == "" {
		if e, ok := mimeToExt[bm]; ok {
			ext = e
		} else if exts, err := mime.ExtensionsByType(bm); err == nil && len(exts) > 0 {
			cand := strings.ToLower(strings.TrimPrefix(exts[0], "."))
			if extSafeRe.MatchString(cand) {
				ext = cand
			}
		}
	}
	if ext == "" {
		if kindHint == "audio" {
			ext = "webm"
		} else {
			ext = "bin"
		}
	}

	// Classify attachment kind.
	switch {
	case kindHint == "audio" || strings.HasPrefix(bm, "audio/") || audioExtSet[ext]:
		kind = "audio"
		if ext == "mp4" {
			// Safari MediaRecorder emits audio/mp4; store as .m4a so handleAsset serves audio/mp4.
			ext = "m4a"
		}
		if !strings.HasPrefix(bm, "audio/") {
			if eCT, ok := extType[ext]; ok && strings.HasPrefix(eCT, "audio/") {
				ct = eCT
			} else {
				ct = "audio/webm"
			}
		}
	case imageExt[sniff] != "" && ext != "svg":
		kind = "image"
		ct = sniff
		ext = imageExt[sniff]
	default:
		kind = "file"
	}
	return ext, ct, kind
}

func isUnsafeInlineType(ct, ext string) bool {
	bm := baseMIME(ct)
	switch ext {
	case "html", "htm", "xhtml", "svg", "svgz", "js", "mjs", "cjs", "xml", "swf":
		return true
	}
	return strings.Contains(bm, "html") ||
		strings.Contains(bm, "svg") ||
		strings.Contains(bm, "javascript") ||
		strings.Contains(bm, "ecmascript") ||
		strings.Contains(bm, "xml")
}

// sniffImage returns the extension of a supported raster image. SVG is refused on purpose: it
// can carry scripts and would run on the panel's origin.
func sniffImage(b []byte) (string, error) {
	ct := http.DetectContentType(b)
	if ext, ok := imageExt[ct]; ok {
		return ext, nil
	}
	return "", fmt.Errorf("只支持 PNG / JPEG / GIF / WebP 图片（检测到 %s）", ct)
}

func assetName(b []byte, ext string) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:24] + "." + ext
}

// expandPrefix fills {yyyy} {mm} {dd} and normalises slashes.
func expandPrefix(p string, now time.Time) string {
	p = prefixSafeRe.ReplaceAllString(strings.TrimSpace(p), "")
	p = strings.NewReplacer("{yyyy}", now.Format("2006"), "{mm}", now.Format("01"), "{dd}", now.Format("02")).Replace(p)
	p = strings.Trim(path.Clean("/"+p), "/")
	if p == "" || p == "." {
		return ""
	}
	return p + "/"
}

func (m *Module) s3Client(is ImageStore) (ObjectStoreClient, error) {
	if m.ObjectStoreFactory == nil {
		return nil, errors.New("当前宿主未启用 S3/OSS 对象存储适配器")
	}
	return m.ObjectStoreFactory(ObjectStoreConfig{
		Endpoint: is.Endpoint, Region: is.Region, Bucket: is.Bucket, AccessKey: is.AccessKey, SecretKey: is.SecretKey,
		PathStyle: is.PathStyle, PublicACL: is.PublicACL, PublicBase: is.PublicBase,
	})
}

func (m *Module) s3ClientFromAssetSource(src *AssetSourceInfo) (ObjectStoreClient, error) {
	if src == nil {
		return nil, errors.New("所选素材中心存储源不存在")
	}
	if src.Kind != "s3" {
		return nil, errors.New("所选素材源不是 S3/OSS 对象存储")
	}
	if src.ReadOnly {
		return nil, errors.New("所选素材源为只读模式，无法作为笔记图床上传")
	}
	if m.ObjectStoreFactory == nil {
		return nil, errors.New("当前宿主未启用 S3/OSS 对象存储适配器")
	}
	return m.ObjectStoreFactory(src.Config)
}

func (m *Module) resolveAssetSourceKey(src *AssetSourceInfo, customPrefix, name string) (string, error) {
	if m.AssetSourceBridge != nil {
		return m.AssetSourceBridge.ResolveKey(src, customPrefix, name, time.Now())
	}
	tpl := strings.TrimSpace(customPrefix)
	if tpl == "" && src != nil {
		tpl = strings.TrimSpace(src.UploadPrefix)
	}
	if tpl == "" {
		tpl = "notes/{yyyy}/{mm}/"
	}
	return strings.TrimLeft(expandPrefix(tpl, time.Now())+name, "/"), nil
}

// storeImage 接收 ctx（context.Context，请求生命周期）、data（[]byte，图片）、scope（uploadDestination，页面范围）。
// 返回正文可引用的地址。图像、会话或存储校验失败会返回错误，受保护页及离线队列不经过外部存储。
func (m *Module) storeImage(ctx context.Context, data []byte, scope uploadDestination) (string, error) {
	ext, err := sniffImage(data)
	if err != nil {
		return "", err
	}
	name := assetName(data, ext)
	ns, err := m.st.GetNotesSettings()
	if err != nil {
		return "", err
	}
	if !scope.local && ns.ImageStore.Type == ImageStoreAssetSource {
		if m.AssetSourceBridge == nil {
			return "", errors.New("当前宿主未启用素材中心存储源")
		}
		src, err := m.AssetSourceBridge.GetSource(strings.TrimSpace(ns.ImageStore.AssetSourceID))
		if err != nil {
			return "", fmt.Errorf("关联的素材中心存储源不存在或已删除，请在笔记设置中重新选择")
		}
		c, err := m.s3ClientFromAssetSource(src)
		if err != nil {
			return "", err
		}
		key, err := m.resolveAssetSourceKey(src, ns.ImageStore.Prefix, name)
		if err != nil {
			return "", err
		}
		if err := c.Put(ctx, key, data, extType[ext]); err != nil {
			return "", err
		}
		sum := sha256.Sum256(data)
		var w, h int
		if cfg, _, decErr := image.DecodeConfig(bytes.NewReader(data)); decErr == nil {
			w, h = cfg.Width, cfg.Height
		}
		m.AssetSourceBridge.RegisterUpload(AssetUploadRecord{
			SourceID:  src.ID,
			ObjectKey: key,
			Kind:      "image",
			Title:     name,
			Filename:  name,
			MimeType:  extType[ext],
			SizeBytes: int64(len(data)),
			SHA256:    hex.EncodeToString(sum[:]),
			Width:     w,
			Height:    h,
		})
		if m.Events != nil {
			m.Events.Publish(events.Event{Type: "assets.changed", Source: "notes", Summary: "笔记上传配图已登记至素材中心"})
		}
		return c.PublicURL(key), nil
	}
	if !scope.local && ns.ImageStore.Type == ImageStoreS3 {
		c, err := m.s3Client(ns.ImageStore)
		if err != nil {
			return "", fmt.Errorf("图床配置不完整: %w", err)
		}
		key := expandPrefix(ns.ImageStore.Prefix, time.Now()) + name
		if err := c.Put(ctx, key, data, extType[ext]); err != nil {
			return "", err
		}
		return c.PublicURL(key), nil
	}
	a, err := m.saveLocalAsset(scope.id, "."+ext, name, data, scope.key)
	if err != nil {
		return "", err
	}
	return localAssetPrefix + a.Filename, nil
}

// handleUpload 从 r（*http.Request）读取图片，向 w（http.ResponseWriter）返回受管地址，无返回值。
// 请求超限、会话失效或存储异常均向调用者报错。
func (m *Module) handleUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxImageBytes+1<<20)
	f, _, err := r.FormFile("file")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("读取上传文件失败（单张不超过 20 MB）: %w", err))
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxImageBytes+1))
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if len(data) > maxImageBytes {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("图片不能超过 20 MB"))
		return
	}
	scope, err := m.uploadDestination(r)
	if err != nil {
		writeLockErr(w, err)
		return
	}
	url, err := m.storeImage(r.Context(), data, scope)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"url": url})
}

// storeAttachment saves an uploaded file or audio/voice recording using the configured note storage
// backend (local / asset_source OSS / standalone S3) and returns the metadata to embed in Markdown.
func (m *Module) storeAttachment(ctx context.Context, data []byte, origName, partCT, kindHint string) (UploadedAttachment, error) {
	return m.storeAttachmentInScope(ctx, data, origName, partCT, kindHint, uploadDestination{})
}

// storeAttachmentInScope 接收 ctx（context.Context）、data（[]byte，原件）、origName、partCT、kindHint（string，文件属性）
// 和 scope（uploadDestination，目标页及密钥），返回可嵌入正文的元信息。拒绝空文件，原样返回上传或登记错误。
func (m *Module) storeAttachmentInScope(ctx context.Context, data []byte, origName, partCT, kindHint string, scope uploadDestination) (UploadedAttachment, error) {
	if len(data) == 0 {
		return UploadedAttachment{}, errors.New("上传的文件为空")
	}
	head := data
	if len(head) > 512 {
		head = head[:512]
	}
	ext, ct, kind := detectAttachmentMeta(origName, partCT, kindHint, head)
	fallback := "attachment." + ext
	if kind == "audio" {
		fallback = "voice." + ext
	}
	displayName := sanitizeDisplayFilename(origName, fallback)
	storedName := assetName(data, ext)
	ns, err := m.st.GetNotesSettings()
	if err != nil {
		return UploadedAttachment{}, err
	}

	var outURL string
	backend := ns.ImageStore.Type
	if scope.local {
		backend = ""
	}
	switch backend {
	case ImageStoreAssetSource:
		if m.AssetSourceBridge == nil {
			return UploadedAttachment{}, errors.New("当前宿主未启用素材中心存储源")
		}
		src, err := m.AssetSourceBridge.GetSource(strings.TrimSpace(ns.ImageStore.AssetSourceID))
		if err != nil {
			return UploadedAttachment{}, fmt.Errorf("关联的素材中心存储源不存在或已删除，请在笔记设置中重新选择")
		}
		c, err := m.s3ClientFromAssetSource(src)
		if err != nil {
			return UploadedAttachment{}, err
		}
		key, err := m.resolveAssetSourceKey(src, ns.ImageStore.Prefix, storedName)
		if err != nil {
			return UploadedAttachment{}, err
		}
		if err := c.Put(ctx, key, data, ct); err != nil {
			return UploadedAttachment{}, err
		}
		sum := sha256.Sum256(data)
		assetKind := "file"
		switch {
		case kind == "image":
			assetKind = "image"
		case kind == "audio":
			assetKind = "audio"
		case strings.HasPrefix(baseMIME(ct), "video/"):
			assetKind = "video"
		}
		var w, h int
		if assetKind == "image" {
			if cfg, _, decErr := image.DecodeConfig(bytes.NewReader(data)); decErr == nil {
				w, h = cfg.Width, cfg.Height
			}
		}
		m.AssetSourceBridge.RegisterUpload(AssetUploadRecord{
			SourceID:  src.ID,
			ObjectKey: key,
			Kind:      assetKind,
			Title:     displayName,
			Filename:  displayName,
			MimeType:  ct,
			SizeBytes: int64(len(data)),
			SHA256:    hex.EncodeToString(sum[:]),
			Width:     w,
			Height:    h,
		})
		if m.Events != nil {
			m.Events.Publish(events.Event{Type: "assets.changed", Source: "notes", Summary: "笔记上传附件已登记至素材中心"})
		}
		outURL = c.PublicURL(key)

	case ImageStoreS3:
		c, err := m.s3Client(ns.ImageStore)
		if err != nil {
			return UploadedAttachment{}, fmt.Errorf("存储配置不完整: %w", err)
		}
		key := expandPrefix(ns.ImageStore.Prefix, time.Now()) + storedName
		if err := c.Put(ctx, key, data, ct); err != nil {
			return UploadedAttachment{}, err
		}
		outURL = c.PublicURL(key)

	default:
		a, err := m.saveLocalAsset(scope.id, "."+ext, displayName, data, scope.key)
		if err != nil {
			return UploadedAttachment{}, err
		}
		outURL = localAssetPrefix + a.Filename
	}
	return UploadedAttachment{
		URL:  outURL,
		Name: displayName,
		Size: int64(len(data)),
		MIME: baseMIME(ct),
		Kind: kind,
	}, nil
}

// handleUploadFile 从 r（*http.Request）读取文件或录音，向 w（http.ResponseWriter）返回登记结果，无返回值。
// 超限、无会话和存储失败均通过错误响应报告。
func (m *Module) handleUploadFile(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxAttachmentBytes+(2<<20))
	// 限制整个请求后将文件部分保留在内存，防止 Go 在认证与加密之前把大文件明文写到系统临时目录。
	if err := r.ParseMultipartForm(maxAttachmentBytes + (2 << 20)); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("读取上传文件失败（单个文件不超过 100 MB）: %w", err))
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	f, hdr, err := r.FormFile("file")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("没有收到文件: %w", err))
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxAttachmentBytes+1))
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if len(data) > maxAttachmentBytes {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("文件不能超过 100 MB"))
		return
	}
	origName := strings.TrimSpace(r.FormValue("filename"))
	if origName == "" && hdr != nil {
		origName = hdr.Filename
	}
	partCT := ""
	if hdr != nil {
		partCT = hdr.Header.Get("Content-Type")
	}
	kindHint := strings.TrimSpace(strings.ToLower(r.FormValue("kind")))
	scope, err := m.uploadDestination(r)
	if err != nil {
		writeLockErr(w, err)
		return
	}
	att, err := m.storeAttachmentInScope(r.Context(), data, origName, partCT, kindHint, scope)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, att)
}

// handleAsset 校验 r（*http.Request）中的文件名，向 w（http.ResponseWriter）写入成功响应或错误，无返回值。
// 加密文件必须先认证才能下载和读取，普通文件缺失时尝试按需恢复。
func (m *Module) handleAsset(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if !assetNameRe.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	if protectedAssetNameRe.MatchString(name) {
		m.serveProtectedAsset(w, r, name)
		return
	}
	// 旧明文在清理保护期内可能仍存在。只有普通笔记确实共享时才允许直接读取。
	if allowed, err := m.st.maySharePlainAsset(name); err != nil || !allowed {
		http.NotFound(w, r)
		return
	}
	f, err := m.openAsset(name)
	if os.IsNotExist(err) && m.fetchMissingAsset(r.Context(), name) == nil {
		f, err = m.openAsset(name)
	}
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	ct := mimeForExt(ext)
	download := r.URL.Query().Get("download") == "1"
	unsafeInline := isUnsafeInlineType(ct, ext)

	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-cache")
	// Uploaded files other than safe raster images are sandboxed so untrusted content can never script this origin.
	if imageExt[baseMIME(ct)] == "" {
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self' data:; media-src 'self'; style-src 'unsafe-inline'")
	}
	if unsafeInline {
		ct = "application/octet-stream"
		download = true
	}
	w.Header().Set("Content-Type", ct)
	dlName := sanitizeDisplayFilename(r.URL.Query().Get("filename"), name)
	if download {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": dlName}))
	} else if r.URL.Query().Get("filename") != "" {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": dlName}))
	}
	// http.ServeContent handles Range requests (essential for seeking audio/video) and streaming.
	http.ServeContent(w, r, "", st.ModTime(), f)
}

// localAssets lists the panel-hosted assets (images, files, audio) a note references.
func localAssets(content string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range localAssetRe.FindAllStringSubmatch(content, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	return out
}

// ---------------------------------------------------------------- settings

// SettingsView is the settings without the secret.
type SettingsView struct {
	NotesSettings
	HasSecret bool `json:"has_secret"`
}

func view(ns NotesSettings) SettingsView {
	v := SettingsView{NotesSettings: ns, HasSecret: ns.ImageStore.SecretKey != ""}
	v.ImageStore.SecretKey = ""
	return v
}

func (m *Module) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	ns, err := m.st.GetNotesSettings()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, view(ns))
}

// mergeSecret keeps the saved secret when the form leaves it empty.
func (m *Module) mergeSecret(in *ImageStore) {
	if in.SecretKey != "" {
		return
	}
	if old, err := m.st.GetNotesSettings(); err == nil {
		in.SecretKey = old.ImageStore.SecretKey
	}
}

func (m *Module) validateSettings(ns *NotesSettings, prev *NotesSettings) error {
	if !ValidTheme(ns.Theme) {
		return fmt.Errorf("未知主题: %s", ns.Theme)
	}
	if !ValidCodeTheme(ns.CodeTheme) {
		return fmt.Errorf("未知代码主题: %s", ns.CodeTheme)
	}
	if ns.Width != "wide" {
		ns.Width = "normal"
	}
	ns.DailyFolderTitle = strings.TrimSpace(ns.DailyFolderTitle)
	if utf8.RuneCountInString(ns.DailyFolderTitle) > 60 {
		return errors.New("每日笔记目录名最多 60 字")
	}
	if strings.TrimSpace(ns.ClipTemplate) == "" || strings.TrimSpace(ns.ClipTemplate) == DefaultClipTemplate {
		ns.ClipTemplate = ""
	}
	if utf8.RuneCountInString(ns.ClipTemplate) > 2000 {
		return errors.New("闪记模板最多 2000 字")
	}
	switch ns.ImageStore.Type {
	case ImageStoreLocal:
	case ImageStoreS3:
		if _, err := m.s3Client(ns.ImageStore); err != nil {
			return err
		}
	case ImageStoreAssetSource:
		ns.ImageStore.AssetSourceID = strings.TrimSpace(ns.ImageStore.AssetSourceID)
		if ns.ImageStore.AssetSourceID == "" {
			return errors.New("请选择素材中心的一个可写 OSS 存储源")
		}
		// Weak cross-module reference (AGENTS.md 1.2-3): validate target only when newly selected or changed.
		if prev == nil || prev.ImageStore.Type != ImageStoreAssetSource || prev.ImageStore.AssetSourceID != ns.ImageStore.AssetSourceID {
			if m.AssetSourceBridge == nil {
				return errors.New("当前宿主未启用素材中心存储源")
			}
			src, err := m.AssetSourceBridge.GetSource(ns.ImageStore.AssetSourceID)
			if err != nil {
				return errors.New("所选素材中心存储源不存在")
			}
			if _, err := m.s3ClientFromAssetSource(src); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("未知图床类型: %s", ns.ImageStore.Type)
	}
	return nil
}

func (m *Module) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	var ns NotesSettings
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&ns); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.mergeSecret(&ns.ImageStore)
	prev, prevErr := m.st.GetNotesSettings()
	var prevPtr *NotesSettings
	if prevErr == nil {
		prevPtr = &prev
	}
	if err := m.validateSettings(&ns, prevPtr); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := m.st.SaveNotesSettings(ns); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed("settings")
	httpx.WriteJSON(w, http.StatusOK, view(ns))
}

// A 1×1 transparent PNG used to check that uploads work.
var probePNG = []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00, 0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae, 0x42, 0x60, 0x82}

// handleTestStore uploads a probe object with the posted (unsaved) configuration, checks that
// it can be read back from the public URL, then deletes it.
func (m *Module) handleTestStore(w http.ResponseWriter, r *http.Request) {
	var is ImageStore
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&is); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	var (
		c   ObjectStoreClient
		key string
		err error
	)
	probeName := "dashbord-probe-" + fmt.Sprint(time.Now().UnixNano()) + ".png"
	if is.Type == ImageStoreAssetSource {
		if m.AssetSourceBridge == nil {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("当前宿主未启用素材中心存储源"))
			return
		}
		src, sErr := m.AssetSourceBridge.GetSource(strings.TrimSpace(is.AssetSourceID))
		if sErr != nil {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("所选素材中心存储源不存在"))
			return
		}
		c, err = m.s3ClientFromAssetSource(src)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		key, err = m.resolveAssetSourceKey(src, is.Prefix, probeName)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
	} else {
		m.mergeSecret(&is)
		c, err = m.s3Client(is)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		key = expandPrefix(is.Prefix, time.Now()) + probeName
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := c.Put(ctx, key, probePNG, "image/png"); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("上传失败: %w", err))
		return
	}
	res := map[string]any{"ok": true, "url": c.PublicURL(key)}
	// Reading back tells whether the bucket / domain is publicly readable.
	if req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.PublicURL(key), nil); err == nil {
		probeCli := &http.Client{Timeout: 15 * time.Second}
		if m.PublicOnly != nil && m.PublicOnly() {
			probeCli.Transport = &http.Transport{
				DialContext: (&net.Dialer{Timeout: 10 * time.Second, Control: httpx.PublicOnlyControl(nil)}).DialContext,
			}
		}
		resp, err := probeCli.Do(req)
		switch {
		case err != nil:
			res["warning"] = "上传成功，但通过访问地址读取失败：" + err.Error()
		case resp.StatusCode/100 != 2:
			res["warning"] = fmt.Sprintf("上传成功，但访问地址返回 %s：请把存储桶设为公共读，或填写已绑定的自定义域名", resp.Status)
		default:
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
			if !bytes.Equal(b, probePNG) {
				res["warning"] = "上传成功，但访问地址返回的内容不是刚上传的图片，请检查访问域名"
			}
		}
		if resp != nil {
			resp.Body.Close()
		}
	}
	_ = c.Delete(ctx, key)
	httpx.WriteJSON(w, http.StatusOK, res)
}
