// 学习提醒的仓储适配器。可携带偏好以不可变修订同步，本机许可和通知名额单独管理。
package practice

import (
	"context"
	"dashbord/modules/practice/domain"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
	"time"
)

// adviceHistory 接收可选修订编号，返回单项或全部历史。使用调用者当前事务，先释放游标再读许可，避免单连接阻塞。
func (s *Store) adviceHistory(id string) ([]domain.AdviceRule, error) {
	query := "SELECT body FROM practice_advice_rules"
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
	var out []domain.AdviceRule
	for rows.Next() {
		var raw string
		var r domain.AdviceRule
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

// decodeAdvice 接收同步记录，返回验证后的修订或格式、摘要错误。删除用明确的静默修订表达，拒绝物理墓碑。
func decodeAdvice(rec syncer.ChangeRecord) (domain.AdviceRule, error) {
	var r domain.AdviceRule
	if rec.Deleted || len(rec.Payload) > syncer.MaxEntityPayloadBytes || json.Unmarshal(rec.Payload, &r) != nil || r.ID != rec.EntityID || uuid.Validate(r.ID) != nil || makeRec("tutor_reminder", r.ID, r).Hash != rec.Hash {
		return r, errors.New("提醒修订标识或摘要无效")
	}
	for _, id := range r.Parents {
		if uuid.Validate(id) != nil {
			return r, errors.New("提醒父版本号无效")
		}
	}
	return r, r.Validate()
}

// applyAdvice 接收远端或已确认的本地修订，返回合入回执。调用方持有事务，远端不产生新意图。
// 只在收到新修订时撤销旧许可。重复同步不打断已授权设备，离线分支全部保存，不依据墙钟覆盖。
func (s *Store) applyAdvice(rec syncer.ChangeRecord) (syncer.ApplyResult, error) {
	var zero syncer.ApplyResult
	r, err := decodeAdvice(rec)
	if err != nil {
		return zero, err
	}
	old, err := s.adviceHistory(r.ID)
	if err != nil {
		return zero, err
	}
	if len(old) > 0 && makeRec("tutor_reminder", r.ID, old[0]).Hash != rec.Hash {
		return zero, errors.New("同一提醒修订号的内容不同")
	}
	if len(old) == 0 {
		if _, err = s.db().Exec("INSERT INTO practice_advice_rules(id,body) VALUES(?,?)", r.ID, string(rec.Payload)); err != nil {
			return zero, err
		}
		if _, err = s.db().Exec("DELETE FROM practice_advice_grant"); err != nil {
			return zero, err
		}
		if _, _, err = s.advicePolicy(); err != nil {
			return zero, err
		}
	}
	return syncer.ApplyResult{Applied: true, NotifyChange: len(old) == 0, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
}

// advicePolicy 无参数，返回事务快照中的偏好、安全有效的本机授权及读取错误。授权与单一版本绑定，分歧、缺失时不发通知。
func (s *Store) advicePolicy() (domain.AdvicePolicy, bool, error) {
	rows, err := s.adviceHistory("")
	if err != nil {
		return domain.AdvicePolicy{}, false, err
	}
	p, err := domain.ReplayAdvice(rows)
	if err != nil || !p.Allows("notify", true) {
		return p, false, err
	}
	var enabled bool
	err = s.db().QueryRow("SELECT EXISTS(SELECT 1 FROM practice_advice_grant WHERE revision=?)", p.Heads[0]).Scan(&enabled)
	return p, enabled, err
}

// saveAdvice 接收用户看到的父版本及新选项，返回写入或过期错误。重复发送同号同内容视作成功，修订与出站意图一起提交。
func (s *Store) saveAdvice(r domain.AdviceRule) error {
	// 传入事务仓储并返回合并错误。比较分支和写入必须在同一事务中完成，防止过期页面越过另一台设备的静默选择。
	return s.write(func(u *Store) error {
		old, err := u.adviceHistory(r.ID)
		if err != nil {
			return err
		}
		if len(old) > 0 {
			r.Seq = old[0].Seq
		} else {
			p, _, err := u.advicePolicy()
			if err != nil {
				return err
			}
			r, err = p.Revise(r)
			if err != nil {
				return err
			}
		}
		result, err := u.applyAdvice(makeRec("tutor_reminder", r.ID, r))
		if err == nil && result.NotifyChange {
			u.recordSyncChange("tutor_reminder", r.ID, false)
		}
		return err
	})
}

// grantAdvice 接收调用上下文和已核对的修订号，空号表示随时撤权。只更新本机服务许可，失败回滚，不生成同步意图。
func (s *Store) grantAdvice(ctx context.Context, id string) error {
	tx, err := s.wb.DB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if id == "" {
		if _, err = tx.Exec("DELETE FROM practice_advice_grant"); err != nil {
			return err
		}
	} else {
		u := &Store{wb: s.wb, tx: tx}
		p, _, err := u.advicePolicy()
		if err != nil {
			return err
		}
		if !p.Allows("notify", true) || p.Heads[0] != id {
			return errors.New("请先保存积极提醒并核对最新版本")
		}
		if _, err = tx.Exec("INSERT OR REPLACE INTO practice_advice_grant(id,revision) VALUES(1,?)", id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// reserveAdvice 接收当前规划时间、策略与候选，返回成功占用的一条或空。必须与资格检查共享事务。
// 读取最近两天以覆盖夏令时的长日，提交后才允许外部投递。通道回执未知时仍占名额，避免重发。
func (s *Store) reserveAdvice(now time.Time, p domain.AdvicePolicy, tips []domain.AdviceTip) (*domain.AdviceTip, error) {
	floor := now.Add(-48 * time.Hour).Unix()
	rows, err := s.db().Query("SELECT reason,delivered FROM practice_advice_log WHERE delivered>=?", floor)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var history []domain.AdviceDelivery
	for rows.Next() {
		var item domain.AdviceDelivery
		if err = rows.Scan(&item.Reason, &item.At); err != nil {
			return nil, err
		}
		history = append(history, item)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	next := p.SelectAdvice(now, tips, history)
	if next == nil {
		return nil, nil
	}
	if _, err = s.db().Exec("INSERT INTO practice_advice_log(reason,delivered) VALUES(?,?)", next.Key, now.Unix()); err != nil {
		return nil, err
	}
	_, err = s.db().Exec("DELETE FROM practice_advice_log WHERE delivered<?", floor)
	return next, err
}
