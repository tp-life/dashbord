// 收件箱整理规则。每条记录独立提交，批量处理一条失败时不影响其他条目，重放同一代次的动作不会重复追加。
package notes

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// OrganizeCapture 接收条目 ID 和整理请求，返回状态、确定性动作及目标页面。版本漂移、权限或写入失败都会回滚。
func (m *Module) OrganizeCapture(captureID string, req OrganizeReq) (*OrganizeRes, error) {
	var out *OrganizeRes
	err := m.withCaptureTransaction(func(scoped *Module) error {
		var err error
		out, err = scoped.organize(captureID, req)
		if err != nil {
			return err
		}
		// 同批次多条闪记可能属于同一篇，向调用端返回本次实际改动后的版本，不替它放宽下一次乐观锁。
		out.Versions = map[string]time.Time{}
		for c := range scoped.st.captureTx.changes {
			if c.kind != "note" {
				continue
			}
			n, err := scoped.st.GetNote(c.id)
			if err != nil {
				return err
			}
			out.Versions[n.ID] = n.UpdatedAt
		}
		return nil
	})
	return out, err
}

// organize 在调用者的写事务中接收条目 ID 和目标意图。返回已提交所需的状态、动作，错误由外层回滚。
// 先查动作再校验正文版本，以便丢失确认后的重放依然成功。重入箱推进代次后，旧客户端不能操作新代次。
func (m *Module) organize(id string, req OrganizeReq) (*OrganizeRes, error) {
	item, err := m.st.GetCapture(id)
	if err != nil {
		return nil, err
	}
	kind := strings.ToLower(strings.TrimSpace(req.ActionKind))
	epoch, status := item.ReopenEpoch, item.Status
	intent, target, title, parent := "", "", "", strings.TrimSpace(req.ParentID)
	summary := ""
	switch kind {
	case "archive":
		status, summary = "archived", "已归档"
	case "done":
		status, summary = "done", "已完成整理"
	case "reopen":
		if status != "pending" {
			epoch++
		}
		status, summary = "pending", "重新放入收件箱"
	case "tag":
		req.Tags = NormalizeNoteTags(req.Tags)
		if len(req.Tags) == 0 {
			return nil, errors.New("请填写标签")
		}
		intent, summary = strings.Join(req.Tags, ","), "已添加标签"
	case "extract", "move":
		status, summary = "done", "已提取为新笔记"
		title = strings.TrimSpace(req.TargetTitle)
		if title == "" {
			title = "整理自收件箱"
		}
		key := parent + "|" + title
		if kind == "move" {
			key = "move|" + key
			summary = "已移动，原位保留链接"
		}
		target = DeterministicExtractNoteID(item.ID, epoch, key)
		if kind == "move" && req.TargetNoteID != "" {
			target = strings.TrimSpace(req.TargetNoteID)
		}
		intent = target
	case "append", "quote_ref", "freeze_ref":
		target = strings.TrimSpace(req.TargetNoteID)
		if target == "" {
			return nil, errors.New("请选择目标笔记")
		}
		intent, summary = target, "已追加静态摘录"
		if kind == "quote_ref" {
			summary = "已插入实时引用"
		} else if kind == "freeze_ref" {
			summary = "已将实时引用转为静态摘录"
		} else if req.Complete {
			status = "done"
		}
	default:
		return nil, errors.New("不支持的整理动作")
	}
	if req.ReopenEpoch != nil && *req.ReopenEpoch != item.ReopenEpoch {
		if !(kind == "reopen" && item.Status == "pending" && *req.ReopenEpoch+1 == item.ReopenEpoch) {
			return nil, errors.New("记录已重新入箱，请刷新后再确认")
		}
	}
	act := CaptureAction{ID: CaptureActionEntityID(id, epoch, kind, intent), CaptureID: id, ReopenEpoch: epoch, ActionKind: kind, TargetNoteID: target, ResultSummary: summary}
	if old, err := m.st.GetCaptureActionForSync(act.ID); err == nil {
		// “仅追加”之后可再点“追加并完成”，只推进状态，不能复制第二份正文。
		if kind == "append" && req.Complete && item.Status == "pending" {
			item, err = m.st.UpdateCaptureStatus(id, "done", epoch)
			if err != nil {
				return nil, err
			}
			m.changed(item.NoteID)
		}
		return &OrganizeRes{Capture: *item, Action: *old, TargetNoteID: old.TargetNoteID}, nil
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if kind == "reopen" && item.Status == "pending" {
		return nil, errors.New("条目已经在收件箱中")
	}
	if target != "" || kind == "tag" {
		if err := m.writeCaptureResult(item, req, &act, title, parent); err != nil {
			return nil, err
		}
	}
	if status != item.Status || epoch != item.ReopenEpoch {
		item, err = m.st.UpdateCaptureStatus(id, status, epoch)
		if err != nil {
			return nil, err
		}
	}
	saved, err := m.st.SaveCaptureAction(act)
	if err != nil {
		return nil, err
	}
	m.changed(item.NoteID)
	if target != "" {
		m.changed(target)
	}
	return &OrganizeRes{Capture: *item, Action: *saved, TargetNoteID: target}, nil
}

// writeCaptureResult 接收条目、请求、待保存动作以及新篇标题与目录字符串，返回保护校验或写入错误。
// 复制生成新锚点，移动保留原身份。向已有页面写入前同时核对两侧的版本与保护范围。
func (m *Module) writeCaptureResult(c *CaptureItem, req OrganizeReq, act *CaptureAction, title, parent string) error {
	ref := m.st.ResolveReference(context.Background(), c.AnchorID, c.NoteID, nil)
	if ref.Status != "ok" {
		return errors.New("来源已受保护、失效或尚未同步，请刷新后重试")
	}
	src, prot, err := m.st.writableCaptureNote(ref.NoteID, req.SourceUpdatedAt)
	if err != nil {
		return err
	}
	kind, target := act.ActionKind, act.TargetNoteID
	if kind == "tag" {
		tags := NormalizeNoteTags(append(src.Tags, req.Tags...))
		_, err = m.st.UpdateNote(src.ID, NotePatch{Tags: &tags})
		if err == nil {
			m.changed(src.ID)
		}
		return err
	}
	if target == src.ID {
		return errors.New("来源和目标不能是同一篇笔记")
	}
	existing := kind == "freeze_ref" || kind == "append" || kind == "quote_ref" || (kind == "move" && req.TargetNoteID != "")
	if existing {
		_, tp, err := m.st.writableCaptureNote(target, req.TargetUpdatedAt)
		if err != nil {
			return err
		}
		if prot.EffectiveAIExclude && !tp.EffectiveAIExclude {
			return errors.New("来源已排除 AI，请选择同样排除 AI 的目标")
		}
	} else if parent != "" {
		if _, _, err := m.st.writableCaptureNote(parent, nil); err != nil {
			return err
		}
	}
	sourceLink := fmt.Sprintf("> [返回来源](#notes/%s)", src.ID)
	if c.AnchorID != "" {
		sourceLink = fmt.Sprintf("> [返回来源段落](#notes/%s?anchor=%s)", src.ID, c.AnchorID)
	}
	text := strings.Trim(StripAnchors(ref.Content), "\r\n")
	if strings.TrimSpace(text) == "" {
		text = src.Title
	}
	act.TargetAnchorID = captureAnchor(act.ID)
	body := sourceLink + "\n\n" + anchoredBody(act.TargetAnchorID, text)
	if kind == "quote_ref" {
		// 实时引用只保存受控标识，显示时按当前权限解析，不把源文本、标题或渲染缓存写入目标。
		if !noteRefID.MatchString(src.ID) || (c.AnchorID != "" && !noteRefID.MatchString(c.AnchorID)) {
			return errors.New("引用标识无效")
		}
		act.TargetAnchorID = ""
		body = fmt.Sprintf(`<div data-note-ref="%s" data-anchor="%s"></div>`, src.ID, c.AnchorID)
	}
	if kind == "move" {
		if c.AnchorID != "" {
			act.TargetAnchorID = c.AnchorID
		}
		body = anchoredBody(act.TargetAnchorID, text)
		// 移动整页中的多条闪记时保留每条内部身份，不能把其他收件箱条目的锚点去掉。
		if c.AnchorID == "" && len(ParseAnchors(src.Content)) > 0 {
			body = src.Content
			act.TargetAnchorID = ""
		}
	}
	if kind == "freeze_ref" {
		// 只转换用户已选目标内的唯一引用，不从模糊候选中随意选择，也不允许覆盖后续编辑。
		dst, err := m.st.GetNote(target)
		if err != nil {
			return err
		}
		next, matches := rewriteReferences(dst.Content, c.NoteID, c.AnchorID, body)
		if matches != 1 {
			return errors.New("目标中没有唯一对应的实时引用，请重新选择")
		}
		return m.st.replaceCaptureContent(dst, next, "引用转为静态摘录前快照")
	}
	if existing {
		if _, err := m.Append(nil, target, body); err != nil {
			return err
		}
	} else {
		if _, err := m.st.CreateNoteWithID(Note{ID: target, Title: title, ParentID: parent, Content: body + "\n", AIExclude: prot.EffectiveAIExclude}); err != nil {
			return err
		}
	}
	if kind == "move" {
		replacement := fmt.Sprintf("> [已移动，打开目标笔记](#notes/%s)", target)
		if c.AnchorID != "" {
			var ok bool
			replacement, ok = ReplaceAnchoredBlock(src.Content, c.AnchorID, replacement)
			if !ok {
				return errors.New("原段落已变化，请刷新后重新选择")
			}
		}
		if err := m.st.replaceCaptureContent(src, replacement, "移动前快照"); err != nil {
			return err
		}
		m.changed(src.ID)
	}
	return nil
}
