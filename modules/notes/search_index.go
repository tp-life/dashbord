// 笔记搜索投影只保存可再生的词项和页面标识，正文与权限始终以当前主库为准。
package notes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/tp-life/workbench/httpx"
	wbmodule "github.com/tp-life/workbench/module"
)

// searchMigration 返回目录索引、失效日志与缓存迁移。无参数，无错误返回。
// 变更序号和库标识是本机投影的事务性失效标记，不是用户数据，不进入同步或模块备份。
// 触发器与页面修改同事务提交，覆盖本地、批量、同步、恢复和物理删除。每页仅留最后一次失效。
// 词表放在 CacheUpSQL，缺少独立缓存库的宿主使用同库事务，缺少 FTS5 时保留原文检索。
func searchMigration() wbmodule.Migration {
	m := wbmodule.Migration{Version: 6, UpSQL: `
CREATE INDEX IF NOT EXISTS idx_notes_tree_page ON notes_pages(deleted_at,parent_id,pinned DESC,sort_order,updated_at DESC,id);
CREATE INDEX IF NOT EXISTS idx_notes_overview_page ON notes_pages(deleted_at,pinned DESC,updated_at DESC,id);
CREATE INDEX IF NOT EXISTS idx_notes_search_excluded ON notes_pages(id) WHERE ai_exclude<>0;
CREATE INDEX IF NOT EXISTS idx_notes_hidden_search ON notes_pages(id) WHERE lock_iter>0 OR deleted_at IS NOT NULL;
CREATE TABLE IF NOT EXISTS notes_search_source (id INTEGER PRIMARY KEY, token TEXT NOT NULL);
INSERT OR IGNORE INTO notes_search_source VALUES (1,hex(randomblob(16)));
CREATE TABLE IF NOT EXISTS notes_search_changes (seq INTEGER PRIMARY KEY AUTOINCREMENT, note_id TEXT UNIQUE NOT NULL);
CREATE TRIGGER IF NOT EXISTS notes_search_insert AFTER INSERT ON notes_pages BEGIN
 DELETE FROM notes_search_changes WHERE note_id=NEW.id;
 INSERT INTO notes_search_changes(note_id) VALUES(NEW.id);
END;
CREATE TRIGGER IF NOT EXISTS notes_search_update AFTER UPDATE OF parent_id,title,content,tags_json,lock_iter,deleted_at ON notes_pages BEGIN
 DELETE FROM notes_search_changes WHERE note_id=NEW.id;
 INSERT INTO notes_search_changes(note_id) VALUES(NEW.id);
END;
CREATE TRIGGER IF NOT EXISTS notes_search_delete AFTER DELETE ON notes_pages BEGIN
 DELETE FROM notes_search_changes WHERE note_id=OLD.id;
 INSERT INTO notes_search_changes(note_id) VALUES(OLD.id);
END;`}
	// 按宿主实际链接的 SQLite 驱动探测，避免不支持该扩展时迁移阻止整个模块启动。
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return m
	}
	defer db.Close()
	var enabled int
	if db.QueryRow("SELECT sqlite_compileoption_used('ENABLE_FTS5')").Scan(&enabled) == nil && enabled == 1 {
		m.CacheUpSQL = `
CREATE TABLE IF NOT EXISTS notes_search_state (id INTEGER PRIMARY KEY, source TEXT NOT NULL, seq INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS notes_search_docs (rowid INTEGER PRIMARY KEY, note_id TEXT NOT NULL UNIQUE);
CREATE VIRTUAL TABLE IF NOT EXISTS notes_search_fts USING fts5(terms,content='',contentless_delete=1,tokenize='trigram case_sensitive 1');
`
	}
	return m
}

// searchWriter 串行化投影写入。宿主可以反复实例化 Store，不能只锁某个 Store 实例。
// 单写者等待可被上游取消，读取结果后即释放，不阻塞后续正文核验。
var searchWriter = make(chan struct{}, 1)

// searchText 将原文（string）转为大小写折叠的字符流（string），不产生异常。
// 每个字符两侧追加分隔符，使一个汉字和两个汉字也拥有完整三元组，代码标点和空格仍保留。
func searchText(raw string) string {
	var b strings.Builder
	b.Grow(len(raw) + utf8.RuneCountInString(raw) + 1)
	b.WriteByte(1)
	for _, r := range strings.ToLower(raw) {
		b.WriteRune(r)
		b.WriteByte(1)
	}
	return b.String()
}

// warmSearchIndex 为已有笔记库在宿主后台补齐索引。ctx 由模块的停止信号取消，返回数据库或取消错误。
// 空库与不支持 FTS 的宿主无需建索引。复用检索写锁和事务水位，前台已完成构建时只读水位即可返回。
// 全局聚合搜索有较短的超时，不能把首建工作绑定在某一次搜索请求上，否则大库的每次输入都会中断首建。
func (s *Store) warmSearchIndex(ctx context.Context) error {
	if s.wb == nil || s.wb.CacheDB() == nil {
		return nil
	}
	var available bool
	if err := s.wb.DB().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM notes_pages WHERE deleted_at IS NULL)`).Scan(&available); err != nil || !available {
		return err
	}
	cache := s.wb.CacheDB()
	if err := cache.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='notes_search_fts' AND type='table')`).Scan(&available); err != nil || !available {
		return err
	}
	select {
	case searchWriter <- struct{}{}:
		defer func() { <-searchWriter }()
	case <-ctx.Done():
		return ctx.Err()
	}
	return s.refreshSearch(ctx, cache, false)
}

// searchCandidates 按解析后的必要条件（ParsedNoteQuery）返回候选 ID 的 JSON 数组、是否实际使用索引及错误。
// ctx 用于取消等待和 SQLite 读写。force 表示用户显式请求全量重建。正常查询遇到索引不可用时由调用方退回原文核验。
func (s *Store) searchCandidates(ctx context.Context, pq ParsedNoteQuery, force bool) (string, bool, error) {
	terms := append(append(append([]string{}, pq.Terms...), pq.Phrases...), pq.TitleTerms...)
	if len(terms) == 0 && !force {
		return "", false, nil
	}
	if s.wb == nil {
		return "", false, errors.New("当前宿主没有笔记索引库")
	}
	select {
	case searchWriter <- struct{}{}:
		defer func() { <-searchWriter }()
	case <-ctx.Done():
		return "", false, ctx.Err()
	}
	db := s.wb.CacheDB()
	if err := s.refreshSearch(ctx, db, force); err != nil {
		return "", false, err
	}
	if force {
		return "", true, nil
	}
	// 表达式只由转义后的短语组成，用户输入不能引入 FTS 运算符或列限定。
	for i, t := range terms {
		terms[i] = `"` + strings.ReplaceAll(searchText(t), `"`, `""`) + `"`
	}
	rows, err := db.QueryContext(ctx, `SELECT note_id FROM notes_search_docs WHERE rowid IN (SELECT rowid FROM notes_search_fts WHERE notes_search_fts MATCH ?)`, strings.Join(terms, " AND "))
	if err != nil {
		return "", false, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return "", false, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return "", false, err
	}
	raw, err := json.Marshal(ids)
	return string(raw), true, err
}

// refreshSearch 将主库变更投影到 cache（*sql.DB），force 为 true 时强制重建，ctx 控制取消。
// 返回数据库或取消错误。先读取已提交的最大序号，写入完成后与词表一道提交水位，
// 两库之间若发生并发修改，后续序号仍然大于水位，下一次查询会补齐，不会遗漏变更。
func (s *Store) refreshSearch(ctx context.Context, cache *sql.DB, force bool) error {
	var token string
	var latest int64
	if err := s.wb.DB().QueryRowContext(ctx, `SELECT token,COALESCE((SELECT MAX(seq) FROM notes_search_changes),0) FROM notes_search_source WHERE id=1`).Scan(&token, &latest); err != nil {
		return err
	}
	var oldToken string
	var seq int64
	err := cache.QueryRowContext(ctx, `SELECT source,seq FROM notes_search_state WHERE id=1`).Scan(&oldToken, &seq)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	full := force || oldToken != token || latest < seq
	if !full && latest == seq {
		return nil
	}
	tx, err := cache.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if full {
		if _, err = tx.ExecContext(ctx, `DELETE FROM notes_search_fts;DELETE FROM notes_search_docs;`); err != nil {
			return err
		}
	}
	// 当宿主仅提供一个连接时必须复用缓存事务，禁止持有写事务再向同一连接池借读连接。
	var src interface {
		QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	} = s.wb.DB()
	if cache == s.wb.DB() {
		src = tx
	}
	selected := `SELECT id FROM notes_pages`
	var args []any
	if !full {
		// 锁定、移动或删除父节点也会影响后代。UNION 自动去重，脏数据成环也可收敛。
		selected = `SELECT note_id FROM notes_search_changes WHERE seq>? UNION SELECT p.id FROM notes_pages p JOIN changed c ON p.parent_id=c.id`
		args = append(args, seq)
	}
	rows, err := src.QueryContext(ctx, `WITH RECURSIVE changed(id) AS (`+selected+`),
 hidden(id) AS (SELECT id FROM notes_pages WHERE lock_iter>0 OR deleted_at IS NOT NULL UNION SELECT p.id FROM notes_pages p JOIN hidden h ON p.parent_id=h.id)
 SELECT c.id,p.id IS NOT NULL AND p.deleted_at IS NULL,COALESCE(p.title,''),
 CASE WHEN h.id IS NULL THEN COALESCE(p.tags_json,'') ELSE '' END,
 CASE WHEN h.id IS NULL THEN COALESCE(p.content,'') ELSE '' END
 FROM changed c LEFT JOIN notes_pages p ON p.id=c.id LEFT JOIN hidden h ON h.id=c.id`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	insert, err := tx.PrepareContext(ctx, `INSERT INTO notes_search_fts(rowid,terms) VALUES(?,?)`)
	if err != nil {
		return err
	}
	defer insert.Close()
	doc, err := tx.PrepareContext(ctx, `INSERT INTO notes_search_docs(note_id) VALUES(?)`)
	if err != nil {
		return err
	}
	defer doc.Close()
	for rows.Next() {
		var id, title, tags, body string
		var active bool
		if err := rows.Scan(&id, &active, &title, &tags, &body); err != nil {
			return err
		}
		if !full {
			if _, err := tx.ExecContext(ctx, `DELETE FROM notes_search_fts WHERE rowid=(SELECT rowid FROM notes_search_docs WHERE note_id=?)`, id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM notes_search_docs WHERE note_id=?`, id); err != nil {
				return err
			}
		}
		if !active {
			continue
		}
		res, err := doc.ExecContext(ctx, id)
		if err != nil {
			return err
		}
		rid, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := insert.ExecContext(ctx, rid, searchText(title+"\n"+strings.Join(parseTagsJSON(tags), " ")+"\n"+body)); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO notes_search_state VALUES(1,?,?)`, token, latest); err != nil {
		return err
	}
	return tx.Commit()
}

// handleRebuildSearch 接收 HTTP 请求 r，向 w 写入重建结果，无返回值。失败保留原索引，普通搜索仍可降级。
func (m *Module) handleRebuildSearch(w http.ResponseWriter, r *http.Request) {
	if _, _, err := m.st.searchCandidates(r.Context(), ParsedNoteQuery{}, true); err != nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ready": true})
}
