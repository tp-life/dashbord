// 卡包的确认与撤销都写不可变回执。同步只接收数据，永不根据远端回执重做一次用户动作。
package practice

import (
	"bytes"
	"dashbord/modules/practice/domain"
	"encoding/json"
	"errors"
	"github.com/tp-life/workbench/syncer"
	"io"
	"time"
)

// cardReceipts 接收可选回执号，返回当前事务内的有序结果或存储错误。无需跨库查询或额外锁。
func (s *Store) cardReceipts(id string) ([]domain.CardReceipt, error) {
	if id == "" {
		return reportRows[domain.CardReceipt](s, "SELECT body FROM practice_card_receipts ORDER BY id")
	}
	return reportRows[domain.CardReceipt](s, "SELECT body FROM practice_card_receipts WHERE id=?", id)
}

// decodeCardReceipt 接收单条同步或归档消息，返回经过摘要、类型与范围核对的回执或错误。外来正文不能混入保护点。
func decodeCardReceipt(rec syncer.ChangeRecord) (domain.CardReceipt, error) {
	var b domain.CardReceipt
	d := json.NewDecoder(bytes.NewReader(rec.Payload))
	d.DisallowUnknownFields()
	if rec.Deleted || len(rec.Payload) > 512<<10 || d.Decode(&b) != nil || d.Decode(new(any)) != io.EOF || b.Validate() != nil || b.ID != rec.EntityID || makeRec("card_receipt", b.ID, b).Hash != rec.Hash {
		return b, errors.New("卡包回执损坏")
	}
	return b, nil
}

// applyCardReceipt 接收远端或本地规范消息，返回合入结果及错误。唯一键在同一事务防重，乱序撤销可先到，不写出站意图。
func (s *Store) applyCardReceipt(rec syncer.ChangeRecord) (syncer.ApplyResult, error) {
	var out syncer.ApplyResult
	b, err := decodeCardReceipt(rec)
	if err != nil {
		return out, err
	}
	raw, _ := json.Marshal(b)
	result, err := s.db().Exec("INSERT INTO practice_card_receipts(id,body) VALUES(?,?) ON CONFLICT(id) DO NOTHING", b.ID, string(raw))
	if err != nil {
		return out, err
	}
	n, err := result.RowsAffected()
	return syncer.ApplyResult{Applied: true, NotifyChange: n > 0, NewHash: rec.Hash, NewHLC: rec.HLC}, err
}

// AppendCardReceipt 接收本地保护点或撤销回执，返回事务错误。登记键必须与单条和全量导出一致。
func (s *Store) AppendCardReceipt(b domain.CardReceipt) error {
	if s.tx == nil {
		return errors.New("缺少卡包事务")
	}
	res, err := s.applyCardReceipt(makeRec("card_receipt", b.ID, b))
	if err != nil {
		return err
	}
	if res.NotifyChange {
		s.recordSyncChange("card_receipt", b.ID, false)
	}
	return s.intentErr
}

// portableCard 接收本地卡片，返回公开字段的副本，无错误。排期、原始来源、卡号和评分均不在公开卡片内。
func portableCard(c PracticeCard) domain.PortableCard {
	return domain.PortableCard{Front: c.Front, Back: c.Back, Kind: c.Kind, Tags: append([]string{}, c.Tags...)}
}

// CardInventory 接收导入目标或空串，返回牌组卡片和保护点或读取错误。预览与确认各自持有完整事务快照。
// 仅撤销和历史需要核对作答与引用。即使只有另一端刚到达的评分撤销，也不应将其所属卡片批量收回。
func (s *Store) CardInventory(deck string) ([]domain.CardHead, []domain.CardReceipt, error) {
	if deck != "" {
		if _, err := s.GetPracticeDeck(deck); err != nil {
			if errors.Is(err, ErrNotFound) {
				return nil, nil, domain.ExchangeIssue("目标牌组已移除，请重新选择")
			}
			return nil, nil, err
		}
	}
	rows, err := s.listStoredCards(deck, "", true)
	if err != nil {
		return nil, nil, err
	}
	receipts, err := s.cardReceipts("")
	if err != nil {
		return nil, nil, err
	}
	used := map[string]bool{}
	if deck == "" && len(receipts) > 0 {
		ids, err := s.db().Query(`SELECT card_id FROM practice_card_reviews UNION SELECT card_id FROM practice_review_voids UNION SELECT card_id FROM practice_relearn UNION SELECT card_id FROM practice_review_doubts
 UNION SELECT json_extract(body,'$.citation.card') FROM practice_materials WHERE json_extract(body,'$.citation.card') IS NOT NULL`)
		if err != nil {
			return nil, nil, err
		}
		defer ids.Close()
		for ids.Next() {
			var id string
			if err = ids.Scan(&id); err != nil {
				return nil, nil, err
			}
			used[id] = true
		}
		if err = ids.Err(); err != nil {
			return nil, nil, err
		}
	}
	var cards []domain.CardHead
	for _, c := range rows {
		if c.SourceKind == "interview" {
			continue
		}
		_, version := marshalAndHash(toCardPayload(c))
		cards = append(cards, domain.CardHead{PortableCard: portableCard(c), ID: c.ID, Deck: c.DeckID, Status: c.Status, Version: version, Used: used[c.ID]})
	}
	return cards, receipts, nil
}

// ApplyCardMutation 接收已复核的创建、追加标签或撤销，返回存储或版本错误。复用普通卡字段时钟，不删除任何评分和学习证据。
func (s *Store) ApplyCardMutation(change domain.CardMutation) error {
	if s.tx == nil {
		return errors.New("缺少卡包事务")
	}
	old, err := s.GetPracticeCard(change.ID)
	if change.Create {
		if !errors.Is(err, ErrNotFound) {
			return errors.New("卡号已存在或无法确认")
		}
		old = &PracticeCard{ID: change.ID, DeckID: change.Deck, Kind: change.Kind, Front: change.Front, Back: change.Back, SourceKind: "card_pack", CreatedAt: time.Now().Unix()}
	} else {
		if err != nil {
			return err
		}
		_, version := marshalAndHash(toCardPayload(*old))
		if old.SourceKind == "interview" || version != change.Version {
			return errors.New("卡片版本已变化")
		}
	}
	old.Tags = change.Tags
	old.Status = change.Status
	_, err = s.saveCardInTransaction(*old)
	return err
}
