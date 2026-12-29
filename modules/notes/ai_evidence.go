// 笔记证据域规则。只有通过可见性核验的内容可以分段、建立向量、加入证据或用于出处预览。
package notes

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// 不展开双链、带别名的 Markdown 内链及实时引用。插件卡片中的快照可能保留已经撤权的标题与摘要。
var indirectAIRef = regexp.MustCompile(`(?is)!?\[\[.*?\]\]|!?\[[^\]]*\]\([^)]*\)|<(?:span|div)[^>]*data-[^>]*>.*?</(?:span|div)>|<!--.*?-->`)

// cleanAIText 接收 Markdown 字符串，返回去掉来源快照与内部控制标记后的原文，不读库且无错误。
func cleanAIText(src string) string {
	return strings.TrimSpace(indirectAIRef.ReplaceAllString(src, ""))
}

// 本地稀疏概念向量模型。中文双字词和英文单词用于字面匹配，相关词共享高权重维度。
// 向量在当前请求内按段生成并立即释放。模型、分段和内容版本变动时自动重建，不备份、不上传。
const semanticModel = "本地概念向量 v1 · 段落 v1"

var aiConcepts = [][]string{
	{"预算", "经费", "开销", "开支", "成本", "费用", "budget", "expense", "cost"},
	{"会议", "讨论", "例会", "沟通", "会谈", "meeting", "discussion"},
	{"日程", "日历", "时间表", "排期", "安排", "计划", "calendar", "schedule", "plan"},
	{"待办", "任务", "行动项", "工作项", "todo", "task", "action"},
	{"风险", "隐患", "危险", "故障", "risk", "hazard"},
	{"发布", "上线", "部署", "投产", "交付", "deploy", "release"},
	{"出行", "旅行", "旅游", "行程", "出差", "travel", "trip"},
	{"复盘", "小结", "总结", "回顾", "回溯", "review", "retrospective", "summary"},
	{"收入", "营收", "销售额", "收益", "revenue", "income"},
	{"汽车", "车辆", "轿车", "车子", "car", "automobile"},
	{"备份", "恢复", "还原", "容灾", "backup", "restore"},
	{"学习", "读书", "阅读", "课程", "learning", "study", "reading"},
	{"项目", "工程", "project"}, {"健康", "医疗", "保健", "health"},
	{"密码", "口令", "凭据", "password", "credential"},
}

// conceptVector 接收一段字符串，返回稀疏二元特征和概念权重。按字符切分避免截断中文，无外部调用及错误。
func conceptVector(text string) map[string]int {
	text = strings.ToLower(text)
	v := map[string]int{}
	var previous rune
	var word strings.Builder
	for _, r := range text + " " {
		if unicode.Is(unicode.Han, r) {
			if previous != 0 {
				v[string([]rune{previous, r})] = 1
			}
			previous = r
		} else {
			previous = 0
		}
		if unicode.IsLetter(r) && !unicode.Is(unicode.Han, r) || unicode.IsDigit(r) {
			word.WriteRune(r)
		} else if word.Len() > 0 {
			v[word.String()] = 1
			word.Reset()
		}
	}
	for i, words := range aiConcepts {
		for _, w := range words {
			if strings.Contains(text, w) {
				v[fmt.Sprintf("#%d", i)] = 4
				break
			}
		}
	}
	return v
}

// similarity 比较两个稀疏整数向量的余弦值；空向量相似度为零，无错误。先作整数累加保证多次重建次序一致。
func similarity(a, b map[string]int) float64 {
	var product, aa, bb int
	for k, v := range a {
		product += v * b[k]
		aa += v * v
	}
	for _, v := range b {
		bb += v * v
	}
	if aa == 0 || bb == 0 {
		return 0
	}
	return float64(product) / math.Sqrt(float64(aa)*float64(bb))
}

type evidenceRank struct {
	item  AIEvidenceItem
	score float64
}

// candidates 以 ctx（请求上下文）、req（显式范围）取得允许检索的 ID，返回候选集或查询错误；任何缺参都不回退到全库。
func (s *Store) candidates(ctx context.Context, req AIEvidenceReq) ([]string, error) {
	switch req.Scope {
	case AIScopeNote, AIScopeSelection:
		return []string{req.NoteID}, nil
	case AIScopeNotes:
		return req.NoteIDs, nil
	case AIScopeFolder:
		return s.NoteSubtreeIDs(req.FolderID)
	case AIScopeKB, AIScopeWorkbench, AIScopeSearch:
		q := strings.TrimSpace(req.Question)
		if req.Scope == AIScopeSearch {
			q = strings.TrimSpace(req.SearchQuery)
		}
		if q == "" {
			return nil, errors.New("请提供检索内容")
		}
		result, err := s.QueryNotes(ctx, NoteQueryReq{Query: q, ForAI: true, Limit: 200})
		if err != nil {
			return nil, err
		}
		if len(result.ParseErrors) > 0 {
			return nil, errors.New(strings.Join(result.ParseErrors, "、"))
		}
		ids := []string{}
		for _, n := range result.Hits {
			ids = append(ids, n.ID)
		}
		// 只有自由提问可以退回分词匹配。搜索面板里的标签、目录与排除条件必须保持原义。
		if len(ids) == 0 && req.Scope != AIScopeSearch && !req.Semantic {
			words := strings.FieldsFunc(q, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsPunct(r) })
			for _, word := range words[:min(4, len(words))] {
				if word == q || utf8.RuneCountInString(word) < 2 {
					continue
				}
				hits, e := s.QueryNotes(ctx, NoteQueryReq{Query: word, ForAI: true, Limit: 30})
				if e != nil {
					return nil, e
				}
				for _, hit := range hits.Hits {
					ids = append(ids, hit.ID)
				}
			}
		}
		return ids, nil
	default:
		return nil, errors.New("未知的 AI 资料范围")
	}
}

// bestEvidence 接收已核权页面、显式请求、字面关键词和可选查询向量，返回最高相关段及相似度；选区不属于原文时返回空结果。
func bestEvidence(n *Note, req AIEvidenceReq, terms []string, vector map[string]int) evidenceRank {
	title := cleanAIText(n.Title)
	best := evidenceRank{}
	text := strings.ReplaceAll(n.Content, "\r\n", "\n")
	for i, raw := range strings.Split(text, "\n\n") {
		part := cleanAIText(raw)
		if part == "" {
			continue
		}
		score := 0.0
		if req.Scope == AIScopeSelection {
			sel := strings.TrimSpace(req.SelectionText)
			if sel == "" || cleanAIText(sel) != sel {
				return evidenceRank{}
			}
			// 选区可能跨段，核验完整净化正文并按原段落起点定位；只发送选区文字，不额外发送页名。
			if !strings.Contains(cleanAIText(text), sel) && !strings.Contains(plainMarkdown(cleanAIText(text)), sel) {
				return evidenceRank{}
			}
			p := strings.Index(text, sel)
			if p >= 0 {
				i = strings.Count(text[:p], "\n\n")
			}
			return evidenceRank{item: AIEvidenceItem{NoteID: n.ID, NoteTitle: "当前选区", NoteUpdatedAt: n.UpdatedAt.UTC(), ParagraphIndex: i, Snippet: sel}, score: 1}
		}
		lower := strings.ToLower(part)
		first := -1
		for _, t := range terms {
			if t == "" {
				continue
			}
			if pos := strings.Index(lower, t); pos >= 0 {
				score += 2
				if first < 0 {
					first = pos
				}
			}
			if strings.Contains(strings.ToLower(title), t) {
				score++
			}
		}
		if vector != nil {
			score += similarity(vector, conceptVector(title+" "+part))
		}
		if best.item.Snippet != "" && score <= best.score {
			continue
		}
		// 将较长代码段的命中位置移入预算窗口，保持段号与普通搜索一致。
		if first > 0 && first < len(part) && utf8.ValidString(part[:first]) {
			before := []rune(part[:first])
			if len(before) > 150 {
				part = string(before[len(before)-150:]) + part[first:]
			}
		}
		item := AIEvidenceItem{NoteID: n.ID, NoteTitle: title, NoteUpdatedAt: n.UpdatedAt.UTC(), ParagraphIndex: i, Snippet: part}
		if anchors := ParseAnchors(raw); len(anchors) > 0 {
			item.AnchorID = anchors[0].AnchorID
		}
		best = evidenceRank{item: item, score: score}
	}
	return best
}

// ReadEvidence 用 ctx（请求上下文）和 req（限定范围）读取本地证据，返回可直接预览的片段或查询错误，不触发模型。
func (s *Store) ReadEvidence(ctx context.Context, req AIEvidenceReq) (AIEvidenceRes, error) {
	if req.Scope == "" {
		req.Scope = AIScopeNote
	}
	res := AIEvidenceRes{Scope: req.Scope, Evidence: []AIEvidenceItem{}}
	allowed, err := s.EffectiveProtectionMap()
	if err != nil {
		return res, err
	}
	ids, err := s.candidates(ctx, req)
	if err != nil {
		return res, err
	}
	var vector map[string]int
	if req.Semantic && req.Scope != AIScopeSelection {
		vector = conceptVector(req.Question)
		res.SemanticModel = semanticModel
	}
	q := req.Question
	if req.Scope == AIScopeSearch {
		q = req.SearchQuery
	}
	parsed := ParseNoteQuery(strings.ToLower(q), time.Local)
	terms := append(parsed.Terms, parsed.Phrases...)
	seen := map[string]bool{}
	var ranks []evidenceRank
	for _, id := range ids {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		if p, ok := allowed[id]; !ok || !p.AllowedForAI() {
			res.ExcludedCount++
			continue
		}
		n, err := s.GetNote(id)
		if err != nil || n.Locked || n.AIExclude || n.DeletedAt != nil {
			res.ExcludedCount++
			continue
		}
		// 单篇摘要、大纲与待办要覆盖后文，按段保留证据编号。命中相关问题时优先匹配段，等分保持原顺序。
		if req.Scope == AIScopeNote {
			for index, part := range strings.Split(strings.ReplaceAll(n.Content, "\r\n", "\n"), "\n\n") {
				paragraph := *n
				paragraph.Content = part
				rank := bestEvidence(&paragraph, req, terms, vector)
				rank.item.ParagraphIndex = index
				if rank.item.Snippet != "" {
					ranks = append(ranks, rank)
				}
			}
			continue
		}
		rank := bestEvidence(n, req, terms, vector)
		if rank.item.Snippet != "" {
			ranks = append(ranks, rank)
		}
	}
	// 全库可补充未逐字命中的语义结果。只扫描一份读快照，游标期间不嵌套查询，避免单连接死锁。
	// 显式多篇、目录和搜索结果不允许由向量近邻扩展范围。
	if vector != nil && (req.Scope == AIScopeKB || req.Scope == AIScopeWorkbench) {
		rows, err := s.db.QueryContext(ctx, `SELECT id,title,content,updated_at FROM notes_pages WHERE lock_iter=0 AND ai_exclude=0 AND deleted_at IS NULL ORDER BY id`)
		if err != nil {
			return res, err
		}
		defer rows.Close()
		for rows.Next() {
			var n Note
			if err := rows.Scan(&n.ID, &n.Title, &n.Content, &n.UpdatedAt); err != nil {
				return res, err
			}
			if p, ok := allowed[n.ID]; seen[n.ID] || !ok || !p.AllowedForAI() {
				continue
			}
			rank := bestEvidence(&n, req, terms, vector)
			if rank.score > 0 {
				rank.item.Snippet = truncateRunes(rank.item.Snippet, 1600)
				ranks = append(ranks, rank)
			}
		}
		if err := rows.Err(); err != nil {
			return res, err
		}
		rows.Close()
	}
	sort.SliceStable(ranks, func(i, j int) bool {
		if ranks[i].score == ranks[j].score {
			return ranks[i].item.NoteID < ranks[j].item.NoteID
		}
		return ranks[i].score > ranks[j].score
	})
	for _, r := range ranks {
		if !res.addEvidence(req, r.item) {
			break
		}
	}
	res.InsufficientEvidence = len(res.Evidence) == 0
	return res, nil
}

// addEvidence 按请求字符预算加入单条证据、分配本次会话的编号，返回是否还有容量，无外部错误。
func (r *AIEvidenceRes) addEvidence(req AIEvidenceReq, item AIEvidenceItem) bool {
	budget := req.MaxChars
	if budget <= 0 || budget > 24000 {
		budget = 8000
	}
	remain := budget - r.TotalChars
	if remain <= 0 || len(r.Evidence) >= 32 {
		return false
	}
	limit := min(remain, 1600)
	if req.Scope == AIScopeNote || req.Scope == AIScopeSelection {
		limit = remain
	}
	item.Snippet = truncateRunes(item.Snippet, limit)
	item.EvidenceID = fmt.Sprintf("ev-%d", len(r.Evidence)+1)
	r.Evidence = append(r.Evidence, item)
	r.TotalChars += utf8.RuneCountInString(item.Snippet)
	return true
}
