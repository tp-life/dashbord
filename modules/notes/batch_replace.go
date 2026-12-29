package notes

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/httpx"
)

// BatchReplaceReq 描述批量替换预览请求。
type BatchReplaceReq struct {
	Find          string   `json:"find"`
	Replace       string   `json:"replace"`
	NoteIDs       []string `json:"note_ids,omitempty"`
	Query         string   `json:"query,omitempty"`
	FolderID      string   `json:"folder_id,omitempty"`
	CaseSensitive bool     `json:"case_sensitive,omitempty"`
	WholeWord     bool     `json:"whole_word,omitempty"`
	UseRegex      bool     `json:"use_regex,omitempty"`
}

// BatchReplacePreviewItem 描述单篇笔记的替换预览结果。
type BatchReplacePreviewItem struct {
	NoteID        string    `json:"note_id"`
	Title         string    `json:"title"`
	BaseUpdatedAt time.Time `json:"base_updated_at"`
	MatchCount    int       `json:"match_count"`
	BeforeSnippet string    `json:"before_snippet"`
	AfterSnippet  string    `json:"after_snippet"`
}

// BatchReplaceSkip 描述被跳过未参与替换的笔记及原因。
type BatchReplaceSkip struct {
	NoteID string `json:"note_id"`
	Title  string `json:"title"`
	Reason string `json:"reason"`
}

// BatchReplacePreviewRes 是批量替换预览响应。
type BatchReplacePreviewRes struct {
	Items        []BatchReplacePreviewItem `json:"items"`
	Skipped      []BatchReplaceSkip        `json:"skipped,omitempty"`
	TotalMatches int                       `json:"total_matches"`
}

// BatchReplaceTarget 指定要执行替换的单个笔记及其预览时的版本基线。
type BatchReplaceTarget struct {
	NoteID        string    `json:"note_id"`
	BaseUpdatedAt time.Time `json:"base_updated_at"`
}

// BatchReplaceApplyReq 描述批量替换执行请求。
type BatchReplaceApplyReq struct {
	Find          string               `json:"find"`
	Replace       string               `json:"replace"`
	CaseSensitive bool                 `json:"case_sensitive,omitempty"`
	WholeWord     bool                 `json:"whole_word,omitempty"`
	UseRegex      bool                 `json:"use_regex,omitempty"`
	Targets       []BatchReplaceTarget `json:"targets"`
}

// BatchReplaceApplyRes 描述批量替换执行结果，支持按 BatchID 整批撤销。
type BatchReplaceApplyRes struct {
	BatchID       string             `json:"batch_id"`
	AppliedCount  int                `json:"applied_count"`
	TotalReplaced int                `json:"total_replaced"`
	AppliedIDs    []string           `json:"applied_ids"`
	Failed        []BatchReplaceSkip `json:"failed,omitempty"`
}

// BatchReplaceUndoRes 描述整批撤销结果。
type BatchReplaceUndoRes struct {
	BatchID     string             `json:"batch_id"`
	RestoredIDs []string           `json:"restored_ids"`
	Skipped     []BatchReplaceSkip `json:"skipped,omitempty"`
}

type replaceBatchEntry struct {
	NoteID         string
	Title          string
	RevisionID     string
	AfterUpdatedAt time.Time
}

type replaceBatchRegistry struct {
	mu      sync.Mutex
	batches map[string][]replaceBatchEntry
}

var globalReplaceBatches = &replaceBatchRegistry{batches: map[string][]replaceBatchEntry{}}

func (r *replaceBatchRegistry) put(batchID string, entries []replaceBatchEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.batches) > 64 {
		// 仅保留最近一批，避免内存无限增长。
		for k := range r.batches {
			delete(r.batches, k)
			if len(r.batches) <= 32 {
				break
			}
		}
	}
	r.batches[batchID] = entries
}

func (r *replaceBatchRegistry) get(batchID string) ([]replaceBatchEntry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.batches[batchID]
	return v, ok
}

// protectedMarkdownRe 匹配批量替换绝不可改写的区域：
// 1. HTML 注释（含受控段落锚点）；
// 2. 内嵌系统块 <div data-...>...</div>；
// 3. Markdown 链接/图片目标 URL 部分 ](...)。
var protectedMarkdownRe = regexp.MustCompile(`<!--[\s\S]*?-->|<div\s+data-[^>]*>[\s\S]*?</div>|\]\([^)\n]*\)`)

func compileReplaceMatcher(find string, caseSensitive, wholeWord, useRegex bool) (*regexp.Regexp, error) {
	if find == "" {
		return nil, errors.New("查找内容不能为空")
	}
	if len(find) > 256 {
		return nil, errors.New("查找表达式过长（上限 256 字符）")
	}
	pattern := find
	if !useRegex {
		pattern = regexp.QuoteMeta(find)
	}
	if wholeWord {
		pattern = `\b` + pattern + `\b`
	}
	if !caseSensitive {
		pattern = `(?i)` + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, errors.New("查找正则表达式无效：" + err.Error())
	}
	return re, nil
}

// replaceProtectedMarkdown 仅在 Markdown 可写正文区间执行替换，严格跳过 HTML 注释、系统块与链接目标 URL。
func replaceProtectedMarkdown(src string, re *regexp.Regexp, repl string, literal bool) (string, int) {
	protected := protectedMarkdownRe.FindAllStringIndex(src, -1)
	if len(protected) == 0 {
		return replaceSegment(src, re, repl, literal)
	}
	var out strings.Builder
	out.Grow(len(src))
	pos := 0
	total := 0
	for _, span := range protected {
		if span[0] > pos {
			seg, n := replaceSegment(src[pos:span[0]], re, repl, literal)
			out.WriteString(seg)
			total += n
		}
		out.WriteString(src[span[0]:span[1]])
		pos = span[1]
	}
	if pos < len(src) {
		seg, n := replaceSegment(src[pos:], re, repl, literal)
		out.WriteString(seg)
		total += n
	}
	return out.String(), total
}

func replaceSegment(seg string, re *regexp.Regexp, repl string, literal bool) (string, int) {
	matches := re.FindAllStringIndex(seg, -1)
	if len(matches) == 0 {
		return seg, 0
	}
	if literal {
		return re.ReplaceAllLiteralString(seg, repl), len(matches)
	}
	return re.ReplaceAllString(seg, repl), len(matches)
}

// PreviewBatchReplace 生成批量替换预览：跳过加锁页与回收站，仅替换可写正文区间。
func (s *Store) PreviewBatchReplace(ctx context.Context, req BatchReplaceReq) (BatchReplacePreviewRes, error) {
	re, err := compileReplaceMatcher(req.Find, req.CaseSensitive, req.WholeWord, req.UseRegex)
	if err != nil {
		return BatchReplacePreviewRes{}, err
	}

	var candidateIDs []string
	if len(req.NoteIDs) > 0 {
		candidateIDs = req.NoteIDs
	} else {
		qRes, err := s.QueryNotes(ctx, NoteQueryReq{
			Query:    req.Query,
			FolderID: req.FolderID,
			Limit:    200,
		})
		if err != nil {
			return BatchReplacePreviewRes{}, err
		}
		for _, h := range qRes.Hits {
			candidateIDs = append(candidateIDs, h.ID)
		}
	}

	out := BatchReplacePreviewRes{Items: []BatchReplacePreviewItem{}}
	seen := map[string]bool{}
	for _, id := range candidateIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		n, err := s.GetNote(id)
		if err != nil {
			continue
		}
		if n.DeletedAt != nil {
			out.Skipped = append(out.Skipped, BatchReplaceSkip{NoteID: n.ID, Title: n.Title, Reason: "在回收站中"})
			continue
		}
		if n.Locked {
			out.Skipped = append(out.Skipped, BatchReplaceSkip{NoteID: n.ID, Title: n.Title, Reason: "加密笔记已跳过"})
			continue
		}
		after, count := replaceProtectedMarkdown(n.Content, re, req.Replace, !req.UseRegex)
		if count == 0 || after == n.Content {
			continue
		}
		out.TotalMatches += count
		out.Items = append(out.Items, BatchReplacePreviewItem{
			NoteID:        n.ID,
			Title:         n.Title,
			BaseUpdatedAt: n.UpdatedAt.UTC(),
			MatchCount:    count,
			BeforeSnippet: NoteSearchSnippet(n.Content, req.Find),
			AfterSnippet:  NoteSearchSnippet(after, req.Replace),
		})
	}
	return out, nil
}

// ApplyBatchReplace 逐篇校验版本并执行批量替换；修改前保留修订快照，冲突项不覆盖并逐项报告。
func (s *Store) ApplyBatchReplace(_ context.Context, req BatchReplaceApplyReq) (BatchReplaceApplyRes, error) {
	re, err := compileReplaceMatcher(req.Find, req.CaseSensitive, req.WholeWord, req.UseRegex)
	if err != nil {
		return BatchReplaceApplyRes{}, err
	}
	batchID := uuid.NewString()
	res := BatchReplaceApplyRes{BatchID: batchID, AppliedIDs: []string{}}
	var entries []replaceBatchEntry

	for _, t := range req.Targets {
		cur, err := s.GetNote(t.NoteID)
		if err != nil {
			res.Failed = append(res.Failed, BatchReplaceSkip{NoteID: t.NoteID, Reason: "笔记不存在"})
			continue
		}
		if cur.DeletedAt != nil {
			res.Failed = append(res.Failed, BatchReplaceSkip{NoteID: cur.ID, Title: cur.Title, Reason: "笔记已在回收站中"})
			continue
		}
		if cur.Locked {
			res.Failed = append(res.Failed, BatchReplaceSkip{NoteID: cur.ID, Title: cur.Title, Reason: "加密笔记已跳过"})
			continue
		}
		if !t.BaseUpdatedAt.IsZero() && !cur.UpdatedAt.UTC().Truncate(time.Millisecond).Equal(t.BaseUpdatedAt.UTC().Truncate(time.Millisecond)) {
			res.Failed = append(res.Failed, BatchReplaceSkip{NoteID: cur.ID, Title: cur.Title, Reason: "版本已变更，已跳过以防覆盖"})
			continue
		}
		after, count := replaceProtectedMarkdown(cur.Content, re, req.Replace, !req.UseRegex)
		if count == 0 || after == cur.Content {
			continue
		}
		rev, _, rerr := s.SaveNoteRevision(cur.ID, cur.Title, cur.Icon, cur.Content, nil, "external", "批量替换前快照 · "+batchID[:8])
		if rerr != nil {
			res.Failed = append(res.Failed, BatchReplaceSkip{NoteID: cur.ID, Title: cur.Title, Reason: "保存修订快照失败：" + rerr.Error()})
			continue
		}
		revID := ""
		if rev != nil {
			revID = rev.ID
		} else if list, lerr := s.ListNoteRevisions(cur.ID); lerr == nil && len(list) > 0 {
			revID = list[0].ID
		}
		updated, uerr := s.UpdateNote(cur.ID, NotePatch{Content: &after})
		if uerr != nil {
			res.Failed = append(res.Failed, BatchReplaceSkip{NoteID: cur.ID, Title: cur.Title, Reason: "写入失败：" + uerr.Error()})
			continue
		}
		res.AppliedCount++
		res.TotalReplaced += count
		res.AppliedIDs = append(res.AppliedIDs, cur.ID)
		entries = append(entries, replaceBatchEntry{
			NoteID:         cur.ID,
			Title:          cur.Title,
			RevisionID:     revID,
			AfterUpdatedAt: updated.UpdatedAt.UTC(),
		})
	}
	if len(entries) > 0 {
		globalReplaceBatches.put(batchID, entries)
	}
	return res, nil
}

// UndoBatchReplace 整批撤销指定批次的替换：仅自动恢复仍停留在批次结果版本的页面，后续被修改的页面跳过并提示。
func (s *Store) UndoBatchReplace(_ context.Context, batchID string) (BatchReplaceUndoRes, error) {
	entries, ok := globalReplaceBatches.get(batchID)
	if !ok {
		return BatchReplaceUndoRes{}, errors.New("未找到可撤销的替换批次记录")
	}
	res := BatchReplaceUndoRes{BatchID: batchID, RestoredIDs: []string{}}
	for _, e := range entries {
		cur, err := s.GetNote(e.NoteID)
		if err != nil {
			res.Skipped = append(res.Skipped, BatchReplaceSkip{NoteID: e.NoteID, Title: e.Title, Reason: "笔记已不存在"})
			continue
		}
		if cur.Locked {
			res.Skipped = append(res.Skipped, BatchReplaceSkip{NoteID: cur.ID, Title: cur.Title, Reason: "笔记已加锁，需解锁后手动恢复"})
			continue
		}
		if !cur.UpdatedAt.UTC().Truncate(time.Millisecond).Equal(e.AfterUpdatedAt.UTC().Truncate(time.Millisecond)) {
			res.Skipped = append(res.Skipped, BatchReplaceSkip{NoteID: cur.ID, Title: cur.Title, Reason: "该笔记在替换后已被修改，已跳过自动回退"})
			continue
		}
		rev, _, err := s.GetNoteRevision(e.NoteID, e.RevisionID)
		if err != nil {
			res.Skipped = append(res.Skipped, BatchReplaceSkip{NoteID: cur.ID, Title: cur.Title, Reason: "缺少替换前快照"})
			continue
		}
		_, _, _ = s.SaveNoteRevision(cur.ID, cur.Title, cur.Icon, cur.Content, nil, "restore", "撤销批量替换前备份")
		content := rev.Content
		if _, err := s.UpdateNote(cur.ID, NotePatch{Content: &content}); err != nil {
			res.Skipped = append(res.Skipped, BatchReplaceSkip{NoteID: cur.ID, Title: cur.Title, Reason: "恢复失败：" + err.Error()})
			continue
		}
		res.RestoredIDs = append(res.RestoredIDs, cur.ID)
	}
	return res, nil
}

func (m *Module) handleBatchReplacePreview(w http.ResponseWriter, r *http.Request) {
	var req BatchReplaceReq
	if err := decode(w, r, &req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := m.st.PreviewBatchReplace(r.Context(), req)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (m *Module) handleBatchReplaceApply(w http.ResponseWriter, r *http.Request) {
	var req BatchReplaceApplyReq
	if err := decode(w, r, &req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := m.st.ApplyBatchReplace(r.Context(), req)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if res.AppliedCount > 0 {
		m.changed("")
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (m *Module) handleBatchReplaceUndo(w http.ResponseWriter, r *http.Request) {
	var in struct {
		BatchID string `json:"batch_id"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := m.st.UndoBatchReplace(r.Context(), strings.TrimSpace(in.BatchID))
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if len(res.RestoredIDs) > 0 {
		m.changed("")
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}
