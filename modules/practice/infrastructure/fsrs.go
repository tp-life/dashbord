// 记忆模型适配器只持有一次重放的单元状态，不在不同题目、挖空或请求间共享可变对象。
package infrastructure

import (
	"time"

	"dashbord/modules/practice/domain"
	fsrs "github.com/open-spaced-repetition/go-fsrs/v3"
)

// fsrsModel 封装固定依赖版本的参数和卡片，第三方字段不进入同步协议。
type fsrsModel struct {
	scheduler *fsrs.FSRS
	card      fsrs.Card
}

// NewMemoryModel 接收已验证的策略 p，返回单元专用模型。其余策略由领域直接推进，返回空实现，无错误。
func NewMemoryModel(p domain.ReviewPolicy) domain.MemoryModel {
	if p.Algorithm != "fsrs" {
		return nil
	}
	params := fsrs.DefaultParam()
	// 复习队列以自然日为单位，关闭分钟级重复及随机扰动，确保同一份离线记录能得出相同日期。
	params.EnableShortTerm = false
	params.EnableFuzz = false
	params.RequestRetention = p.Retention
	return &fsrsModel{scheduler: fsrs.NewFSRS(params), card: fsrs.NewCard()}
}

// Next 接收按 UTC 排序的有效评分 e，返回下次复习间隔天数，无错误。只修改该单元的临时状态。
func (m *fsrsModel) Next(e domain.ReviewEvent) int {
	grade := fsrs.Good
	switch e.Grade {
	case "again":
		grade = fsrs.Again
	case "hard":
		grade = fsrs.Hard
	case "easy":
		grade = fsrs.Easy
	}
	m.card = m.scheduler.Next(m.card, e.At, grade).Card
	return max(1, int(m.card.ScheduledDays))
}

// RecallAt 接收排期时刻 now（time.Time），返回当前单元模型的回忆概率。只读已重放的临时卡，模型无错误返回。
func (m *fsrsModel) RecallAt(now time.Time) float64 {
	return m.scheduler.GetRetrievability(m.card, now.UTC())
}
