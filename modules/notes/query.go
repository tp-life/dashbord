package notes

import (
	"container/heap"
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tp-life/workbench/httpx"
)

// NoteQueryReq 是统一笔记检索请求（供侧栏快搜、独立面板与全局工作台搜索共用）。
type NoteQueryReq struct {
	allIDs       bool     // 仅供替换预览读取候选 ID，不参与 JSON 协议。
	NoteID       string   `json:"note_id,omitempty"`
	TitleFilter  string   `json:"title_filter,omitempty"`
	Query        string   `json:"query"`
	Tags         []string `json:"tags,omitempty"`
	FolderID     string   `json:"folder_id,omitempty"`
	After        string   `json:"after,omitempty"`
	Before       string   `json:"before,omitempty"`
	Has          []string `json:"has,omitempty"`
	ForAI        bool     `json:"for_ai,omitempty"`
	IncludeTrash bool     `json:"include_trash,omitempty"`
	Limit        int      `json:"limit,omitempty"`
	Offset       int      `json:"offset,omitempty"`
}

// NoteMatchLocation 描述一篇笔记中的一处段落命中定位（普通检索临时定位，不修改原文）。
type NoteMatchLocation struct {
	ParagraphIndex int    `json:"paragraph_index"`
	Snippet        string `json:"snippet"`
	Offset         int    `json:"offset"`
	Needle         string `json:"needle,omitempty"`
	AnchorID       string `json:"anchor_id,omitempty"`
	Length         int    `json:"length"`
}

// NoteQueryHit 是统一检索返回的单篇命中结果。
type NoteQueryHit struct {
	ID         string              `json:"id"`
	ParentID   string              `json:"parent_id,omitempty"`
	Path       []string            `json:"path,omitempty"`
	Title      string              `json:"title"`
	Icon       string              `json:"icon,omitempty"`
	Tags       []string            `json:"tags,omitempty"`
	Locked     bool                `json:"locked"`
	Pinned     bool                `json:"pinned"`
	Snippet    string              `json:"snippet"`
	MatchCount int                 `json:"match_count"`
	Matches    []NoteMatchLocation `json:"matches,omitempty"`
	Score      int                 `json:"score"`
	UpdatedAt  time.Time           `json:"updated_at"`
}

// NoteQueryRes 是统一检索响应。
type NoteQueryRes struct {
	Hits         []NoteQueryHit `json:"hits"`
	TotalNotes   int            `json:"total_notes"`
	TotalMatches int            `json:"total_matches"`
	HasMore      bool           `json:"has_more"`
	NextOffset   int            `json:"next_offset,omitempty"`
	FTSAvailable bool           `json:"fts_available"`
	ParseErrors  []string       `json:"parse_errors,omitempty"`
}

// ParsedNoteQuery 表示解析后的查询条件树。
type ParsedNoteQuery struct {
	Terms       []string
	Phrases     []string
	Excludes    []string
	Tags        []string
	ExcludeTags []string
	TitleTerms  []string
	InFolders   []string
	HasKinds    []string
	After       *time.Time
	Before      *time.Time
	Errors      []string
}

var (
	imgMDRe     = regexp.MustCompile(`!\[[^\]]*\]\([^)]+\)`)
	audioMDRe   = regexp.MustCompile(`data-audio=|\[audio\]|\.(mp3|wav|m4a|ogg|webm)\b`)
	fileMDRe    = regexp.MustCompile(`data-file=|/api/notes/attachments/`)
	diagramMDRe = regexp.MustCompile("data-diagram=|```mermaid")
	linkMDRe    = regexp.MustCompile(`\[\[[^\]]+\]\]|\[[^\]]+\]\([^)]+\)`)
)

// ParseNoteQuery 解析统一查询语法：
// 支持多关键词、双引号短语、"-" 排除词、tag:、in:、title:、after:、before:、has:。
func ParseNoteQuery(raw string, loc *time.Location) ParsedNoteQuery {
	if loc == nil {
		loc = time.Local
	}
	var pq ParsedNoteQuery
	s := strings.TrimSpace(raw)
	if s == "" {
		return pq
	}

	// 按空白切分，但保留双引号内部的完整短语。
	var tokens []string
	var cur strings.Builder
	inQuote := false
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		if r == '"' {
			if inQuote {
				if cur.Len() > 0 {
					tokens = append(tokens, `"`+cur.String()+`"`)
					cur.Reset()
				}
				inQuote = false
			} else {
				if cur.Len() > 0 {
					tokens = append(tokens, cur.String())
					cur.Reset()
				}
				inQuote = true
			}
			continue
		}
		if !inQuote && (r == ' ' || r == '\t' || r == '\n' || r == '\r') {
			if cur.Len() > 0 {
				tokens = append(tokens, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteRune(r)
	}
	if cur.Len() > 0 {
		if inQuote {
			pq.Errors = append(pq.Errors, "双引号短语未闭合")
			tokens = append(tokens, `"`+cur.String()+`"`)
		} else {
			tokens = append(tokens, cur.String())
		}
	}

	for _, tok := range tokens {
		if len(tok) >= 2 && strings.HasPrefix(tok, `"`) && strings.HasSuffix(tok, `"`) {
			phrase := strings.TrimSpace(tok[1 : len(tok)-1])
			if phrase != "" {
				pq.Phrases = append(pq.Phrases, phrase)
			}
			continue
		}
		if strings.HasPrefix(tok, "-") && len(tok) > 1 {
			sub := tok[1:]
			if strings.HasPrefix(strings.ToLower(sub), "tag:") {
				if tg := strings.TrimSpace(sub[4:]); tg != "" {
					pq.ExcludeTags = append(pq.ExcludeTags, tg)
				}
			} else {
				pq.Excludes = append(pq.Excludes, sub)
			}
			continue
		}
		lower := strings.ToLower(tok)
		switch {
		case strings.HasPrefix(lower, "tag:"):
			if v := strings.TrimSpace(tok[4:]); v != "" {
				pq.Tags = append(pq.Tags, v)
			}
		case strings.HasPrefix(lower, "in:"):
			if v := strings.TrimSpace(tok[3:]); v != "" {
				pq.InFolders = append(pq.InFolders, v)
			}
		case strings.HasPrefix(lower, "title:"):
			if v := strings.TrimSpace(tok[6:]); v != "" {
				pq.TitleTerms = append(pq.TitleTerms, v)
			}
		case strings.HasPrefix(lower, "has:"):
			if v := strings.ToLower(strings.TrimSpace(tok[4:])); v != "" {
				pq.HasKinds = append(pq.HasKinds, v)
			}
		case strings.HasPrefix(lower, "after:"):
			v := strings.TrimSpace(tok[6:])
			if t, err := time.ParseInLocation("2006-01-02", v, loc); err == nil {
				u := t.UTC()
				pq.After = &u
			} else {
				pq.Errors = append(pq.Errors, "无效的 after 日期格式（需 YYYY-MM-DD）："+v)
			}
		case strings.HasPrefix(lower, "before:"):
			v := strings.TrimSpace(tok[7:])
			if t, err := time.ParseInLocation("2006-01-02", v, loc); err == nil {
				u := t.AddDate(0, 0, 1).Add(-time.Nanosecond).UTC()
				pq.Before = &u
			} else {
				pq.Errors = append(pq.Errors, "无效的 before 日期格式（需 YYYY-MM-DD）："+v)
			}
		default:
			pq.Terms = append(pq.Terms, tok)
		}
	}
	return pq
}

// ProbeFTS5 探测当前 SQLite 驱动是否支持 FTS5。
func (s *Store) ProbeFTS5() bool {
	if s.db == nil {
		return false
	}
	var enabled int
	if err := s.db.QueryRow(`SELECT sqlite_compileoption_used('ENABLE_FTS5')`).Scan(&enabled); err == nil {
		return enabled == 1
	}
	return false
}

// rankedSearchHit 仅在本次请求有效。正文与匹配统计来自同一条权限查询，避免分页取摘要时再次读取已改变的正文。
type rankedSearchHit struct {
	hit  NoteQueryHit
	body string
}

// searchWindow 按最弱命中在堆顶维护前 offset+limit 项。高频词命中全库时，首页只保留当前页所需的正文。
type searchWindow []rankedSearchHit

// Len 返回窗口中的实际候选数，无参数，不会失败。
func (w searchWindow) Len() int { return len(w) }

// Less 判断有效索引 i、j 对应的候选是否应先淘汰。按分值、更新时间、稳定 ID 比较，越界表示内部错误。
func (w searchWindow) Less(i, j int) bool {
	a, b := w[i].hit, w[j].hit
	if a.Score != b.Score {
		return a.Score < b.Score
	}
	if !a.UpdatedAt.Equal(b.UpdatedAt) {
		return a.UpdatedAt.Before(b.UpdatedAt)
	}
	return a.ID > b.ID
}

// Swap 交换有效索引 i、j 对应的候选，不返回值，越界表示内部错误。
func (w searchWindow) Swap(i, j int) { w[i], w[j] = w[j], w[i] }

// Push 接收堆传入的 rankedSearchHit 值并追加，无返回值。类型错误表示内部调用约定被破坏。
func (w *searchWindow) Push(value any) { *w = append(*w, value.(rankedSearchHit)) }

// Pop 取出非空堆尾项，清除其正文引用后返回。仅由堆操作调用，空堆表示内部错误。
func (w *searchWindow) Pop() any {
	last := len(*w) - 1
	removed := (*w)[last]
	(*w)[last] = rankedSearchHit{}
	*w = (*w)[:last]
	return removed
}

// QueryNotes 执行统一全文与过滤检索：
// - 支持标题、标签、正文分担多关键词命中；
// - 原文二次核验，遵守锁定与 AI 排除继承权限；
// - 返回段落级临时定位与确定性排序。
func (s *Store) QueryNotes(ctx context.Context, req NoteQueryReq) (NoteQueryRes, error) {
	if req.Limit <= 0 {
		req.Limit = 50
	}
	if req.Limit > 200 {
		req.Limit = 200
	}
	if req.Offset < 0 {
		req.Offset = 0
	}

	pq := ParseNoteQuery(req.Query, time.Local)
	// 链接补全直接按标题字面量查询，无需对检索运算符做转义。
	literalTitle := strings.ToLower(strings.TrimSpace(req.TitleFilter))
	if literalTitle != "" {
		pq.TitleTerms = append(pq.TitleTerms, literalTitle)
	}
	for _, tg := range req.Tags {
		if t := strings.TrimSpace(tg); t != "" {
			pq.Tags = append(pq.Tags, t)
		}
	}
	if fid := strings.TrimSpace(req.FolderID); fid != "" {
		pq.InFolders = append(pq.InFolders, fid)
	}
	for _, hk := range req.Has {
		if h := strings.ToLower(strings.TrimSpace(hk)); h != "" {
			pq.HasKinds = append(pq.HasKinds, h)
		}
	}
	if req.After != "" {
		if t, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(req.After), time.Local); err == nil {
			u := t.UTC()
			pq.After = &u
		} else {
			pq.Errors = append(pq.Errors, "无效的 after 日期："+req.After)
		}
	}
	if req.Before != "" {
		if t, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(req.Before), time.Local); err == nil {
			u := t.AddDate(0, 0, 1).Add(-time.Nanosecond).UTC()
			pq.Before = &u
		} else {
			pq.Errors = append(pq.Errors, "无效的 before 日期："+req.Before)
		}
	}

	if err := ctx.Err(); err != nil {
		return NoteQueryRes{}, err
	}
	// 索引只是候选加速。取消时立即返回；缺少扩展或缓存损坏时仍允许使用原文查询。
	var candidates string
	var indexed bool
	if !req.IncludeTrash && req.NoteID == "" {
		candidates, indexed, _ = s.searchCandidates(ctx, pq, false)
		if err := ctx.Err(); err != nil {
			return NoteQueryRes{}, err
		}
	}
	where := `deleted_at IS NULL`
	if req.IncludeTrash {
		where = `1=1`
	}
	var args []any
	if pq.After != nil {
		where += ` AND updated_at >= ?`
		args = append(args, *pq.After)
	}
	if pq.Before != nil {
		where += ` AND updated_at <= ?`
		args = append(args, *pq.Before)
	}

	if req.NoteID != "" {
		where += " AND id=?"
		args = append(args, req.NoteID)
	}
	if indexed {
		// 空回收站时 deleted_at 的等值索引会误导未运行 ANALYZE 的 SQLite。
		// 一元加号保持 IS NULL 语义，排除这条低选择性索引，让计划按候选主键回表。
		where = strings.Replace(where, "deleted_at IS NULL", "+deleted_at IS NULL", 1)
		where += " AND id IN (SELECT value FROM json_each(?))"
		args = append(args, candidates)
	}
	// 单条 SQL 中同时读取祖先保护和正文，避免并发加锁后沿用旧权限。递归采用 UNION，
	// 环形目录也会终止。仅有显式目录筛选时计算子树，日期条件不限制父节点。
	prefix := `WITH RECURSIVE locked(id) AS (
   SELECT id FROM notes_pages WHERE lock_iter>0 UNION SELECT n.id FROM notes_pages n JOIN locked p ON n.parent_id=p.id),
   trashed(id) AS (SELECT id FROM notes_pages WHERE deleted_at IS NOT NULL UNION SELECT n.id FROM notes_pages n JOIN trashed p ON n.parent_id=p.id),
   excluded(id) AS (SELECT id FROM notes_pages WHERE ai_exclude<>0 UNION SELECT n.id FROM notes_pages n JOIN excluded p ON n.parent_id=p.id)`
	if !req.IncludeTrash || req.ForAI {
		where += " AND id NOT IN (SELECT id FROM trashed)"
	}
	if req.ForAI {
		// 同步可能先收到子页。只有在 64 层内确实找到根节点时才向模型暴露元数据，
		// 防止孤儿、目录环或异常深度绕过上级权限。关联子查询只追溯候选页，不枚举整库。
		where += ` AND id NOT IN (SELECT id FROM excluded) AND id NOT IN (SELECT id FROM locked)
        AND EXISTS (WITH RECURSIVE lineage(parent,depth) AS (
         SELECT notes_pages.parent_id,0 UNION ALL
         SELECT p.parent_id,lineage.depth+1 FROM notes_pages p JOIN lineage ON p.id=lineage.parent WHERE lineage.depth<64)
         SELECT 1 FROM lineage WHERE parent IS NULL OR parent='')`
	}
	if len(pq.InFolders) > 0 {
		var roots []string
		for _, folder := range pq.InFolders {
			rows, err := s.db.QueryContext(ctx, `SELECT id FROM notes_pages WHERE deleted_at IS NULL AND (id=? OR trim(title)=? COLLATE NOCASE) ORDER BY id=? DESC LIMIT 2`, folder, folder, folder)
			if err != nil {
				return NoteQueryRes{}, err
			}
			var ids []string
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err != nil {
					rows.Close()
					return NoteQueryRes{}, err
				}
				ids = append(ids, id)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return NoteQueryRes{}, err
			}
			if len(ids) > 1 && ids[0] != folder {
				pq.Errors = append(pq.Errors, "目录重名，请从筛选器选择完整路径："+folder)
				continue
			}
			if len(ids) > 0 {
				roots = append(roots, ids[0])
			}
		}
		data, _ := json.Marshal(roots)
		prefix += `, scope(id) AS (SELECT value FROM json_each(?) UNION SELECT n.id FROM notes_pages n JOIN scope p ON n.parent_id=p.id)`
		args = append([]any{string(data)}, args...)
		where += " AND id IN (SELECT id FROM scope)"
	}

	// 需要检查正文或未跑 v2 迁移时查询 content，否则走轻量投影列。
	needContent := len(pq.Terms) > 0 || len(pq.Phrases) > 0 || len(pq.Excludes) > 0 || len(pq.HasKinds) > 0 || !s.hasExcerptColumn()
	cols := noteMetaCols
	if needContent {
		cols = noteCols
	}

	cols = strings.Replace(cols, "lock_iter > 0", "id IN (SELECT id FROM locked)", 1)
	rows, err := s.db.QueryContext(ctx, prefix+` SELECT `+cols+` FROM notes_pages WHERE `+where, args...)
	if err != nil {
		return NoteQueryRes{}, err
	}
	defer rows.Close()

	var hits []NoteQueryHit
	totalMatches := 0
	needles := append(append([]string{}, pq.Phrases...), pq.Terms...)
	// 首轮只计算排序统计。对当前结果页再提取上下文，大量高频词命中时不为未显示页创建预览。
	var window searchWindow
	totalNotes := 0

	for rows.Next() {
		if ctx.Err() != nil {
			return NoteQueryRes{}, ctx.Err()
		}
		var n Note
		if needContent {
			n, err = scanNote(rows)
		} else {
			n, err = scanNoteMeta(rows)
		}
		if err != nil {
			return NoteQueryRes{}, err
		}
		effLocked := n.Locked
		var visibleTags []string
		if !effLocked {
			visibleTags = n.Tags
		}
		if !hasAllTags(visibleTags, pq.Tags) {
			continue
		}
		if len(pq.ExcludeTags) > 0 {
			skip := false
			for _, et := range pq.ExcludeTags {
				if hasAllTags(visibleTags, []string{et}) {
					skip = true
					break
				}
			}
			if skip {
				continue
			}
		}

		body := ""
		if !effLocked {
			body = n.Content
		}

		if len(pq.HasKinds) > 0 && !matchesHasKinds(body, effLocked, pq.HasKinds) {
			continue
		}

		titleLower := strings.ToLower(n.Title)
		bodyLower := strings.ToLower(body)
		tagsLower := strings.ToLower(strings.Join(visibleTags, " "))

		// 标题限定词检查
		okTitle := true
		for _, tt := range pq.TitleTerms {
			if !strings.Contains(titleLower, strings.ToLower(tt)) {
				okTitle = false
				break
			}
		}
		if !okTitle {
			continue
		}

		// 排除词检查
		excluded := false
		for _, ex := range pq.Excludes {
			if term := strings.ToLower(ex); strings.Contains(titleLower, term) || strings.Contains(tagsLower, term) || strings.Contains(bodyLower, term) {
				excluded = true
				break
			}
		}
		if excluded {
			continue
		}

		// 精确短语检查
		phraseOk := true
		for _, ph := range pq.Phrases {
			phLower := strings.ToLower(ph)
			if !strings.Contains(titleLower, phLower) && !strings.Contains(bodyLower, phLower) {
				phraseOk = false
				break
			}
		}
		if !phraseOk {
			continue
		}

		// 多关键词检查（所有词必须命中，允许标题、标签与正文共同分担）
		termsOk := true
		titleHits := 0
		for _, term := range pq.Terms {
			tl := strings.ToLower(term)
			inTitle := strings.Contains(titleLower, tl)
			inTags := strings.Contains(tagsLower, tl)
			inBody := strings.Contains(bodyLower, tl)
			if !inTitle && !inTags && !inBody {
				termsOk = false
				break
			}
			if inTitle {
				titleHits++
			}
		}
		if !termsOk {
			continue
		}

		totalNotes++
		if req.allIDs {
			hits = append(hits, NoteQueryHit{ID: n.ID})
			continue
		}
		matchCount := 0
		for _, needle := range needles {
			matchCount += strings.Count(bodyLower, strings.ToLower(needle))
		}
		if matchCount == 0 && (titleHits > 0 || len(pq.Phrases) > 0 || len(pq.TitleTerms) > 0) {
			matchCount = 1
		}

		// 评分：标题精确命中 > 短语命中 > 标题词覆盖 > 正文命中数
		score := 10
		rawLower := strings.ToLower(strings.TrimSpace(req.Query))
		if literalTitle != "" && strings.HasPrefix(titleLower, literalTitle) {
			score += 100
		}
		if rawLower != "" && titleLower == rawLower || literalTitle != "" && titleLower == literalTitle {
			score += 1000
		}
		for _, ph := range pq.Phrases {
			if strings.Contains(titleLower, strings.ToLower(ph)) {
				score += 300
			} else {
				score += 120
			}
		}
		score += titleHits * 80
		score += matchCount * 10
		if n.Pinned {
			score += 5
		}

		snippet := n.Excerpt
		if effLocked {
			snippet = ""
		}
		totalMatches += matchCount
		candidate := NoteQueryHit{
			ID:       n.ID,
			ParentID: n.ParentID,

			Title:      n.Title,
			Icon:       n.Icon,
			Tags:       visibleTags,
			Locked:     effLocked,
			Pinned:     n.Pinned,
			Snippet:    snippet,
			MatchCount: matchCount,

			Score:     score,
			UpdatedAt: n.UpdatedAt,
		}
		// 不直接相加不可信 offset 与 limit，防止整型溢出使越界页意外命中。
		heap.Push(&window, rankedSearchHit{hit: candidate, body: body})
		if len(window)-req.Offset > req.Limit {
			heap.Pop(&window)
		}
	}
	if err := rows.Err(); err != nil {
		return NoteQueryRes{}, err
	}

	// 仅排序保留下来的窗口，后续摘要只需处理屏幕上这一页的正文。
	sort.Sort(sort.Reverse(window))
	start := min(req.Offset, totalNotes)
	end := len(window)
	pageHits := make([]NoteQueryHit, 0, max(0, end-start))
	if req.allIDs {
		pageHits = hits
		end = totalNotes
	} else if start < end {
		for _, entry := range window[start:end] {
			pageHits = append(pageHits, entry.hit)
		}
		// 只对本页命中项沿父链回溯，不让十万篇库中的无关项进入 Go 堆。
		ids := make([]string, len(pageHits))
		byID := map[string]int{}
		for i, h := range pageHits {
			if body := window[start+i].body; body != "" {
				matches, _ := locateNoteMatches(body, needles, 32)
				pageHits[i].Matches = matches
				if len(matches) > 0 {
					pageHits[i].Snippet = matches[0].Snippet
				} else {
					pageHits[i].Snippet = NoteExcerpt(body)
				}
			}
			ids[i] = h.ID
			byID[h.ID] = i
		}
		data, _ := json.Marshal(ids)
		paths, err := s.db.QueryContext(ctx, `WITH RECURSIVE path(root,id,depth) AS (
   SELECT id,parent_id,1 FROM notes_pages WHERE id IN (SELECT value FROM json_each(?))
   UNION ALL SELECT path.root,n.parent_id,path.depth+1 FROM notes_pages n JOIN path ON path.id=n.id WHERE path.depth<64)
   SELECT path.root,COALESCE(NULLIF(trim(n.title),''),'无标题') FROM path JOIN notes_pages n ON n.id=path.id ORDER BY depth DESC`, string(data))
		if err != nil {
			return NoteQueryRes{}, err
		}
		defer paths.Close()
		for paths.Next() {
			var id, title string
			if err := paths.Scan(&id, &title); err != nil {
				return NoteQueryRes{}, err
			}
			i := byID[id]
			pageHits[i].Path = append(pageHits[i].Path, title)
		}
		if err := paths.Err(); err != nil {
			return NoteQueryRes{}, err
		}
	}
	if pageHits == nil {
		pageHits = []NoteQueryHit{}
	}
	hasMore := end < totalNotes
	nextOffset := 0
	if hasMore {
		nextOffset = end
	}

	return NoteQueryRes{
		Hits:         pageHits,
		TotalNotes:   totalNotes,
		TotalMatches: totalMatches,
		HasMore:      hasMore,
		NextOffset:   nextOffset,
		FTSAvailable: indexed,
		ParseErrors:  pq.Errors,
	}, nil
}

// matchesHasKinds 根据可见正文 body、锁状态 locked 和条件 kinds 判定是否全部满足。返回布尔值，无错误。
func matchesHasKinds(body string, locked bool, kinds []string) bool {
	for _, k := range kinds {
		switch k {
		case "locked":
			if !locked {
				return false
			}
		case "image", "img":
			if locked || !imgMDRe.MatchString(body) {
				return false
			}
		case "audio":
			if locked || !audioMDRe.MatchString(strings.ToLower(body)) {
				return false
			}
		case "file", "attachment":
			if locked || !fileMDRe.MatchString(body) {
				return false
			}
		case "diagram":
			if locked || !diagramMDRe.MatchString(body) {
				return false
			}
		case "link":
			if locked || !linkMDRe.MatchString(body) {
				return false
			}
		}
	}
	return true
}

// locateNoteMatches 按正文顺序返回临时段落位置及总命中数。body 是原始 Markdown，
// needles 为查询词，maxMatches 限制预览体积，不截断统计。无匹配时返回空切片和零，无错误。
// 与持久锚点共用代码围栏分段规则。偏移按 Unicode 字符计算，避免中文按字节切断。
func locateNoteMatches(body string, needles []string, maxMatches int) ([]NoteMatchLocation, int) {
	if body == "" || len(needles) == 0 {
		return nil, 0
	}
	var out []NoteMatchLocation
	count := 0
	// 复用段落锚点解析的空行边界。围栏内部空行不是段落，锚点注释不计入可见段落。
	startByte, idx := 0, 0
	spans := ParseAnchors(body)
	boundaries := append(anchorLines(body), anchorLine{start: len(body), after: len(body)})
	for _, line := range boundaries {
		blockStart := startByte
		block := strings.TrimRight(body[startByte:line.start], "\r\n")
		startByte = line.after
		if block == "" {
			continue
		}
		anchor := ""
		for _, span := range spans {
			if blockStart >= span.start && blockStart < span.end {
				anchor = span.AnchorID
				break
			}
		}
		plain := strings.ToLower(block)
		for _, needle := range needles {
			nl := strings.ToLower(needle)
			if nl == "" {
				continue
			}
			count += strings.Count(plain, nl)
			for at := 0; len(out) < maxMatches; {
				pos := strings.Index(plain[at:], nl)
				if pos < 0 {
					break
				}
				pos += at
				start := utf8.RuneCountInString(plain[:pos])
				length := utf8.RuneCountInString(nl)
				text := []rune(block)
				snippet := string(text[max(0, start-42):min(len(text), start+length+64)])
				out = append(out, NoteMatchLocation{ParagraphIndex: idx, Snippet: snippet, Offset: start, Length: length, Needle: needle, AnchorID: anchor})
				at = pos + len(nl)
			}
		}
		idx++
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].ParagraphIndex < out[j].ParagraphIndex || out[i].ParagraphIndex == out[j].ParagraphIndex && out[i].Offset < out[j].Offset
	})
	return out, count
}

// ---------------------------------------------------------------- HTTP handlers (Phase 2)

// handleTreePage 从请求 r 读取分页参数，向 w 写入元数据或数据库错误，无返回值。
func (m *Module) handleTreePage(w http.ResponseWriter, r *http.Request) {
	parentID := r.URL.Query().Get("parent_id")
	if parentID == "" && r.URL.Query().Get("all") == "1" {
		parentID = "*"
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	q := r.URL.Query()
	if q.Get("facets") == "1" {
		m.handleNoteFacets(w, r)
		return
	}
	page, err := m.st.listNotePage(r.Context(), parentID, offset, limit, q.Get("sort"), q.Get("tag"), q.Get("ids"))
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, page)
}

// handleQueryNotes 解析请求 r 并向 w 写入统一结果或请求、存储错误，无返回值。
func (m *Module) handleQueryNotes(w http.ResponseWriter, r *http.Request) {
	var req NoteQueryReq
	if r.Method == http.MethodPost {
		if err := decode(w, r, &req); err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
	} else {
		q := r.URL.Query()
		req.Query = q.Get("q")
		req.FolderID = q.Get("folder_id")
		req.After = q.Get("after")
		req.Before = q.Get("before")
		req.Limit, _ = strconv.Atoi(q.Get("limit"))
		req.Offset, _ = strconv.Atoi(q.Get("offset"))
		if tags := strings.TrimSpace(q.Get("tags")); tags != "" {
			req.Tags = strings.Split(tags, ",")
		}
	}
	res, err := m.st.QueryNotes(r.Context(), req)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

// handleNoteFacets 获取全库可见标签的计数，供分页侧栏异步加载。r 控制取消，w 输出 JSON 或数据库失败，无返回值。
// 聚合独立于首屏目录，避免标签统计阻塞首屏。锁定或已删除节点的子树不能通过计数泄露标签。
func (m *Module) handleNoteFacets(w http.ResponseWriter, r *http.Request) {
	rows, err := m.st.db.QueryContext(r.Context(), `WITH RECURSIVE hidden(id) AS (
 SELECT id FROM notes_pages WHERE lock_iter>0 OR deleted_at IS NOT NULL
 UNION SELECT n.id FROM notes_pages n JOIN hidden p ON n.parent_id=p.id)
 SELECT t.value,COUNT(*) FROM notes_pages n,json_each(CASE WHEN json_valid(n.tags_json) THEN n.tags_json ELSE '[]' END) t
 WHERE n.id NOT IN (SELECT id FROM hidden) GROUP BY t.value COLLATE NOCASE ORDER BY COUNT(*) DESC,t.value`)
	if err != nil {
		httpx.WriteErr(w, 500, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var tag string
		var n int
		if err := rows.Scan(&tag, &n); err != nil {
			httpx.WriteErr(w, 500, err)
			return
		}
		out = append(out, map[string]any{"tag": tag, "count": n})
	}
	if err := rows.Err(); err != nil {
		httpx.WriteErr(w, 500, err)
		return
	}
	httpx.WriteJSON(w, 200, out)
}
