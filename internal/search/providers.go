package search

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"dashbord/internal/store"
	"github.com/tp-life/workbench/broker"
	"time"
)

// NetworkPeer describes a Tailscale/network peer provided by the host integration.
type NetworkPeer struct {
	ID       string
	HostName string
	DNSName  string
	IP       string
	Online   bool
	Tags     []string
}

type funcProvider struct {
	id      string
	aliases []string
	fn      func(ctx context.Context, q SearchQuery) ([]SearchHit, error)
}

func (p funcProvider) ModuleID() string  { return p.id }
func (p funcProvider) Aliases() []string { return p.aliases }
func (p funcProvider) Search(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
	return p.fn(ctx, q)
}

// DefaultProviders builds all 18 module search providers backed by the flagship store and optional
// network peer lister.
func DefaultProviders(st *store.Store, listNetworkPeers func(ctx context.Context) []NetworkPeer, brokers ...*broker.Broker) []Provider {
	var b *broker.Broker
	if len(brokers) > 0 {
		b = brokers[0]
	}
	db := st.DB()
	cacheDB := st.CacheDB()
	return []Provider{
		notesProvider(b),
		scheduleProvider(db),
		projectsProvider(db),
		rssProvider(db),
		booksProvider(db),
		collectProvider(db),
		assetsProvider(db),
		codelabProvider(db),
		practiceProvider(db),
		githubProvider(db, cacheDB),
		marketProvider(db),
		hotProvider(cacheDB),
		warningsProvider(db),
		deployProvider(db),
		frpProvider(db),
		devtoolsProvider(db),
		localProvider(db),
		networkProvider(listNetworkPeers),
	}
}

func likePattern(term string) string {
	return "%" + strings.ToLower(strings.TrimSpace(term)) + "%"
}

func perModLimit(q SearchQuery) int {
	if len(q.Modules) == 1 {
		if q.Limit > 25 {
			return 25
		}
		return q.Limit
	}
	if q.Limit < 6 {
		return q.Limit
	}
	return 6
}

func matchesAllTags(itemTags []string, required []string) bool {
	if len(required) == 0 {
		return true
	}
	set := make(map[string]bool, len(itemTags))
	for _, t := range itemTags {
		set[strings.ToLower(strings.TrimSpace(t))] = true
	}
	for _, req := range required {
		if !set[strings.ToLower(strings.TrimSpace(req))] {
			return false
		}
	}
	return true
}

func parseJSONStringSlice(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err == nil {
		return out
	}
	return nil
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// notesProvider 根据宿主的能力代理 b 返回笔记查询适配器。缺少代理时返回空结果，调用或解码错误交由聚合器隔离。
// 消费方只定义所需字段，协议通过 JSON 传递，禁止访问笔记私有仓储或引用提供方的 Go 类型。
func notesProvider(b *broker.Broker) Provider {
	return funcProvider{
		id: "notes", aliases: []string{"note"},
		fn: func(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
			if b == nil {
				return nil, nil
			}
			request, err := json.Marshal(map[string]any{"query": q.Term, "tags": q.Tags, "for_ai": q.ForAI, "limit": perModLimit(q)})
			if err != nil {
				return nil, err
			}
			value, err := b.Call(ctx, broker.BuiltinCaller("search"), "notes.query.v1", request)
			if err != nil {
				return nil, err
			}
			data, err := json.Marshal(value)
			if err != nil {
				return nil, err
			}
			var res struct {
				Hits []struct {
					ID        string    `json:"id"`
					Title     string    `json:"title"`
					Snippet   string    `json:"snippet"`
					Tags      []string  `json:"tags"`
					Locked    bool      `json:"locked"`
					Score     int       `json:"score"`
					UpdatedAt time.Time `json:"updated_at"`
				} `json:"hits"`
			}
			if err := json.Unmarshal(data, &res); err != nil {
				return nil, err
			}
			out := make([]SearchHit, 0, len(res.Hits))
			for _, h := range res.Hits {
				title := strings.TrimSpace(h.Title)
				if title == "" {
					title = "无标题"
				}
				sub := h.Snippet
				if h.Locked {
					sub = "🔒 已加密"
				}
				out = append(out, SearchHit{
					Entity:    EntityRef{Module: "notes", Type: "note", ID: h.ID},
					Category:  "笔记",
					Title:     title,
					Subtitle:  truncate(sub, 120),
					Tags:      h.Tags,
					Score:     float64(h.Score),
					UpdatedAt: fmtISO(h.UpdatedAt),
					Locked:    h.Locked,
					Link:      UiLink{Module: "notes", Ref: h.ID},
				})
			}
			return out, nil
		},
	}
}

func scheduleProvider(db *sql.DB) Provider {
	return funcProvider{
		id: "schedule", aliases: []string{"cal", "todo", "todos", "sched"},
		fn: func(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
			lim := perModLimit(q)
			pat := likePattern(q.Term)
			out := make([]SearchHit, 0, lim)

			// Events (only when no tag filter, as events don't carry tags).
			if len(q.Tags) == 0 {
				rows, err := db.QueryContext(ctx, `
					SELECT id, title, description, location, start_at, updated_at
					FROM schedule_events
					WHERE (? = '%%' OR lower(title) LIKE ? OR lower(description) LIKE ? OR lower(location) LIKE ?)
					ORDER BY start_at DESC LIMIT ?`, pat, pat, pat, pat, lim/2+1)
				if err == nil {
					defer rows.Close()
					for rows.Next() {
						var id, title, desc, loc, startAt, updatedAt string
						if rows.Scan(&id, &title, &desc, &loc, &startAt, &updatedAt) == nil {
							sub := strings.TrimSpace(strings.Join(nonEmpty(startAt, loc, truncate(desc, 60)), " · "))
							out = append(out, SearchHit{
								Entity:    EntityRef{Module: "schedule", Type: "event", ID: id},
								Category:  "日程",
								Title:     title,
								Subtitle:  sub,
								Score:     scoreText(q.Term, title, sub),
								UpdatedAt: updatedAt,
								Link:      UiLink{Module: "schedule", Tab: "agenda", Ref: id},
							})
						}
					}
				}
			}

			// Todos.
			rows, err := db.QueryContext(ctx, `
				SELECT id, title, description, done, tags_json, COALESCE(due_at, ''), updated_at
				FROM schedule_todos
				WHERE (? = '%%' OR lower(title) LIKE ? OR lower(description) LIKE ? OR lower(tags_json) LIKE ?)
				ORDER BY done ASC, updated_at DESC LIMIT ?`, pat, pat, pat, pat, lim*2)
			if err == nil {
				defer rows.Close()
				for rows.Next() {
					var id, title, desc, tagsJSON, dueAt, updatedAt string
					var done int
					if rows.Scan(&id, &title, &desc, &done, &tagsJSON, &dueAt, &updatedAt) == nil {
						tags := parseJSONStringSlice(tagsJSON)
						if !matchesAllTags(tags, q.Tags) {
							continue
						}
						status := ""
						if done != 0 {
							status = "已完成"
						}
						sub := strings.Join(nonEmpty(status, dueAt, truncate(desc, 60)), " · ")
						out = append(out, SearchHit{
							Entity:    EntityRef{Module: "schedule", Type: "todo", ID: id},
							Category:  "待办",
							Title:     title,
							Subtitle:  sub,
							Tags:      tags,
							Score:     scoreText(q.Term, title, sub),
							UpdatedAt: updatedAt,
							Link:      UiLink{Module: "schedule", Tab: "todos", Ref: "todo:" + id},
						})
						if len(out) >= lim {
							break
						}
					}
				}
			}
			return out, nil
		},
	}
}

func projectsProvider(db *sql.DB) Provider {
	return funcProvider{
		id: "projects", aliases: []string{"proj", "project"},
		fn: func(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
			lim := perModLimit(q)
			pat := likePattern(q.Term)
			out := make([]SearchHit, 0, lim)

			rows, err := db.QueryContext(ctx, `
				SELECT id, name, description, tags_json, archived, updated_at
				FROM projects_items
				WHERE (? = '%%' OR lower(name) LIKE ? OR lower(description) LIKE ? OR lower(tags_json) LIKE ?)
				ORDER BY archived ASC, pinned DESC, updated_at DESC LIMIT ?`, pat, pat, pat, pat, lim*2)
			if err == nil {
				defer rows.Close()
				for rows.Next() {
					var id, name, desc, tagsJSON, updatedAt string
					var archived int
					if rows.Scan(&id, &name, &desc, &tagsJSON, &archived, &updatedAt) == nil {
						tags := parseJSONStringSlice(tagsJSON)
						if !matchesAllTags(tags, q.Tags) {
							continue
						}
						sub := truncate(desc, 100)
						if archived != 0 {
							sub = strings.Join(nonEmpty("已归档", sub), " · ")
						}
						out = append(out, SearchHit{
							Entity:    EntityRef{Module: "projects", Type: "project", ID: id},
							Category:  "项目",
							Title:     name,
							Subtitle:  sub,
							Tags:      tags,
							Score:     scoreText(q.Term, name, sub),
							UpdatedAt: updatedAt,
							Link:      UiLink{Module: "projects", Tab: id},
						})
						if len(out) >= lim {
							return out, nil
						}
					}
				}
			}

			if len(q.Tags) == 0 && len(out) < lim {
				trows, err := db.QueryContext(ctx, `
					SELECT t.id, t.project_id, t.title, t.status, COALESCE(p.name, ''), t.updated_at
					FROM projects_tasks t
					LEFT JOIN projects_items p ON p.id = t.project_id
					WHERE (? = '%%' OR lower(t.title) LIKE ? OR lower(t.description) LIKE ?)
					ORDER BY t.updated_at DESC LIMIT ?`, pat, pat, pat, lim-len(out))
				if err == nil {
					defer trows.Close()
					for trows.Next() {
						var id, projID, title, status, projName, updatedAt string
						if trows.Scan(&id, &projID, &title, &status, &projName, &updatedAt) == nil {
							sub := strings.Join(nonEmpty(projName, status), " · ")
							out = append(out, SearchHit{
								Entity:    EntityRef{Module: "projects", Type: "task", ID: id},
								Category:  "项目任务",
								Title:     title,
								Subtitle:  sub,
								Score:     scoreText(q.Term, title, sub),
								UpdatedAt: updatedAt,
								Link:      UiLink{Module: "projects", Tab: projID, Ref: "task:" + id},
							})
						}
					}
				}
			}
			return out, nil
		},
	}
}

func rssProvider(db *sql.DB) Provider {
	return funcProvider{
		id: "rss", aliases: []string{"read"},
		fn: func(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
			if len(q.Tags) > 0 {
				return nil, nil
			}
			lim := perModLimit(q)
			pat := likePattern(q.Term)
			out := make([]SearchHit, 0, lim)

			rows, err := db.QueryContext(ctx, `
				SELECT a.id, COALESCE(NULLIF(a.title_zh, ''), a.title), COALESCE(f.title, ''), a.summary, a.sort_at
				FROM rss_articles a
				LEFT JOIN rss_feeds f ON f.id = a.feed_id
				WHERE (? = '%%' OR lower(a.title) LIKE ? OR lower(a.title_zh) LIKE ? OR lower(a.summary) LIKE ?)
				ORDER BY a.sort_at DESC LIMIT ?`, pat, pat, pat, pat, lim)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			for rows.Next() {
				var id, title, feedTitle, summary, sortAt string
				if rows.Scan(&id, &title, &feedTitle, &summary, &sortAt) == nil {
					sub := strings.Join(nonEmpty(feedTitle, truncate(summary, 80)), " · ")
					out = append(out, SearchHit{
						Entity:    EntityRef{Module: "rss", Type: "article", ID: id},
						Category:  "阅读",
						Title:     title,
						Subtitle:  sub,
						Score:     scoreText(q.Term, title, sub),
						UpdatedAt: sortAt,
						Link:      UiLink{Module: "rss", Ref: "article:" + id},
					})
				}
			}
			return out, nil
		},
	}
}

func booksProvider(db *sql.DB) Provider {
	return funcProvider{
		id: "books", aliases: []string{"book"},
		fn: func(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
			lim := perModLimit(q)
			pat := likePattern(q.Term)
			out := make([]SearchHit, 0, lim)

			rows, err := db.QueryContext(ctx, `
				SELECT id, title, author, status, tags, updated_at
				FROM books
				WHERE (? = '%%' OR lower(title) LIKE ? OR lower(author) LIKE ? OR lower(tags) LIKE ?)
				ORDER BY updated_at DESC LIMIT ?`, pat, pat, pat, pat, lim*2)
			if err == nil {
				defer rows.Close()
				for rows.Next() {
					var id, title, author, status, tagsRaw, updatedAt string
					if rows.Scan(&id, &title, &author, &status, &tagsRaw, &updatedAt) == nil {
						tags := parseJSONStringSlice(tagsRaw)
						if len(tags) == 0 {
							tags = splitCSV(tagsRaw)
						}
						if !matchesAllTags(tags, q.Tags) {
							continue
						}
						sub := strings.Join(nonEmpty(author, status), " · ")
						out = append(out, SearchHit{
							Entity:    EntityRef{Module: "books", Type: "book", ID: id},
							Category:  "书籍",
							Title:     title,
							Subtitle:  sub,
							Tags:      tags,
							Score:     scoreText(q.Term, title, sub),
							UpdatedAt: updatedAt,
							Link:      UiLink{Module: "books", Ref: id},
						})
						if len(out) >= lim {
							return out, nil
						}
					}
				}
			}

			if len(q.Tags) == 0 && len(out) < lim && strings.TrimSpace(q.Term) != "" {
				arows, err := db.QueryContext(ctx, `
					SELECT a.id, a.book_id, COALESCE(b.title, ''), a.exact, a.note, a.chapter, a.updated_at
					FROM book_annotations a
					LEFT JOIN books b ON b.id = a.book_id
					WHERE lower(a.exact) LIKE ? OR lower(a.note) LIKE ?
					ORDER BY a.updated_at DESC LIMIT ?`, pat, pat, lim-len(out))
				if err == nil {
					defer arows.Close()
					for arows.Next() {
						var id, bookID, bookTitle, exact, note, chapter, updatedAt string
						if arows.Scan(&id, &bookID, &bookTitle, &exact, &note, &chapter, &updatedAt) == nil {
							title := truncate(exact, 80)
							if title == "" {
								title = truncate(note, 80)
							}
							sub := strings.Join(nonEmpty(bookTitle, chapter, truncate(note, 60)), " · ")
							out = append(out, SearchHit{
								Entity:    EntityRef{Module: "books", Type: "annotation", ID: id},
								Category:  "书摘划线",
								Title:     title,
								Subtitle:  sub,
								Score:     scoreText(q.Term, title, sub),
								UpdatedAt: updatedAt,
								Link:      UiLink{Module: "books", Ref: bookID},
							})
						}
					}
				}
			}
			return out, nil
		},
	}
}

func collectProvider(db *sql.DB) Provider {
	return funcProvider{
		id: "collect", aliases: []string{"col"},
		fn: func(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
			lim := perModLimit(q)
			pat := likePattern(q.Term)
			rows, err := db.QueryContext(ctx, `
				SELECT c.id, c.kind, c.title, c.url, c.content, c.note, c.source_label, c.updated_at,
				       COALESCE((SELECT group_concat(t.name, ',') FROM collect_item_tags it JOIN collect_tags t ON t.id = it.tag_id WHERE it.item_id = c.id), '')
				FROM collect_items c
				WHERE (? = '%%' OR lower(c.title) LIKE ? OR lower(c.url) LIKE ? OR lower(c.content) LIKE ? OR lower(c.note) LIKE ?)
				ORDER BY c.pinned DESC, c.updated_at DESC LIMIT ?`, pat, pat, pat, pat, pat, lim*3)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			out := make([]SearchHit, 0, lim)
			for rows.Next() {
				var id, kind, title, url, content, note, srcLabel, updatedAt, tagsCSV string
				if rows.Scan(&id, &kind, &title, &url, &content, &note, &srcLabel, &updatedAt, &tagsCSV) == nil {
					tags := splitCSV(tagsCSV)
					if !matchesAllTags(tags, q.Tags) {
						continue
					}
					display := strings.TrimSpace(title)
					if display == "" {
						if kind == "text" {
							display = truncate(content, 80)
						} else {
							display = url
						}
					}
					if display == "" {
						display = "未命名收藏"
					}
					sub := strings.Join(nonEmpty(srcLabel, truncate(note, 80)), " · ")
					out = append(out, SearchHit{
						Entity:    EntityRef{Module: "collect", Type: "item", ID: id},
						Category:  "收藏",
						Title:     display,
						Subtitle:  sub,
						Tags:      tags,
						Score:     scoreText(q.Term, display, sub),
						UpdatedAt: updatedAt,
						Link:      UiLink{Module: "collect", Ref: id},
					})
					if len(out) >= lim {
						break
					}
				}
			}
			return out, nil
		},
	}
}

func assetsProvider(db *sql.DB) Provider {
	return funcProvider{
		id: "assets", aliases: []string{"asset"},
		fn: func(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
			lim := perModLimit(q)
			pat := likePattern(q.Term)
			rows, err := db.QueryContext(ctx, `
				SELECT a.id, a.kind, a.title, a.filename, a.note, a.updated_at,
				       COALESCE((SELECT group_concat(t.name, ',') FROM asset_item_tags it JOIN asset_tags t ON t.id = it.tag_id WHERE it.asset_id = a.id), '')
				FROM assets a
				WHERE a.trashed_at IS NULL
				  AND (? = '%%' OR lower(a.title) LIKE ? OR lower(a.filename) LIKE ? OR lower(a.note) LIKE ?)
				ORDER BY a.updated_at DESC LIMIT ?`, pat, pat, pat, pat, lim*3)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			out := make([]SearchHit, 0, lim)
			for rows.Next() {
				var id, kind, title, filename, note, updatedAt, tagsCSV string
				if rows.Scan(&id, &kind, &title, &filename, &note, &updatedAt, &tagsCSV) == nil {
					tags := splitCSV(tagsCSV)
					if !matchesAllTags(tags, q.Tags) {
						continue
					}
					display := strings.TrimSpace(title)
					if display == "" {
						display = filename
					}
					if display == "" {
						display = "未命名素材"
					}
					sub := strings.Join(nonEmpty(kind, truncate(note, 80)), " · ")
					out = append(out, SearchHit{
						Entity:    EntityRef{Module: "assets", Type: "item", ID: id},
						Category:  "素材",
						Title:     display,
						Subtitle:  sub,
						Tags:      tags,
						Score:     scoreText(q.Term, display, sub),
						UpdatedAt: updatedAt,
						Link:      UiLink{Module: "assets", Tab: "item/" + id},
					})
					if len(out) >= lim {
						break
					}
				}
			}
			return out, nil
		},
	}
}

func codelabProvider(db *sql.DB) Provider {
	return funcProvider{
		id: "codelab", aliases: []string{"code"},
		fn: func(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
			if len(q.Tags) > 0 {
				return nil, nil
			}
			lim := perModLimit(q)
			pat := likePattern(q.Term)
			out := make([]SearchHit, 0, lim)

			rows, err := db.QueryContext(ctx, `
				SELECT id, display_name, remote_url, ref, updated_at
				FROM codelab_repos
				WHERE (? = '%%' OR lower(display_name) LIKE ? OR lower(remote_url) LIKE ?)
				ORDER BY updated_at DESC LIMIT ?`, pat, pat, pat, lim)
			if err == nil {
				defer rows.Close()
				for rows.Next() {
					var id, name, remoteURL, ref, updatedAt string
					if rows.Scan(&id, &name, &remoteURL, &ref, &updatedAt) == nil {
						sub := strings.Join(nonEmpty(ref, remoteURL), " · ")
						out = append(out, SearchHit{
							Entity:    EntityRef{Module: "codelab", Type: "repo", ID: id},
							Category:  "源码仓库",
							Title:     name,
							Subtitle:  sub,
							Score:     scoreText(q.Term, name, sub),
							UpdatedAt: updatedAt,
							Link:      UiLink{Module: "codelab", Tab: "repo:" + id, Ref: "repo:" + id},
						})
					}
				}
			}

			if len(out) < lim {
				rrows, err := db.QueryContext(ctx, `
					SELECT r.id, r.repo_id, r.goal, COALESCE(p.display_name, ''), r.updated_at
					FROM codelab_routes r
					LEFT JOIN codelab_repos p ON p.id = r.repo_id
					WHERE (? = '%%' OR lower(r.goal) LIKE ?)
					ORDER BY r.updated_at DESC LIMIT ?`, pat, pat, lim-len(out))
				if err == nil {
					defer rrows.Close()
					for rrows.Next() {
						var id, repoID, goal, repoName, updatedAt string
						if rrows.Scan(&id, &repoID, &goal, &repoName, &updatedAt) == nil {
							out = append(out, SearchHit{
								Entity:    EntityRef{Module: "codelab", Type: "route", ID: id},
								Category:  "导读路线",
								Title:     goal,
								Subtitle:  repoName,
								Score:     scoreText(q.Term, goal, repoName),
								UpdatedAt: updatedAt,
								Link:      UiLink{Module: "codelab", Tab: "repo:" + repoID, Ref: "route:" + id},
							})
						}
					}
				}
			}
			return out, nil
		},
	}
}

func practiceProvider(db *sql.DB) Provider {
	return funcProvider{
		id: "practice", aliases: []string{"card", "prac"},
		fn: func(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
			lim := perModLimit(q)
			pat := likePattern(q.Term)
			out := make([]SearchHit, 0, lim)

			crows, err := db.QueryContext(ctx, `
				SELECT id, front, back, tags, updated_at
				FROM practice_cards
				WHERE (? = '%%' OR lower(front) LIKE ? OR lower(back) LIKE ? OR lower(tags) LIKE ?)
				ORDER BY updated_at DESC LIMIT ?`, pat, pat, pat, pat, lim*2)
			if err == nil {
				defer crows.Close()
				for crows.Next() {
					var id, front, back, tagsRaw, updatedAt string
					if crows.Scan(&id, &front, &back, &tagsRaw, &updatedAt) == nil {
						tags := parseJSONStringSlice(tagsRaw)
						if len(tags) == 0 {
							tags = splitCSV(tagsRaw)
						}
						if !matchesAllTags(tags, q.Tags) {
							continue
						}
						title := truncate(front, 80)
						sub := truncate(back, 100)
						out = append(out, SearchHit{
							Entity:    EntityRef{Module: "practice", Type: "card", ID: id},
							Category:  "记忆卡片",
							Title:     title,
							Subtitle:  sub,
							Tags:      tags,
							Score:     scoreText(q.Term, title, sub),
							UpdatedAt: updatedAt,
							Link:      UiLink{Module: "practice", Tab: "cards", Ref: "card:" + id},
						})
						if len(out) >= lim {
							return out, nil
						}
					}
				}
			}

			if len(out) < lim {
				prows, err := db.QueryContext(ctx, `
					SELECT slug, frontend_id, COALESCE(NULLIF(title_cn, ''), title), difficulty, tags
					FROM practice_problems
					WHERE (? = '%%' OR lower(title) LIKE ? OR lower(title_cn) LIKE ? OR lower(slug) LIKE ? OR lower(tags) LIKE ?)
					LIMIT ?`, pat, pat, pat, pat, pat, lim*2)
				if err == nil {
					defer prows.Close()
					for prows.Next() {
						var slug, fid, title, diff, tagsRaw string
						if prows.Scan(&slug, &fid, &title, &diff, &tagsRaw) == nil {
							tags := parseJSONStringSlice(tagsRaw)
							if len(tags) == 0 {
								tags = splitCSV(tagsRaw)
							}
							if !matchesAllTags(tags, q.Tags) {
								continue
							}
							display := strings.TrimSpace(fid + " " + title)
							out = append(out, SearchHit{
								Entity:   EntityRef{Module: "practice", Type: "problem", ID: slug},
								Category: "练习题目",
								Title:    display,
								Subtitle: diff,
								Tags:     tags,
								Score:    scoreText(q.Term, display, diff),
								Link:     UiLink{Module: "practice", Tab: "problem:" + slug, Ref: "problem:" + slug},
							})
							if len(out) >= lim {
								break
							}
						}
					}
				}
			}
			return out, nil
		},
	}
}

func githubProvider(db, cacheDB *sql.DB) Provider {
	return funcProvider{
		id: "github", aliases: []string{"gh"},
		fn: func(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
			lim := perModLimit(q)
			pat := likePattern(q.Term)
			out := make([]SearchHit, 0, lim)

			metaByName := map[string]struct {
				tags []string
				note string
			}{}
			if mrows, err := db.QueryContext(ctx, `SELECT full_name, tags_json, note FROM github_star_meta`); err == nil {
				defer mrows.Close()
				for mrows.Next() {
					var fullName, tagsJSON, note string
					if mrows.Scan(&fullName, &tagsJSON, &note) == nil {
						metaByName[fullName] = struct {
							tags []string
							note string
						}{tags: parseJSONStringSlice(tagsJSON), note: note}
					}
				}
			}

			if cacheDB != nil {
				rows, err := cacheDB.QueryContext(ctx, `
					SELECT full_name, data_json
					FROM github_stars
					WHERE (? = '%%' OR lower(full_name) LIKE ? OR lower(data_json) LIKE ?)
					ORDER BY starred_at DESC LIMIT ?`, pat, pat, pat, lim*3)
				if err == nil {
					defer rows.Close()
					for rows.Next() {
						var fullName, dataJSON string
						if rows.Scan(&fullName, &dataJSON) == nil {
							meta := metaByName[fullName]
							if !matchesAllTags(meta.tags, q.Tags) {
								continue
							}
							var repo struct {
								Description string `json:"description"`
								Language    string `json:"language"`
							}
							_ = json.Unmarshal([]byte(dataJSON), &repo)
							sub := strings.Join(nonEmpty(repo.Language, meta.note, truncate(repo.Description, 90)), " · ")
							out = append(out, SearchHit{
								Entity:   EntityRef{Module: "github", Type: "star", ID: fullName},
								Category: "GitHub Star",
								Title:    fullName,
								Subtitle: sub,
								Tags:     meta.tags,
								Score:    scoreText(q.Term, fullName, sub),
								Link:     UiLink{Module: "github", Tab: "stars", Ref: fullName},
							})
							if len(out) >= lim {
								break
							}
						}
					}
				}
			}
			return out, nil
		},
	}
}

func marketProvider(db *sql.DB) Provider {
	return funcProvider{
		id: "market", aliases: []string{"mkt"},
		fn: func(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
			if len(q.Tags) > 0 {
				return nil, nil
			}
			lim := perModLimit(q)
			pat := likePattern(q.Term)
			rows, err := db.QueryContext(ctx, `
				SELECT ref, name, board, group_name
				FROM market_watchlist
				WHERE (? = '%%' OR lower(ref) LIKE ? OR lower(name) LIKE ? OR lower(group_name) LIKE ?)
				ORDER BY sort_order ASC LIMIT ?`, pat, pat, pat, pat, lim)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			out := make([]SearchHit, 0, lim)
			for rows.Next() {
				var ref, name, board, group string
				if rows.Scan(&ref, &name, &board, &group) == nil {
					title := strings.TrimSpace(name)
					if title == "" {
						title = ref
					}
					sub := strings.Join(nonEmpty(ref, board, group), " · ")
					out = append(out, SearchHit{
						Entity:   EntityRef{Module: "market", Type: "symbol", ID: ref},
						Category: "行情自选",
						Title:    title,
						Subtitle: sub,
						Score:    scoreText(q.Term, title, sub),
						Link:     UiLink{Module: "market", Ref: ref},
					})
				}
			}
			return out, nil
		},
	}
}

func hotProvider(cacheDB *sql.DB) Provider {
	return funcProvider{
		id: "hot", aliases: []string{"hot"},
		fn: func(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
			if cacheDB == nil || len(q.Tags) > 0 {
				return nil, nil
			}
			lim := perModLimit(q)
			pat := likePattern(q.Term)
			rows, err := cacheDB.QueryContext(ctx, `
				SELECT id, source, title, desc
				FROM hot_items
				WHERE (? = '%%' OR lower(title) LIKE ? OR lower(desc) LIKE ? OR lower(source) LIKE ?)
				ORDER BY last_seen DESC, last_rank ASC LIMIT ?`, pat, pat, pat, pat, lim)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			out := make([]SearchHit, 0, lim)
			for rows.Next() {
				var id, source, title, desc string
				if rows.Scan(&id, &source, &title, &desc) == nil {
					sub := strings.Join(nonEmpty(source, truncate(desc, 80)), " · ")
					out = append(out, SearchHit{
						Entity:   EntityRef{Module: "hot", Type: "item", ID: id},
						Category: "热点",
						Title:    title,
						Subtitle: sub,
						Score:    scoreText(q.Term, title, sub),
						Link:     UiLink{Module: "hot", Ref: id},
					})
				}
			}
			return out, nil
		},
	}
}

func warningsProvider(db *sql.DB) Provider {
	return funcProvider{
		id: "warnings", aliases: []string{"warn", "warning"},
		fn: func(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
			if len(q.Tags) > 0 {
				return nil, nil
			}
			lim := perModLimit(q)
			pat := likePattern(q.Term)
			rows, err := db.QueryContext(ctx, `
				SELECT id, text, detail, level, status, updated_at
				FROM warnings
				WHERE (? = '%%' OR lower(text) LIKE ? OR lower(detail) LIKE ? OR lower(scenes) LIKE ?)
				ORDER BY sort ASC, updated_at DESC LIMIT ?`, pat, pat, pat, pat, lim)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			out := make([]SearchHit, 0, lim)
			for rows.Next() {
				var id, text, detail, level, status, updatedAt string
				if rows.Scan(&id, &text, &detail, &level, &status, &updatedAt) == nil {
					sub := strings.Join(nonEmpty(level, status, truncate(detail, 80)), " · ")
					out = append(out, SearchHit{
						Entity:    EntityRef{Module: "warnings", Type: "warning", ID: id},
						Category:  "自我警示",
						Title:     text,
						Subtitle:  sub,
						Score:     scoreText(q.Term, text, sub),
						UpdatedAt: updatedAt,
						Link:      UiLink{Module: "warnings", Ref: id},
					})
				}
			}
			return out, nil
		},
	}
}

func deployProvider(db *sql.DB) Provider {
	return funcProvider{
		id: "deploy", aliases: []string{"dep"},
		fn: func(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
			if len(q.Tags) > 0 {
				return nil, nil
			}
			lim := perModLimit(q)
			pat := likePattern(q.Term)
			out := make([]SearchHit, 0, lim)

			hrows, err := db.QueryContext(ctx, `
				SELECT id, name, group_name, host, status, updated_at
				FROM hosts
				WHERE (? = '%%' OR lower(name) LIKE ? OR lower(group_name) LIKE ? OR lower(host) LIKE ?)
				ORDER BY updated_at DESC LIMIT ?`, pat, pat, pat, pat, lim)
			if err == nil {
				defer hrows.Close()
				for hrows.Next() {
					var id, name, group, hostAddr, status, updatedAt string
					if hrows.Scan(&id, &name, &group, &hostAddr, &status, &updatedAt) == nil {
						sub := strings.Join(nonEmpty(group, hostAddr, status), " · ")
						out = append(out, SearchHit{
							Entity:    EntityRef{Module: "deploy", Type: "host", ID: id},
							Category:  "部署主机",
							Title:     name,
							Subtitle:  sub,
							Score:     scoreText(q.Term, name, sub),
							UpdatedAt: updatedAt,
							Link:      UiLink{Module: "deploy", Tab: "hosts", Ref: id},
						})
					}
				}
			}

			if len(out) < lim {
				drows, err := db.QueryContext(ctx, `
					SELECT id, instance_name, service_name, runtime_status, updated_at
					FROM deployments
					WHERE (? = '%%' OR lower(instance_name) LIKE ? OR lower(service_name) LIKE ?)
					ORDER BY updated_at DESC LIMIT ?`, pat, pat, pat, lim-len(out))
				if err == nil {
					defer drows.Close()
					for drows.Next() {
						var id, inst, svc, status, updatedAt string
						if drows.Scan(&id, &inst, &svc, &status, &updatedAt) == nil {
							title := strings.TrimSpace(inst)
							if title == "" {
								title = svc
							}
							sub := strings.Join(nonEmpty(svc, status), " · ")
							out = append(out, SearchHit{
								Entity:    EntityRef{Module: "deploy", Type: "deployment", ID: id},
								Category:  "部署实例",
								Title:     title,
								Subtitle:  sub,
								Score:     scoreText(q.Term, title, sub),
								UpdatedAt: updatedAt,
								Link:      UiLink{Module: "deploy", Tab: "deployments", Ref: id},
							})
						}
					}
				}
			}
			return out, nil
		},
	}
}

func frpProvider(db *sql.DB) Provider {
	return funcProvider{
		id: "frp", aliases: []string{"frp"},
		fn: func(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
			if len(q.Tags) > 0 {
				return nil, nil
			}
			lim := perModLimit(q)
			pat := likePattern(q.Term)
			rows, err := db.QueryContext(ctx, `
				SELECT id, name, type, local_ip, local_port, remote_port, subdomain
				FROM frp_proxies
				WHERE (? = '%%' OR lower(name) LIKE ? OR lower(subdomain) LIKE ? OR lower(type) LIKE ?)
				ORDER BY created_at DESC LIMIT ?`, pat, pat, pat, pat, lim)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			out := make([]SearchHit, 0, lim)
			for rows.Next() {
				var id, name, typ, localIP, subdomain string
				var localPort, remotePort int
				if rows.Scan(&id, &name, &typ, &localIP, &localPort, &remotePort, &subdomain) == nil {
					sub := strings.Join(nonEmpty(typ, subdomain, localIP), " · ")
					out = append(out, SearchHit{
						Entity:   EntityRef{Module: "frp", Type: "proxy", ID: id},
						Category: "FRP 隧道",
						Title:    name,
						Subtitle: sub,
						Score:    scoreText(q.Term, name, sub),
						Link:     UiLink{Module: "network", Tab: "frp-tunnels", Ref: id},
					})
				}
			}
			return out, nil
		},
	}
}

func devtoolsProvider(db *sql.DB) Provider {
	return funcProvider{
		id: "devtools", aliases: []string{"dev"},
		fn: func(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
			if len(q.Tags) > 0 {
				return nil, nil
			}
			lim := perModLimit(q)
			pat := likePattern(q.Term)
			out := make([]SearchHit, 0, lim)

			crows, err := db.QueryContext(ctx, `
				SELECT id, name, updated_at
				FROM devtools_http_collections
				WHERE (? = '%%' OR lower(name) LIKE ?)
				ORDER BY sort ASC LIMIT ?`, pat, pat, lim)
			if err == nil {
				defer crows.Close()
				for crows.Next() {
					var id, name, updatedAt string
					if crows.Scan(&id, &name, &updatedAt) == nil {
						out = append(out, SearchHit{
							Entity:    EntityRef{Module: "devtools", Type: "collection", ID: id},
							Category:  "调试集合",
							Title:     name,
							Score:     scoreText(q.Term, name, ""),
							UpdatedAt: updatedAt,
							Link:      UiLink{Module: "devtools", Tab: "http", Ref: id},
						})
					}
				}
			}

			if len(out) < lim {
				rrows, err := db.QueryContext(ctx, `
					SELECT id, name, method, url, updated_at
					FROM devtools_http_requests
					WHERE (? = '%%' OR lower(name) LIKE ? OR lower(url) LIKE ?)
					ORDER BY updated_at DESC LIMIT ?`, pat, pat, pat, lim-len(out))
				if err == nil {
					defer rrows.Close()
					for rrows.Next() {
						var id, name, method, url, updatedAt string
						if rrows.Scan(&id, &name, &method, &url, &updatedAt) == nil {
							sub := strings.TrimSpace(method + " " + url)
							out = append(out, SearchHit{
								Entity:    EntityRef{Module: "devtools", Type: "request", ID: id},
								Category:  "接口请求",
								Title:     name,
								Subtitle:  sub,
								Score:     scoreText(q.Term, name, sub),
								UpdatedAt: updatedAt,
								Link:      UiLink{Module: "devtools", Tab: "http", Ref: id},
							})
						}
					}
				}
			}
			return out, nil
		},
	}
}

func localProvider(db *sql.DB) Provider {
	return funcProvider{
		id: "local", aliases: []string{"svc"},
		fn: func(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
			if len(q.Tags) > 0 {
				return nil, nil
			}
			lim := perModLimit(q)
			pat := likePattern(q.Term)
			rows, err := db.QueryContext(ctx, `
				SELECT id, name, group_name, kind, notes, updated_at
				FROM local_services
				WHERE (? = '%%' OR lower(name) LIKE ? OR lower(group_name) LIKE ? OR lower(notes) LIKE ?)
				ORDER BY sort_order ASC, updated_at DESC LIMIT ?`, pat, pat, pat, pat, lim)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			out := make([]SearchHit, 0, lim)
			for rows.Next() {
				var id, name, group, kind, notes, updatedAt string
				if rows.Scan(&id, &name, &group, &kind, &notes, &updatedAt) == nil {
					sub := strings.Join(nonEmpty(group, kind, truncate(notes, 70)), " · ")
					out = append(out, SearchHit{
						Entity:    EntityRef{Module: "local", Type: "service", ID: id},
						Category:  "本机服务",
						Title:     name,
						Subtitle:  sub,
						Score:     scoreText(q.Term, name, sub),
						UpdatedAt: updatedAt,
						Link:      UiLink{Module: "local", Tab: "services", Ref: id},
					})
				}
			}
			return out, nil
		},
	}
}

func networkProvider(listPeers func(ctx context.Context) []NetworkPeer) Provider {
	return funcProvider{
		id: "network", aliases: []string{"net"},
		fn: func(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
			if listPeers == nil {
				return nil, nil
			}
			peers := listPeers(ctx)
			term := strings.ToLower(strings.TrimSpace(q.Term))
			lim := perModLimit(q)
			out := make([]SearchHit, 0, lim)
			for _, p := range peers {
				if !matchesAllTags(p.Tags, q.Tags) {
					continue
				}
				sub := strings.Join(nonEmpty(p.IP, p.DNSName), " · ")
				if term != "" &&
					!strings.Contains(strings.ToLower(p.HostName), term) &&
					!strings.Contains(strings.ToLower(p.DNSName), term) &&
					!strings.Contains(strings.ToLower(p.IP), term) {
					continue
				}
				out = append(out, SearchHit{
					Entity:   EntityRef{Module: "network", Type: "peer", ID: p.ID},
					Category: "网络节点",
					Title:    p.HostName,
					Subtitle: sub,
					Tags:     p.Tags,
					Score:    scoreText(q.Term, p.HostName, sub),
					Link:     UiLink{Module: "network", Tab: "overview", Ref: p.ID},
				})
				if len(out) >= lim {
					break
				}
			}
			return out, nil
		},
	}
}

func nonEmpty(items ...string) []string {
	out := make([]string, 0, len(items))
	for _, s := range items {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
