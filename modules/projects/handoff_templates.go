// 交接模板属于项目，与本机任务交接会话分离。管理模板不会调用模型、读取笔记、启动代理或执行模板中的命令。
package projects

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"time"

	"dashbord/modules/projects/domain/disclosure"
	"github.com/go-chi/chi/v5"
)

// briefTemplateCommand 以项目版本保护单次用户修改，删除需要独立动作，缺失模板正文不能解释为删除。
type briefTemplateCommand struct {
	Scope    string                    `json:"scope,omitempty"`
	Expected time.Time                 `json:"expected"`
	Action   string                    `json:"action"`
	ID       string                    `json:"id,omitempty"`
	Template *disclosure.BriefTemplate `json:"template,omitempty"`
}

// templateInputError 标记可直接展示的领域校验错误。驱动、数据库和出站错误只返回通用提示。
type templateInputError struct{ error }

// briefTemplateItem 为当前有效的模板附加内容标识，列表不返回删除历史。
type briefTemplateItem struct {
	ID string `json:"id"`
	disclosure.BriefTemplate
}

// decodeBriefTemplates 接收 raw（项目表中的 JSON），返回校验过的集合或格式错误。拒绝将损坏记录当作空项目继续写入。
func decodeBriefTemplates(raw string) (disclosure.BriefTemplates, error) {
	var items disclosure.BriefTemplates
	if decodePortable([]byte(raw), &items) != nil || items == nil {
		return nil, errors.New("项目交接模板格式无效")
	}
	return items, items.Validate()
}

// briefTemplates 接收 ctx（请求上下文）和 id（项目标识），返回项目模板和同一时刻的项目版本，缺失或格式异常时返回错误。
// 单条查询取得一致视图，不需写锁。只读项目自己的静态说明，不把模板附加到常规项目列表或助手问答。
func (s *Store) briefTemplates(ctx context.Context, id string) (disclosure.BriefTemplates, time.Time, error) {
	var raw string
	var updated time.Time
	err := s.db.QueryRowContext(ctx, "SELECT brief_templates_json,updated_at FROM projects_live_items WHERE id=?", id).Scan(&raw, &updated)
	if err != nil {
		return nil, time.Time{}, err
	}
	items, err := decodeBriefTemplates(raw)
	return items, updated, err
}

// changeBriefTemplate 接收 ctx（请求上下文）、id（项目标识）及 cmd（单项修改），返回是否已经写入、业务或出站登记错误。
// 与项目回收及恢复共用写入边界。事务内校验版本、替换模板并登记待办，提交后再调用宿主，避免单连接数据库自锁。
func (s *Store) changeBriefTemplate(ctx context.Context, id string, cmd briefTemplateCommand) (bool, error) {
	if cmd.Expected.IsZero() || !(cmd.Action == "save" && cmd.Template != nil || cmd.Action == "remove" && cmd.ID != "" && cmd.Template == nil) {
		return false, errors.New("请指定待保存或移除的交接模板和项目版本")
	}
	if err := s.beginProjectWrite(); err != nil {
		return false, err
	}
	defer s.endProjectWrite()
	s.removalMu.Lock()
	defer s.removalMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var raw, life string
	var version time.Time
	err = tx.QueryRowContext(ctx, "SELECT brief_templates_json,lifecycle_json,updated_at FROM projects_live_items WHERE id=? AND archived=0", id).Scan(&raw, &life, &version)
	if err != nil {
		return false, err
	}
	if !version.Equal(cmd.Expected) {
		return false, errors.New("项目已变化，请重新核对模板")
	}
	items, err := decodeBriefTemplates(raw)
	if err != nil {
		return false, err
	}
	next, err := items.Edit(cmd.ID, cmd.Template)
	if err != nil {
		return false, templateInputError{err}
	}
	payload, err := json.Marshal(next)
	if err != nil {
		return false, err
	}
	// 时钟回拨时仍推进项目版本。SQLite 快照不能升级或旧值已变化时整笔失败，不自动覆盖同事刚保存的版本。
	now := time.Now().UTC()
	if !now.After(version) {
		now = version.Add(time.Nanosecond)
	}
	result, err := tx.ExecContext(ctx, "UPDATE projects_items SET brief_templates_json=?,updated_at=?,recycle_pending_at=? WHERE id=? AND recycled_at IS NULL AND brief_templates_json=?", string(payload), now, now, id, raw)
	if err != nil {
		return false, err
	}
	if n, e := result.RowsAffected(); e != nil || n != 1 {
		return false, errors.New("交接模板已变化")
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	if err = s.flushRecycle(recycleReceipt{"project", id, life, now}, nil); err != nil {
		return true, errors.Join(errRecyclePending, err)
	}
	return true, nil
}

// templateScope 接收项目和使用者标识（string），返回当前进程内的模板编辑范围，无外部错误。
// 项目版本单独保护并发编辑。身份摘要不随模板刷新改变，便于同一用户保留手稿，切换身份后则须重新打开。
func templateScope(project, owner string) string {
	mac := hmac.New(sha256.New, assistantSessionKey)
	_ = json.NewEncoder(mac).Encode([]string{"brief-templates/v1", project, owner})
	return hex.EncodeToString(mac.Sum(nil))
}

// handleBriefTemplates 接收 w（HTTP 响应）与 r（项目范围及可选编辑命令），无返回值。保存失败不会伪报成功。
// 静态说明可独立维护，生成、预览、导出和回报均由手工交接入口另行核对项目 AI 规则。
func (m *Module) handleBriefTemplates(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	owner := m.aiOwner(r)
	if owner == "" {
		writeErr(w, 403, errAIContext)
		return
	}
	id := chi.URLParam(r, "id")
	scope := templateScope(id, owner)
	if r.Method == http.MethodPost {
		var cmd briefTemplateCommand
		r.Body = http.MaxBytesReader(w, r.Body, 48<<10)
		if !decodeAIRequest(w, r, &cmd) {
			return
		}
		// 模板可以在关闭模型时维护，但请求体到达期间切换了登录身份就不能代原用户提交便携说明。
		if r.Context().Err() != nil || owner != m.aiOwner(r) || cmd.Scope != "" && cmd.Scope != scope {
			writeErr(w, 409, errAIContext)
			return
		}
		committed, err := m.st.changeBriefTemplate(r.Context(), id, cmd)
		if committed {
			m.changed("项目交接模板已更新")
		}
		if err != nil {
			var input templateInputError
			switch {
			case committed:
				writeErr(w, 503, errors.New("模板已保存，同步登记待补办，请刷新核对"))
			case errors.Is(err, sql.ErrNoRows):
				writeErr(w, 404, ErrNotFound)
			case errors.As(err, &input):
				writeErr(w, 400, input)
			default:
				writeErr(w, 409, errors.New("无法更新模板，请核对项目版本、归档状态和模板列表"))
			}
			return
		}
		writeJSON(w, 200, map[string]any{"saved": true, "scope": scope})
		return
	}
	items, updated, err := m.st.briefTemplates(r.Context(), id)
	if err != nil {
		writeErr(w, 404, errors.New("无法读取当前项目的交接模板"))
		return
	}
	list := []briefTemplateItem{}
	for key, row := range items {
		if row.Template != nil {
			list = append(list, briefTemplateItem{key, *row.Template})
		}
	}
	// 接收 i、j（两个列表下标），返回固定次序，无异常。同名离线分支按内容标识区分，不用名称选中模板。
	sort.Slice(list, func(i, j int) bool {
		if list[i].Name != list[j].Name {
			return list[i].Name < list[j].Name
		}
		return list[i].ID < list[j].ID
	})
	// 排序期间发生身份变化时，不将上一身份可读的项目模板交给新的窗口。
	if r.Context().Err() != nil || owner != m.aiOwner(r) {
		writeErr(w, 409, errAIContext)
		return
	}
	writeJSON(w, 200, map[string]any{"items": list, "updated_at": updated, "scope": scope})
}
