// 知识关系用例只编排同一工作单元中的读取、领域核对和追加。远端合入由同步适配器处理，不重复登记本地意图。
package application

import (
	"dashbord/modules/practice/domain"
	"errors"
)

// RelationRepository 提供路线投影与独立的关系修订。调用方在事务中实现端口，不通过目标接口改动路线或证据。
type RelationRepository interface {
	// StudyGoals 无参数，返回当前事务可见的目标或读取错误。
	StudyGoals() ([]domain.Projection, error)
	// RelationRevisions 接收操作号，空串表示全部，返回历史或读取错误。
	RelationRevisions(string) ([]domain.RelationRevision, error)
	// AppendRelation 接收已确认的修订，返回写入或出站登记错误。
	AppendRelation(domain.RelationRevision) error
}

// ChangeRelation 接收事务仓储、编辑内容与服务端秒级时间戳，返回不可变回执或错误。先核对重试，旧请求不能因为同步或目标回收而重复写入。
func ChangeRelation(repo RelationRepository, cmd domain.RelationCommand, at int64) (domain.RelationRevision, error) {
	var zero domain.RelationRevision
	rows, err := repo.RelationRevisions("")
	if err != nil {
		return zero, err
	}
	for _, row := range rows {
		if row.ID != cmd.ID {
			continue
		}
		if !row.Matches(cmd) {
			return zero, errors.New("该操作号已经用于其他知识关系修改")
		}
		return row, nil
	}
	if err = domain.CanEditRelation(rows, cmd); err != nil {
		return zero, err
	}
	next, err := domain.NextRelation(rows, cmd, at)
	if err != nil {
		return zero, err
	}
	goals, err := repo.StudyGoals()
	if err != nil {
		return zero, err
	}
	if err = domain.CheckRelation(goals, rows, next); err != nil {
		return zero, err
	}
	return next, repo.AppendRelation(next)
}
