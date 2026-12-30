// 笔记所有者在授权目录中按固定模板创建知识页面。跨模块回执仅含稳定标识，不发送正文和修订历史。
package notes

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"dashbord/modules/notes/domain/knowledge"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"
)

const knowledgeCreateV1 = "notes.knowledge_create.v1"

// knowledgeCreate 是笔记侧独立的创建协议。没有修改、恢复、移动和采纳操作。
type knowledgeCreate struct {
	Parent    string    `json:"parent_id"`
	Version   time.Time `json:"parent_version"`
	Kind      string    `json:"kind"`
	Title     string    `json:"title"`
	Operation string    `json:"operation"`
	Project   string    `json:"project"`
	IDs       []string  `json:"ids"`
}

// visibleKnowledge 接收 ctx（请求上下文）、reader（事务读取器）与 id（目标标识），返回授权或查询错误。
// 此处属于人工作业，继承锁和回收限制必须生效。AI 排除只针对模型使用，不能阻止人工整理资料。
func visibleKnowledge(ctx context.Context, reader protectionReader, id string) error {
	p, complete, err := protectionAt(ctx, reader, id)
	if err != nil {
		return err
	}
	if !complete || p.EffectiveLocked || p.Trashed {
		return broker.ErrCapabilityDenied
	}
	return nil
}

// createKnowledge 接收 ctx（请求上下文）、caller（宿主身份）和 arg（本地 JSON）。返回创建回执或权限、版本及写入错误。
// 使用已有的笔记写事务核对祖先、父版本和操作标识。提交后沿用同一笔记出站键并发布刷新，不建立第二个正文存储。
func (m *Module) createKnowledge(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	if !caller.Internal || caller.Kind != module.KindBuiltin || caller.ID != "projects" {
		return nil, broker.ErrCapabilityDenied
	}
	var req knowledgeCreate
	raw, ok := arg.(json.RawMessage)
	if !ok || json.Unmarshal(raw, &req) != nil || req.Parent == "" || req.Version.IsZero() {
		return nil, errors.New("缺少有效的目录或版本")
	}
	operation, err := uuid.Parse(req.Operation)
	if err != nil || operation == uuid.Nil {
		return nil, errors.New("缺少有效的创建操作标识")
	}
	title := strings.TrimSpace(req.Title)
	// 新的固定模板只接受规范标识。任务权限由项目在创建前核实，笔记采纳前还要重新获取同一项目的当前摘要。
	var body string
	switch {
	case req.Kind == "adr_tasks":
		body, err = knowledge.DecisionDraft(title, knowledge.TaskRefs{Project: req.Project, IDs: req.IDs})
	case req.Project != "" || len(req.IDs) > 0:
		return nil, errors.New("该模板不支持关联任务")
	default:
		body, err = knowledge.Draft(req.Kind, title)
	}
	if err != nil {
		return nil, err
	}
	id := wbstore.SyncDeterministicUUID5("knowledge-create", req.Parent+"\n"+operation.String())
	// scoped（事务内笔记模块）承载本次创建，返回错误即回滚。重放不能覆盖后来的人工作品或恢复被删除的笔记。
	err = m.withCaptureTransaction(func(scoped *Module) error {
		if err := visibleKnowledge(ctx, scoped.st.db, req.Parent); err != nil {
			return err
		}
		var version time.Time
		if err := scoped.st.db.QueryRowContext(ctx, "SELECT updated_at FROM notes_pages WHERE id=?", req.Parent).Scan(&version); err != nil || !req.Version.Equal(version) {
			return errors.New("资料目录已变化")
		}
		e := visibleKnowledge(ctx, scoped.st.db, id)
		if e == nil {
			old, err := scoped.st.GetNote(id)
			if err != nil || old.ParentID != req.Parent || old.Content != body || old.Title != title {
				return errors.New("操作标识已使用，请核对原笔记")
			}
			return nil
		}
		if !errors.Is(e, ErrNotFound) {
			return e
		}
		if _, err := scoped.createFromMarkdown(id, req.Parent, title, "", body, false, "项目资料"); err != nil {
			return err
		}
		return ctx.Err()
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{"id": id, "parent_id": req.Parent})
}
