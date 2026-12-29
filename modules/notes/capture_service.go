// 笔记捕获用例协调快速笔记、每日追加与手动标记。收件箱只保存来源和稳定标识，预览从当前正文解析。
package notes

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
)

// captureFingerprint 接收可序列化的捕获请求值，返回不可逆摘要。固定字段结构不含映射或不支持类型。
// 计算时使用原始请求而不是默认时间、模板渲染结果，跨日或模板变化后重放不会被误判。
func captureFingerprint(v any) string {
	raw, _ := json.Marshal(v)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

// captureAnchor 接收稳定业务 ID 字符串，返回确定性段落 ID，无错误。两端独立处理同一动作时正文能收敛。
func captureAnchor(id string) string {
	return "anc_" + strings.ReplaceAll(SyncDeterministicUUID5("note-capture-anchor", id), "-", "")[:16]
}

// Capture 接收统一捕获请求，返回新建或已存在的条目。无浏览器解锁上下文时，锁定页面不能追加。
func (m *Module) Capture(req CaptureReq) (*CaptureItem, error) {
	return m.capture(nil, req, "")
}

// capture 接收可空的 HTTP 解锁上下文、统一请求、可选原始请求摘要，返回条目或事务错误。
// 首先在写锁内核对重放身份；即使先前请求已经提交且响应丢失，也不重复创建每日页面或追加正文。
func (m *Module) capture(r *http.Request, req CaptureReq, hash string) (*CaptureItem, error) {
	req.CaptureID = strings.TrimSpace(req.CaptureID)
	if req.CaptureID == "" {
		req.CaptureID = uuid.NewString()
	}
	if len(req.CaptureID) > 128 || strings.ContainsAny(req.CaptureID, "/\r\n") {
		return nil, errors.New("捕获标识无效")
	}
	if hash == "" {
		hash = captureFingerprint(req)
	}
	var out *CaptureItem
	err := m.withCaptureTransaction(func(scoped *Module) error {
		if existing, err := scoped.st.GetCapture(req.CaptureID); err == nil {
			if existing.RequestHash != "" && existing.RequestHash != hash {
				return errors.New("捕获标识已用于另一份内容，请重新提交")
			}
			out = existing
			return nil
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		c := CaptureItem{ID: req.CaptureID, RequestHash: hash, Source: strings.TrimSpace(req.Source), SourceURL: strings.TrimSpace(req.SourceURL), SourceTitle: strings.TrimSpace(req.SourceTitle), CapturedDate: strings.TrimSpace(req.CapturedDate)}
		mode := strings.ToLower(strings.TrimSpace(req.Mode))
		if mode == "" {
			mode = "flash"
		}
		if c.Source == "" {
			c.Source = mode
		}
		if c.CapturedDate == "" {
			c.CapturedDate = time.Now().Format("2006-01-02")
		}
		if !ValidDailyDate(c.CapturedDate) {
			return errors.New("日期格式应为 YYYY-MM-DD")
		}
		switch mode {
		case "flash":
			body := strings.TrimSpace(StripAnchors(req.Content))
			if body == "" {
				return errors.New("闪记内容不能为空")
			}
			n, err := scoped.EnsureDailyNote(c.CapturedDate)
			if err != nil {
				return err
			}
			prot, err := scoped.st.NoteProtection(n.ID)
			if err != nil {
				return err
			}
			if prot.AncestorLocked || prot.Trashed {
				return errLocked
			}
			if prot.SelfLocked {
				c.SourceURL, c.SourceTitle = "", ""
			}
			c.NoteID, c.AnchorID = n.ID, captureAnchor(c.ID)
			if _, err := scoped.Append(r, n.ID, anchoredBody(c.AnchorID, body)); err != nil {
				return err
			}
		case "quick_note":
			title := strings.TrimSpace(req.Title)
			if title == "" && strings.TrimSpace(req.Content) == "" {
				return errors.New("随手记不能为空")
			}
			if title == "" {
				title = "快速笔记"
			}
			c.NoteID = SyncDeterministicUUID5("note-capture-quick", c.ID)
			if _, err := scoped.st.CreateNoteWithID(Note{ID: c.NoteID, Title: title, Icon: "📝", Content: StripAnchors(req.Content), SortOrder: scoped.st.nextNoteSort("")}); err != nil {
				return err
			}
		case "manual":
			c.NoteID, c.AnchorID = strings.TrimSpace(req.NoteID), strings.TrimSpace(req.AnchorID)
			n, _, err := scoped.st.writableCaptureNote(c.NoteID, req.SourceUpdatedAt)
			if err != nil {
				return err
			}
			if req.Selection != "" {
				marked, anchor, err := markSelection(n.Content, req.Selection, captureAnchor(c.ID))
				if err != nil {
					return err
				}
				c.AnchorID = anchor
				if marked != n.Content {
					if err := scoped.st.replaceCaptureContent(n, marked, "标记段落前快照"); err != nil {
						return err
					}
				}
			} else if c.AnchorID != "" {
				if _, ok := ExtractAnchoredBlock(n.Content, c.AnchorID); !ok {
					return errors.New("段落不存在或无法唯一定位")
				}
			}
		default:
			return errors.New("不支持的捕获方式")
		}
		var err error
		out, err = scoped.st.InsertCapture(c)
		if err == nil {
			scoped.changed(c.NoteID)
		}
		return err
	})
	return out, err
}

// writableCaptureNote 接收页面 ID 字符串和可选预览时间，返回当前正文、继承保护与错误。
// 在同一写事务里重读版本和父链，防止预览之后加锁、删除或编辑仍按旧内容整理。
func (s *Store) writableCaptureNote(id string, version *time.Time) (*Note, NoteProtection, error) {
	p, err := s.NoteProtection(id)
	if err != nil {
		return nil, p, err
	}
	if p.Trashed || p.EffectiveLocked {
		return nil, p, errors.New("笔记或其上级已加锁或在回收站中")
	}
	n, err := s.GetNote(id)
	if err != nil {
		return nil, p, err
	}
	if version != nil && !sameVersion(*version, n.UpdatedAt) {
		return nil, p, errors.New("笔记已发生变化，请刷新后重新确认")
	}
	return n, p, nil
}

// replaceCaptureContent 接收已验证的页面、目标正文和修订标签，返回写入错误。修订失败必须导致外层事务回滚。
func (s *Store) replaceCaptureContent(n *Note, body, label string) error {
	if _, _, err := s.SaveNoteRevision(n.ID, n.Title, n.Icon, n.Content, nil, "external", label); err != nil {
		return err
	}
	_, err := s.UpdateNote(n.ID, NotePatch{Content: &body})
	return err
}

// ResolveReference 按上下文、段落 ID、提示页面字符串和已访问路径读取最新片段，返回可见结果或受限状态。
// 真实身份来自正文，提示页只是候选。同步乱序造成多个候选时不得返回任一份正文，保护检查逐跳执行。
func (s *Store) ResolveReference(ctx context.Context, anchorID, hintNoteID string, visited []string) ResolvedReference {
	anchorID, hintNoteID = strings.TrimSpace(anchorID), strings.TrimSpace(hintNoteID)
	res := ResolvedReference{Status: "missing", NoteID: hintNoteID, AnchorID: anchorID}
	if ctx.Err() != nil {
		res.Status = "pending_sync"
		return res
	}
	if len(visited) >= 6 {
		res.Status = "cycle"
		return res
	}
	for _, id := range visited {
		if id != "" && (id == anchorID || id == hintNoteID) {
			res.Status = "cycle"
			return res
		}
	}
	var span AnchorSpan
	if anchorID != "" {
		found := 0
		candidates, err := s.ScanNoteContent("notes-anchor:v1:"+anchorID, true)
		if err != nil {
			res.Status = "pending_sync"
			return res
		}
		for _, n := range candidates {
			for _, sp := range ParseAnchors(n.Content) {
				if sp.AnchorID == anchorID {
					res.NoteID, span = n.ID, sp
					found++
				}
			}
		}
		if found > 1 {
			res.Status = "pending_sync"
			return res
		}
		// 锁定后的正文不再可搜索。移动动作仍可提供目标 ID 用于核权，绝不借此绕过锁。
		if found == 0 {
			var moved string
			if err := s.db.QueryRow("SELECT target_note_id FROM notes_actions WHERE target_anchor_id=? AND action_kind='move' AND undone=0 ORDER BY created_at DESC LIMIT 1", anchorID).Scan(&moved); err == nil {
				res.NoteID = moved
			}
		}
	}
	for _, id := range visited {
		if id != "" && id == res.NoteID {
			res.Status = "cycle"
			return res
		}
	}
	p, err := s.NoteProtection(res.NoteID)
	if err != nil {
		res.Status = "pending_sync"
		return res
	}
	if p.Trashed {
		res.Status = "deleted"
		return res
	}
	if p.EffectiveLocked {
		res.Status = "locked"
		return res
	}
	n, err := s.GetNote(res.NoteID)
	if err != nil || n.Locked || n.DeletedAt != nil {
		res.Status = "pending_sync"
		return res
	}
	body := n.Content
	if anchorID != "" {
		if span.AnchorID == "" {
			return res
		}
		// 重新核对扫描期间发生的修改，避免交付旧快照的内容。
		sp, ok := ExtractAnchoredBlock(body, anchorID)
		if !ok {
			res.Status = "pending_sync"
			return res
		}
		body, res.ParagraphIndex = sp.Text, sp.ParagraphIndex
	}
	res.Status, res.NoteTitle, res.Content, res.UpdatedAt, res.AIExcluded = "ok", n.Title, body, &n.UpdatedAt, p.EffectiveAIExclude
	return res
}
