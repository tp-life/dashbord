// 普通卡片评分核对。每次更正追加到原评分内，沿用原始单元、用户授权和快照边界。
package practice

import (
	"dashbord/modules/practice/domain"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// correctedRating 接收已编码的同步记录，返回其是否需要更正协议，无错误。仅检查本模块刚导出的合法载荷，解码异常保守拦截。
func correctedRating(rec syncer.ChangeRecord) bool {
	if rec.EntityType != "card_review" || rec.Deleted {
		return false
	}
	var p practiceCardReviewPayload
	return json.Unmarshal(rec.Payload, &p) != nil || len(p.Changes) > 0
}

// firstGrade 无参数，返回首次自评，无错误。旧评分没有独立原始字段，保持其原值与规范摘要。
func (r PracticeCardReview) firstGrade() string {
	if r.Original != "" {
		return r.Original
	}
	return r.Grade
}

// loadChanges 接收当前查询的单行扫描器，返回读取或更正链错误。单条与批量读取共用投影，不在持有游标时另取数据库连接。
func (r *PracticeCardReview) loadChanges(row interface{ Scan(...any) error }) error {
	var raw string
	if err := row.Scan(&r.ID, &r.CardID, &r.Cloze, &r.Grade, &r.ReviewedAt, &raw); err != nil {
		return err
	}
	if raw == "[]" || raw == "null" {
		return nil
	}
	if err := json.Unmarshal([]byte(raw), &r.Changes); err != nil {
		return err
	}
	var err error
	r.Changes, err = r.Changes.Merge(nil)
	if err != nil {
		return err
	}
	r.Original = r.Grade
	r.Grade, r.Heads = r.Changes.Effective(r.Original)
	return nil
}

// applyRating 接收远端记录及载荷，返回合入结果或原始身份、修订和存储错误。外层写事务已复核撤销标志。
// 合入只追加此前未见的更正，原始题号、挖空、时间、首次自评不能被网络重试改写。只有合并得到不同集合才需要补推。
func (a *PracticeAdapter) applyRating(rec syncer.ChangeRecord, p practiceCardReviewPayload) (syncer.ApplyResult, error) {
	cur, err := a.st.GetPracticeCardReview(rec.EntityID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return syncer.ApplyResult{}, err
	}
	var previous domain.RatingChanges
	if cur != nil {
		if cur.CardID != p.CardID || cur.Cloze != p.Cloze || cur.firstGrade() != p.Grade || cur.ReviewedAt.Unix() != p.ReviewedAt {
			return syncer.ApplyResult{}, errReuse
		}
		previous = cur.Changes
	}
	p.Changes, err = previous.Merge(p.Changes)
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	hash, err := syncer.CanonicalHash(p)
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	changed := cur == nil || !reflect.DeepEqual(previous, p.Changes)
	if changed {
		err = a.st.SyncUpsertPracticeCardReview(PracticeCardReview{ID: rec.EntityID, CardID: p.CardID, Cloze: p.Cloze, Grade: p.Grade, ReviewedAt: time.Unix(p.ReviewedAt, 0).UTC(), Changes: p.Changes})
		if err != nil {
			return syncer.ApplyResult{}, err
		}
	}
	return syncer.ApplyResult{Applied: true, NeedsPush: hash != rec.Hash, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: changed}, nil
}

// changeRating 接收卡号、评分号字符串及确认的更正，返回失败原因。同一短事务复核原评分、父链和卡片归属，防止撤销后复活。
// 重复回执不再次登记，成功后只有原评分键进入出站队列。更正不创建临时重练起点。
func (s *Store) changeRating(card, id string, change domain.RatingChange) error {
	return s.write(func(tx *Store) error {
		if blocked, err := tx.legacyRatings(); err != nil {
			return err
		} else if blocked {
			return errors.New("其他设备尚未声明支持评分更正，请升级后重新同步学习设置")
		}
		c, err := tx.GetPracticeCard(card)
		if err != nil {
			return err
		}
		if c.SourceKind == "interview" || c.Status == "withdrawn" {
			return errors.New("此卡片不允许修改普通复习记录")
		}
		r, err := tx.GetPracticeCardReview(id)
		if err != nil {
			return err
		}
		if r.CardID != card {
			return errReuse
		}
		changes, err := r.Changes.Append(change, r.firstGrade())
		if err != nil {
			return err
		}
		if len(changes) == len(r.Changes) {
			return nil
		}
		r.Changes = changes
		if err = tx.SyncUpsertPracticeCardReview(*r); err != nil {
			return err
		}
		tx.recordSyncChange("card_review", id, false)
		return nil
	})
}

// handleRatings 接收响应流与已鉴权请求，无返回值。读取单卡历史或提交已确认的更正；不接收客户端替换的时间和题面。
// 查询借用同一快照核对卡片归属，授权失效和记录变化时保留前端草案，用户可重新核对。
func (m *Module) handleRatings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	card := chi.URLParam(r, "id")
	if card == "" {
		writeJSON(w, 400, map[string]string{"error": "卡片编号不能为空"})
		return
	}
	if r.Method == http.MethodGet {
		access, err := m.accessFor(r)
		if err != nil {
			writeJSON(w, 403, map[string]string{"error": "无法核对当前工作区"})
			return
		}
		scope := ""
		if access != nil {
			scope = access.Scope
		}
		tx, err := m.Store.wb.DB().BeginTx(r.Context(), nil)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": "无法读取复习记录"})
			return
		}
		defer tx.Rollback()
		reader := &Store{wb: m.Store.wb, tx: tx}
		c, err := reader.GetPracticeCard(card)
		if err != nil || c.SourceKind == "interview" || c.Status == "withdrawn" {
			writeJSON(w, 404, map[string]string{"error": "卡片不可用"})
			return
		}
		ratings, err := reader.ListPracticeCardReviews(card)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": "无法读取评分历史"})
			return
		}
		writeJSON(w, 200, map[string]any{"scope": scope, "ratings": ratings})
		return
	}
	if !m.allowCardScope(w, r) {
		return
	}
	var q struct {
		Review string              `json:"review"`
		Change domain.RatingChange `json:"change"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&q) != nil || dec.Decode(new(any)) != io.EOF || uuid.Validate(q.Change.ID) != nil || q.Review == "" {
		writeJSON(w, 400, map[string]string{"error": "评分或更正操作号无效"})
		return
	}
	if err := m.Store.changeRating(card, q.Review, q.Change); err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, 200, map[string]bool{"ok": true})
}
