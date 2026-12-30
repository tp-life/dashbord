// 成长档案复用学习模块内的历史记录。只同步用户明确移除的活动摘要，不持久化查询、预览、首末正文或派生统计。
package practice

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	"dashbord/modules/practice/domain"
	"github.com/tp-life/workbench/syncer"
)

const growthEntity = "growth_removed"

// growthMarker 接收活动摘要，返回采用归档标准对象结构的记录。载荷只保存同一摘要，无正文及可变时间戳，不产生序列化错误。
func growthMarker(key string) syncer.ChangeRecord {
	return makeRec(growthEntity, key, struct {
		ID string `json:"id"`
	}{key})
}

// growthMarkers 接收可选摘要 id，返回对应的不可变移除标记或数据库错误。调用方事务提供与历史相同的读取快照，无需额外锁。
func (s *Store) growthMarkers(id string) ([]syncer.ChangeRecord, error) {
	query := "SELECT id FROM practice_growth_removed"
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
	var out []syncer.ChangeRecord
	for rows.Next() {
		var key string
		if err = rows.Scan(&key); err != nil {
			return nil, err
		}
		out = append(out, growthMarker(key))
	}
	return out, rows.Err()
}

// checkGrowthMarker 校验同步记录 r 的摘要、载荷与标识，返回格式错误。远端不能向档案注入正文或通过墓碑让历史重新出现。
func checkGrowthMarker(r syncer.ChangeRecord) error {
	key, err := hex.DecodeString(r.EntityID)
	expected := growthMarker(r.EntityID)
	if err != nil || len(key) != 32 || hex.EncodeToString(key) != r.EntityID || r.Deleted || !bytes.Equal(expected.Payload, r.Payload) || expected.Hash != r.Hash {
		return errors.New("成长档案移除标记无效")
	}
	return nil
}

// applyGrowthMarker 接收单条移除标记，返回合入结果或事务错误。主键保证并发离线移除取并集，重复合入不刷新也不回写出站队列。
func (s *Store) applyGrowthMarker(r syncer.ChangeRecord) (syncer.ApplyResult, error) {
	var out syncer.ApplyResult
	if err := checkGrowthMarker(r); err != nil {
		return out, err
	}
	res, err := s.db().Exec("INSERT INTO practice_growth_removed(id) VALUES(?) ON CONFLICT(id) DO NOTHING", r.EntityID)
	if err != nil {
		return out, err
	}
	n, err := res.RowsAffected()
	return syncer.ApplyResult{Applied: true, NewHash: r.Hash, NewHLC: r.HLC, NotifyChange: n > 0}, err
}

// growthArchive 接收规划时区下的时间，返回当前事务中的完整档案或来源读取错误。所有来源使用同一快照，不在数据库锁内调用外部模块。
func (s *Store) growthArchive(now time.Time) (domain.GrowthArchive, error) {
	in, err := s.growthInput(now)
	if err != nil {
		return domain.GrowthArchive{}, err
	}
	return in.Archive(now), nil
}

// growthInput 接收规划时区的当前时间 now（time.Time），返回一个事务内的事实及排除清单，查询失败返回错误。
// 预览和模拟移除共用这份快照，在内存重放，既不重复扫描版本表也不写临时标记。
func (s *Store) growthInput(now time.Time) (domain.GrowthInput, error) {
	var in, empty domain.GrowthInput
	var err error
	in.ReportInput, err = s.reportInput(domain.Day{Date: now.Format(time.DateOnly), Zone: now.Location().String()})
	if err != nil {
		return empty, err
	}
	if in.Drills.CheckTopicAccess(now) != nil {
		return empty, errors.New("考试中或训练记录不完整，暂时无法查阅成长档案")
	}
	// 项目源码可能很大。档案列表仅读取元信息，两端对比时再按稳定编号加载两个版本。
	if in.Labs, err = reportRows[domain.LabRevision](s, `SELECT json_object('id',id,'project',project,'seq',seq,'at',json_extract(body,'$.at'),
 'source',json_object('title',json_extract(body,'$.source.title'),'language',json_extract(body,'$.source.language')),
 'work',json_extract(body,'$.work'),'evidence',json_extract(body,'$.evidence')) FROM practice_lab ORDER BY id`); err != nil {
		return empty, err
	}
	if in.Research, err = s.ResearchRows("", ""); err != nil {
		return empty, err
	}
	if in.Library, err = reportRows[domain.LibraryEvent](s, "SELECT body FROM practice_library WHERE sensitive=0 ORDER BY id"); err != nil {
		return empty, err
	}
	if in.Language, err = s.LanguageRows("", ""); err != nil {
		return empty, err
	}
	markers, err := s.growthMarkers("")
	if err != nil {
		return empty, err
	}
	in.Hidden = map[string]bool{}
	for _, r := range markers {
		in.Hidden[r.EntityID] = true
	}
	// 旧的算法训练事实不含面试分类。只取排除名单，不为列表读取任何算法源代码。
	in.Excluded = map[string]bool{}
	rows, err := s.db().Query("SELECT id FROM practice_attempts WHERE mode='interview'")
	if err != nil {
		return empty, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return empty, err
		}
		in.Excluded[id] = true
	}
	if err = rows.Err(); err != nil {
		return empty, err
	}
	return in, nil
}

// growthDays 接收服务器时钟，返回规划日界、每日活动数与请假记录，或任意查询错误。使用只读快照且不将正文交给今日页。
func (s *Store) growthDays(now time.Time) (time.Time, map[string]int, []domain.BreakRevision, error) {
	tx, err := s.wb.DB().BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return now, nil, nil, err
	}
	defer tx.Rollback()
	unit := &Store{wb: s.wb, tx: tx}
	at, err := unit.reportClock(now, "")
	if err != nil {
		return now, nil, nil, err
	}
	days, err := unit.activityDates(at)
	if err != nil {
		return now, nil, nil, err
	}
	history, err := unit.BreakHistory()
	if err != nil {
		return now, nil, nil, err
	}

	return at, days, history, tx.Commit()
}

// activityDates 接收规划时区的时间，返回可参与连续学习的日期和次数或读取错误。只供首页等高频入口，复用调用方只读事务。
// 只提取活动编号与时刻，避免为一个数字解码整本内容库、目标修订、实验源码或评审意见。
func (s *Store) activityDates(now time.Time) (map[string]int, error) {
	days := map[string]int{}
	markers, err := s.growthMarkers("")
	if err != nil {
		return nil, err
	}
	hidden := map[string]bool{}
	for _, r := range markers {
		hidden[r.EntityID] = true
	}
	// add 接收活动种类、操作号与实际时间，无返回值。移除标记与档案使用同一标识，未发生的活动不提前参与计算。
	add := func(kind, id string, at int64) {
		if at <= 0 || at > now.Unix() || len(hidden) > 0 && hidden[domain.GrowthKey(kind, id)] {
			return
		}
		days[time.Unix(at, 0).In(now.Location()).Format(time.DateOnly)]++
	}
	// 旧作答使用 SQLite 的日期类型，按驱动原有格式读取。新操作采用 UTC 秒，父项未到的作答须等待对应内容。
	for _, q := range []struct{ kind, query string }{
		{"attempt", "SELECT id,finished_at FROM practice_attempts WHERE deleted=0 AND mode!='interview'"},
		{"card_review", "SELECT r.id,r.reviewed_at FROM practice_card_reviews r JOIN practice_cards c ON c.id=r.card_id WHERE c.source_kind!='interview'"},
		{"lab", "SELECT id,json_extract(body,'$.at') FROM practice_lab"},
		{"language", "SELECT a.id,json_extract(a.body,'$.at') FROM practice_language a JOIN practice_language p ON p.id=a.root WHERE json_extract(a.body,'$.answer')!=''"},
		{"research", "SELECT a.id,json_extract(a.body,'$.at') FROM practice_research a JOIN practice_research p ON p.id=a.root WHERE json_extract(a.body,'$.text')!=''"},
		{"library", "SELECT a.id,json_extract(a.body,'$.at') FROM practice_library a JOIN practice_library s ON s.id=a.parent JOIN practice_library p ON p.id=s.parent WHERE a.sensitive=0 AND json_extract(a.body,'$.action')='recall'"},
	} {
		rows, err := s.db().Query(q.query)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			var at int64
			if q.kind == "attempt" || q.kind == "card_review" {
				var stamp time.Time
				err = rows.Scan(&id, &stamp)
				at = stamp.Unix()
			} else {
				err = rows.Scan(&id, &at)
			}
			if err != nil {
				rows.Close()
				return nil, err
			}
			add(q.kind, id, at)
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return nil, err
		}
	}
	// 专注必须存在有效工作区间，专项训练需要排除诊断，不能把打开页面或中间停点直接算作学习。
	history, err := s.StudyHistory()
	if err != nil {
		return nil, err
	}
	sessions, err := domain.ReportSessions(domain.Day{Date: now.Format(time.DateOnly), Zone: now.Location().String()}, history)
	if err != nil {
		return nil, err
	}
	for _, session := range sessions {
		if session.Seconds > 0 {
			add("session", session.ID, session.Started)
		}
	}
	board, err := s.DrillBoard()
	if err != nil {
		return nil, err
	}
	for _, answer := range board.Attempts {
		if !answer.Diagnostic {
			add("submission", answer.ID, answer.At)
		}
	}
	return days, nil
}
