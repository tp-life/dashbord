// 源码研究应用服务。外部位置确认在事务前执行，工作单元内只重放学习自己的任务和目标。
package application

import (
	"errors"
	"reflect"

	"dashbord/modules/practice/domain"
)

// ResearchRepository 限定为学习任务和目标。禁止通过此接口读取源码仓库或项目目录。
type ResearchRepository interface {
	// ResearchRows 接收可选任务号与操作号，返回事务内可见记录和读取错误。
	ResearchRows(root, id string) ([]domain.ResearchEvent, error)
	// StudyGoals 无参数，返回当前学习目标或读取错误。
	StudyGoals() ([]domain.Projection, error)
	// AppendResearch 接收已核对的事件，返回事务或同步登记错误。
	AppendResearch(domain.ResearchEvent) error
}

// SaveResearch 接收工作单元、输入、已知归档版本和当前时间，返回确认事件或校验错误。重复提交只返回原事件，不覆盖并发笔记。
func SaveResearch(repo ResearchRepository, in domain.ResearchInput, visibility string, now int64) (domain.ResearchEvent, error) {
	var empty domain.ResearchEvent
	if in.ID == "" || in.Root == "" {
		return empty, errors.New("请提供操作号与研究任务号")
	}
	old, err := repo.ResearchRows("", in.ID)
	if err != nil {
		return empty, err
	}
	if len(old) > 0 {
		if !reflect.DeepEqual(old[0].ResearchInput, in) {
			return empty, errors.New("操作号已用于其他研究内容")
		}
		return old[0], nil
	}
	rows, err := repo.ResearchRows(in.Root, "")
	if err != nil {
		return empty, err
	}
	state, _, err := domain.ReplayResearch(rows)
	if err != nil {
		return empty, err
	}
	event, err := domain.NewResearch(in, state[in.Root], visibility, now)
	if err != nil {
		return empty, err
	}
	if in.Task != nil && in.Task.Goal != "" {
		goals, err := repo.StudyGoals()
		if err != nil {
			return empty, err
		}
		ok := false
		for _, g := range goals {
			if g.ID == in.Task.Goal && g.Goal.Status != "trashed" {
				ok = true
				break
			}
		}
		if !ok {
			return empty, errors.New("关联的学习目标已不可用")
		}
	}
	return event, repo.AppendResearch(event)
}
