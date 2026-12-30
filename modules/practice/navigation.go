// 学习导航的持久化、同步与 HTTP 适配。可携带偏好属于学习模块，临时搜索和编辑草稿只存在于当前页面。
package practice

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// NavigationHistory 接收操作号 id（空表示全部），返回修订列表或查询、解码错误。单条查询复用调用方事务，无需额外锁；合并结果与查询顺序无关。
func (s *Store) NavigationHistory(id string) ([]domain.NavigationRevision, error) {
	query := "SELECT body FROM practice_navigation"
	var args []any
	if id != "" {
		query += " WHERE id=?"
		args = append(args, id)
	}
	rows, err := s.db().Query(query+" ORDER BY id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.NavigationRevision
	for rows.Next() {
		var raw []byte
		var rev domain.NavigationRevision
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &rev); err != nil {
			return nil, err
		}
		out = append(out, rev)
	}
	return out, rows.Err()
}

// decodeNavigation 接收同步或归档记录，返回经验证的导航修订或错误。拒绝墓碑和未识别字段，避免恢复默认被误解为删除历史。
func decodeNavigation(rec syncer.ChangeRecord) (domain.NavigationRevision, error) {
	var rev domain.NavigationRevision
	id, err := uuid.Parse(rec.EntityID)
	if err != nil || id == uuid.Nil || id.String() != rec.EntityID || rec.Deleted || len(rec.Payload) > 16384 || json.Unmarshal(rec.Payload, &rev) != nil || rev.ID != rec.EntityID || makeRec("navigation", rev.ID, rev).Hash != rec.Hash {
		return rev, errors.New("学习导航修订标识或摘要错误")
	}
	return rev, rev.Validate()
}

// applyNavigation 接收远端记录或本地确认的修订，返回应用回执或冲突错误。写事务由外层提供，主键避免并发重复插入，远端路径不产生出站意图。
func (s *Store) applyNavigation(rec syncer.ChangeRecord) (syncer.ApplyResult, error) {
	var zero syncer.ApplyResult
	rev, err := decodeNavigation(rec)
	if err != nil {
		return zero, err
	}
	old, err := s.NavigationHistory(rev.ID)
	if err != nil {
		return zero, err
	}
	if len(old) > 0 && makeRec("navigation", rev.ID, old[0]).Hash != rec.Hash {
		return zero, errors.New("同一导航操作的内容不一致")
	}
	if len(old) == 0 {
		// 仅持久化已验证的结构，防止原始负载夹带未知字段或设备私有内容。
		raw, err := json.Marshal(rev)
		if err != nil {
			return zero, err
		}
		if _, err = s.db().Exec("INSERT INTO practice_navigation(id,body) VALUES(?,?)", rev.ID, string(raw)); err != nil {
			return zero, err
		}
	}
	return syncer.ApplyResult{Applied: true, NotifyChange: len(old) == 0, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
}

// AppendNavigation 接收本地已确认的修订，返回写入或同步意图错误。业务行和待登记记录必须一起提交，禁止在共享仓储上直接写入。
func (s *Store) AppendNavigation(rev domain.NavigationRevision) error {
	if s.tx == nil {
		return errors.New("学习导航缺少写入事务")
	}
	result, err := s.applyNavigation(makeRec("navigation", rev.ID, rev))
	if err != nil {
		return err
	}
	if result.NotifyChange {
		s.recordSyncChange("navigation", rev.ID, false)
	}
	return s.intentErr
}

// handleNavigation 接收 HTTP 响应和请求，无返回值。读取失败返回 500，提交格式错误返回 400，版本冲突保留原状态供用户重新核对。
func (m *Module) handleNavigation(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodPost {
		var cmd domain.NavigationCommand
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&cmd) != nil || decoder.Decode(new(any)) != io.EOF || uuid.Validate(cmd.ID) != nil {
			writeJSON(w, 400, map[string]string{"error": "导航请求格式不正确"})
			return
		}
		// 在同一事务里校验各项基线并追加一个操作，避免同时编辑时只保存一半。
		state, err := localWrite(m.Store, func(unit *Store) (domain.NavigationState, error) { return application.ChangeNavigation(unit, cmd) })
		if err != nil {
			writeJSON(w, 409, map[string]string{"error": err.Error()})
			return
		}
		m.emitChanged()
		writeJSON(w, 200, state)
		return
	}
	history, err := m.Store.NavigationHistory("")
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法读取学习导航"})
		return
	}
	state, err := domain.ReplayNavigation(history)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	// 推荐只影响未自定义的分组。目标暂时不可用仍可整理导航，且不向导航页面发送目标内容。
	var suggest bool
	if state.Fields["fold.specialty"].Value == "" {
		if goals, err := m.Store.StudyGoals(); err == nil {
			suggest = domain.SuggestSpecialty(goals)
		}
	}
	writeJSON(w, 200, map[string]any{"fields": state.Fields, "specialty": suggest, "disabled": m.disabled})
}
