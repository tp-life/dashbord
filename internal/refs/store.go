// Package refs 管理宿主双向引用。可再生索引仅在本机 cache.db 保存，不参加同步或备份。
// 项目相关的来源由所有者按请求解析，不将名称或上次授权写入缓存。
package refs

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"time"

	"dashbord/internal/search"
	"dashbord/internal/store"
)

// IndexVersion 升级后重建旧索引，移除日程、素材、部署等已由所有者在线提供的关系。
const IndexVersion = "2"

// Edge represents one directed explicit cross-module reference.
type Edge struct {
	Src      search.EntityRef
	Dst      search.EntityRef
	Relation string
	Context  string
}

// RelatedItem is a resolved inbound or outbound entity returned by GET /api/refs.
type RelatedItem struct {
	Entity   search.EntityRef `json:"entity"`
	Relation string           `json:"relation"`
	Title    string           `json:"title"`
	Subtitle string           `json:"subtitle,omitempty"`
	Context  string           `json:"context,omitempty"`
	Locked   bool             `json:"locked,omitempty"`
	Missing  bool             `json:"missing,omitempty"`
	Link     search.UiLink    `json:"link"`
}

// RelatedResponse is returned by GET /api/refs and workbench.backlinks.v1.
type RelatedResponse struct {
	Entity   search.EntityRef `json:"entity"`
	Inbound  []RelatedItem    `json:"inbound"`
	Outbound []RelatedItem    `json:"outbound"`
}

// CapabilityReq is the input for workbench.backlinks.v1.
type CapabilityReq struct {
	Module string `json:"module" jsonschema:"required,description=Module ID of the entity (e.g. notes, projects, schedule, books, collect, codelab, practice, warnings, market, assets, deploy)"`
	Type   string `json:"type" jsonschema:"required,description=Entity subtype within the module (e.g. note, project, task, event, todo, book, item, card, repo, warning, symbol)"`
	ID     string `json:"id" jsonschema:"required,description=Entity primary ID"`
}

// Stats reports the current state of the local entity_refs cache.
type Stats struct {
	IndexVersion string `json:"index_version"`
	EdgeCount    int    `json:"edge_count"`
	LastRebuild  string `json:"last_rebuild,omitempty"`
}

// Index 维护本机索引。可选读取器由组合根在启动前装配，查询时不复用其他请求的结果。
type Index struct {
	read   referenceReader
	lookup ownerLookup
	st     *store.Store
	mu     sync.Mutex
}

func NewIndex(st *store.Store) *Index {
	return &Index{st: st}
}

func (idx *Index) NeedsRebuild(ctx context.Context) bool {
	cdb := idx.st.CacheDB()
	if cdb == nil {
		return false
	}
	var ver string
	err := cdb.QueryRowContext(ctx, `SELECT value FROM entity_refs_meta WHERE key = 'index_version'`).Scan(&ver)
	return err != nil || ver != IndexVersion
}

func (idx *Index) Stats(ctx context.Context) Stats {
	cdb := idx.st.CacheDB()
	if cdb == nil {
		return Stats{}
	}
	var out Stats
	_ = cdb.QueryRowContext(ctx, `SELECT value FROM entity_refs_meta WHERE key = 'index_version'`).Scan(&out.IndexVersion)
	_ = cdb.QueryRowContext(ctx, `SELECT value FROM entity_refs_meta WHERE key = 'last_full_rebuild_at'`).Scan(&out.LastRebuild)
	_ = cdb.QueryRowContext(ctx, `SELECT COUNT(*) FROM entity_refs`).Scan(&out.EdgeCount)
	return out
}

// RebuildAll 接收 ctx（context.Context），返回持久化的缓存边数量或事务错误。
// 先获取可重建来源，再持锁替换缓存与版本，避免调用来源时占用缓存连接。在线解析的关联不计入数量。
func (idx *Index) RebuildAll(ctx context.Context) (int, error) {
	cdb := idx.st.CacheDB()
	if cdb == nil {
		return 0, nil
	}
	edges := idx.extractAll(ctx)
	idx.mu.Lock()
	defer idx.mu.Unlock()

	tx, err := cdb.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM entity_refs`); err != nil {
		return 0, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	stmt, err := tx.PrepareContext(ctx, `
		INSERT OR REPLACE INTO entity_refs
			(src_module, src_type, src_id, dst_module, dst_type, dst_id, relation, context, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	for _, e := range edges {
		if e.Src.ID == "" || e.Dst.ID == "" {
			continue
		}
		if _, err := stmt.ExecContext(ctx,
			e.Src.Module, e.Src.Type, e.Src.ID,
			e.Dst.Module, e.Dst.Type, e.Dst.ID,
			e.Relation, e.Context, now); err != nil {
			return 0, err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO entity_refs_meta(key, value) VALUES ('index_version', ?)`, IndexVersion); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO entity_refs_meta(key, value) VALUES ('last_full_rebuild_at', ?)`, now); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(edges), nil
}

// RebuildModule refreshes all edges whose src_module == moduleID.
func (idx *Index) RebuildModule(ctx context.Context, moduleID string) error {
	cdb := idx.st.CacheDB()
	if cdb == nil {
		return nil
	}
	edges := idx.extractForModule(ctx, moduleID)
	idx.mu.Lock()
	defer idx.mu.Unlock()

	tx, err := cdb.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM entity_refs WHERE src_module = ?`, moduleID); err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	stmt, err := tx.PrepareContext(ctx, `
		INSERT OR REPLACE INTO entity_refs
			(src_module, src_type, src_id, dst_module, dst_type, dst_id, relation, context, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, e := range edges {
		if e.Src.ID == "" || e.Dst.ID == "" {
			continue
		}
		if _, err := stmt.ExecContext(ctx,
			e.Src.Module, e.Src.Type, e.Src.ID,
			e.Dst.Module, e.Dst.Type, e.Dst.ID,
			e.Relation, e.Context, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UpdateNoteEmbeds replaces embed edges originating from one unlocked note (from notes.refs_changed).
func (idx *Index) UpdateNoteEmbeds(ctx context.Context, noteID string, refs map[string][]string) error {
	cdb := idx.st.CacheDB()
	if cdb == nil || noteID == "" {
		return nil
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()

	tx, err := cdb.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM entity_refs WHERE src_module = 'notes' AND src_type = 'note' AND src_id = ? AND relation = 'embed'`, noteID); err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	for kind, ids := range refs {
		dstMod, dstType := mapEmbedKind(kind)
		if dstMod == "" {
			continue
		}
		for _, dstID := range ids {
			if strings.TrimSpace(dstID) == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT OR REPLACE INTO entity_refs
					(src_module, src_type, src_id, dst_module, dst_type, dst_id, relation, context, updated_at)
				VALUES ('notes', 'note', ?, ?, ?, ?, 'embed', '', ?)`,
				noteID, dstMod, dstType, dstID, now); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// DeleteEntity removes all inbound and outbound edges referencing a purged entity.
func (idx *Index) DeleteEntity(ctx context.Context, ref search.EntityRef) error {
	cdb := idx.st.CacheDB()
	if cdb == nil || ref.ID == "" {
		return nil
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	_, err := cdb.ExecContext(ctx, `
		DELETE FROM entity_refs
		WHERE (src_module = ? AND src_type = ? AND src_id = ?)
		   OR (dst_module = ? AND dst_type = ? AND dst_id = ?)`,
		ref.Module, ref.Type, ref.ID,
		ref.Module, ref.Type, ref.ID)
	return err
}

func mapEmbedKind(kind string) (string, string) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "collect":
		return "collect", "item"
	case "warning":
		return "warnings", "warning"
	case "market":
		return "market", "symbol"
	case "book":
		return "books", "book"
	case "codelab":
		return "codelab", "repo"
	case "project":
		return "projects", "project"
	case "schedule":
		return "schedule", "event"
	case "asset":
		return "assets", "item"
	default:
		return "", ""
	}
}

// extractAll 接收 ctx（context.Context），返回允许持久化的索引边，缺席的来源跳过，无外部错误。
// 即时解析的来源不参与定时重建，防止缓存恢复过期授权。
func (idx *Index) extractAll(ctx context.Context) []Edge {
	mods := []string{"notes", "practice", "collect"}
	var all []Edge
	for _, m := range mods {
		all = append(all, idx.extractForModule(ctx, m)...)
	}
	return all
}

// extractForModule 接收查询上下文和来源模块标识，返回索引边。未知来源或所有者不可用时返回空集合。
func (idx *Index) extractForModule(ctx context.Context, moduleID string) []Edge {
	db := idx.st.DB()
	if db == nil {
		return nil
	}
	var out []Edge
	switch moduleID {
	case "notes":
		// 1. Note-to-note wikilinks (notes_links only indexes unlocked notes).
		if rows, err := db.QueryContext(ctx, `SELECT src_id, dst_id FROM notes_links`); err == nil {
			defer rows.Close()
			for rows.Next() {
				var src, dst string
				if rows.Scan(&src, &dst) == nil && src != "" && dst != "" {
					out = append(out, Edge{
						Src:      search.EntityRef{Module: "notes", Type: "note", ID: src},
						Dst:      search.EntityRef{Module: "notes", Type: "note", ID: dst},
						Relation: "wikilink",
					})
				}
			}
		}
		// 2. Embedded warnings in notes.
		if rows, err := db.QueryContext(ctx, `SELECT note_id, warning_id FROM warning_note_refs`); err == nil {
			defer rows.Close()
			for rows.Next() {
				var nid, wid string
				if rows.Scan(&nid, &wid) == nil && nid != "" && wid != "" {
					out = append(out, Edge{
						Src:      search.EntityRef{Module: "notes", Type: "note", ID: nid},
						Dst:      search.EntityRef{Module: "warnings", Type: "warning", ID: wid},
						Relation: "embed",
					})
				}
			}
		}
		// 3. Embedded collect items in notes (kind != 'derived').
		if rows, err := db.QueryContext(ctx, `SELECT note_id, item_id FROM collect_note_links WHERE kind != 'derived'`); err == nil {
			defer rows.Close()
			for rows.Next() {
				var nid, cid string
				if rows.Scan(&nid, &cid) == nil && nid != "" && cid != "" {
					out = append(out, Edge{
						Src:      search.EntityRef{Module: "notes", Type: "note", ID: nid},
						Dst:      search.EntityRef{Module: "collect", Type: "item", ID: cid},
						Relation: "embed",
					})
				}
			}
		}

	case "collect":
		if rows, err := db.QueryContext(ctx, `SELECT item_id, note_id FROM collect_note_links WHERE kind = 'derived'`); err == nil {
			defer rows.Close()
			for rows.Next() {
				var cid, nid string
				if rows.Scan(&cid, &nid) == nil && cid != "" && nid != "" {
					out = append(out, Edge{
						Src:      search.EntityRef{Module: "collect", Type: "item", ID: cid},
						Dst:      search.EntityRef{Module: "notes", Type: "note", ID: nid},
						Relation: "derived_note",
					})
				}
			}
		}

	case "practice":
		if rows, err := db.QueryContext(ctx, `SELECT id, source_kind, source_id FROM practice_cards WHERE source_id != ''`); err == nil {
			defer rows.Close()
			for rows.Next() {
				var cid, kind, sid string
				if rows.Scan(&cid, &kind, &sid) == nil && sid != "" {
					dstMod, dstType := mapPracticeSource(kind)
					if dstMod != "" {
						out = append(out, Edge{
							Src:      search.EntityRef{Module: "practice", Type: "card", ID: cid},
							Dst:      search.EntityRef{Module: dstMod, Type: dstType, ID: sid},
							Relation: "source",
						})
					}
				}
			}
		}

	}
	return out
}

func mapPracticeSource(kind string) (string, string) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "note":
		return "notes", "note"
	case "rss", "video":
		return "rss", "article"
	case "book":
		return "books", "book"
	case "codelab":
		return "codelab", "repo"
	case "collect":
		return "collect", "item"
	default:
		return "", ""
	}
}

// QueryRelated 接受上下文与实体标识，返回普通面板可见的双向关联，数据库故障返回错误。
func (idx *Index) QueryRelated(ctx context.Context, ref search.EntityRef) (RelatedResponse, error) {
	return idx.queryRelated(ctx, ref, false)
}

// queryRelated 接收上下文、当前实体及是否供助手使用的标志，返回双向关联，查询或迭代失败则返回错误。
// 缓存为可重建的只读快照，无需持锁或事务。先读完两个方向并释放单连接，再请求所有者解析，避免重入阻塞。
func (idx *Index) queryRelated(ctx context.Context, ref search.EntityRef, forAI bool) (RelatedResponse, error) {
	res := RelatedResponse{
		Entity:   ref,
		Inbound:  []RelatedItem{},
		Outbound: []RelatedItem{},
	}
	cdb := idx.st.CacheDB()
	if !search.ModuleVisible(ctx, ref.Module) || ref.Module == "" || ref.Type == "" || ref.ID == "" {
		return res, nil
	}

	// 轻量宿主可不装配缓存库。实时关系有自己的所有者，不能因缺失可再生索引而一并丢弃。
	if cdb == nil {
		idx.resolveEdges(ctx, &res, forAI)
		return res, nil
	}

	// 旧版本的索引可能正在后台重建。先在限额之前排除已迁移的来源，避免旧边挤掉仍有效的关联。
	inRows, err := cdb.QueryContext(ctx, `
		SELECT src_module, src_type, src_id, relation, context
		FROM entity_refs
		WHERE dst_module = ? AND dst_type = ? AND dst_id = ?
		AND src_module NOT IN ('projects','schedule','assets','local','deploy')
        ORDER BY updated_at DESC LIMIT 100`, ref.Module, ref.Type, ref.ID)
	if err != nil {
		return res, err
	}
	defer inRows.Close()
	for inRows.Next() {
		var r search.EntityRef
		var rel, ctext string
		if inRows.Scan(&r.Module, &r.Type, &r.ID, &rel, &ctext) == nil && search.ModuleVisible(ctx, r.Module) {
			res.Inbound = append(res.Inbound, RelatedItem{Entity: r, Relation: rel, Context: ctext})
		}
	}

	if err = inRows.Err(); err != nil {
		return res, err
	}
	outRows, err := cdb.QueryContext(ctx, `
		SELECT dst_module, dst_type, dst_id, relation, context
		FROM entity_refs
		WHERE src_module = ? AND src_type = ? AND src_id = ?
		AND src_module NOT IN ('projects','schedule','assets','local','deploy')
        ORDER BY updated_at DESC LIMIT 100`, ref.Module, ref.Type, ref.ID)
	if err != nil {
		return res, err
	}
	defer outRows.Close()
	for outRows.Next() {
		var r search.EntityRef
		var rel, ctext string
		if outRows.Scan(&r.Module, &r.Type, &r.ID, &rel, &ctext) == nil && search.ModuleVisible(ctx, r.Module) {
			res.Outbound = append(res.Outbound, RelatedItem{Entity: r, Relation: rel, Context: ctext})
		}
	}
	if err = outRows.Err(); err != nil {
		return res, err
	}
	idx.resolveEdges(ctx, &res, forAI)
	return res, nil
}

// resolve 接受上下文、实体、关系名与上下文片段，返回旧类型的导航项，失效时标记缺失，无异常。
func (idx *Index) resolve(ctx context.Context, ref search.EntityRef, relation, ctext string) RelatedItem {
	item := RelatedItem{
		Entity:   ref,
		Relation: relation,
		Context:  ctext,
		Link:     defaultLink(ref),
	}
	db := idx.st.DB()
	if db == nil {
		item.Missing = true
		item.Title = ref.ID
		return item
	}
	switch ref.Module + ":" + ref.Type {
	case "collect:item":
		var title, url, content string
		if err := db.QueryRowContext(ctx, `SELECT title, url, content FROM collect_items WHERE id = ?`, ref.ID).Scan(&title, &url, &content); err == nil {
			item.Title = firstNonEmpty(title, url, trimRunes(content, 60), "收藏条目")
			item.Subtitle = "收藏"
			return item
		}

	case "warnings:warning":
		var text, level string
		if err := db.QueryRowContext(ctx, `SELECT text, level FROM warnings WHERE id = ?`, ref.ID).Scan(&text, &level); err == nil {
			item.Title = text
			item.Subtitle = strings.TrimSpace("自我警示 · " + level)
			return item
		}

	case "market:symbol":
		item.Title = ref.ID
		item.Subtitle = "行情标的"
		return item

	case "books:book":
		var title, author string
		if err := db.QueryRowContext(ctx, `SELECT title, author FROM books WHERE id = ?`, ref.ID).Scan(&title, &author); err == nil {
			item.Title = title
			item.Subtitle = strings.TrimSpace("书籍 · " + author)
			return item
		}

	case "codelab:repo":
		var name string
		if err := db.QueryRowContext(ctx, `SELECT display_name FROM codelab_repos WHERE id = ?`, ref.ID).Scan(&name); err == nil {
			item.Title = name
			item.Subtitle = "源码仓库"
			return item
		}

	case "rss:article":
		var title string
		if err := db.QueryRowContext(ctx, `SELECT COALESCE(NULLIF(title_zh, ''), title) FROM rss_articles WHERE id = ?`, ref.ID).Scan(&title); err == nil {
			item.Title = title
			item.Subtitle = "阅读文章"
			return item
		}

	case "practice:card":
		var front string
		if err := db.QueryRowContext(ctx, `SELECT front FROM practice_cards WHERE id = ?`, ref.ID).Scan(&front); err == nil {
			item.Title = trimRunes(front, 64)
			item.Subtitle = "记忆卡片"
			return item
		}

	}

	item.Missing = true
	item.Title = ref.ID
	item.Subtitle = ref.Module + "/" + ref.Type
	return item
}

func defaultLink(ref search.EntityRef) search.UiLink {
	switch ref.Module + ":" + ref.Type {
	case "notes:note":
		return search.UiLink{Module: "notes", Ref: ref.ID}
	case "projects:project":
		return search.UiLink{Module: "projects", Tab: ref.ID}
	case "schedule:event":
		return search.UiLink{Module: "schedule", Tab: "agenda", Ref: ref.ID}
	case "schedule:todo":
		return search.UiLink{Module: "schedule", Tab: "todos", Ref: "todo:" + ref.ID}
	case "collect:item":
		return search.UiLink{Module: "collect", Ref: ref.ID}
	case "warnings:warning":
		return search.UiLink{Module: "warnings", Ref: ref.ID}
	case "market:symbol":
		return search.UiLink{Module: "market", Ref: ref.ID}
	case "books:book":
		return search.UiLink{Module: "books", Ref: ref.ID}
	case "codelab:repo":
		return search.UiLink{Module: "codelab", Tab: "repo:" + ref.ID, Ref: "repo:" + ref.ID}
	case "rss:article":
		return search.UiLink{Module: "rss", Ref: "article:" + ref.ID}
	case "practice:card":
		return search.UiLink{Module: "practice", Tab: "cards", Ref: "card:" + ref.ID}
	case "assets:collection":
		return search.UiLink{Module: "assets", Tab: "collection/" + ref.ID}
	case "deploy:deployment":
		return search.UiLink{Module: "deploy", Tab: "deployments", Ref: ref.ID}
	case "local:service":
		return search.UiLink{Module: "local", Tab: "services", Ref: ref.ID}
	default:
		return search.UiLink{Module: ref.Module, Ref: ref.ID}
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func trimRunes(s string, n int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// Keep unused sql import check clean if needed.
var _ = sql.ErrNoRows
