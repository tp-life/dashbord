// Package refs maintains the local-only cross-module backlinks graph (entity_refs in cache.db),
// exposing GET /api/refs, POST /api/refs/rebuild, and Broker capability workbench.backlinks.v1.
//
// Multi-device sync policy (AGENTS.md §1): explicitly excluded. entity_refs is a regenerable
// derived index stored in cache.db; it rebuilds automatically on startup, on domain events, and
// after multi-device sync pulls.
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

// IndexVersion is stored in entity_refs_meta; bumping it triggers a background full rebuild.
const IndexVersion = "1"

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

// Index manages entity_refs in cache.db using read-only queries over the flagship main DB.
type Index struct {
	st *store.Store
	mu sync.Mutex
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

// RebuildAll clears and rebuilds the entire entity_refs graph from all explicit cross-module sources.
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

func (idx *Index) extractAll(ctx context.Context) []Edge {
	mods := []string{"notes", "projects", "schedule", "practice", "collect", "market", "assets", "deploy"}
	var all []Edge
	for _, m := range mods {
		all = append(all, idx.extractForModule(ctx, m)...)
	}
	return all
}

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

	case "market":
		if rows, err := db.QueryContext(ctx, `SELECT ref, note_id FROM market_note_links`); err == nil {
			defer rows.Close()
			for rows.Next() {
				var ref, nid string
				if rows.Scan(&ref, &nid) == nil && ref != "" && nid != "" {
					out = append(out, Edge{
						Src:      search.EntityRef{Module: "market", Type: "symbol", ID: ref},
						Dst:      search.EntityRef{Module: "notes", Type: "note", ID: nid},
						Relation: "linked_note",
					})
				}
			}
		}

	case "projects":
		if rows, err := db.QueryContext(ctx, `SELECT id, note_id FROM projects_items WHERE note_id != ''`); err == nil {
			defer rows.Close()
			for rows.Next() {
				var pid, nid string
				if rows.Scan(&pid, &nid) == nil && pid != "" && nid != "" {
					out = append(out, Edge{
						Src:      search.EntityRef{Module: "projects", Type: "project", ID: pid},
						Dst:      search.EntityRef{Module: "notes", Type: "note", ID: nid},
						Relation: "linked_note",
					})
				}
			}
		}

	case "schedule":
		if rows, err := db.QueryContext(ctx, `SELECT id, note_id, project_id FROM schedule_events WHERE note_id != '' OR project_id != ''`); err == nil {
			defer rows.Close()
			for rows.Next() {
				var id, nid, pid string
				if rows.Scan(&id, &nid, &pid) == nil {
					if nid != "" {
						out = append(out, Edge{
							Src:      search.EntityRef{Module: "schedule", Type: "event", ID: id},
							Dst:      search.EntityRef{Module: "notes", Type: "note", ID: nid},
							Relation: "linked_note",
						})
					}
					if pid != "" {
						out = append(out, Edge{
							Src:      search.EntityRef{Module: "schedule", Type: "event", ID: id},
							Dst:      search.EntityRef{Module: "projects", Type: "project", ID: pid},
							Relation: "belongs_project",
						})
					}
				}
			}
		}
		if rows, err := db.QueryContext(ctx, `SELECT id, note_id, project_id FROM schedule_todos WHERE note_id != '' OR project_id != ''`); err == nil {
			defer rows.Close()
			for rows.Next() {
				var id, nid, pid string
				if rows.Scan(&id, &nid, &pid) == nil {
					if nid != "" {
						out = append(out, Edge{
							Src:      search.EntityRef{Module: "schedule", Type: "todo", ID: id},
							Dst:      search.EntityRef{Module: "notes", Type: "note", ID: nid},
							Relation: "linked_note",
						})
					}
					if pid != "" {
						out = append(out, Edge{
							Src:      search.EntityRef{Module: "schedule", Type: "todo", ID: id},
							Dst:      search.EntityRef{Module: "projects", Type: "project", ID: pid},
							Relation: "belongs_project",
						})
					}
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

	case "assets":
		if rows, err := db.QueryContext(ctx, `SELECT id, project_id FROM asset_collections WHERE project_id != ''`); err == nil {
			defer rows.Close()
			for rows.Next() {
				var aid, pid string
				if rows.Scan(&aid, &pid) == nil && aid != "" && pid != "" {
					out = append(out, Edge{
						Src:      search.EntityRef{Module: "assets", Type: "collection", ID: aid},
						Dst:      search.EntityRef{Module: "projects", Type: "project", ID: pid},
						Relation: "belongs_project",
					})
				}
			}
		}

	case "deploy":
		if rows, err := db.QueryContext(ctx, `SELECT id, project_id, local_service_id FROM deployments WHERE project_id != '' OR local_service_id != ''`); err == nil {
			defer rows.Close()
			for rows.Next() {
				var did, pid, lsid string
				if rows.Scan(&did, &pid, &lsid) == nil {
					if pid != "" {
						out = append(out, Edge{
							Src:      search.EntityRef{Module: "deploy", Type: "deployment", ID: did},
							Dst:      search.EntityRef{Module: "projects", Type: "project", ID: pid},
							Relation: "belongs_project",
						})
					}
					if lsid != "" {
						out = append(out, Edge{
							Src:      search.EntityRef{Module: "deploy", Type: "deployment", ID: did},
							Dst:      search.EntityRef{Module: "local", Type: "service", ID: lsid},
							Relation: "host_service",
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

// QueryRelated returns resolved bidirectional (inbound + outbound) relationships for ref.
func (idx *Index) QueryRelated(ctx context.Context, ref search.EntityRef) (RelatedResponse, error) {
	res := RelatedResponse{
		Entity:   ref,
		Inbound:  []RelatedItem{},
		Outbound: []RelatedItem{},
	}
	cdb := idx.st.CacheDB()
	if cdb == nil || ref.Module == "" || ref.Type == "" || ref.ID == "" {
		return res, nil
	}

	inRows, err := cdb.QueryContext(ctx, `
		SELECT src_module, src_type, src_id, relation, context
		FROM entity_refs
		WHERE dst_module = ? AND dst_type = ? AND dst_id = ?
		ORDER BY updated_at DESC LIMIT 100`, ref.Module, ref.Type, ref.ID)
	if err != nil {
		return res, err
	}
	defer inRows.Close()
	for inRows.Next() {
		var r search.EntityRef
		var rel, ctext string
		if inRows.Scan(&r.Module, &r.Type, &r.ID, &rel, &ctext) == nil {
			res.Inbound = append(res.Inbound, idx.resolve(ctx, r, rel, ctext))
		}
	}

	outRows, err := cdb.QueryContext(ctx, `
		SELECT dst_module, dst_type, dst_id, relation, context
		FROM entity_refs
		WHERE src_module = ? AND src_type = ? AND src_id = ?
		ORDER BY updated_at DESC LIMIT 100`, ref.Module, ref.Type, ref.ID)
	if err != nil {
		return res, err
	}
	defer outRows.Close()
	for outRows.Next() {
		var r search.EntityRef
		var rel, ctext string
		if outRows.Scan(&r.Module, &r.Type, &r.ID, &rel, &ctext) == nil {
			res.Outbound = append(res.Outbound, idx.resolve(ctx, r, rel, ctext))
		}
	}
	return res, nil
}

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
	case "notes:note":
		n, err := idx.st.NotesStore().GetNote(ref.ID)
		if err != nil || n == nil || n.DeletedAt != nil {
			item.Missing = true
			item.Title = "已删除的笔记"
			return item
		}
		item.Title = strings.TrimSpace(n.Title)
		if item.Title == "" {
			item.Title = "无标题"
		}
		item.Locked = n.Locked
		if n.Locked {
			item.Subtitle = "🔒 已加密笔记"
			item.Context = "" // Never expose context for locked notes.
		} else {
			item.Subtitle = "笔记"
		}
		return item

	case "projects:project":
		var name string
		if err := db.QueryRowContext(ctx, `SELECT name FROM projects_items WHERE id = ?`, ref.ID).Scan(&name); err == nil {
			item.Title = name
			item.Subtitle = "项目"
			return item
		}

	case "schedule:event":
		var title, startAt string
		if err := db.QueryRowContext(ctx, `SELECT title, start_at FROM schedule_events WHERE id = ?`, ref.ID).Scan(&title, &startAt); err == nil {
			item.Title = title
			item.Subtitle = strings.TrimSpace("日程 · " + startAt)
			return item
		}

	case "schedule:todo":
		var title string
		var done int
		if err := db.QueryRowContext(ctx, `SELECT title, done FROM schedule_todos WHERE id = ?`, ref.ID).Scan(&title, &done); err == nil {
			item.Title = title
			if done != 0 {
				item.Subtitle = "待办 · 已完成"
			} else {
				item.Subtitle = "待办"
			}
			return item
		}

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
		var name, group string
		if err := db.QueryRowContext(ctx, `SELECT name, group_name FROM market_watchlist WHERE ref = ?`, ref.ID).Scan(&name, &group); err == nil {
			item.Title = firstNonEmpty(name, ref.ID)
			item.Subtitle = strings.TrimSpace("行情 · " + ref.ID)
			return item
		}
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

	case "assets:collection":
		var name string
		if err := db.QueryRowContext(ctx, `SELECT name FROM asset_collections WHERE id = ?`, ref.ID).Scan(&name); err == nil {
			item.Title = name
			item.Subtitle = "素材合集"
			return item
		}

	case "deploy:deployment":
		var inst, svc string
		if err := db.QueryRowContext(ctx, `SELECT instance_name, service_name FROM deployments WHERE id = ?`, ref.ID).Scan(&inst, &svc); err == nil {
			item.Title = firstNonEmpty(inst, svc, ref.ID)
			item.Subtitle = "部署实例"
			return item
		}

	case "local:service":
		var name string
		if err := db.QueryRowContext(ctx, `SELECT name FROM local_services WHERE id = ?`, ref.ID).Scan(&name); err == nil {
			item.Title = name
			item.Subtitle = "本机服务"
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
