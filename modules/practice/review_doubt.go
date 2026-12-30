// 复习疑问沿用学习模块的事务、加密补交身份和同步通道。清理下载、撤销评分都不改变已标记的疑问。
package practice

import (
	"dashbord/modules/practice/domain"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

const doubtKind = "review_doubt"

// openDoubt 只补充当前版本核对结果和普通卡片的简短标题，供原卡导航使用，不参与同步。
type openDoubt struct {
	domain.ReviewDoubt
	Title   string `json:"title"`
	Changed bool   `json:"changed"`
}

// openDoubts 无参数，按标记顺序返回未解决疑问或查询错误。一次联查保证卡面和疑问来自同一快照，无需额外锁。
// 避免把挖空答案或改版后的内容当作旧问题展示。收回的卡片与面试来源不能出现在普通复习列表中。
func (s *Store) openDoubts() ([]openDoubt, error) {
	rows, err := s.db().Query(`SELECT d.id,d.card_id,d.cloze,d.version,d.reason,d.marked_ms,c.kind,c.front,c.back,c.source_kind,c.source_id
 FROM practice_review_doubts d JOIN practice_cards c ON c.id=d.card_id
 WHERE d.solved=0 AND c.source_kind!='interview' AND c.status!='withdrawn' ORDER BY d.marked_ms,d.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []openDoubt{}
	for rows.Next() {
		var d openDoubt
		var c PracticeCard
		if err = rows.Scan(&d.ID, &d.Card, &d.Cloze, &d.Version, &d.Reason, &d.Order, &c.Kind, &c.Front, &c.Back, &c.SourceKind, &c.SourceID); err != nil {
			return nil, err
		}
		c.ID = d.Card
		d.Changed = cardBaseline(c) != d.Version
		if !d.Changed && d.Cloze == 0 && c.Kind != "cloze" {
			title := []rune(c.Front)
			d.Title = string(title[:min(48, len(title))])
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// doubtRows 接收可选疑问号 id、卡号 card（string），空值表示不限。返回规范记录或数据错误，共用外层读写事务。
func (s *Store) doubtRows(id, card string) ([]domain.ReviewDoubt, error) {
	q := "SELECT id,card_id,cloze,version,reason,marked_ms,solved FROM practice_review_doubts WHERE 1=1"
	var args []any
	if id != "" {
		q += " AND id=?"
		args = append(args, id)
	}
	if card != "" {
		q += " AND card_id=?"
		args = append(args, card)
	}
	rows, err := s.db().Query(q+" ORDER BY id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.ReviewDoubt
	for rows.Next() {
		var d domain.ReviewDoubt
		if err = rows.Scan(&d.ID, &d.Card, &d.Cloze, &d.Version, &d.Reason, &d.Order, &d.Solved); err != nil {
			return nil, err
		}
		if err = d.Validate(); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// putDoubt 接收疑问 d 和本地请求时间 now（远端合入时为零），返回最终状态、是否改变和冲突或存储错误。
// 调用方持有写事务。先查原回执，网络重试不重新验已变更的卡面。新建时按与评分相同的单元规则核对，解决只需核对原号。
func (s *Store) putDoubt(d domain.ReviewDoubt, now time.Time) (domain.ReviewDoubt, bool, error) {
	old, err := s.doubtRows(d.ID, "")
	if err != nil {
		return d, false, err
	}
	if len(old) > 0 {
		d, err = old[0].Merge(d)
		if err != nil {
			return d, false, errReuse
		}
		if d == old[0] {
			return d, false, nil
		}
	} else if !now.IsZero() {
		if d.Solved {
			return d, false, errReviewChanged
		}
		// 离线下载中的毫秒偏移仅用于排序，服务端按秒验证边界，不依据设备时间裁决并发。
		unit := PracticeCardReview{CardID: d.Card, Cloze: d.Cloze, ReviewedAt: time.UnixMilli(d.Order)}
		if err = s.checkCardVersion(unit, d.Version, now); err != nil {
			return d, false, err
		}
		c, err := s.GetPracticeCard(d.Card)
		if err != nil {
			return d, false, err
		}
		if c.SourceKind == "interview" {
			return d, false, errReviewChanged
		}
	}
	_, err = s.db().Exec(`INSERT INTO practice_review_doubts(id,card_id,cloze,version,reason,marked_ms,solved) VALUES(?,?,?,?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET solved=excluded.solved`, d.ID, d.Card, d.Cloze, d.Version, d.Reason, d.Order, d.Solved)
	if err != nil {
		return d, false, err
	}
	if !now.IsZero() {
		s.recordSyncChange(doubtKind, d.ID, false)
	}
	return d, true, nil
}

// decodeDoubt 接收同步或快照记录 rec，返回疑问或协议错误。同号异文和夹带额外字段的载荷不允许进入备份。
func decodeDoubt(rec syncer.ChangeRecord) (domain.ReviewDoubt, error) {
	var d domain.ReviewDoubt
	if len(rec.Payload) > 4096 || json.Unmarshal(rec.Payload, &d) != nil || d.ID != rec.EntityID || uuid.Validate(d.ID) != nil || makeRec(doubtKind, d.ID, d).Hash != rec.Hash {
		return d, errors.New("复习疑问标识或内容错误")
	}
	return d, d.Validate()
}

// applyDoubt 接收已核验归属的同步记录 rec，返回合入结果或错误。仅父卡整体删除能清除记录，独立墓碑不得覆盖本机仍在处理的疑问。
func (s *Store) applyDoubt(rec syncer.ChangeRecord) (syncer.ApplyResult, error) {
	var zero syncer.ApplyResult
	if rec.Deleted {
		old, err := s.doubtRows(rec.EntityID, "")
		if err != nil || len(old) > 0 {
			return zero, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC}, nil
	}
	d, err := decodeDoubt(rec)
	if err != nil {
		return zero, err
	}
	final, changed, err := s.putDoubt(d, time.Time{})
	if err != nil {
		return zero, err
	}
	return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: changed, NeedsPush: final != d}, nil
}

// legacyDoubts 无参数，在当前快照内检查是否有未声明标疑能力的设备，返回布尔值和查询错误。能力只决定同步范围。
func (s *Store) legacyDoubts() (bool, error) {
	var blocked bool
	err := s.db().QueryRow("SELECT EXISTS(SELECT 1 FROM practice_review_peers WHERE doubts!=1)").Scan(&blocked)
	return blocked, err
}

// handleReviewDoubt 接收响应器 w 和已认证请求 r，校验原工作区后写入或解决疑问，无返回值。永久冲突供人工核对，临时错误保留原号重发。
func (m *Module) handleReviewDoubt(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// 有工作区身份的宿主必须显式携带原范围，防止登出后离线副本被投递到其他账户。
	if m.DraftOwner != nil && r.Header.Get("X-Practice-Scope") == "" {
		writeJSON(w, 403, map[string]string{"error": "请在原工作区确认疑问"})
		return
	}
	if !m.allowCardScope(w, r) {
		return
	}
	var d domain.ReviewDoubt
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if dec.Decode(&d) != nil || dec.Decode(new(any)) != io.EOF || uuid.Validate(d.ID) != nil || d.Validate() != nil {
		writeJSON(w, 400, map[string]string{"error": "请核对疑问原因和原卡信息"})
		return
	}
	// 事务回调接收当前写入仓储 tx，返回刷新标志与存储错误。仅在业务和同步意图共同提交后刷新。
	changed, err := localWrite(m.Store, func(tx *Store) (bool, error) {
		_, added, err := tx.putDoubt(d, m.now())
		return added, err
	})
	if err != nil {
		if errors.Is(err, errReviewChanged) || errors.Is(err, errReviewClock) || errors.Is(err, errReuse) {
			writeJSON(w, 409, map[string]string{"error": "疑问对应的卡面、时间或记录已变化，请核对原卡"})
		} else {
			writeJSON(w, 503, map[string]string{"error": "疑问暂时无法保存"})
		}
		return
	}
	if changed {
		m.emitChanged()
	}
	writeJSON(w, 200, map[string]string{"id": d.ID})
}
