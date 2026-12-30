// 评分回执和撤销归属于学习模块。独立撤销记录只携带所属卡号，不复制答案或分数。
package practice

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/tp-life/workbench/syncer"
)

var (
	errReviewVoided  = errors.New("这次评分已撤销，旧操作不会重新计分")
	errReviewChanged = errors.New("卡片内容或可用状态已变化，请核对后重新作答")
	errReviewClock   = errors.New("评分时间异常，请核对设备时间后重试")
)

// cardBaseline 接收卡片 c，返回对应内容版本摘要。只比较答题所见内容，调整标签、排序不会使离线作答失效。
// 输入全为基础值，不会触发 JSON 编码错误。
func cardBaseline(c PracticeCard) string {
	raw, _ := json.Marshal([]string{c.ID, c.Kind, c.Front, c.Back, c.SourceKind, c.SourceID})
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

// checkCardVersion 接收评分 r、前端所见版本 version 和服务端时刻 now，返回版本、时间或存储错误。
// 在评分事务内核对，避免客户端离线期间挖空被替换，先查重再调用，保证旧回执仍可领取。
func (s *Store) checkCardVersion(r PracticeCardReview, version string, now time.Time) error {
	c, err := s.GetPracticeCard(r.CardID)
	if errors.Is(err, ErrNotFound) {
		return errReviewChanged
	}
	if err != nil {
		return err
	}
	if c.Status != "active" || cardBaseline(*c) != version {
		return errReviewChanged
	}
	if c.Kind == "cloze" {
		if !slices.Contains(ParseClozeIndices(c.Front), r.Cloze) {
			return errReviewChanged
		}
	} else if r.Cloze != 0 {
		return errReviewChanged
	}
	if r.ReviewedAt.Unix() < c.CreatedAt || r.ReviewedAt.Unix() > now.Unix() {
		return errReviewClock
	}
	return nil
}

// voidOwner 接收原评分操作号 id，返回已撤销的卡号或空串。查询复用调用方事务，损坏时阻止补写。
func (s *Store) voidOwner(id string) (string, error) {
	var card string
	err := s.db().QueryRow("SELECT card_id FROM practice_review_voids WHERE id=?", id).Scan(&card)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return card, err
}

// putVoid 接收原操作号 id、卡号 card 和是否为可携带撤销 portable，返回归属或写入错误。
// 外层写事务同时移除评分。旧端墓碑只生成本机重试保护，收到新版撤销时升级，不能从旧墓碑反向生成同步操作。
func (s *Store) putVoid(id, card string, portable bool) error {
	if id == "" || card == "" {
		return errReuse
	}
	cur, err := s.voidOwner(id)
	if err != nil {
		return err
	}
	if cur != "" && cur != card {
		return errReuse
	}
	r, err := s.GetPracticeCardReview(id)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if r != nil && r.CardID != card {
		return errReuse
	}
	if _, err = s.db().Exec("INSERT INTO practice_review_voids(id,card_id,portable) VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET portable=max(portable,excluded.portable)", id, card, portable); err != nil {
		return err
	}
	// 评分撤销优先于任意重练。和评分一起清理该卡的子记录，迟到步骤由撤销号阻断。
	if _, err = s.db().Exec("DELETE FROM practice_relearn WHERE review_id=? AND card_id=?", id, card); err != nil {
		return err
	}
	return s.SyncDeletePracticeCardReview(id)
}

// voidRecords 接收可选操作号 id、卡号 owner、敏感许可 sensitive（空键表示全部），返回按原操作号排序的撤销或查询错误。
// 仅在所属卡仍存在时导出，未到达的父项不能绕过面试隐私过滤。快照使用同一读事务。
func (s *Store) voidRecords(id, owner string, sensitive bool) ([]syncer.ChangeRecord, error) {
	q := "SELECT v.id,v.card_id FROM practice_review_voids v JOIN practice_cards c ON c.id=v.card_id WHERE v.portable=1"
	var args []any
	if !sensitive {
		q += " AND c.source_kind!='interview'"
	}
	if owner != "" {
		q += " AND v.card_id=?"
		args = append(args, owner)
	}
	if id != "" {
		q += " AND v.id=?"
		args = append(args, id)
	}
	rows, err := s.db().Query(q+" ORDER BY v.id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []syncer.ChangeRecord
	for rows.Next() {
		var key, card string
		if err = rows.Scan(&key, &card); err != nil {
			return nil, err
		}
		out = append(out, makeRec("review_void", key, map[string]string{"card_id": card}))
	}
	return out, rows.Err()
}

// applyVoid 接收远端撤销 rec，返回合入结果或协议、存储错误。允许先于评分到达，不产生本地出站意图。
func (s *Store) applyVoid(rec syncer.ChangeRecord) (syncer.ApplyResult, error) {
	var ref struct {
		Card string `json:"card_id"`
	}
	if rec.Deleted || json.Unmarshal(rec.Payload, &ref) != nil || ref.Card == "" || makeRec("review_void", rec.EntityID, map[string]string{"card_id": ref.Card}).Hash != rec.Hash {
		return syncer.ApplyResult{}, errors.New("评分撤销记录不完整")
	}
	if err := s.putVoid(rec.EntityID, ref.Card, true); err != nil {
		return syncer.ApplyResult{}, err
	}
	return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
}
