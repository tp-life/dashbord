// 学习日用例只编排读取、校验与追加。数据库适配器负责在同一事务内核对事件版本。
package application

import (
	"context"
	"dashbord/modules/practice/domain"
	"time"
)

// StudyRepository 在同一工作单元中提供有序历史和本地追加，用户操作与同步登记一起提交。
type StudyRepository interface {
	// StudyHistory 无参数，返回事务内的有序事实或查询错误。
	StudyHistory() ([]domain.StudyEvent, error)
	// StudyGoals 无参数，返回同一事务可见的学习目标或读取错误。
	StudyGoals() ([]domain.Projection, error)
	// AppendStudy 接收不可变学习事件，追加事实和同步意图，返回存储错误。
	AppendStudy(domain.StudyEvent) error
}

// StudyConflict 表示校验不通过的学习操作。数据库和事务故障保留原错误，避免客户端误将临时故障当作不可重发的拒绝。
type StudyConflict string

// Error 无参数，返回可供用户核对的原因字符串，无额外异常。
func (reason StudyConflict) Error() string { return string(reason) }

// RecordStudy 接收请求上下文、事务仓储、待确认事件、服务端时间和自动修订的独立操作号，返回第一次提交的事件或业务及持久化错误。
// 操作号由客户端生成，重复请求沿用既有开始时间，不会因网络重试额外消耗预算。
func RecordStudy(ctx context.Context, repo StudyRepository, event domain.StudyEvent, now time.Time, revisionID string) (domain.StudyEvent, error) {
	if err := ctx.Err(); err != nil {
		return event, err
	}
	if event.Kind() == "study_day" {
		return event, StudyConflict("请选择计划、专注或停点操作")
	}
	history, err := repo.StudyHistory()
	if err != nil {
		return event, err
	}
	exists := false
	event.Seq = 1
	for _, past := range history {
		if past.ID == event.ID {
			if err := event.CheckRetry(past); err != nil {
				return event, StudyConflict(err.Error())
			}
			return past, nil
		}
		if past.ID == event.Day.ID() {
			exists = true
		}
		event.Seq = max(event.Seq, past.Seq+1)
	}
	a, err := domain.ReplayStudy(event.Day, history)
	if err != nil {
		return event, StudyConflict(err.Error())
	}
	if err = event.Prepare(a, now); err != nil {
		return event, StudyConflict(err.Error())
	}
	if event.Plan != nil {
		goals, err := repo.StudyGoals()
		if err != nil {
			return event, err
		}
		if err = a.CheckRoutes(event.Plan.Items, goals); err != nil {
			return event, StudyConflict(err.Error())
		}
	}
	if !exists {
		if err = repo.AppendStudy(domain.StudyEvent{Day: event.Day, ID: event.Day.ID()}); err != nil {
			return event, err
		}
	}
	if err = repo.AppendStudy(event); err != nil {
		return event, err
	}
	// 仅首次本地完成触发调度。历史回放、远端合入、重复保存和跨日续学均不能偷偷重排今天。
	if event.Point == nil || !event.Point.Done || a.Plan == nil || a.Rules().Mode == "manual" {
		return event, nil
	}
	start, end, err := event.Day.Bounds()
	if err != nil || now.Before(start) || !now.Before(end) {
		return event, err
	}
	for _, s := range a.Sessions {
		if s.ID == event.Point.Session && a.Done[s.Task.ID] {
			return event, nil
		}
	}
	after, err := domain.ReplayStudy(event.Day, append(history, event))
	if err != nil {
		return event, err
	}
	goals, err := repo.StudyGoals()
	if err != nil {
		return event, err
	}
	if plan := after.AfterCompletion(goals); plan != nil {
		revision := domain.StudyEvent{ID: revisionID, Day: event.Day, Seq: event.Seq + 1, Plan: plan}
		// 自动建议不能阻止用户保存学习事实。内容不满足约束时保留原安排，数据库故障则由事务统一回滚。
		if revision.Validate() == nil {
			return event, repo.AppendStudy(revision)
		}
	}
	return event, nil
}

// CompareStudyPlan 接收请求上下文、只读仓储、规划日核对请求及当前时间，返回候选修订、保护理由或读取错误。
// 只在同一快照读取两组事实，禁止预览时创建规划日、追加计划或触发日程写入。业务拒绝与暂时性数据库错误分开返回。
func CompareStudyPlan(ctx context.Context, repo StudyRepository, q domain.PlanComparison, now time.Time) (domain.PlanReview, error) {
	var zero domain.PlanReview
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	history, err := repo.StudyHistory()
	if err != nil {
		return zero, err
	}
	agenda, err := domain.ReplayStudy(q.Day, history)
	if err != nil {
		return zero, StudyConflict(err.Error())
	}
	goals, err := repo.StudyGoals()
	if err != nil {
		return zero, err
	}
	preview, err := agenda.ReviewPlan(q, goals, now)
	if err != nil {
		return zero, StudyConflict(err.Error())
	}
	return preview, nil
}
