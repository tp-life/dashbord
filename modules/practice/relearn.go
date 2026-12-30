// 临时重练的存储和请求适配器。正式评分与重练起点在同一事务写入，后续步骤单独追加，禁止回写正式评分。
package practice

import (
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"

	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// relearnRows 接收事件号 id、原评分号 review、卡号 card 三个可选字符串过滤条件，返回事件或读取错误。
// 仅执行一次查询，写入和归档时复用调用方事务。子项可以先于评分到达，不用内联查询过滤缺失的父项。
func (s *Store) relearnRows(id, review, card string) ([]domain.RelearnEvent, error) {
	query := "SELECT id,review_id,card_id,body FROM practice_relearn WHERE 1=1"
	var args []any
	if id != "" {
		query += " AND id=?"
		args = append(args, id)
	}
	if review != "" {
		query += " AND review_id=?"
		args = append(args, review)
	}
	if card != "" {
		query += " AND card_id=?"
		args = append(args, card)
	}
	return s.readRelearn(query+" ORDER BY id", args...)
}

// readRelearn 接收内部查询 query（string）和绑定参数 args，返回事件列表或数据库及格式错误。
// 单次只读查询复用当前事务。核对索引和正文，避免归档使用的标识、删除范围与面试卡片过滤条件不一致。
func (s *Store) readRelearn(query string, args ...any) ([]domain.RelearnEvent, error) {
	rows, err := s.db().Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.RelearnEvent
	for rows.Next() {
		var id, review, card, raw string
		var e domain.RelearnEvent
		if err = rows.Scan(&id, &review, &card, &raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(raw), &e); err != nil {
			return nil, err
		}
		if e.ID != id || e.Review != review || e.Card != card {
			return nil, errors.New("重练索引与记录不一致")
		}
		if err = e.Validate(); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// relearnQueue 接收正式排期尚未到期且上次忘记的候选单元，返回仍需重练的有序列表。读取失败或版本矛盾返回错误。
// 牌组停用、挖空变更、已有新评分或原评分撤销的单元不进入候选集，因此旧事件不能恢复旧卡面。
func (s *Store) relearnQueue(candidates []CardUnit) ([]CardUnit, error) {
	out := []CardUnit{}
	if len(candidates) == 0 {
		return out, nil
	}
	// 只读取尚未正式到期的候选组，使用索引避免每次翻卡都解码全部历史。单个 JSON 参数不受大量占位符限制。
	ids := make([]string, 0, len(candidates))
	for _, u := range candidates {
		ids = append(ids, u.Review)
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	events, err := s.readRelearn("SELECT id,review_id,card_id,body FROM practice_relearn WHERE review_id IN (SELECT value FROM json_each(?))", string(raw))
	if err != nil {
		return nil, err
	}
	groups := map[string][]domain.RelearnEvent{}
	for _, e := range events {
		groups[e.Review] = append(groups[e.Review], e)
	}
	for _, u := range candidates {
		state, err := domain.ReplayRelearn(groups[u.Review])
		if err != nil {
			return nil, err
		}
		if state.Incomplete || state.Finished || state.Root.Card != u.Card.ID || state.Root.Cloze != u.Cloze || state.Root.Version != cardBaseline(u.Card) {
			continue
		}
		u.Version = state.Root.Version
		u.Order = state.Order
		u.Repeats = state.Repeats
		out = append(out, u)
	}
	// 同秒评分按原操作号打破平局，保证两台设备收到乱序操作后仍能按相同顺序接续。
	// 比较两个单元 a、b，返回顺序差或评分号的比较结果，无异常。
	slices.SortFunc(out, func(a, b CardUnit) int {
		if diff := cmp.Compare(a.Order, b.Order); diff != 0 {
			return diff
		}
		return cmp.Compare(a.Review, b.Review)
	})
	return out, nil
}

// decodeRelearn 接收不可变的同步消息 rec，返回已验证的重练事件或格式错误。拒绝携带卡面正文及其他多余字段。
func decodeRelearn(rec syncer.ChangeRecord) (domain.RelearnEvent, error) {
	var e domain.RelearnEvent
	if rec.Deleted || len(rec.Payload) > syncer.MaxEntityPayloadBytes || json.Unmarshal(rec.Payload, &e) != nil || e.ID != rec.EntityID || uuid.Validate(e.ID) != nil || uuid.Validate(e.Review) != nil || e.Target != "" && uuid.Validate(e.Target) != nil || makeRec("relearn", e.ID, e).Hash != rec.Hash {
		return e, errors.New("重练记录标识或内容错误")
	}
	return e, e.Validate()
}

// putRelearn 接收事件 e 和本地写入标志 local，返回是否新增及错误。同一事务核对已存在内容，相同操作重放不产生出站记录。
// 本地和远端都按事件号合并。离线并发使用不同编号，不根据远端时间戳覆盖尚未上传的本地进度。
func (s *Store) putRelearn(e domain.RelearnEvent, local bool) (bool, error) {
	old, err := s.relearnRows(e.ID, "", "")
	if err != nil {
		return false, err
	}
	if len(old) > 0 {
		if old[0] != e {
			return false, errReuse
		}
		return false, nil
	}
	rows, err := s.relearnRows("", e.Review, "")
	if err != nil {
		return false, err
	}
	state, err := domain.ReplayRelearn(append(rows, e))
	if err != nil {
		// 本地错误多为旧页面撤销了不属于该次重练的步骤。不能按临时网络故障不断重试。
		if local {
			return false, errReviewChanged
		}
		return false, err
	}
	if local && state.Incomplete {
		return false, errReviewChanged
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return false, err
	}
	if _, err = s.db().Exec("INSERT INTO practice_relearn(id,review_id,card_id,body) VALUES(?,?,?,?)", e.ID, e.Review, e.Card, string(raw)); err != nil {
		return false, err
	}
	if local {
		s.recordSyncChange("relearn", e.ID, false)
	}
	return true, nil
}

// applyRelearn 接收远端事件 rec，返回幂等回执或合入错误。所属卡删除负责整体清理，单条删除不能使已完成的重练重新出现。
func (s *Store) applyRelearn(rec syncer.ChangeRecord) (syncer.ApplyResult, error) {
	var zero syncer.ApplyResult
	if rec.Deleted {
		old, err := s.relearnRows(rec.EntityID, "", "")
		if err != nil || len(old) > 0 {
			return zero, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC}, nil
	}
	e, err := decodeRelearn(rec)
	if err != nil {
		return zero, err
	}
	added, err := s.putRelearn(e, false)
	if err != nil {
		return zero, err
	}
	return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: added}, nil
}

// handleRelearn 接收响应写入器 w 与重练请求 r，无返回值。身份或卡面已变化时拒绝旧操作，存储失败允许按原操作号重试。
func (m *Module) handleRelearn(w http.ResponseWriter, r *http.Request) {
	if scope := r.Header.Get("X-Practice-Scope"); scope != "" {
		access, err := m.accessFor(r)
		if err != nil || access == nil || scope != access.Scope {
			writeJSON(w, 403, map[string]string{"error": "请返回原工作区补交重练"})
			return
		}
	}
	var e domain.RelearnEvent
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if dec.Decode(&e) != nil || dec.Decode(new(any)) != io.EOF || uuid.Validate(e.ID) != nil || uuid.Validate(e.Review) != nil || e.Target != "" && uuid.Validate(e.Target) != nil || e.Action == "start" || e.Validate() != nil {
		writeJSON(w, 400, map[string]string{"error": "请核对重练步骤与原评分"})
		return
	}
	// 在同一事务核对已提交回执、评分、卡面和撤销目标。重发成功操作优先返回回执，不会再次改变队列。
	now := m.now()
	// 事务回调接收当前仓储 s，返回是否新增步骤以及版本冲突或写入错误。
	added, err := localWrite(m.Store, func(s *Store) (bool, error) {
		old, err := s.relearnRows(e.ID, "", "")
		if err != nil {
			return false, err
		}
		if len(old) > 0 {
			if old[0] != e {
				return false, errReuse
			}
			return false, nil
		}
		review, err := s.GetPracticeCardReview(e.Review)
		if errors.Is(err, ErrNotFound) {
			return false, errReviewChanged
		}
		if err != nil {
			return false, err
		}
		if review.Grade != "again" || review.CardID != e.Card || review.Cloze != e.Cloze {
			return false, errReviewChanged
		}
		if err = s.checkCardVersion(*review, e.Version, now); err != nil {
			return false, err
		}
		root, err := s.relearnRows(e.Review, "", "")
		if err != nil {
			return false, err
		}
		if len(root) == 0 || root[0].Version != e.Version {
			return false, errReviewChanged
		}
		return s.putRelearn(e, true)
	})
	if err != nil {
		if errors.Is(err, errReviewChanged) || errors.Is(err, errReuse) || errors.Is(err, errReviewClock) {
			writeJSON(w, 409, map[string]string{"error": "重练或原评分已变化，请重新核对队列"})
		} else {
			writeJSON(w, 503, map[string]string{"error": "重练暂时无法保存，请稍后重试"})
		}
		return
	}
	if added {
		m.emitChanged()
	}
	writeJSON(w, 200, map[string]string{"id": e.ID})
}
