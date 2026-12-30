// 外部 Markdown 写入只给明确授权的目标。操作标识用于核对同一份创建意图，不等同于任意笔记的读取凭据。
package notes

import (
	"context"
	"errors"
	"strings"
)

// saveCapabilityMarkdown 接收 ctx（调用期限）、req（创建参数）及 md（已转换的正文）。
// 返回新建、显式覆盖或原样重放的回执。遇到保护限制、同标识不同内容、事务及出站错误时不返回旧笔记。
// 祖先核查、已有内容比对和实际写入共用事务。互斥锁与普通追加共用，不在写锁内调用其他模块。
func (m *Module) saveCapabilityMarkdown(ctx context.Context, req NoteCreateRequest, md string) (*Note, error) {
	if req.ID != strings.TrimSpace(req.ID) || req.ParentID != strings.TrimSpace(req.ParentID) {
		return nil, errors.New("笔记标识无效")
	}
	if req.VerifyCreate && (req.ID == "" || req.Overwrite || strings.TrimSpace(req.Title) == "") {
		return nil, errors.New("核对创建需要标识和标题，不能覆盖原笔记")
	}
	var saved *Note
	var replay bool
	// 接收 scoped（事务内模块），返回目标核对或写入错误。复用正式创建路径的标题、图标与末尾换行规则。
	err := m.withCaptureTransaction(func(scoped *Module) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if req.ParentID != "" {
			if err := visibleKnowledge(ctx, scoped.st.db, req.ParentID); err != nil {
				return err
			}
		}
		if req.ID != "" {
			// 只允许实际不存在的标识进入新建路径。已回收、祖先失效或锁定都不能被误当成可以复用的空位置。
			err := visibleKnowledge(ctx, scoped.st.db, req.ID)
			if err != nil && !errors.Is(err, ErrNotFound) {
				return err
			}
			if err == nil && !req.Overwrite {
				old, err := scoped.st.GetNote(req.ID)
				if err != nil {
					return err
				}
				if old.ParentID != req.ParentID || old.Title != strings.TrimSpace(req.Title) || old.Icon != strings.TrimSpace(req.Icon) || old.Content != strings.TrimSpace(md)+"\n" {
					return errors.New("创建标识已使用，请核对原笔记")
				}
				// 仅回显与请求一致的字段和时间，不能借创建重放读取后来添加的标签、收藏状态或修订信息。
				saved = &Note{ID: old.ID, ParentID: old.ParentID, Title: old.Title, Icon: old.Icon, Content: old.Content, CreatedAt: old.CreatedAt, UpdatedAt: old.UpdatedAt}
				replay = true
				return ctx.Err()
			}
		}
		var err error
		saved, err = scoped.createFromMarkdown(req.ID, req.ParentID, req.Title, strings.TrimSpace(req.Icon), md, req.Overwrite, req.Source)
		if err != nil {
			return err
		}
		return ctx.Err()
	})
	if err != nil {
		return nil, err
	}
	// 上一次可能已提交正文但在出站交接时失联。只处理现存的待交接序号，已完成请求不再产生出站。
	if replay && m.st.wb != nil {
		if err := m.st.deliverChange("note", SyncEntityID("note", saved.ID), false, true); err != nil {
			return nil, err
		}
	}
	return saved, nil
}
