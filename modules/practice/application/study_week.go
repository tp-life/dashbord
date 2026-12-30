// 学习首页的趋势只读用例。仓储为本次请求提供同一快照，业务资格和自然日切分由领域服务裁定。
package application

import (
	"time"

	"dashbord/modules/practice/domain"
)

// WeekRepository 仅暴露重放所需的学习事实，不能从趋势页写入报告、成绩或评估。
type WeekRepository interface {
	// DrillBoard 无参数，返回本次查询专用的训练投影或读取错误。复核状态只在该临时投影中更新。
	DrillBoard() (domain.DrillBoard, error)
	// EvidenceHistory 接收知识点编号，空串读取全部复核，返回修订集合或读取错误。
	EvidenceHistory(string) ([]domain.Evidence, error)
	// StudyHistory 无参数，读取已同步或本机已提交的计划与会话事件，返回事件序列或读取错误。
	StudyHistory() ([]domain.StudyEvent, error)
	// WeekPractice 无参数，返回普通算法作答、普通卡片评分时间与读取错误。不允许返回面试或撤销记录。
	WeekPractice() ([]domain.AttemptFact, []int64, error)
}

// ReadWeek 接收事务仓储 repo 及已核对规划时区的时间 now，返回只读双周趋势或快照读取错误。
// 先核实考试状态，禁止借趋势接口获取即时反馈。空历史与读取故障必须区分，任何读取失败均不返回部分成绩。
func ReadWeek(repo WeekRepository, now time.Time) (domain.WeekView, error) {
	var zero domain.WeekView
	board, err := repo.DrillBoard()
	if err != nil {
		return zero, err
	}
	if hold := domain.WeekHold(now, board); hold != nil {
		return *hold, nil
	}
	if len(board.Attempts) > 0 {
		history, err := repo.EvidenceHistory("")
		if err != nil {
			return zero, err
		}
		board.ResolveReviews(history, now)
	}
	events, err := repo.StudyHistory()
	if err != nil {
		return zero, err
	}
	sessions, err := domain.ReportSessions(domain.Day{Date: now.Format(time.DateOnly), Zone: now.Location().String()}, events)
	if err != nil {
		return zero, err
	}
	attempts, reviews, err := repo.WeekPractice()
	if err != nil {
		return zero, err
	}
	input := domain.WeekInput{Drills: board, Sessions: sessions, Code: attempts, Reviews: reviews}
	return input.Summarize(now), nil
}
