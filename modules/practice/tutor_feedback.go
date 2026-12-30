// 点评只消费学习模块内部的来源版本。草稿、预览和建议驻留内存，不进入同步或备份；本人确认的错因复用原作答修订。
package practice

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
)

// CheckTutorSource 接收点评来源 src，按同一个只读事务核对考试和来源状态，返回存储或领域限制错误。
// 发送前和交付时均重新读取，事务在返回前释放，不持锁等待模型。算法记录只查评估与时间，不查询代码和笔记。
func (s *Store) CheckTutorSource(src domain.TutorSource) error {
	tx, err := s.wb.DB().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	u := &Store{wb: s.wb, tx: tx}
	board, err := u.DrillBoard()
	if err != nil {
		return err
	}
	var events []domain.Evidence
	var fact *domain.AttemptFact
	switch src.Kind {
	case "english":
		// 归档和正在考试都会使旧许可失效。只读快照在核对后立即释放，不向提示补入释义、录音或同词其他作答。
		if src.ID == "" {
			return errors.New("请选择原词条")
		}
		rows, err := u.LanguageRows(src.ID, "")
		if err != nil {
			return err
		}
		if err = src.CheckLanguage(rows); err != nil {
			return err
		}
		return board.CheckTopicAccess(time.Now())
	case "lab":
		// 与读取考试状态共享只读快照。新版本、离线分叉或上游缺失均须重新选取，绝不向提示追加仓储中的源码。
		if src.ID == "" || len(src.Heads) != 1 {
			return errors.New("请先保存并选择一个实验版本")
		}
		rows, err := u.LabRows(src.ID, "")
		if err != nil {
			return err
		}
		heads, missing, err := domain.LabHeads(rows)
		if err != nil || missing || !slices.Equal(heads, src.Heads) {
			return errors.New("实验版本已经变化，请返回实验室核对后重新准备点评")
		}
		return board.CheckTopicAccess(time.Now())
	case "topic", "interview_weak", "goal_step":
		return application.CheckTopicSource(u, src, board, time.Now())
	case "reading":
		// 只读取书目历史。模型看到的正文仅来自预览中的可编辑节选，服务端不访问用户设备或外部原件。
		rows, err := u.MaterialRevisions(src.ID)
		if err != nil {
			return err
		}
		return src.CheckReading(board, time.Now(), rows)
	case "algorithm":
		var at time.Time
		var raw string
		err = tx.QueryRow("SELECT finished_at,assessment FROM practice_attempts WHERE id=? AND deleted=0", src.ID).Scan(&at, &raw)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if err == nil {
			fact = &domain.AttemptFact{ID: src.ID, At: at.Unix()}
			if raw != "" {
				if err = json.Unmarshal([]byte(raw), &fact.Assessment); err != nil {
					return err
				}
			}
		}
	case "explain", "project", "retell":
		events, err = u.EvidenceHistory("")
		if err != nil {
			return err
		}
	}
	return src.Check(time.Now(), board, events, fact)
}
