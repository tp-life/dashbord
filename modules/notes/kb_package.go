package notes

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/syncer"
)

// KBPackageFormatVersion 表示完整知识库迁移包格式版本。
const KBPackageFormatVersion = 1

// KBPackagePreview 描述导入完整知识库包前的预检报告。
type KBPackagePreview struct {
	ReviewToken        string `json:"review_token,omitempty"`
	baseline           string
	Valid              bool     `json:"valid"`
	FormatVersion      int      `json:"format_version"`
	ExportedAt         string   `json:"exported_at,omitempty"`
	NoteCount          int      `json:"note_count"`
	RevisionCount      int      `json:"revision_count"`
	CaptureCount       int      `json:"capture_count"`
	ViewCount          int      `json:"view_count"`
	ReadingCount       int      `json:"reading_count"`
	AttachmentCount    int      `json:"attachment_count"`
	AssetBlobCount     int      `json:"asset_blob_count"`
	ExternalAssetLinks []string `json:"external_asset_links,omitempty"`
	Warnings           []string `json:"warnings,omitempty"`
	Errors             []string `json:"errors,omitempty"`
}

// ExportKBPackage 导出完整的自足知识库包（包含页面树、标签、置顶、视图、进度、收件箱、锚点、画板、
// 修订、受管附件与本地附件原件；严禁打包本机密钥、未提交草稿或本机运行状态）。
func (m *Module) ExportKBPackage(ctx context.Context, includeCredentials bool) (BackupBundle, error) {
	ad := NewNotesAdapter(m.st)
	return ad.ExportBackup(ctx, BackupExportOpts{
		Purpose:            PurposeFullBackup,
		IncludeCredentials: includeCredentials,
		IncludeRevisions:   true,
		IncludeAssets:      true,
		AssetsDir:          m.assetsDir,
	})
}

// PreviewKBPackage 在导入前预检知识库包的格式版本、JSON 完整性、附件校验和及目录树无环性。
func (m *Module) PreviewKBPackage(bundle BackupBundle) KBPackagePreview {
	prev := KBPackagePreview{
		Valid:              true,
		FormatVersion:      bundle.Manifest.FormatVersion,
		ExternalAssetLinks: bundle.Manifest.ExternalAssetLinks,
	}
	if bundle.Manifest.RecordsDigest != "" {
		digest, err := syncer.CanonicalHash(bundle.Records)
		if err != nil || digest != bundle.Manifest.RecordsDigest {
			prev.Valid = false
			prev.Errors = append(prev.Errors, "记录摘要不符，可能缺少或修改了内容")
		}
	}
	if len(bundle.Records) == 0 {
		prev.Valid = false
		prev.Errors = append(prev.Errors, "包中没有可导入的记录")
	}
	if !bundle.Manifest.ExportedAt.IsZero() {
		prev.ExportedAt = bundle.Manifest.ExportedAt.UTC().Format(time.RFC3339)
	}
	if bundle.Manifest.FormatVersion <= 0 || bundle.Manifest.FormatVersion > NotesSyncProtocolVersion {
		prev.Valid = false
		prev.Errors = append(prev.Errors, fmt.Sprintf("不支持的知识库包版本：%d", bundle.Manifest.FormatVersion))
	}

	// 除了包内校验，按稳定身份预告将覆盖的页面和本机独有页面。不得在预检期间执行写操作。
	local, baseline, err := importBaseline(m.st.db)
	if err != nil {
		prev.Valid = false
		prev.Errors = append(prev.Errors, err.Error())
		return prev
	}
	prev.baseline = baseline
	if prev.ReviewToken, err = importReview(bundle, baseline); err != nil {
		prev.Valid = false
		prev.Errors = append(prev.Errors, err.Error())
		return prev
	}
	seen := map[[2]string]bool{}
	parentOf := map[string]string{}
	for _, rec := range bundle.Records {
		identity := [2]string{rec.EntityType, rec.EntityID}
		if seen[identity] || !isKnownNotesEntityType(rec.EntityType) || strings.TrimSpace(rec.EntityID) == "" || (!rec.Deleted && (len(rec.Payload) == 0 || unsupportedPayloadVersion(rec.Payload))) {
			prev.Valid = false
			prev.Errors = append(prev.Errors, "记录重复、缺少身份或版本不受支持 "+rec.EntityType)
			continue
		}
		seen[identity] = true
		if rec.Deleted {
			continue
		}
		if len(rec.Payload) == 0 || !json.Valid(rec.Payload) || bytes.TrimSpace(rec.Payload)[0] != '{' {
			prev.Valid = false
			prev.Errors = append(prev.Errors, fmt.Sprintf("记录 %s/%s JSON 已损坏", rec.EntityType, rec.EntityID))
			continue
		}
		switch rec.EntityType {
		case "note":
			prev.NoteCount++
			var p notePayload
			if json.Unmarshal(rec.Payload, &p) == nil {
				parentOf[rec.EntityID] = p.ParentID
			} else {
				prev.Valid = false
				prev.Errors = append(prev.Errors, "无法解析笔记 "+rec.EntityID)
			}
		case "revision":
			prev.RevisionCount++
		case "capture":
			prev.CaptureCount++
		case "saved_view":
			prev.ViewCount++
		case "reading":
			prev.ReadingCount++
		case "attachment":
			prev.AttachmentCount++
		}
	}

	if len(parentOf) > 0 {
		overlap := 0
		for id := range parentOf {
			if local[id] {
				overlap++
			}
		}
		if len(local) > 0 {
			prev.Warnings = append(prev.Warnings, fmt.Sprintf("按快照恢复将覆盖 %d 篇同标识笔记，移除 %d 篇本机独有笔记。请先导出本机知识库。", overlap, len(local)-overlap))
		}
	}
	// 检测目录树循环引用。
	for id, pid := range parentOf {
		seen := map[string]bool{id: true}
		cur := pid
		for cur != "" {
			if seen[cur] {
				prev.Valid = false
				prev.Errors = append(prev.Errors, fmt.Sprintf("目录树存在循环引用：%s", cur))
				break
			}
			seen[cur] = true
			cur = parentOf[cur]
		}
	}

	// 核验每个自足附件原件的长度与 SHA-256。
	prev.AssetBlobCount = len(bundle.Assets)
	files := map[string]bool{}
	for _, blob := range bundle.Assets {
		if blob.SHA256 == "" || files[blob.Filename] || blob.Filename == "" || strings.HasPrefix(blob.Filename, ".") || strings.ContainsAny(blob.Filename, `/\`) {
			prev.Valid = false
			prev.Errors = append(prev.Errors, "原件缺少校验和、名称无效或重复")
			continue
		}
		files[blob.Filename] = true
		if m.assetsDir != "" {
			dst := filepath.Join(m.assetsDir, blob.Filename)
			if info, e := os.Lstat(dst); e == nil {
				if !info.Mode().IsRegular() || info.Size() != blob.SizeBytes {
					prev.Valid = false
					prev.Errors = append(prev.Errors, "本机同名原件冲突 "+blob.Filename)
					continue
				}
				if data, e := os.ReadFile(dst); e != nil || SHA256Hex(data) != blob.SHA256 {
					prev.Valid = false
					prev.Errors = append(prev.Errors, "本机原件校验冲突 "+blob.Filename)
				}
			} else if !os.IsNotExist(e) {
				prev.Valid = false
				prev.Errors = append(prev.Errors, "无法检查本机原件 "+blob.Filename)
			}
		}
		if int64(len(blob.Data)) != blob.SizeBytes {
			prev.Valid = false
			prev.Errors = append(prev.Errors, fmt.Sprintf("附件 %s 长度校验失败", blob.Filename))
			continue
		}
		if blob.SHA256 != "" && !strings.EqualFold(SHA256Hex(blob.Data), blob.SHA256) {
			prev.Valid = false
			prev.Errors = append(prev.Errors, fmt.Sprintf("附件 %s SHA-256 校验失败", blob.Filename))
		}
	}
	for _, miss := range bundle.Manifest.MissingItems {
		prev.Warnings = append(prev.Warnings, miss.Reason)
	}
	return prev
}

// ImportKBPackage 预检通过后将知识库包导入本机（含原子落盘附件原件）；任何预检失败立即中止并保留原库完整。
func (m *Module) ImportKBPackage(ctx context.Context, bundle BackupBundle, includeCredentials bool) (syncer.RestoreResult, error) {
	return m.applyKBPackage(ctx, bundle, includeCredentials, "")
}

// applyKBPackage 接受 ctx（请求上下文）、bundle（待恢复包）、凭据开关和 review（HTTP 预检确认值）。
// 返回恢复统计及错误。进程内调用允许即时预检，用户确认则必须与同一包、本机版本同时匹配。
func (m *Module) applyKBPackage(ctx context.Context, bundle BackupBundle, includeCredentials bool, review string) (syncer.RestoreResult, error) {
	// 串行化导入及保护副本轮换。并发导入不能互相覆盖受保护的前一版本。
	m.importMu.Lock()
	defer m.importMu.Unlock()
	prev := m.PreviewKBPackage(bundle)
	if !prev.Valid {
		return syncer.RestoreResult{}, errors.New("知识库包预检失败：" + strings.Join(prev.Errors, "；"))
	}
	if review != "" && prev.ReviewToken != review {
		return syncer.RestoreResult{}, errors.New("本机数据或导入包已经变化，请重新预检")
	}
	if err := m.guardImport(ctx); err != nil {
		return syncer.RestoreResult{}, err
	}
	ad := NewNotesAdapter(m.st)
	ad.importBaseline = prev.baseline
	res, err := ad.RestoreBackupWithAssets(ctx, bundle, RestoreBackupOpts{
		ApplyOpts: syncer.ApplyOpts{IncludeCredentials: includeCredentials},
		AssetsDir: m.assetsDir,
	})
	if err == nil {
		m.changed("")
	}
	return res, err
}

// ExportStandardMarkdownZip 导出标准 Markdown ZIP 包：
// - 按目录树组织相对路径；
// - 支持 stripInternalMarkers 移除受控段落锚点注释；
// - 默认跳过加密/受保护笔记，绝不泄露密文或未授权明文。
func (m *Module) ExportStandardMarkdownZip(stripInternalMarkers bool) ([]byte, int, int, error) {
	all, err := m.st.ListNotesForExport()
	if err != nil {
		return nil, 0, 0, err
	}
	protection, err := m.st.EffectiveProtectionMap()
	if err != nil {
		return nil, 0, 0, err
	}
	referenced := map[string]bool{}
	byID := map[string]Note{}
	for _, n := range all {
		if n.DeletedAt == nil {
			byID[n.ID] = n
		}
	}
	sanitize := func(s string) string {
		s = strings.TrimSpace(s)
		if s == "" || s == "." || s == ".." {
			s = "无标题"
		}
		return strings.NewReplacer("/", "_", "\\", "_", ":", "_", "*", "_", "?", "_", "\"", "_", "<", "_", ">", "_", "|", "_").Replace(s)
	}
	relPath := func(n Note) string {
		var parts []string
		cur := n
		seen := map[string]bool{cur.ID: true}
		for i := 0; i < 16; i++ {
			parts = append(parts, sanitize(cur.Title))
			if cur.ParentID == "" || seen[cur.ParentID] {
				break
			}
			p, ok := byID[cur.ParentID]
			if !ok {
				break
			}
			seen[p.ID] = true
			cur = p
		}
		for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
			parts[i], parts[j] = parts[j], parts[i]
		}
		return strings.Join(parts, "/") + ".md"
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	usedNames := map[string]int{}
	exported := 0
	skippedLocked := 0

	for _, n := range all {
		if n.DeletedAt != nil {
			continue
		}
		if n.Locked || protection[n.ID].EffectiveLocked {
			skippedLocked++
			continue
		}
		name := relPath(n)
		for c := 1; usedNames[name] > 0; c++ {
			ext := filepath.Ext(name)
			name = fmt.Sprintf("%s_%d%s", strings.TrimSuffix(relPath(n), ext), c+1, ext)
		}
		usedNames[name]++

		// 仅携带实际导出的普通正文引用的原件。相对路径从当前 Markdown 目录计算，不暴露宿主路径。
		prefix := strings.Repeat("../", strings.Count(name, "/")) + "assets/"
		body := localAssetRe.ReplaceAllStringFunc(n.Content, func(link string) string {
			filename := path.Base(link)
			if !assetNameRe.MatchString(filename) || protectedAssetNameRe.MatchString(filename) {
				return link
			}
			referenced[filename] = true
			return prefix + filename
		})
		if stripInternalMarkers {
			body = publicReferenceText(StripAnchors(body))
		}
		w, err := zw.Create(name)
		if err != nil {
			_ = zw.Close()
			return nil, 0, 0, err
		}
		header := fmt.Sprintf("# %s\n\n", n.Title)
		if _, err := w.Write([]byte(header + body)); err != nil {
			_ = zw.Close()
			return nil, 0, 0, err
		}
		exported++
	}

	// 打包普通范围的本地附件（跳过受保护隔离副本）。
	if m.assetsDir != "" {
		if entries, err := os.ReadDir(m.assetsDir); err == nil {
			for _, ent := range entries {
				if !ent.Type().IsRegular() || !referenced[ent.Name()] || !assetNameRe.MatchString(ent.Name()) || protectedAssetNameRe.MatchString(ent.Name()) {
					continue
				}
				data, err := os.ReadFile(filepath.Join(m.assetsDir, ent.Name()))
				if err != nil {
					continue
				}
				if w, err := zw.Create("assets/" + ent.Name()); err == nil {
					_, _ = w.Write(data)
				}
			}
		}
	}

	if err := zw.Close(); err != nil {
		return nil, 0, 0, err
	}
	return buf.Bytes(), exported, skippedLocked, nil
}

// ---------------------------------------------------------------- HTTP handlers (Phase 7)

func (m *Module) handleExportKBPackage(w http.ResponseWriter, r *http.Request) {
	incCreds := r.URL.Query().Get("include_credentials") == "1"
	bundle, err := m.ExportKBPackage(r.Context(), incCreds)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="dashbord-notes-kb-%s.json"`, time.Now().Format("20060102-1504")))
	_ = json.NewEncoder(w).Encode(bundle)
}

func (m *Module) handlePreviewKBPackage(w http.ResponseWriter, r *http.Request) {
	var bundle BackupBundle
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<20)).Decode(&bundle); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("无法解析知识库包 JSON："+err.Error()))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, m.PreviewKBPackage(bundle))
}

func (m *Module) handleImportKBPackage(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ReviewToken        string       `json:"review_token"`
		Bundle             BackupBundle `json:"bundle"`
		IncludeCredentials bool         `json:"include_credentials,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<20)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("无法解析导入请求："+err.Error()))
		return
	}
	if in.ReviewToken == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请先预检知识库包"))
		return
	}
	res, err := m.applyKBPackage(r.Context(), in.Bundle, in.IncludeCredentials, in.ReviewToken)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"restored": res.Restored, "skipped": res.Skipped, "warnings": res.Warnings})
}

func (m *Module) handleExportStandardMarkdown(w http.ResponseWriter, r *http.Request) {
	strip := r.URL.Query().Get("strip_markers") != "0"
	data, exported, skippedLocked, err := m.ExportStandardMarkdownZip(strip)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("X-Notes-Exported", fmt.Sprintf("%d", exported))
	w.Header().Set("X-Notes-Skipped-Locked", fmt.Sprintf("%d", skippedLocked))
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="dashbord-notes-markdown-%s.zip"`, time.Now().Format("20060102")))
	_, _ = w.Write(data)
}
