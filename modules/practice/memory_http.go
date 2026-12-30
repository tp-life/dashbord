// 记忆管理只由已登录用户显式操作。关闭许可时不读取正文，HTTP 禁止缓存，使用记录与学习证据分离。
package practice

import (
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
)

// memoryUse 仅显示本机调用的用途、版本和状态。费用未知时不能断言供应商已收到资料。
type memoryUse struct {
	At      int64  `json:"at"`
	Version string `json:"version"`
	Purpose string `json:"purpose"`
	Model   string `json:"model"`
	State   string `json:"state"`
}

// memoryItem 只投影尚未删除的候选版本，禁止摘要和已覆盖的操作号不发往前端。
type memoryItem struct {
	ID        string              `json:"id"`
	Version   string              `json:"version"`
	Heads     []domain.MemoryHead `json:"heads"`
	Uses      []memoryUse         `json:"uses"`
	Allowed   []string            `json:"allowed,omitempty"`
	Valid     []string            `json:"valid,omitempty"`
	Insight   string              `json:"insight,omitempty"`
	Selection string              `json:"selection,omitempty"`
}

// memoryItems 接收当前身份、选择范围和可选目标，返回同一读取事务的记忆和本机调用历史。每条最多列出最近二十项，读取失败不返回半份结果。
func (s *Store) memoryItems(owner, purpose, goal string) ([]memoryItem, error) {
	all, bans, err := s.MemoryList()
	if err != nil {
		return nil, err
	}
	out := []memoryItem{}
	index := map[string]int{}
	for _, m := range all {
		if m.Erased {
			continue
		}
		now := time.Now().Unix()
		if purpose != "" {
			// 用途、目标、封禁和有效期检查在读取依据之前执行，选择器不接触其他授权范围的记录。
			if _, err = m.CheckScope(domain.MemoryRef{ID: m.ID, Version: m.Version()}, purpose, goal, bans, now); err != nil {
				continue
			}
		}
		basis, err := s.memoryBasis(m, now)
		if err != nil {
			return nil, err
		}
		ref, note := m.Selection(basis)
		if purpose != "" {
			if ref.ID == "" {
				continue
			}
			// 导师页面只接收独立陈述和允许引用的统计建议，清除原始来源、版本与依据编号。
			h := m.Heads[0]
			h.Source, h.Records = "", nil
			out = append(out, memoryItem{ID: m.ID, Version: ref.Version, Heads: []domain.MemoryHead{h}, Insight: note})
			continue
		}
		item := memoryItem{ID: m.ID, Version: m.Version(), Heads: m.Heads, Uses: []memoryUse{}, Insight: note, Selection: ref.Version}
		if len(m.Heads) == 1 {
			for _, r := range m.Heads[0].Records {
				if basis.Allowed[r] {
					item.Allowed = append(item.Allowed, r.Version)
				}
				if _, ok := basis.Visible[r]; ok {
					item.Valid = append(item.Valid, r.Version)
				}
			}
		}
		index[m.ID] = len(out)
		out = append(out, item)
	}
	if purpose != "" {
		return out, nil
	}
	rows, err := s.db().Query(`SELECT u.memory_id,u.version,c.started,c.purpose,c.model,c.state FROM practice_memory_uses u
 JOIN practice_tutor_calls c ON u.call_id=c.id WHERE c.owner=? AND c.state!='skipped' ORDER BY c.started DESC,c.id DESC`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var u memoryUse
		if err = rows.Scan(&id, &u.Version, &u.At, &u.Purpose, &u.Model, &u.State); err != nil {
			return nil, err
		}
		if i, ok := index[id]; ok && len(out[i].Uses) < 20 {
			out[i].Uses = append(out[i].Uses, u)
		}
	}
	return out, rows.Err()
}

// permissionSummary 接收已验证的本机身份 owner，返回许可条数和最近一次可能使用记忆的调用摘要。
// 设置页只展示授权元数据，绝不解密正文、查询原题或触发外发。查询共享上层读事务，不一致或读取错误时不报告空许可。
func (s *Store) permissionSummary(owner string) (int, *memoryUse, error) {
	var count int
	if err := s.db().QueryRow("SELECT count(*) FROM practice_memory_grants").Scan(&count); err != nil {
		return 0, nil, err
	}
	var last memoryUse
	err := s.db().QueryRow(`SELECT c.started,c.purpose,c.model,c.state FROM practice_tutor_calls c
	WHERE c.owner=? AND c.state!='skipped' AND EXISTS(SELECT 1 FROM practice_memory_uses u WHERE u.call_id=c.id)
	ORDER BY c.started DESC,c.id DESC LIMIT 1`, owner).Scan(&last.At, &last.Purpose, &last.Model, &last.State)
	if err == sql.ErrNoRows {
		return count, nil, nil
	}
	if err != nil {
		return 0, nil, err
	}
	return count, &last, nil
}

// handleMemories 接收 HTTP 响应与请求，无返回值。身份缺失、数据过期和存储失败分别拒绝，事务确认后立即撤销在途授权并刷新其他页面。
func (m *Module) handleMemories(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner := ""
	if m.DraftOwner != nil {
		owner = m.DraftOwner(r)
	}
	if owner == "" {
		writeJSON(w, 403, map[string]string{"error": "无法确认当前身份"})
		return
	}
	if r.Method == http.MethodPost {
		var cmd application.MemoryCommand
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&cmd) != nil || dec.Decode(new(any)) != io.EOF || cmd.Action != "access" && uuid.Validate(cmd.ID) != nil {
			writeJSON(w, 400, map[string]string{"error": "请检查记忆操作与编号"})
			return
		}
		// 单次事务用权限和记忆两个版本防止其他页面并发覆盖。生成新标识仅在本地写入发生，远端合入不调用此路径。
		err := m.Store.write(func(u *Store) error { return application.ManageMemory(u, owner, cmd, uuid.NewString(), time.Now()) })
		if err != nil {
			writeJSON(w, 409, map[string]string{"error": err.Error()})
			return
		}
		m.tutorGate.InvalidateMemories()
		m.emitChanged()
		writeJSON(w, 200, map[string]bool{"saved": true})
		return
	}
	tx, err := m.Store.wb.DB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "暂时无法读取记忆"})
		return
	}
	defer tx.Rollback()
	unit := &Store{wb: m.Store.wb, tx: tx}
	a, err := unit.MemoryAccess(owner)
	// 摘要与正文选择互斥。即使关闭本机记忆，也只允许绑定身份查看既有调用状态，不能借此读取历史记忆。
	if r.URL.Query().Get("permissions") == "1" {
		if err != nil {
			writeJSON(w, 403, map[string]string{"error": "无法核对本机身份"})
			return
		}
		count, last, readErr := unit.permissionSummary(owner)
		if readErr != nil {
			writeJSON(w, 500, map[string]string{"error": "暂时无法读取授权摘要"})
			return
		}
		writeJSON(w, 200, map[string]any{"access": a, "grants": count, "latest": last})
		return
	}
	items := []memoryItem{}
	if err == nil && a.Enabled {
		items, err = unit.memoryItems(owner, r.URL.Query().Get("select"), r.URL.Query().Get("goal"))
	}
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": "无法核对本机记忆与许可"})
		return
	}
	writeJSON(w, 200, map[string]any{"access": a, "items": items})
}
