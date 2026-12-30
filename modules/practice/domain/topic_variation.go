// 独立变式只保存正式题与练习参数。面试薄弱项的本机定位、导师授权和自定义考察范围不会成为普通训练事实。
package domain

import (
	"errors"
	"strings"
	"time"
)

// InterviewWeaknesses 是复盘的最小只读投影。Head 绑定本次所见的有序标签版本，Tags 保留位置供本人单选。
type InterviewWeaknesses struct {
	Head string   `json:"head"`
	Tags []string `json:"tags"`
}

// Independent 返回是否需要单独核对普通题库发布授权，无参数和异常。各来源共享同一套无来源标识的正式题格式。
func (src TutorSource) Independent() bool {
	return src.Kind == "goal_step" || src.Kind == "interview_weak" || src.Kind == "topic"
}

// validTopic 无参数，检查本机来源类型和字段形状，返回是否合法，无异常。
// 自定义范围不接受任何记录标识。复盘标签从一开始编号，手填则必须显式声明。路线选择绑定节点号，不能混入复盘的位置。
func (src TutorSource) validTopic() bool {
	if src.Reading != nil || src.Kind != "goal_step" && src.GoalNode != "" {
		return false
	}
	switch src.Kind {
	case "topic":
		return src.ID == "" && len(src.Heads) == 0 && src.WeakPoint == 0 && !src.SelfTopic
	case "goal_step":
		return len(src.ID) == 36 && len(src.Heads) == 1 && len(src.Heads[0]) == 64 && src.GoalNode != "" && src.WeakPoint == 0 && !src.SelfTopic
	case "interview_weak":
		return len(src.ID) == 36 && len(src.Heads) == 1 && len(src.Heads[0]) == 64 && (src.SelfTopic && src.WeakPoint == 0 || !src.SelfTopic && src.WeakPoint > 0)
	}
	return false
}

// CheckTopic 接收训练快照 board、时间 now、可选的路线 goal 与当前复盘弱项 points。返回来源失效、选择错误或考试限制。
// 预览、发送与正式发布分别复核。先核对完整标签版本，再按位置读取，避免排序变化后悄悄改用另一条。
func (src TutorSource) CheckTopic(board DrillBoard, now time.Time, goal *Projection, points *InterviewWeaknesses) error {
	if !src.validTopic() {
		return errors.New("请重新核对出题范围")
	}
	if err := board.CheckTopicAccess(now); err != nil {
		return err
	}
	if src.Kind == "topic" {
		return nil
	}
	if src.Kind == "goal_step" {
		// 目标的版本覆盖全部修订。即使步骤同名也不按名称、排序或知识点替换已授权的选择。
		if goal == nil || goal.ID != src.ID || goal.Version != src.Heads[0] || goal.Goal.Status != "active" || len(goal.Conflicts) > 0 {
			return errors.New("目标已更新、暂停或有待处理的版本，请重新核对路线")
		}
		for _, step := range goal.Goal.Nodes {
			if step.ID == src.GoalNode && step.SkipReason == "" {
				return nil
			}
		}
		return errors.New("步骤不存在或已跳过，请重新选择")
	}
	// 手填只依赖这场面试仍处于原复盘状态。自动标签必须另查位置，不能凭标题重新匹配同名项。
	if points == nil || points.Head != src.Heads[0] {
		return errors.New("面试已删除或复盘有更新，请重新选择")
	}
	if !src.SelfTopic && (src.WeakPoint > len(points.Tags) || strings.TrimSpace(points.Tags[src.WeakPoint-1]) == "") {
		return errors.New("面试已删除、复盘有更新或薄弱项不可用，请重新选择")
	}
	return nil
}

// CheckTopicAccess 接收时间 now，返回独立出题入口的可用性错误。考试暂停仍然计时，历史未齐时无法证明已交卷。
func (b DrillBoard) CheckTopicAccess(now time.Time) error {
	if b.Incomplete || (AdviceContext{Drills: b, Now: now}).Examining() {
		return errors.New("考试中或训练记录不完整，暂不能出题")
	}
	return nil
}
