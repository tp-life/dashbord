// 复习休假仓储只保存可携带的休假操作，分批名额从历史评分计算，无独立计数器或跨模块引用。
package practice

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// BreakHistory 无参数，按逻辑序号返回全部休假操作或读取错误。单个只读游标，无需写锁，写入时复用外层事务。
func (s *Store) BreakHistory() ([]domain.BreakRevision, error) {
	rows, err := s.db().Query("SELECT body FROM practice_review_breaks ORDER BY seq,id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.BreakRevision
	for rows.Next() {
		var data string
		var r domain.BreakRevision
		if err = rows.Scan(&data); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(data), &r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// breakRecord 接收操作标识 id，返回同键的同步记录或读取、解码错误。单条查询不存在时返回空。
func (s *Store) breakRecord(id string) (*syncer.ChangeRecord, error) {
	var data string
	err := s.db().QueryRow("SELECT body FROM practice_review_breaks WHERE id=?", id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r domain.BreakRevision
	if err = json.Unmarshal([]byte(data), &r); err != nil {
		return nil, err
	}
	rec := makeRec("review_break", id, r)
	return &rec, nil
}

// insertBreak 接收修订 r，校验内容及跨端标识，返回编码、校验和唯一键错误。事务由本地用例或合入调用方持有。
func (s *Store) insertBreak(r domain.BreakRevision) error {
	if err := r.Validate(); err != nil {
		return err
	}
	if uuid.Validate(r.ID) != nil {
		return errors.New("休假操作号无效")
	}
	for _, id := range r.Parents {
		if uuid.Validate(id) != nil {
			return errors.New("休假上级版本号无效")
		}
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if len(data) > syncer.MaxEntityPayloadBytes {
		return errors.New("休假修订过大")
	}
	_, err = s.db().Exec("INSERT INTO practice_review_breaks(id,seq,body) VALUES(?,?,?)", r.ID, r.Seq, string(data))
	return err
}

// AppendBreak 接收本地修订 r，返回写入错误。与出站意图同事务，重复请求在用例层返回首次回执。
func (s *Store) AppendBreak(r domain.BreakRevision) error {
	if s.tx == nil {
		return errors.New("缺少休假事务")
	}
	if err := s.insertBreak(r); err != nil {
		return err
	}
	s.recordSyncChange("review_break", r.ID, false)
	return s.intentErr
}

// applyBreak 接收远端修订 rec，返回实际合入结果或同号冲突错误。允许父版本迟到，远端写入不再次产生同步意图。
func (s *Store) applyBreak(rec syncer.ChangeRecord) (syncer.ApplyResult, error) {
	var zero syncer.ApplyResult
	var r domain.BreakRevision
	if rec.Deleted || json.Unmarshal(rec.Payload, &r) != nil || r.ID != rec.EntityID {
		return zero, errors.New("休假安排必须按操作号追加")
	}
	hash, err := syncer.CanonicalHash(r)
	if err != nil || hash != rec.Hash {
		return zero, errors.New("休假修订摘要不一致")
	}
	old, err := s.breakRecord(r.ID)
	if err != nil {
		return zero, err
	}
	if old != nil && old.Hash != hash {
		return zero, errors.New("同一休假操作号存在不同内容")
	}
	if old == nil {
		if err = s.insertBreak(r); err != nil {
			return zero, err
		}
	}
	return syncer.ApplyResult{Applied: true, NewHash: hash, NewHLC: rec.HLC, NotifyChange: old == nil}, nil
}

// reviewWindow 接收当前时间 now，返回当下派题规则。读取异常时暂停自动推荐并提示，不能在未知状态下恢复提醒。
func (m *Module) reviewWindow(now time.Time) domain.ReviewWindow {
	zone := now.Location().String()
	if zone == "Local" || zone == "" {
		zone = "UTC"
	}
	rows, err := m.Store.BreakHistory()
	if err != nil {
		return domain.ReviewWindow{Paused: true, Incomplete: true, Zone: zone}
	}
	return domain.ReplayBreaks(rows, now, zone)
}

// handleReviewBreak 接收 HTTP 响应写入器 w 和请求 r，无返回值。输入错误、并发冲突分别反馈，提交成功才广播刷新。
func (m *Module) handleReviewBreak(w http.ResponseWriter, r *http.Request) {
	var cmd domain.BreakRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&cmd) != nil || dec.Decode(new(any)) != io.EOF || uuid.Validate(cmd.ID) != nil {
		writeJSON(w, 400, map[string]string{"error": "请核对休假操作号与参数"})
		return
	}
	now := m.now()
	// 回调接收事务仓储，返回确认修订或版本冲突。时钟在事务外读取，以兼容单连接宿主。
	saved, err := localWrite(m.Store, func(unit *Store) (domain.BreakRevision, error) { return application.ChangeBreak(unit, cmd, now) })
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, 200, saved)
}
