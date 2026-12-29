// 手动导入前保留一份本机保护副本。副本绑定宿主主密钥，仅用于恢复事故，不进入同步或导出文件。
package notes

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/tp-life/workbench/syncer"
	"net/http"
	"os"
	"path/filepath"

	"github.com/tp-life/workbench/httpx"
)

// guardImport 为当前非空资料库生成保护副本，ctx 用于中止读取。返回序列化、加密或文件系统错误。
// 临时文件写完后才替换上一份保护副本，宿主没有加密能力时拒绝覆盖非空库，绝不降级保存明文。
func (m *Module) guardImport(ctx context.Context) error {
	var existing bool
	if err := m.st.db.QueryRow("SELECT EXISTS(SELECT 1 FROM notes_pages UNION ALL SELECT 1 FROM notes_views UNION ALL SELECT 1 FROM notes_attachments UNION ALL SELECT 1 FROM notes_captures UNION ALL SELECT 1 FROM notes_prefs UNION ALL SELECT 1 FROM notes_revisions UNION ALL SELECT 1 FROM notes_reading UNION ALL SELECT 1 FROM notes_diagrams UNION ALL SELECT 1 FROM notes_actions)").Scan(&existing); err != nil {
		return err
	}
	if !existing {
		return nil
	}
	cipher := m.st.wb.Cipher()
	if cipher == nil || m.assetsDir == "" {
		return errors.New("无法创建加密的导入前保护副本，已取消覆盖")
	}
	bundle, err := NewNotesAdapter(m.st).ExportBackup(ctx, BackupExportOpts{Purpose: PurposePreRestoreGuard, IncludeRevisions: true, IncludeAssets: true, AssetsDir: m.assetsDir})
	if err != nil {
		return err
	}
	data, err := json.Marshal(bundle)
	if err != nil {
		return err
	}
	sealed, err := cipher.Encrypt(string(data))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(m.assetsDir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(m.assetsDir, ".before-import-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err = file.WriteString(sealed); err != nil {
		return err
	}
	if err = file.Sync(); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(m.assetsDir, ".before-import.sealed"))
}

// handleImportGuard 向 w 下载最近一次手动覆盖前的知识库包，r 为经宿主认证的请求。无返回值。
// 仅处理固定的本机文件，解密失败不输出任何数据。用户可通过正常导入预检后选择恢复。
func (m *Module) handleImportGuard(w http.ResponseWriter, r *http.Request) {
	cipher := m.st.wb.Cipher()
	if cipher == nil || m.assetsDir == "" {
		http.NotFound(w, r)
		return
	}
	raw, err := os.ReadFile(filepath.Join(m.assetsDir, ".before-import.sealed"))
	if err != nil {
		httpx.WriteErr(w, 404, errors.New("没有可用的导入前副本"))
		return
	}
	plain, err := cipher.Decrypt(string(raw))
	if err != nil {
		httpx.WriteErr(w, 400, errors.New("导入前副本无法解密"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="notes-before-import.json"`)
	_, _ = w.Write([]byte(plain))
}

// importBaseline 读取 db（连接池或已取得写锁的事务）的便携实体版本，返回页面集合、版本摘要和读取错误。
// 仅扫描稳定主键和时间戳，不把十万篇正文读入内存。单条查询保证所有分支看到相同的 SQLite 快照。
// 字段长度编码避免自定义键中的分隔符混淆，派生索引、投递进度和本机缓存不影响导入确认。
func importBaseline(db interface {
	Query(string, ...any) (*sql.Rows, error)
}) (map[string]bool, string, error) {
	rows, err := db.Query(`SELECT 'page' AS kind,id AS identity,CAST(updated_at AS TEXT) AS version FROM notes_pages
 UNION ALL SELECT 'view',id,CAST(updated_at AS TEXT) FROM notes_views
 UNION ALL SELECT 'pref',json_array(key,platform),CAST(updated_at AS TEXT) FROM notes_prefs
 UNION ALL SELECT 'reading',entity_id,CAST(updated_at AS TEXT) FROM notes_reading
 UNION ALL SELECT 'diagram',id,CAST(updated_at AS TEXT) FROM notes_diagrams
 UNION ALL SELECT 'revision',id,CAST(created_at AS TEXT) FROM notes_revisions
 UNION ALL SELECT 'capture',id,CAST(updated_at AS TEXT) FROM notes_captures
 UNION ALL SELECT 'action',id,CAST(updated_at AS TEXT) FROM notes_actions
 UNION ALL SELECT 'attachment',id,CAST(updated_at AS TEXT) FROM notes_attachments
 ORDER BY 1,2`)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	pages := map[string]bool{}
	h := sha256.New()
	for rows.Next() {
		var kind, id, version string
		if err := rows.Scan(&kind, &id, &version); err != nil {
			return nil, "", err
		}
		if kind == "page" {
			pages[id] = true
		}
		fmt.Fprintf(h, "%d:%s%d:%s%d:%s", len(kind), kind, len(id), id, len(version), version)
	}
	return pages, hex.EncodeToString(h.Sum(nil)), rows.Err()
}

// importReview 将 bundle（当前完整包）的清单、记录、文件身份和 baseline（本机版本摘要）绑定。
// 返回供本次确认的校验值和序列化错误。原件字节另行按 SHA-256 核对，避免重复编码大文件。
func importReview(bundle BackupBundle, baseline string) (string, error) {
	bundle.Assets = append([]BackupAssetBlob(nil), bundle.Assets...)
	for i := range bundle.Assets {
		bundle.Assets[i].Data = nil
	}
	return syncer.CanonicalHash([]any{baseline, bundle})
}
