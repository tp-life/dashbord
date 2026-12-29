// 知识库回答写入与撤销。显式保留的答案属于普通笔记，沿用 notes 同步、备份和修订开关，授权票据仅驻留本机。
package notes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
)

var errAIWriteConflict = errors.New("目标笔记已更改、受保护或不再可用，请重新预览")

type aiUndoReq struct {
	UndoID     string `json:"undo_id"`
	NoteID     string `json:"note_id"`
	RevisionID string `json:"revision_id,omitempty"`
}

type aiWritePlan struct {
	WriteID string `json:"write_id"`
	Before  string `json:"before"`
	After   string `json:"after"`
	Title   string `json:"title"`
	current *Note
	next    string
}

// acceptedParts 验证 content（勾选结果字符串）是否为 answer（原始回答字符串）的有序段落子集。返回合法性，不允许客户端改写证据标号。
func acceptedParts(answer, content string) bool {
	if content == "" {
		return false
	}
	parts := strings.Split(content, "\n\n")
	i := 0
	for _, s := range strings.Split(answer, "\n\n") {
		if s = strings.TrimSpace(s); s != "" && s == strings.TrimSpace(parts[i]) {
			i++
			if i == len(parts) {
				return true
			}
		}
	}
	return false
}

// aiReferences 把正文中实际使用的已核验引用转换为稳定的宿主链接。参数为正文字符串和引用数组，返回出处段落，无额外读取或错误。
func aiReferences(content string, citations []AIEvidenceItem) string {
	refs := []string{}
	for _, c := range citations {
		if !strings.Contains(content, "["+c.EvidenceID+"]") {
			continue
		}
		// 只保留编号与弱引用，不复制标题或摘要，以便来源锁定后仍可隐藏元数据。
		link := "#notes/" + url.PathEscape(c.NoteID)
		if c.Link != nil {
			link = "#" + url.PathEscape(c.Link.Module) + "/" + url.PathEscape(c.Link.Tab)
			if c.Link.Ref != "" {
				link += "?ref=" + url.QueryEscape(c.Link.Ref)
			}
		}
		refs = append(refs, fmt.Sprintf("[%s](%s)", c.EvidenceID, link))
	}
	if len(refs) == 0 {
		return ""
	}
	return "\n\n> 参考出处：" + strings.Join(refs, " · ")
}

// planAIWrite 接收 ctx（请求上下文）及 req（已选段落、范围凭据与目标版本），返回局部差异及完整待写正文；任一来源、选区或目标失效均拒绝。
func (m *Module) planAIWrite(ctx context.Context, req AIApplySuggestionReq) (aiWritePlan, error) {
	var plan aiWritePlan
	citations, err := m.verifyAnswer(ctx, req.Proof)
	if err != nil {
		return plan, err
	}
	content := strings.TrimSpace(req.Content)
	if !acceptedParts(req.Proof.Answer, content) {
		return plan, errors.New("请勾选回答中的原始段落")
	}
	if req.Mode == "new_note" {
		if req.ParentID != "" {
			p, e := m.st.NoteProtection(req.ParentID)
			if e != nil || !p.AllowedForAI() {
				return plan, errAIWriteConflict
			}
		}
		plan.Title = strings.TrimSpace(req.Title)
		if plan.Title == "" {
			plan.Title = "AI 知识库整理"
		}
		plan.After = content + aiReferences(content, citations)
		plan.next = plan.After
		return plan, nil
	}
	p, err := m.st.NoteProtection(req.TargetNoteID)
	if err != nil || !p.AllowedForAI() {
		return plan, errAIWriteConflict
	}
	cur, err := m.st.GetNote(req.TargetNoteID)
	if err != nil || cur.Locked || cur.DeletedAt != nil || cur.AIExclude || !req.BaseUpdatedAt.Equal(cur.UpdatedAt) {
		return plan, errAIWriteConflict
	}
	plan.Title = cur.Title
	plan.current = cur
	plan.After = content
	switch req.Mode {
	case "append":
		plan.After += aiReferences(content, citations)
		plan.next = strings.TrimRight(cur.Content, "\n") + "\n\n" + plan.After
	case "replace_body":
		if req.Proof.Request.Scope != AIScopeNote || req.Proof.Request.NoteID != cur.ID {
			return plan, errAIWriteConflict
		}
		plan.Before = cur.Content
		plan.next = content
	case "insert_after", "replace_selection":
		scope := req.Proof.Request
		selection := strings.TrimSpace(scope.SelectionText)
		// 只有唯一、完整的 Markdown 原文匹配才能替换，富文本投影或多处同名片段不可猜测。
		if scope.Scope != AIScopeSelection || scope.NoteID != cur.ID || selection == "" || strings.Count(cur.Content, selection) != 1 {
			return plan, errors.New("选区无法唯一定位，请在源码模式重新选择完整段落")
		}
		plan.Before = selection
		if req.Mode == "insert_after" {
			plan.After = selection + "\n\n" + content
		}
		plan.next = strings.Replace(cur.Content, selection, plan.After, 1)
	default:
		return plan, errors.New("不支持的写入方式")
	}
	if len(plan.next) > maxNoteContent || cur.Content == plan.next {
		return plan, errors.New("内容未变化或超过笔记大小限制")
	}
	return plan, nil
}

// commitAIChange 接收原版笔记指针、待写正文和撤销新建标记，返回已提交笔记。单条条件更新同时核验版本和祖先权限；冲突时零行写入。
// 撤销新建时若已有下级页面必须拒绝，避免误回收他人新增资料。回收按普通更新同步，不能发出删除墓碑。
func (s *Store) commitAIChange(cur *Note, next string, trash bool) (*Note, error) {
	const guard = ` WHERE id=? AND updated_at=? AND content=? AND deleted_at IS NULL AND lock_iter=0 AND ai_exclude=0
 AND NOT EXISTS (WITH RECURSIVE parents(id,parent_id,blocked) AS (
 SELECT id,parent_id,(deleted_at IS NOT NULL OR lock_iter>0 OR ai_exclude=1) FROM notes_pages WHERE id=?
 UNION SELECT n.id,n.parent_id,(n.deleted_at IS NOT NULL OR n.lock_iter>0 OR n.ai_exclude=1) FROM notes_pages n JOIN parents p ON p.parent_id=n.id
 ) SELECT 1 FROM parents WHERE blocked)`
	now := time.Now().UTC()
	if !now.Truncate(time.Millisecond).After(cur.UpdatedAt.Truncate(time.Millisecond)) {
		now = cur.UpdatedAt.Add(time.Millisecond)
	}
	var res sql.Result
	var err error
	if trash {
		res, err = s.db.Exec(`UPDATE notes_pages SET deleted_at=?,trash_batch=?,trash_device=?,updated_at=?`+guard+` AND NOT EXISTS(SELECT 1 FROM notes_pages WHERE parent_id=?)`, now, uuid.NewString(), "AI 撤销", now, cur.ID, cur.UpdatedAt, cur.Content, cur.ID, cur.ID)
	} else {
		res, err = s.db.Exec(`UPDATE notes_pages SET content=?,excerpt=?,updated_at=?`+guard, next, NoteExcerpt(next), now, cur.ID, cur.UpdatedAt, cur.Content, cur.ID)
	}
	if err != nil {
		return nil, err
	}
	if n, e := res.RowsAffected(); e != nil || n != 1 {
		return nil, errAIWriteConflict
	}
	if trash {
		s.purgeDigests([]string{cur.ID}, false)
	} else {
		s.rebuildNoteLinks(cur.ID, next)
	}
	s.RecordSyncChange(SyncModNotes, "note", cur.ID, false)
	updated := *cur
	updated.Content = next
	updated.Excerpt = NoteExcerpt(next)
	updated.UpdatedAt = now
	return &updated, nil
}

// previewAIWrite 接收请求上下文和拟提交建议，核验并签发绑定目标、基线、出处与段落组合的单次凭据，异常不改笔记。
func (m *Module) previewAIWrite(ctx context.Context, req AIApplySuggestionReq) (aiWritePlan, error) {
	req.WriteID = ""
	plan, err := m.planAIWrite(ctx, req)
	if err != nil {
		return plan, err
	}
	plan.WriteID = m.grants.issue(aiDigest("write", req, plan.next))
	return plan, nil
}

// ApplyAISuggestion 接收用户勾选的写入请求，返回已保存笔记、修订与撤销凭据，版本冲突不覆盖。供无请求上下文的本地调用使用。
func (m *Module) ApplyAISuggestion(req AIApplySuggestionReq) (AIApplySuggestionRes, error) {
	return m.applyAI(context.Background(), req)
}

// applyAI 在 ctx（请求上下文）中重新计算 req（写入请求），先保存修订再条件写入，返回写入结果或错误。新建不伪造空白修订。
func (m *Module) applyAI(ctx context.Context, req AIApplySuggestionReq) (AIApplySuggestionRes, error) {
	var result AIApplySuggestionRes
	plan, err := m.planAIWrite(ctx, req)
	if err != nil {
		return result, err
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	// 同一预览仅可接受一次，避免双击生成重复的新笔记。过期后须重新核验，不自动重放请求。
	id := req.WriteID
	req.WriteID = ""
	if !m.grants.consume(id, aiDigest("write", req, plan.next)) {
		return result, errors.New("请重新预览即将写入的差异")
	}
	if cur := plan.current; cur != nil {
		// 显式命名修订不能被去重，否则撤销可能错误地指向更早版本。
		rev, _, err := m.st.SaveNoteRevision(cur.ID, cur.Title, cur.Icon, cur.Content, nil, "manual", "AI 建议写入前快照")
		if err != nil {
			return result, err
		}
		result.RevisionID = rev.ID
		result.Note, err = m.st.commitAIChange(cur, plan.next, false)
		if err != nil {
			return AIApplySuggestionRes{}, err
		}
	} else {
		result.Note, err = m.st.CreateNote(Note{ParentID: req.ParentID, Title: plan.Title, Content: plan.next})
		if err != nil {
			return result, err
		}
	}
	n := result.Note
	result.UndoID = m.grants.issue(aiDigest("undo", n.ID, n.UpdatedAt.UTC(), n.Content, result.RevisionID))
	m.changed(n.ID)
	return result, nil
}

// undoAI 接收 ctx（请求上下文）及 req（撤销票据、页面和修订标识），返回是否成功；锁定、后续改动或冒用票据均拒绝。
func (m *Module) undoAI(ctx context.Context, req aiUndoReq) (bool, error) {
	p, err := m.st.NoteProtection(req.NoteID)
	if err != nil || !p.AllowedForAI() {
		return false, errAIWriteConflict
	}
	n, err := m.st.GetNote(req.NoteID)
	if err != nil || !m.grants.check(req.UndoID, aiDigest("undo", req.NoteID, n.UpdatedAt.UTC(), n.Content, req.RevisionID), nil) {
		return false, errAIWriteConflict
	}
	var next string
	if req.RevisionID != "" {
		rev, _, err := m.st.GetNoteRevision(n.ID, req.RevisionID)
		if err != nil || rev.Locked {
			return false, errAIWriteConflict
		}
		next = rev.Content
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if _, err = m.st.commitAIChange(n, next, req.RevisionID == ""); err != nil {
		return false, err
	}
	m.grants.revoke(req.UndoID)
	m.changed(n.ID)
	return true, nil
}

// handleAIWritePreview 接收 HTTP 响应和请求，仅输出即将变更的局部差异，错误返回 400，无返回值。
func (m *Module) handleAIWritePreview(w http.ResponseWriter, r *http.Request) {
	serveAI(w, r, m.previewAIWrite)
}
