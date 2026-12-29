package notes

import (
	"context"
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
				u := t.Add(24*time.Hour - time.Nanosecond).UTC()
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
			u := t.Add(24*time.Hour - time.Nanosecond).UTC()
			pq.Before = &u
		} else {
			pq.Errors = append(pq.Errors, "无效的 before 日期："+req.Before)
		}
	}

	protMap, err := s.EffectiveProtectionMap()
	if err != nil {
		return NoteQueryRes{}, err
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

	// 预先读取目录父子关系用于路径构建与 in: 子树过滤。
	type treeMeta struct {
		parentID string
		title    string
	}
	tree := map[string]treeMeta{}
	rowsMeta, err := s.db.QueryContext(ctx, `SELECT id, COALESCE(parent_id, ''), title FROM notes_pages WHERE `+where)
	if err != nil {
		return NoteQueryRes{}, err
	}
	for rowsMeta.Next() {
		var id, pid, title string
		if rowsMeta.Scan(&id, &pid, &title) == nil {
			tree[id] = treeMeta{parentID: pid, title: title}
		}
	}
	_ = rowsMeta.Close()

	// 计算 in: 允许的目录及后代 ID 集合。
	var allowedFolderIDs map[string]bool
	if len(pq.InFolders) > 0 {
		allowedFolderIDs = map[string]bool{}
		childrenOf := map[string][]string{}
		for id, m := range tree {
			if m.parentID != "" {
				childrenOf[m.parentID] = append(childrenOf[m.parentID], id)
			}
		}
		markSubtree := func(rootID string) {
			stack := []string{rootID}
			for len(stack) > 0 {
				cur := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				if allowedFolderIDs[cur] {
					continue
				}
				allowedFolderIDs[cur] = true
				stack = append(stack, childrenOf[cur]...)
			}
		}
		for _, target := range pq.InFolders {
			tLower := strings.ToLower(target)
			for id, m := range tree {
				if id == target || strings.ToLower(strings.TrimSpace(m.title)) == tLower {
					markSubtree(id)
				}
			}
		}
	}

	buildPath := func(id string) []string {
		var rev []string
		cur := tree[id].parentID
		seen := map[string]bool{id: true}
		for depth := 0; cur != "" && depth < 32; depth++ {
			if seen[cur] {
				break
			}
			seen[cur] = true
			if m, ok := tree[cur]; ok {
				t := strings.TrimSpace(m.title)
				if t == "" {
					t = "无标题"
				}
				rev = append(rev, t)
				cur = m.parentID
			} else {
				break
			}
		}
		for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
			rev[i], rev[j] = rev[j], rev[i]
		}
		return rev
	}

	// 需要检查正文或未跑 v2 迁移时查询 content，否则走轻量投影列。
	needContent := len(pq.Terms) > 0 || len(pq.Phrases) > 0 || len(pq.Excludes) > 0 || len(pq.HasKinds) > 0 || !s.hasExcerptColumn()
	cols := noteMetaCols
	if needContent {
		cols = noteCols
	}

	// SQLite 初筛：把最长的必须词或短语推入 LIKE 减少扫描行（大小写不敏感由后续 Go 二次核验保证）。
	sqlWhere := where
	sqlArgs := append([]any{}, args...)
	if len(pq.Phrases) > 0 {
		sqlWhere += ` AND (title LIKE ? ESCAPE '\' OR content LIKE ? ESCAPE '\')`
		lp := likeArg(pq.Phrases[0])
		sqlArgs = append(sqlArgs, lp, lp)
	} else if len(pq.Terms) > 0 {
		longest := pq.Terms[0]
		for _, t := range pq.Terms[1:] {
			if len(t) > len(longest) {
				longest = t
			}
		}
		sqlWhere += ` AND (title LIKE ? ESCAPE '\' OR content LIKE ? ESCAPE '\' OR tags_json LIKE ? ESCAPE '\')`
		lp := likeArg(longest)
		sqlArgs = append(sqlArgs, lp, lp, lp)
	}

	rows, err := s.db.QueryContext(ctx, `SELECT `+cols+` FROM notes_pages WHERE `+sqlWhere, sqlArgs...)
	if err != nil {
		return NoteQueryRes{}, err
	}
	defer rows.Close()

	var hits []NoteQueryHit
	totalMatches := 0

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
		prot := protMap[n.ID]
		effLocked := n.Locked || prot.EffectiveLocked
		effAIExcl := n.AIExclude || prot.EffectiveAIExclude
		if req.ForAI && (effLocked || effAIExcl || prot.Trashed) {
			continue
		}
		if allowedFolderIDs != nil && !allowedFolderIDs[n.ID] {
			continue
		}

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
		combinedLower := titleLower + "\n" + tagsLower + "\n" + bodyLower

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
			if strings.Contains(combinedLower, strings.ToLower(ex)) {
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

		// 计算段落定位与匹配次数
		needles := append(append([]string{}, pq.Phrases...), pq.Terms...)
		matches := locateNoteMatches(body, needles, 5)
		matchCount := len(matches)
		if matchCount == 0 && (titleHits > 0 || len(pq.Phrases) > 0 || len(pq.TitleTerms) > 0) {
			matchCount = 1
		}

		// 评分：标题精确命中 > 短语命中 > 标题词覆盖 > 正文命中数
		score := 10
		rawLower := strings.ToLower(strings.TrimSpace(req.Query))
		if rawLower != "" && titleLower == rawLower {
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
		} else if len(matches) > 0 {
			snippet = matches[0].Snippet
		} else if len(needles) > 0 {
			snippet = NoteSearchSnippet(body, needles[0])
		} else if snippet == "" && body != "" {
			snippet = NoteExcerpt(body)
		}

		totalMatches += matchCount
		hits = append(hits, NoteQueryHit{
			ID:         n.ID,
			ParentID:   n.ParentID,
			Path:       buildPath(n.ID),
			Title:      n.Title,
			Icon:       n.Icon,
			Tags:       visibleTags,
			Locked:     effLocked,
			Pinned:     n.Pinned,
			Snippet:    snippet,
			MatchCount: matchCount,
			Matches:    matches,
			Score:      score,
			UpdatedAt:  n.UpdatedAt,
		})
	}
	if err := rows.Err(); err != nil {
		return NoteQueryRes{}, err
	}

	// 确定性排序：Score DESC -> UpdatedAt DESC -> ID ASC
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		if !hits[i].UpdatedAt.Equal(hits[j].UpdatedAt) {
			return hits[i].UpdatedAt.After(hits[j].UpdatedAt)
		}
		return hits[i].ID < hits[j].ID
	})

	totalNotes := len(hits)
	start := req.Offset
	if start > totalNotes {
		start = totalNotes
	}
	end := start + req.Limit
	if end > totalNotes {
		end = totalNotes
	}
	pageHits := hits[start:end]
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
		FTSAvailable: s.ProbeFTS5(),
		ParseErrors:  pq.Errors,
	}, nil
}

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

func locateNoteMatches(body string, needles []string, maxMatches int) []NoteMatchLocation {
	if body == "" || len(needles) == 0 {
		return nil
	}
	paras := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n\n")
	var out []NoteMatchLocation
	for idx, p := range paras {
		plain := plainMarkdown(p)
		if plain == "" {
			continue
		}
		pLower := strings.ToLower(plain)
		for _, needle := range needles {
			nl := strings.ToLower(strings.TrimSpace(needle))
			if nl == "" {
				continue
			}
			pos := strings.Index(pLower, nl)
			if pos < 0 {
				continue
			}
			out = append(out, NoteMatchLocation{
				ParagraphIndex: idx,
				Snippet:        NoteSearchSnippet(plain, needle),
				Offset:         pos,
				Length:         len(needle),
			})
			break
		}
		if len(out) >= maxMatches {
			break
		}
	}
	return out
}

// ---------------------------------------------------------------- HTTP handlers (Phase 2)

func (m *Module) handleTreePage(w http.ResponseWriter, r *http.Request) {
	parentID := r.URL.Query().Get("parent_id")
	if parentID == "" && r.URL.Query().Get("all") == "1" {
		parentID = "*"
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	page, err := m.st.ListNotesPaged(parentID, offset, limit)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, page)
}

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
