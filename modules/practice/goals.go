// 学习目标的 HTTP 与 SQLite 适配器。首版与后续修订走独立稳定键，删除、恢复和撤销均追加修订。
package practice

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"sort"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// goalKeys 接收修订 r，返回同步类型和稳定操作号，无错误。首版复用目标标识，重放只更新投影。
func goalKeys(r domain.Revision) (string, string) {
	if r.Before == nil {
		return "goal", r.ID
	}
	return "revision", r.ID
}

// revisions 按目标标识 id（空表示全部）读取不可变历史，返回同序记录或查询、解码错误。
// 单次游标形成一致视图，同一逻辑序号的操作按标识裁决，设备到达顺序不影响投影。
func (s *Store) revisions(id string) ([]domain.Revision, error) {
	q := "SELECT body FROM practice_goals"
	var args []any
	if id != "" {
		q += " WHERE goal_id=?"
		args = append(args, id)
	}
	rows, err := s.db().Query(q+" ORDER BY goal_id,seq,id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Revision
	for rows.Next() {
		var raw string
		var r domain.Revision
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(raw), &r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// projectGoal 接收有序修订，返回含内容版本的投影或哈希错误。任何迟到修订都使旧编辑表单失效。
func projectGoal(history []domain.Revision) (domain.Projection, error) {
	p := domain.Replay(history)
	h, err := syncer.CanonicalHash(history)
	p.Version = h
	return p, err
}

// insertRevision 接收 r（不可变目标修订），返回编码或唯一约束错误。只写业务数据，合入远端不会触发出站。
func (s *Store) insertRevision(r domain.Revision) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if len(raw) > syncer.MaxEntityPayloadBytes {
		return errors.New("目标修订过大，请缩短路线说明")
	}
	_, err = s.db().Exec("INSERT INTO practice_goals(id,goal_id,seq,body) VALUES(?,?,?,?)", r.ID, r.GoalID, r.Sequence, string(raw))
	return err
}

// SaveGoal 接收 ctx 与已校验的 edit，在同一事务核对操作号、基线和当前版本，返回并发或存储错误。
// 不覆盖其他标签页的修改。相同操作重发返回成功，即使首次提交后的响应已丢失。
func (s *Store) SaveGoal(ctx context.Context, edit application.GoalEdit) error {
	if uuid.Validate(edit.ID) != nil || uuid.Validate(edit.Operation) != nil {
		return errors.New("目标标识不正确")
	}
	return s.write(func(unit *Store) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		history, err := unit.revisions(edit.ID)
		if err != nil {
			return err
		}
		for _, r := range history {
			if r.ID == edit.Operation {
				if reflect.DeepEqual(r.After, edit.Goal) {
					return nil
				}
				return errors.New("操作编号已经使用，请刷新后重试")
			}
		}
		r := domain.Revision{ID: edit.Operation, GoalID: edit.ID, Sequence: 1, After: edit.Goal}
		if len(history) > 0 {
			p, err := projectGoal(history)
			if err != nil {
				return err
			}
			if p.ID == "" || edit.Version != p.Version {
				return errors.New("其他设备已更新目标，请保留当前草案并核对最新版本")
			}
			if edit.Goal.Template != p.Goal.Template {
				return errors.New("不能更改原模板出处")
			}
			r.Before = &p.Goal
			r.Sequence = history[len(history)-1].Sequence + 1
		} else if edit.ID != edit.Operation || edit.Version != "" || edit.Goal.Status != "active" {
			return errors.New("新目标必须从进行中开始")
		}
		if err = unit.insertRevision(r); err != nil {
			return err
		}
		kind, id := goalKeys(r)
		unit.recordSyncChange(kind, id, false)
		return nil
	})
}

// goalRecord 接收操作标识 id，返回对应单条同步记录，未找到返回空，读取或解码失败返回错误。
func (s *Store) goalRecord(id string) (*syncer.ChangeRecord, error) {
	var raw string
	err := s.db().QueryRow("SELECT body FROM practice_goals WHERE id=?", id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r domain.Revision
	if err = json.Unmarshal([]byte(raw), &r); err != nil {
		return nil, err
	}
	kind, key := goalKeys(r)
	rec := makeRec(kind, key, r)
	return &rec, nil
}

// goalRecords 无参数，返回全部目标和独立修订的同步记录或仓储错误。投影可以重建，不另作同步实体。
func (s *Store) goalRecords() ([]syncer.ChangeRecord, error) {
	history, err := s.revisions("")
	if err != nil {
		return nil, err
	}
	out := make([]syncer.ChangeRecord, 0, len(history))
	for _, r := range history {
		kind, id := goalKeys(r)
		out = append(out, makeRec(kind, id, r))
	}
	return out, nil
}

// applyGoal 接收远端记录、基线和选项，返回合入结果或格式、存储错误。不可变事件按操作号取并集，无需按设备时钟覆盖。
func (a *PracticeAdapter) applyGoal(rec syncer.ChangeRecord, _ *wbstore.SyncState, _ syncer.ApplyOpts) (syncer.ApplyResult, error) {
	var r domain.Revision
	var zero syncer.ApplyResult
	if rec.Deleted {
		return zero, errors.New("目标修订不能直接物理删除")
	}
	if err := json.Unmarshal(rec.Payload, &r); err != nil {
		return zero, err
	}
	kind, id := goalKeys(r)
	if kind != rec.EntityType || id != rec.EntityID || uuid.Validate(id) != nil || uuid.Validate(r.GoalID) != nil ||
		(r.Before == nil) != (r.GoalID == id) || (r.Before == nil) != (r.Sequence == 1) || r.Sequence < 1 || r.Sequence > 1<<52 {
		return zero, errors.New("目标修订标识或顺序无效")
	}
	// 远端修订必须与本地创建遵守相同起始规则。基线也参与重放，不能接受损坏的旧路线。
	if r.Before == nil && r.After.Status != "active" || r.Before != nil && (r.Before.Validate() != nil || r.Before.Template != r.After.Template) {
		return zero, errors.New("学习修订起点或模板出处无效")
	}
	if err := r.After.Validate(); err != nil {
		return zero, err
	}
	h, err := syncer.CanonicalHash(r)
	if err != nil || h != rec.Hash {
		return zero, errors.New("目标修订摘要不一致，请核对客户端版本")
	}
	cur, err := a.st.goalRecord(id)
	if err != nil {
		return zero, err
	}
	if cur != nil && cur.Hash != h {
		return zero, errors.New("同一目标修订存在不同内容")
	}
	if cur == nil {
		if err = a.st.insertRevision(r); err != nil {
			return zero, err
		}
	}
	return syncer.ApplyResult{Applied: true, NewHash: h, NewHLC: rec.HLC, NotifyChange: cur == nil}, nil
}

// handleGoals 接收响应写入器和 HTTP 请求，无返回值。查询按目标聚合，确认成功后通知；失败保留客户端草案。
func (m *Module) handleGoals(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		var edit application.GoalEdit
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&edit); err != nil {
			writeJSON(w, 400, map[string]string{"error": "请检查学习目标的格式与长度"})
			return
		}
		if err := application.ConfirmGoal(r.Context(), m.Store, edit); err != nil {
			writeJSON(w, 409, map[string]string{"error": err.Error()})
			return
		}
		m.emitChanged()
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	records, err := m.Store.revisions("")
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	byID := map[string][]domain.Revision{}
	for _, rev := range records {
		byID[rev.GoalID] = append(byID[rev.GoalID], rev)
	}
	items := []domain.Projection{}
	for _, history := range byID {
		p, err := projectGoal(history)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		if p.ID != "" {
			items = append(items, p)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Goal.Title == items[j].Goal.Title {
			return items[i].ID < items[j].ID
		}
		return items[i].Goal.Title < items[j].Goal.Title
	})
	writeJSON(w, 200, map[string]any{"items": items})
}
