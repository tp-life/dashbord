// 本模块的待投递表只保存本机尚未交给宿主的同步键，不包含任何正文、密钥或路径。
// 这些运行状态不参与同步与备份。真正的同步基线、时钟及跨端合并仍由宿主公开接口管理。
package notes

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"

	wbmodule "github.com/tp-life/workbench/module"
)

// deliveryMigration 无参生成 v8 迁移，无外部依赖或错误。所有标识均来自固定白名单。
// SQLite 触发器与用户写入同事务，覆盖批量、崩溃、级联和回滚。每次覆盖分配新序号，旧回执不能删除新写入。
// 通过单写者事务的临时标记区分远端写入；标记在同一事务中撤销，其他连接永远观察不到抑制状态。
func deliveryMigration() wbmodule.Migration {
	var ddl strings.Builder
	ddl.WriteString(`
 CREATE TABLE IF NOT EXISTS notes_delivery (
  seq INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL, entity TEXT NOT NULL, deleted INTEGER NOT NULL,
  UNIQUE(kind,entity)
 );
 CREATE TABLE IF NOT EXISTS notes_remote_write (id INTEGER PRIMARY KEY CHECK(id=1));
 `)
	for _, t := range []struct{ table, kind, key, columns string }{
		{"notes_pages", "note", "@.id", "parent_id,title,icon,content,pinned,sort_order,ai_exclude,lock_iter,lock_salt,lock_data,lock_aad,deleted_at,trash_batch,trash_device,tags_json"},
		{"notes_diagrams", "note_diagram", "@.id", ""},
		{"notes_revisions", "revision", "@.id", ""},
		{"notes_reading", "reading", "@.entity_id", ""},
		{"notes_views", "saved_view", "@.id", ""},
		{"notes_prefs", "note_pref", "@.key||':'||@.platform", ""},
		{"notes_captures", "capture", "@.id", ""},
		{"notes_actions", "capture_action", "@.id", ""},
		{"notes_attachments", "attachment", "@.id", "note_id,filename,original_name,kind,mime_type,size_bytes,sha256,protection_scope,external_url"},
	} {
		for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
			event, ref, deleted := op, "NEW", 0
			if op == "DELETE" {
				ref, deleted = "OLD", 1
			}
			if op == "UPDATE" && t.columns != "" {
				event += " OF " + t.columns
			}
			key := strings.ReplaceAll(t.key, "@", ref)
			fmt.Fprintf(&ddl, `
   CREATE TRIGGER IF NOT EXISTS notes_delivery_%s_%s AFTER %s ON %s
   WHEN NOT EXISTS (SELECT 1 FROM notes_remote_write) BEGIN
    DELETE FROM notes_delivery WHERE kind='%s' AND entity=%s;
    INSERT INTO notes_delivery(kind,entity,deleted) VALUES('%s',%s,%d);
   END;
   `, t.kind, op, event, t.table, t.kind, key, t.kind, key, deleted)
		}
	}
	return wbmodule.Migration{Version: 8, UpSQL: ddl.String()}
}

// remoteExec 执行远端或快照的单条写操作，query 为固定 SQL，args 为绑定参数。返回 SQL 结果和事务错误。
// 恢复时直接复用外层事务，旧数据库没有 v8 触发器时保持原行为，不在运行时修改表结构。
func (s *Store) remoteExec(query string, args ...any) (sql.Result, error) {
	if _, ok := s.db.(restoreDB); ok {
		return s.db.Exec(query, args...)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	guarded, err := beginRemoteWrite(tx)
	if err != nil {
		return nil, err
	}
	result, err := tx.Exec(query, args...)
	if err != nil {
		return nil, err
	}
	if guarded {
		if _, err = tx.Exec("DELETE FROM notes_remote_write"); err != nil {
			return nil, err
		}
	}
	return result, tx.Commit()
}

// beginRemoteWrite 在 tx（写事务）中设置远端标记。返回是否已安装 v8 及执行错误，调用方负责清除后提交或回滚。
func beginRemoteWrite(tx *sql.Tx) (bool, error) {
	_, err := tx.Exec("INSERT INTO notes_remote_write(id) VALUES(1)")
	if isMissingTableErr(err) {
		return false, nil
	}
	return err == nil, err
}

// 同一工作区可能有多个仓储包装器。仅序列化短暂的本机回执交接，不在锁内进行网络同步。
var deliveryMu sync.Mutex

// deliverChange 按 kind、id（实体类型及稳定键）交接变更。deleted 是旧库的墓碑提示，retry 表示仅重试未确认项。
// 返回宿主或数据库错误。交接失败时保留原序号，崩溃后最多重复登记同一身份，不会重放旧版正文。
func (s *Store) deliverChange(kind, id string, deleted, retry bool) error {
	deliveryMu.Lock()
	defer deliveryMu.Unlock()
	var seq int64
	err := s.db.QueryRow("SELECT seq,deleted FROM notes_delivery WHERE kind=? AND entity=?", kind, id).Scan(&seq, &deleted)
	if err != nil && !isMissingTableErr(err) && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if seq == 0 && retry {
		return nil
	}
	if kind == "revision" {
		ns, e := s.GetNotesSettings()
		if e != nil {
			return e
		}
		if !ns.SyncRevisions {
			// 关闭时不产生墓碑，重新开启后由全量内容对账恢复仍然存在的修订。
			if seq != 0 {
				_, e = s.db.Exec("DELETE FROM notes_delivery WHERE seq=?", seq)
			}
			return e
		}
	}
	if err = s.wb.RecordSyncChange(SyncModNotes, kind, id, deleted); err != nil {
		return err
	}
	if seq != 0 {
		_, err = s.db.Exec("DELETE FROM notes_delivery WHERE seq=?", seq)
	}
	return err
}

// retryDelivery 无参重试未确认项，返回首个错误。先读完并关闭游标再交接，防止单连接库被自身游标阻塞。
// 启动时先于同步执行，运行中定时重试，避免等待下一次用户编辑。每次只处理当前快照，避免繁忙时无限循环。
func (s *Store) retryDelivery() error {
	rows, err := s.db.Query("SELECT kind,entity FROM notes_delivery ORDER BY seq")
	if isMissingTableErr(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var keys [][2]string
	for rows.Next() {
		var k [2]string
		if err := rows.Scan(&k[0], &k[1]); err != nil {
			rows.Close()
			return err
		}
		keys = append(keys, k)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	for _, k := range keys {
		if err := s.deliverChange(k[0], k[1], false, true); err != nil {
			return err
		}
	}
	return nil
}
