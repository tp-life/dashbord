// 原件管理采用按需引用检查，普通清单无需解压全部历史。审计结果仅回传本机，不持久化或同步。
package notes

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/syncer"
)

// assetReferences 为 id（附件标识）查找现有、回收站、历史及密文登记引用，返回统计或读取错误。
// 不解密笔记，不返回历史正文或受保护标题，未登记的密文始终按不确定处理。ctx 用于中断长历史扫描。
func (s *Store) assetReferences(ctx context.Context, id string) (map[string]int, error) {
	a, err := s.GetAttachment(id)
	if err != nil {
		return nil, err
	}
	if a.Filename == "" {
		return nil, errors.New("外部链接没有受管原件")
	}
	result := map[string]int{"current": 0, "trash": 0, "history": 0, "unknown": 0}
	var current, trash int
	err = s.db.QueryRow("SELECT COUNT(*) FILTER(WHERE deleted_at IS NULL),COUNT(*) FILTER(WHERE deleted_at IS NOT NULL) FROM notes_pages WHERE lock_iter=0 AND instr(content,?)>0", localAssetPrefix+a.Filename).Scan(&current, &trash)
	if err != nil {
		return nil, err
	}
	result["current"], result["trash"] = current, trash
	known, err := s.sealedAssets()
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT 'history',content_gz,sealed FROM notes_revisions
 UNION ALL SELECT CASE WHEN deleted_at IS NULL THEN 'current' ELSE 'trash' END,NULL,lock_data FROM notes_pages WHERE lock_iter>0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind string
		var gz, sealed []byte
		if err := rows.Scan(&kind, &gz, &sealed); err != nil {
			return nil, err
		}
		if len(sealed) > 0 {
			names, ok := known[sealedHash(sealed)]
			if !ok {
				result["unknown"]++
				continue
			}
			if strings.Contains(","+names+",", ","+a.Filename+",") {
				result[kind]++
			}
		} else {
			body, err := gunzipBytes(gz)
			if err != nil {
				return nil, err
			}
			if strings.Contains(body, localAssetPrefix+a.Filename) {
				result[kind]++
			}
		}
	}
	return result, rows.Err()
}

// handleAssetReferences 读取 r（HTTP 请求）对应附件的引用，向 w 写入计数或错误，无返回值。
func (m *Module) handleAssetReferences(w http.ResponseWriter, r *http.Request) {
	result, err := m.st.assetReferences(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, 400, err)
		return
	}
	httpx.WriteJSON(w, 200, result)
}

// handleBlobEstimate 在启用原件通道前以 r 的上下文校验模块开关、密钥、配额与本机候选。
// 向 w 写入按保护范围去重的上限估计或错误，无返回值。不读取第三方地址，不在预检时上传。
func (m *Module) handleBlobEstimate(w http.ResponseWriter, r *http.Request) {
	if m.blobOpen == nil {
		httpx.WriteErr(w, 400, errors.New("当前宿主没有配置附件同步通道"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	store, err := m.blobOpen(ctx, SyncModNotes)
	if err != nil {
		httpx.WriteErr(w, 400, err)
		return
	}
	cfg, err := m.st.wb.GetSyncSettings()
	if err != nil {
		httpx.WriteErr(w, 400, err)
		return
	}
	usage, err := syncer.ComputeUsage(ctx, store.Backend(), cfg.QuotaMB)
	if err != nil {
		httpx.WriteErr(w, 400, err)
		return
	}
	report, err := m.st.AuditAttachments(m.assetsDir, "all")
	if err != nil {
		httpx.WriteErr(w, 500, err)
		return
	}
	var size int64
	seen := map[string]bool{}
	for _, a := range report.Items {
		prefix, err := blobPrefix(a)
		if err != nil || !a.LocalPresent || a.BlobSynced || seen[prefix] {
			continue
		}
		size += a.SizeBytes
		seen[prefix] = true
	}
	httpx.WriteJSON(w, 200, map[string]any{"count": len(seen), "bytes": size, "free": max(int64(0), usage.QuotaBytes-usage.TotalBytes)})
}
