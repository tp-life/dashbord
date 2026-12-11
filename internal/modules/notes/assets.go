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
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"dashbord/internal/events"
	"dashbord/internal/httpx"
	"dashbord/internal/objstore"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

const maxImageBytes = 20 << 20

// Local images are stored as <sha256 prefix>.<ext> and served from this path.
const localAssetPrefix = "/api/notes/assets/"

var (
	assetNameRe  = regexp.MustCompile(`^[a-f0-9]{24}\.(png|jpg|gif|webp)$`)
	localAssetRe = regexp.MustCompile(regexp.QuoteMeta(localAssetPrefix) + `([a-f0-9]{24}\.(?:png|jpg|gif|webp))`)
	prefixSafeRe = regexp.MustCompile(`[^A-Za-z0-9/_.\-{}]+`)
)

var imageExt = map[string]string{"image/png": "png", "image/jpeg": "jpg", "image/gif": "gif", "image/webp": "webp"}
var extType = map[string]string{"png": "image/png", "jpg": "image/jpeg", "gif": "image/gif", "webp": "image/webp"}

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

func s3Client(is store.ImageStore) (*objstore.Client, error) {
	return objstore.New(objstore.Config{
		Endpoint: is.Endpoint, Region: is.Region, Bucket: is.Bucket, AccessKey: is.AccessKey, SecretKey: is.SecretKey,
		PathStyle: is.PathStyle, PublicACL: is.PublicACL, PublicBase: is.PublicBase,
	})
}

func s3ClientFromAssetSource(src store.AssetSource) (*objstore.Client, error) {
	if src.Kind != store.AssetSourceS3 {
		return nil, errors.New("所选素材源不是 S3/OSS 对象存储")
	}
	if src.ReadOnly {
		return nil, errors.New("所选素材源为只读模式，无法作为笔记图床上传")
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

func resolveAssetSourceKey(src store.AssetSource, customPrefix, name string) (string, error) {
	tpl := strings.TrimSpace(customPrefix)
	if tpl == "" {
		tpl = strings.TrimSpace(src.UploadPrefix)
	}
	if tpl == "" {
		tpl = "notes/{yyyy}/{mm}/"
	}
	key := store.NormalizeAssetObjectKey(expandPrefix(tpl, time.Now()) + name)
	if !src.AllowsKey(key) {
		return "", fmt.Errorf("上传路径 %q 不在素材源「%s」的前缀白名单内，请调整笔记图床路径前缀", key, src.Name)
	}
	return key, nil
}

// storeImage saves an image with the configured backend and returns the URL to embed.
func (m *Module) storeImage(ctx context.Context, data []byte) (string, error) {
	ext, err := sniffImage(data)
	if err != nil {
		return "", err
	}
	name := assetName(data, ext)
	ns, err := m.st.GetNotesSettings()
	if err != nil {
		return "", err
	}
	if ns.ImageStore.Type == store.ImageStoreAssetSource {
		src, err := m.st.GetAssetSource(strings.TrimSpace(ns.ImageStore.AssetSourceID), true)
		if err != nil {
			return "", fmt.Errorf("关联的素材中心存储源不存在或已删除，请在笔记设置中重新选择")
		}
		c, err := s3ClientFromAssetSource(src)
		if err != nil {
			return "", err
		}
		key, err := resolveAssetSourceKey(src, ns.ImageStore.Prefix, name)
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
		metaStatus := store.AssetMetaPending
		if w > 0 && h > 0 {
			metaStatus = store.AssetMetaReady
		}
		_, _, _ = m.st.UpsertAsset(store.Asset{
			SourceID:    src.ID,
			ObjectKey:   key,
			Kind:        store.AssetKindImage,
			Title:       name,
			Filename:    name,
			MimeType:    extType[ext],
			SizeBytes:   int64(len(data)),
			SHA256:      hex.EncodeToString(sum[:]),
			Width:       w,
			Height:      h,
			AspectRatio: store.ClassifyAspectRatio(w, h),
			LicenseType: store.AssetLicenseOwned,
			Origin:      "notes",
			MetaStatus:  metaStatus,
		}, nil)
		if m.Events != nil {
			m.Events.Publish(events.Event{Type: events.TypeAssetsChanged, Source: "notes", Summary: "笔记上传配图已登记至素材中心"})
		}
		return c.PublicURL(key), nil
	}
	if ns.ImageStore.Type == store.ImageStoreS3 {
		c, err := s3Client(ns.ImageStore)
		if err != nil {
			return "", fmt.Errorf("图床配置不完整: %w", err)
		}
		key := expandPrefix(ns.ImageStore.Prefix, time.Now()) + name
		if err := c.Put(ctx, key, data, extType[ext]); err != nil {
			return "", err
		}
		return c.PublicURL(key), nil
	}
	if err := os.MkdirAll(m.assetsDir, 0o700); err != nil {
		return "", err
	}
	p := filepath.Join(m.assetsDir, name)
	if _, err := os.Stat(p); err != nil {
		if err := os.WriteFile(p, data, 0o600); err != nil {
			return "", err
		}
	}
	return localAssetPrefix + name, nil
}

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
	url, err := m.storeImage(r.Context(), data)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"url": url})
}

func (m *Module) handleAsset(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if !assetNameRe.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	data, err := os.ReadFile(filepath.Join(m.assetsDir, name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", extType[strings.TrimPrefix(filepath.Ext(name), ".")])
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	_, _ = w.Write(data)
}

// localAssets lists the panel-hosted images a note references.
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
	store.NotesSettings
	HasSecret bool `json:"has_secret"`
}

func view(ns store.NotesSettings) SettingsView {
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
func (m *Module) mergeSecret(in *store.ImageStore) {
	if in.SecretKey != "" {
		return
	}
	if old, err := m.st.GetNotesSettings(); err == nil {
		in.SecretKey = old.ImageStore.SecretKey
	}
}

func (m *Module) validateSettings(ns *store.NotesSettings, prev *store.NotesSettings) error {
	if !ValidTheme(ns.Theme) {
		return fmt.Errorf("未知主题: %s", ns.Theme)
	}
	if !ValidCodeTheme(ns.CodeTheme) {
		return fmt.Errorf("未知代码主题: %s", ns.CodeTheme)
	}
	if ns.Width != "wide" {
		ns.Width = "normal"
	}
	switch ns.ImageStore.Type {
	case store.ImageStoreLocal:
	case store.ImageStoreS3:
		if _, err := s3Client(ns.ImageStore); err != nil {
			return err
		}
	case store.ImageStoreAssetSource:
		ns.ImageStore.AssetSourceID = strings.TrimSpace(ns.ImageStore.AssetSourceID)
		if ns.ImageStore.AssetSourceID == "" {
			return errors.New("请选择素材中心的一个可写 OSS 存储源")
		}
		// Weak cross-module reference (AGENTS.md 1.2-3): validate target only when newly selected or changed.
		if prev == nil || prev.ImageStore.Type != store.ImageStoreAssetSource || prev.ImageStore.AssetSourceID != ns.ImageStore.AssetSourceID {
			src, err := m.st.GetAssetSource(ns.ImageStore.AssetSourceID, true)
			if err != nil {
				return errors.New("所选素材中心存储源不存在")
			}
			if _, err := s3ClientFromAssetSource(src); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("未知图床类型: %s", ns.ImageStore.Type)
	}
	return nil
}

func (m *Module) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	var ns store.NotesSettings
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&ns); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.mergeSecret(&ns.ImageStore)
	prev, prevErr := m.st.GetNotesSettings()
	var prevPtr *store.NotesSettings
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
	var is store.ImageStore
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&is); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	var (
		c   *objstore.Client
		key string
		err error
	)
	probeName := "dashbord-probe-" + fmt.Sprint(time.Now().UnixNano()) + ".png"
	if is.Type == store.ImageStoreAssetSource {
		src, sErr := m.st.GetAssetSource(strings.TrimSpace(is.AssetSourceID), true)
		if sErr != nil {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("所选素材中心存储源不存在"))
			return
		}
		c, err = s3ClientFromAssetSource(src)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		key, err = resolveAssetSourceKey(src, is.Prefix, probeName)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
	} else {
		m.mergeSecret(&is)
		c, err = s3Client(is)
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
		resp, err := http.DefaultClient.Do(req)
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
