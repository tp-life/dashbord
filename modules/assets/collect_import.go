// 素材转存仅调用收藏所有者授权的公开能力。请求级文件定位信息不写入素材记录或备份。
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
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"

	"github.com/go-chi/chi/v5"
)

var errPrivateAssetURL = errors.New("目标地址指向内网地址，已拦截")

// publicOnly 无参数，返回当前宿主是否要求仅访问公网，未配置时返回 false，无错误。
func (m *Module) publicOnly() bool { return m.PublicOnly != nil && m.PublicOnly() }

// remoteHTTPClient 无参数，返回转存专用 HTTP 客户端，无错误。
// 单次连接最多等待十秒，整个下载限时四十五秒。公网模式禁用代理，避免代理绕过地址限制。
func (m *Module) remoteHTTPClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if m.publicOnly() {
		tr.DialContext = (&net.Dialer{
			Timeout: 10 * time.Second,
			Control: httpx.PublicOnlyControl(errPrivateAssetURL),
		}).DialContext
		tr.Proxy = nil
	} else {
		tr.DialContext = (&net.Dialer{Timeout: 10 * time.Second}).DialContext
	}
	return &http.Client{Transport: tr, Timeout: 45 * time.Second}
}

// collectSource 是素材侧使用的收藏元数据子集，忽略正文和非必要字段。
type collectSource struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Note        string `json:"note"`
	URL         string `json:"url"`
	SourceLabel string `json:"source_label"`
	FileSHA256  string `json:"file_sha256"`
	FileMIME    string `json:"file_mime"`
	FileName    string `json:"file_name"`
}

// collectResult 对应 collect.get_item.v1 的响应。缺失或标识不匹配时不能继续导入。
type collectResult struct {
	Found bool           `json:"found"`
	Item  *collectSource `json:"item"`
}

// collectFile 仅在本次转存期间使用提供者明确返回的本机文件路径。
type collectFile struct {
	Found bool   `json:"found"`
	Path  string `json:"path"`
}

// importFromCollectReq 只允许指定素材侧目标与标签，文件来源由所有者决定。
type importFromCollectReq struct {
	SourceID     string   `json:"source_id"`
	Prefix       string   `json:"prefix"`
	TagIDs       []string `json:"tag_ids"`
	CollectionID string   `json:"collection_id"`
	LicenseType  string   `json:"license_type"`
}

// handleImportFromCollect 接收 w（http.ResponseWriter）与 r（*http.Request），无返回值。
// 导入授权的收藏文件并写回素材信息。来源不可用、目标只读、下载或存储失败时返回相应 HTTP 错误。
func (m *Module) handleImportFromCollect(w http.ResponseWriter, r *http.Request) {
	collectID := strings.TrimSpace(chi.URLParam(r, "collectItemId"))
	if collectID == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("缺少收藏条目 ID"))
		return
	}
	var req importFromCollectReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	req.SourceID = strings.TrimSpace(req.SourceID)
	if req.SourceID == "" {
		// The browser extension does not see source configs: use the first writable source.
		if list, err := m.st.ListAssetSources(); err == nil {
			for _, s := range list {
				if !s.ReadOnly {
					req.SourceID = s.ID
					break
				}
			}
		}
	}
	if req.SourceID == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("素材中心还没有可写的存储源"))
		return
	}

	res, err := broker.Invoke[map[string]string, collectResult](r.Context(), m.Broker, m.ID(), "collect.get_item.v1", map[string]string{"id": collectID})
	if broker.IsUnavailable(err) || errors.Is(err, module.ErrModuleDisabled) {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("收藏模块未接入"))
		return
	}
	if err != nil || !res.Found || res.Item == nil || res.Item.ID != collectID {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("收藏条目不存在"))
		return
	}
	item := res.Item
	src, err := m.st.GetAssetSource(req.SourceID, true)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("目标存储源不存在"))
		return
	}
	if src.ReadOnly {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("目标存储源为只读模式，无法转存"))
		return
	}

	// Stage content into a temp file so we can hash, upload via PutStream, and probe locally without extra egress.
	tmp, err := os.CreateTemp("", "dashbord-collect-asset-*")
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	var (
		filename  string
		mimeType  string
		sizeBytes int64
		shaHex    string
		fromLocal bool
	)

	// 只使用所有者按文件摘要授权返回的位置。能力不可用时不推断私有目录，保留已有的公开网址导入路径。
	if len(item.FileSHA256) == 64 {
		lf, err := broker.Invoke[map[string]string, collectFile](r.Context(), m.Broker, m.ID(), "collect.local_file.v1", map[string]string{"sha": item.FileSHA256})
		if err == nil && lf.Found && lf.Path != "" {
			blobPath := lf.Path

			if f, oErr := os.Open(blobPath); oErr == nil {
				h := sha256.New()
				n, cErr := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(f, maxSingleUploadBytes+1))
				_ = f.Close()
				if cErr != nil {
					_ = tmp.Close()
					httpx.WriteErr(w, http.StatusInternalServerError, fmt.Errorf("读取收藏文件失败: %w", cErr))
					return
				}
				if n > maxSingleUploadBytes {
					_ = tmp.Close()
					httpx.WriteErr(w, http.StatusBadRequest, errors.New("收藏文件超过 64 MB 转存上限"))
					return
				}
				sizeBytes = n
				shaHex = hex.EncodeToString(h.Sum(nil))
				// 能力响应和打开文件之间存在替换窗口。摘要不匹配时禁止将另一份内容写入目标存储。
				if !strings.EqualFold(shaHex, item.FileSHA256) {
					_ = tmp.Close()
					httpx.WriteErr(w, http.StatusConflict, errors.New("收藏文件已变化，请重新选择"))
					return
				}
				fromLocal = true
				if item.FileName != "" || item.FileMIME != "" {
					filename = item.FileName
					mimeType = item.FileMIME
				}
				if filename == "" {
					filename = item.Title
				}
			}
		}
	}

	// 2. Fallback: download directly from item.URL (for bookmarked image/video/audio/file URLs).
	if !fromLocal {
		rawURL := strings.TrimSpace(item.URL)
		if rawURL == "" || (!strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://")) {
			_ = tmp.Close()
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("该收藏条目既没有本机文件，也没有可拉取的 HTTP 媒体链接"))
			return
		}
		dlCtx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer cancel()
		httpReq, rErr := http.NewRequestWithContext(dlCtx, http.MethodGet, rawURL, nil)
		if rErr != nil {
			_ = tmp.Close()
			httpx.WriteErr(w, http.StatusBadRequest, rErr)
			return
		}
		httpReq.Header.Set("User-Agent", "Dashbord-Assets/1.0")
		resp, dErr := m.remoteHTTPClient().Do(httpReq)
		if dErr != nil {
			_ = tmp.Close()
			httpx.WriteErr(w, http.StatusBadGateway, fmt.Errorf("拉取收藏链接失败: %w", dErr))
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			_ = tmp.Close()
			httpx.WriteErr(w, http.StatusBadGateway, fmt.Errorf("远端返回 %s，无法转存", resp.Status))
			return
		}
		ct := strings.Split(resp.Header.Get("Content-Type"), ";")[0]
		if strings.HasPrefix(strings.ToLower(ct), "text/html") {
			_ = tmp.Close()
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("该链接指向的是网页 HTML 而非图片/音视频/文件直链"))
			return
		}
		mimeType = strings.TrimSpace(ct)
		h := sha256.New()
		n, cErr := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, maxSingleUploadBytes+1))
		if cErr != nil {
			_ = tmp.Close()
			httpx.WriteErr(w, http.StatusBadGateway, fmt.Errorf("下载收藏链接失败: %w", cErr))
			return
		}
		if n > maxSingleUploadBytes {
			_ = tmp.Close()
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("远端文件超过 64 MB 转存上限"))
			return
		}
		sizeBytes = n
		shaHex = hex.EncodeToString(h.Sum(nil))
		if _, params, pErr := mime.ParseMediaType(resp.Header.Get("Content-Disposition")); pErr == nil && params["filename"] != "" {
			filename = params["filename"]
		}
		if filename == "" {
			if u, uErr := url.Parse(rawURL); uErr == nil {
				base := path.Base(u.Path)
				if base != "" && base != "/" && base != "." {
					filename = base
				}
			}
		}
	}

	// Ensure filename has a usable extension matching detected mime.
	head := make([]byte, 512)
	_, _ = tmp.Seek(0, io.SeekStart)
	hn, _ := tmp.Read(head)
	head = head[:hn]
	if mimeType == "" || mimeType == "application/octet-stream" {
		mimeType = detectMime(filename, head)
	}
	if filename == "" {
		filename = item.Title
	}
	if filename == "" {
		filename = "collect-" + shaHex[:8]
	}
	if path.Ext(filename) == "" {
		if exts, _ := mime.ExtensionsByType(mimeType); len(exts) > 0 {
			filename += exts[0]
		}
	}
	_, _ = tmp.Seek(0, io.SeekStart)

	objectKey := buildTargetObjectKey(src, req.Prefix, filename, shaHex)
	if !src.AllowsKey(objectKey) {
		_ = tmp.Close()
		httpx.WriteErr(w, http.StatusForbidden, fmt.Errorf("目标路径 %q 不在存储源前缀白名单内", objectKey))
		return
	}

	var etag string
	if src.Kind == AssetSourceLocal {
		if !m.localAllowed() {
			_ = tmp.Close()
			httpx.WriteErr(w, http.StatusForbidden, errors.New("当前部署模式禁止写入本机目录"))
			return
		}
		dstAbs, pErr := m.resolveLocalAssetPath(src, objectKey)
		if pErr != nil {
			_ = tmp.Close()
			httpx.WriteErr(w, http.StatusBadRequest, pErr)
			return
		}
		if err := writeReaderAtomic(tmp, dstAbs); err != nil {
			_ = tmp.Close()
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		_ = tmp.Close()
	} else {
		cli, cErr := s3ClientFromSource(src)
		if cErr != nil {
			_ = tmp.Close()
			httpx.WriteErr(w, http.StatusBadRequest, cErr)
			return
		}
		etag, err = cli.PutStream(r.Context(), objectKey, tmp, sizeBytes, mimeType, src.PublicACL)
		_ = tmp.Close()
		if err != nil {
			httpx.WriteErr(w, http.StatusBadGateway, fmt.Errorf("上传至 OSS 失败: %w", err))
			return
		}
	}

	title := strings.TrimSpace(item.Title)
	if title == "" {
		title = sanitizeUploadFilename(filename)
	}
	lic := strings.TrimSpace(req.LicenseType)
	if lic == "" {
		if fromLocal && item.URL == "" {
			lic = AssetLicenseOwned
		} else {
			lic = AssetLicenseUnknown
		}
	}
	kind := InferAssetKind(filename, mimeType)

	saved, _, err := m.st.UpsertAsset(Asset{
		SourceID:          src.ID,
		ObjectKey:         objectKey,
		Kind:              kind,
		Title:             title,
		Filename:          sanitizeUploadFilename(filename),
		MimeType:          mimeType,
		SizeBytes:         sizeBytes,
		ETag:              etag,
		SHA256:            shaHex,
		Note:              strings.TrimSpace(item.Note),
		LicenseType:       lic,
		LicenseSourceURL:  strings.TrimSpace(item.URL),
		LicenseSourceName: strings.TrimSpace(item.SourceLabel),
		Origin:            "collect:" + item.ID,
		MetaStatus:        AssetMetaPending,
	}, req.TagIDs)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	if req.CollectionID != "" {
		_ = m.st.AddAssetsToCollection(req.CollectionID, []string{saved.ID})
	}

	// Probe locally from staged temp file (zero extra OSS egress).
	if probed, pErr := m.probeAndCacheAsset(r.Context(), saved, tmpPath); pErr == nil {
		saved = probed
	}
	m.changed("从收藏转存素材「" + saved.Title + "」")
	httpx.WriteJSON(w, http.StatusCreated, m.decorateAsset(saved, src))
}
