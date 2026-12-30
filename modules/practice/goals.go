// 学习目标的 HTTP 与 SQLite 适配器。首版与后续修订走独立稳定键，删除、恢复和撤销均追加修订。
package practice

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"slices"
	"sort"
	"time"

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
		return application.GoalConflict("目标修订过大，请缩短路线说明")
	}
	_, err = s.db().Exec("INSERT INTO practice_goals(id,goal_id,seq,body) VALUES(?,?,?,?)", r.ID, r.GoalID, r.Sequence, string(raw))
	return err
}

// SaveGoal 接收 ctx 与已校验的 edit，在同一事务核对操作号、基线和当前版本，返回并发或存储错误。
// 不覆盖其他标签页的修改。相同操作重发返回成功，即使首次提交后的响应已丢失。
func (s *Store) SaveGoal(ctx context.Context, edit application.GoalEdit) error {
	if uuid.Validate(edit.ID) != nil || uuid.Validate(edit.Operation) != nil {
		return application.GoalConflict("目标标识不正确")
	}
	// 可选目录字段编码时省略空集合。提前统一空值，最后一个章节删除后的同号重试才能与落库记录相等。
	if len(edit.Goal.Stages) == 0 {
		edit.Goal.Stages = nil
	}
	if len(edit.Goal.Chapters) == 0 {
		edit.Goal.Chapters = nil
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
				if r.UndoBatch == edit.UndoBatch && r.MaterialKey == domain.AttachmentKey(edit.Materials) && r.Resolves == edit.Resolves && reflect.DeepEqual(r.After, edit.Goal) {
					return nil
				}
				return application.GoalConflict("操作编号已经使用，请刷新后重试")
			}
		}
		// 资料归属只在首次确认时建立。重试先查不可变回执，避免资料后来解绑时重新附加。
		if err = edit.Goal.ValidateAttachments(edit.Materials, len(history) == 0); err != nil {
			return application.GoalConflict(err.Error())
		}
		r := domain.Revision{UndoBatch: edit.UndoBatch, MaterialKey: domain.AttachmentKey(edit.Materials), Resolves: edit.Resolves, ID: edit.Operation, GoalID: edit.ID, Sequence: 1, After: edit.Goal}
		if len(history) > 0 {
			p, err := projectGoal(history)
			if err != nil {
				return err
			}
			if p.ID == "" || edit.Version != p.Version {
				return application.GoalConflict("其他设备已更新目标，请保留当前草案并核对最新版本")
			}
			if edit.Goal.Template != p.Goal.Template {
				return application.GoalConflict("不能更改原模板出处")
			}
			// 和版本比对共用写事务。其他设备已裁决时不能用旧决定覆盖新内容。
			if edit.Resolves != "" && !slices.Contains(p.Conflicts, edit.Resolves) {
				return application.GoalConflict("待处理的修订已变化，请刷新后重试")
			}
			r.Before = &p.Goal
			r.Sequence = history[len(history)-1].Sequence + 1
		} else if edit.Resolves != "" || edit.ID != edit.Operation || edit.Version != "" || edit.Goal.Status != "active" {
			return application.GoalConflict("新目标必须从进行中开始")
		}
		// 同号重试已在上方处理。新关联在写入事务内复查，撤销评分或删除作答不能和确认交错。
		if refs := edit.Goal.AddedRecords(r.Before); len(refs) > 0 {
			rows, err := unit.goalRecordsForReview(recordQuery{Refs: refs})
			if err != nil {
				return err
			}
			if len(rows) != len(refs) {
				return application.GoalConflict("所选学习记录已撤回、不可用或尚未同步，请解除关联后重试")
			}
		}
		// 首版只记录本次实际写入的关联操作号。同步乱序时可据此识别不完整批次，绝不从当前可见子集推测应撤销的范围。
		if edit.UndoBatch {
			err = application.WithdrawGoalMaterials(unit, history, r, time.Now().Unix(), uuid.NewString)
		} else if len(edit.Materials) > 0 {
			r.MaterialBatch, err = application.AttachGoalMaterials(unit, edit, time.Now().Unix(), uuid.NewString)
		}
		if err != nil {
			return err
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
	// 回执可以晚到。此处只核对形状，绝不根据同步到达顺序自动解绑。旧版没有回执号时仍可恢复原目标。
	if len(r.MaterialBatch) > 0 {
		if r.MaterialKey == "" || len(r.MaterialBatch) > len(r.After.Nodes) {
			return zero, errors.New("目标资料批次无效")
		}
		seen := map[string]bool{}
		for _, receipt := range r.MaterialBatch {
			if uuid.Validate(receipt) != nil || seen[receipt] {
				return zero, errors.New("资料关联回执无效")
			}
			seen[receipt] = true
		}
	}
	if r.UndoBatch && !r.IsBatchWithdrawal() {
		return zero, errors.New("资料撤销修订无效")
	}
	if r.MaterialKey != "" {
		if _, err := hex.DecodeString(r.MaterialKey); r.Before != nil || len(r.MaterialKey) != 64 || err != nil {
			return zero, errors.New("目标资料选择摘要无效")
		}
	}
	// 远端按实体到达，引用的分支可能还未传来。此处只验证标识，重放只在同一目标内按顺序匹配。
	if r.Resolves != "" && (r.Before == nil || r.Resolves == r.ID || r.Resolves == r.GoalID || uuid.Validate(r.Resolves) != nil) {
		return zero, errors.New("待处理的目标分支标识无效")
	}
	// 远端修订必须与本地创建遵守相同起始规则。基线也参与重放，不能接受损坏的旧路线。
	if r.Before == nil && r.After.Status != "active" || r.Before != nil && (r.Before.Validate() != nil || r.Before.Template != r.After.Template) {
		return zero, errors.New("学习修订起点或模板出处无效")
	}
	if err := r.After.Validate(); err != nil {
		return zero, err
	}
	if err := r.ValidateRouteReceipt(); err != nil {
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
	// 身份密钥只随显式保护请求下发。补交时先比对工作区，即使操作号已经存在也不得跨身份返回回执。
	w.Header().Set("Cache-Control", "no-store")
	scope := r.Header.Get("X-Practice-Scope")
	var access *draftAccess
	if scope != "" || r.URL.Query().Get("protect") == "1" {
		var err error
		access, err = m.accessFor(r)
		if err != nil || scope != "" && (access == nil || access.Scope != scope) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "请在原工作区核对目标草稿"})
			return
		}
	}
	if r.Method == http.MethodPost {
		if r.URL.Query().Get("compare") == "1" {
			m.compareGoalDraft(w, r)
			return
		}
		var edit application.GoalEdit
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&edit); err != nil || dec.Decode(new(any)) != io.EOF {
			writeJSON(w, 400, map[string]string{"error": "请检查学习目标的格式与长度"})
			return
		}
		if err := application.ConfirmGoal(r.Context(), m.Store, edit); err != nil {
			// 只有明确的业务拒绝能退回编辑状态。事务提交结果未知时客户端按原操作号查询回执，不能另发一个目标。
			var conflict application.GoalConflict
			if errors.As(err, &conflict) {
				writeJSON(w, 409, map[string]string{"error": conflict.Error()})
			} else {
				writeJSON(w, 503, map[string]string{"error": "暂时无法核对保存结果，请按原操作重试"})
			}
			return
		}
		m.emitChanged()
		writeJSON(w, 200, map[string]any{"ok": true, "operation": edit.Operation})
		return
	}
	// 看板按需读取证据，避免打开普通目标目录时遍历全部训练。加载失败不会阻止用户查看或编辑路线。
	if id := r.URL.Query().Get("board"); id != "" {
		m.handleRouteBoard(w, r, id)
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
	// 进度投影单独返回，不纳入目标修订摘要。其他设备继续学习时不应使正在编辑的目标失效。
	history, err := m.Store.StudyHistory()
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	result := map[string]any{"items": items, "progress": domain.RouteProgress(items, history)}
	if access != nil && r.URL.Query().Get("protect") == "1" {
		result["access"] = access
	}
	writeJSON(w, 200, result)
}

// handleRouteBoard 接收响应 w、请求 r 和目标号 id，返回空。目录、会话、证据及撤销需处于同一只读事务，避免并发合入时将新成绩套到旧节点上。
// 客户端只提交目标和当前版本，禁止指定级别或将某列回写。版本不符返回冲突，查询失败不输出部分结果。
func (m *Module) handleRouteBoard(w http.ResponseWriter, r *http.Request, id string) {
	tx, err := m.Store.wb.DB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法读取学习看板"})
		return
	}
	defer tx.Rollback()
	unit := &Store{wb: m.Store.wb, tx: tx}
	revisions, err := unit.revisions(id)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	p, err := projectGoal(revisions)
	if err != nil || p.ID == "" || p.Version != r.URL.Query().Get("version") {
		writeJSON(w, 409, map[string]string{"error": "路线已变化，请刷新后重新查看看板"})
		return
	}
	history, err := unit.StudyHistory()
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	events, err := unit.EvidenceHistory("")
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	var facts domain.TrainingFacts
	if len(events) > 0 {
		facts, err = unit.Training()
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
	}
	if err = tx.Commit(); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	progress := domain.RouteProgress([]domain.Projection{p}, history)
	writeJSON(w, 200, p.Goal.RouteBoard(progress[id], events, facts, m.now()))
}

// compareGoalDraft 接收响应写入器 w 和比较请求 r，无返回值。用户主动比较时才读取草稿，不登记同步或写入数据库。
// 单次查询取得完整有序修订。比较后如有新修订，保存时仍在写事务中核对版本，不能把预览当作提交凭据。
func (m *Module) compareGoalDraft(w http.ResponseWriter, r *http.Request) {
	var request struct {
		ID      string      `json:"id"`
		Version string      `json:"version"`
		Base    domain.Goal `json:"base"`
		Draft   domain.Goal `json:"draft"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	dec.DisallowUnknownFields()
	if dec.Decode(&request) != nil || dec.Decode(new(any)) != io.EOF || uuid.Validate(request.ID) != nil || request.Version == "" {
		writeJSON(w, 400, map[string]string{"error": "请核对待比较目标和原始版本"})
		return
	}
	history, err := m.Store.revisions(request.ID)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "暂时无法读取目标修订"})
		return
	}
	current, err := projectGoal(history)
	if err != nil || current.ID != request.ID || current.Version != request.Version {
		writeJSON(w, 409, map[string]string{"error": "当前目标已变化，请刷新列表重新比较"})
		return
	}
	// 旧端序列化空集合可能得到 null。编辑器统一按可迭代空列表呈现，比较时同样规范化，避免无改动的旧字段被判定为冲突。
	if current.Goal.Accepted == nil {
		current.Goal.Accepted = []string{}
	}
	for i := range current.Goal.Nodes {
		if current.Goal.Nodes[i].Requires == nil {
			current.Goal.Nodes[i].Requires = []string{}
		}
	}
	result, err := current.Goal.CompareDraft(request.Base, request.Draft)
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"goal": result, "version": current.Version})
}
