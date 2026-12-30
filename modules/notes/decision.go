// 架构决策采纳只开放给笔记界面。模型工具和项目创建能力不能写入采纳状态。
package notes

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"dashbord/modules/notes/domain/knowledge"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/httpx"
	wbstore "github.com/tp-life/workbench/store"
)

// decisionApproval 绑定用户实际核对的标题、正文、时间和可选前序版本，禁止自动选择更新的决定。
type decisionApproval struct {
	Tasks           []decisionTask `json:"tasks"`
	Confirm         bool           `json:"confirm"`
	Title           string         `json:"title"`
	Content         string         `json:"content"`
	Version         time.Time      `json:"updated_at"`
	Previous        string         `json:"previous"`
	PreviousVersion time.Time      `json:"previous_version"`
}

// decisionID 接收题名和采纳正文两个字符串，返回稳定的笔记自然键，无错误。
// 正文已含原草稿与替代标识。相同确认在离线两端生成同一页，不同结论并列保留。移动目录不影响身份。
func decisionID(title, body string) string {
	return wbstore.SyncDeterministicUUID5("notes/adr/v1", title+"\x00"+body)
}

// adoptDecision 接收 ctx（请求上下文）、id（草稿标识）和 req（人工确认快照），返回新决定标识或校验、提交、同步错误。
// 在同一笔记写事务复查两篇页面及祖先，随后创建新页面与手动历史版本。任一失败都不能改写旧结论。
func (m *Module) adoptDecision(ctx context.Context, id string, req decisionApproval) (string, error) {
	if !req.Confirm || req.Version.IsZero() || strings.TrimSpace(req.Title) == "" || strings.ContainsAny(req.Title, "\r\n\x00") {
		return "", errors.New("需要人工核对标题和版本后确认采纳")
	}
	// 仅允许规范标识进入 Markdown 链接，不能让请求拼接路径或自行注入额外引用。
	for _, key := range []string{id, req.Previous} {
		if key == "" {
			continue
		}
		if parsed, err := uuid.Parse(key); err != nil || parsed.String() != key {
			return "", errors.New("决策标识无效")
		}
	}
	body, err := knowledge.Adopt(id, req.Content, req.Previous)
	if err != nil {
		return "", err
	}
	// 不持有笔记写锁调用项目端口。两侧没有跨模块事务，随后必须在笔记事务内再核对原目录和正文。
	parent, err := m.approvedTaskParent(ctx, id, req)
	if err != nil {
		return "", err
	}
	title := "ADR · " + req.Title
	result := decisionID(title, body)
	// scoped（*Module）只在持有追加锁及 SQLite 事务时有效。返回错误回滚，提交后统一登记笔记、修订及刷新事件。
	err = m.withCaptureTransaction(func(scoped *Module) error {
		st := scoped.st
		if err := visibleKnowledge(ctx, st.db, id); err != nil {
			return errors.New("草稿不可访问")
		}
		draft, err := st.GetNote(id)
		if err != nil || draft.ParentID == "" || (parent != "" && draft.ParentID != parent) || draft.Title != req.Title || draft.Content != req.Content || !draft.UpdatedAt.Equal(req.Version) {
			return errors.New("草稿、目录或版本已变化，请重新核对")
		}
		if req.Previous != "" {
			if err := visibleKnowledge(ctx, st.db, req.Previous); err != nil {
				return errors.New("原决策不可访问")
			}
			old, err := st.GetNote(req.Previous)
			// 限制在同目录，不能借助被移动或手工改写的普通笔记冒充已核准的旧决定。
			if err != nil || old.ParentID != draft.ParentID || !old.UpdatedAt.Equal(req.PreviousVersion) ||
				!strings.HasPrefix(old.Content, "# 架构决策 · 已采纳\n") || decisionID(old.Title, old.Content) != old.ID {
				return errors.New("原决策已变化，请重新核对")
			}
		}
		e := visibleKnowledge(ctx, st.db, result)
		if e == nil {
			existing, err := st.GetNote(result)
			if err != nil || existing.Title != title || existing.Content != body || existing.ParentID != draft.ParentID || draft.AIExclude && !existing.AIExclude {
				return errors.New("对应记录已变化，请查看决策历史")
			}
			return nil
		}
		if !errors.Is(e, ErrNotFound) {
			return errors.New("对应决策已不可用")
		}
		// 与草稿共用上级目录并保留自身 AI 排除，避免以采纳副本绕过源页面的保护策略。
		n, err := st.CreateNoteWithID(Note{ID: result, ParentID: draft.ParentID, Title: title, Content: body, AIExclude: draft.AIExclude})
		if err != nil {
			return err
		}
		if _, _, err = st.SaveNoteRevision(n.ID, n.Title, n.Icon, n.Content, nil, "manual", "架构决策采纳原文"); err != nil {
			return err
		}
		scoped.changed(n.ID)
		return ctx.Err()
	})
	if err != nil {
		return "", err
	}
	return result, nil
}

// handleAdoptDecision 接收 w（响应）和 r（笔记界面确认请求），无返回值。请求体仅用于本次复核，错误不回显正文。
func (m *Module) handleAdoptDecision(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var req decisionApproval
	if err := decode(w, r, &req); err != nil {
		httpx.WriteErr(w, 400, errors.New("确认内容无效"))
		return
	}
	id, err := m.adoptDecision(r.Context(), chi.URLParam(r, "id"), req)
	if err != nil {
		httpx.WriteErr(w, 409, errors.New("未确认采纳，请核对章节、目录权限、当前版本、关联任务和已有决策"))
		return
	}
	httpx.WriteJSON(w, 200, map[string]string{"id": id})
}
