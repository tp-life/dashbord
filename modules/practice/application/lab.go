// 实验室用例在同一工作单元中读取项目历史并提交保存点。并发判定与证据核验由领域层完成。
package application

import (
	"dashbord/modules/practice/domain"
	"errors"
	"reflect"
	"slices"
)

// LabRepository 只提供当前工作单元的修订访问，远端合并不执行本地用例。
type LabRepository interface {
	// LabRows 接收可选项目号和版本号，返回匹配记录或读取错误。
	LabRows(project, id string) ([]domain.LabRevision, error)
	// AppendLab 保存一个不可变修订及同步意图，返回存储或事务错误。
	AppendLab(domain.LabRevision) error
}

// SaveLab 接收事务端口、当前修订请求及时间，返回已提交的保存点或校验、并发、存储错误。
// 操作号重试优先返回原版本，不能因后续编辑产生额外版本。外部请求不能提供服务端时间、序号或验证成绩。
func SaveLab(repo LabRepository, v domain.LabRevision, now int64) (domain.LabRevision, error) {
	if v.ID == "" || v.Project == "" {
		return v, errors.New("缺少项目或操作号")
	}
	existing, err := repo.LabRows("", v.ID)
	if err != nil {
		return v, err
	}
	if len(existing) > 0 {
		old := existing[0]
		if !reflect.DeepEqual(v.Work, old.Work) || v.Project != old.Project || !slices.Equal(v.Parents, old.Parents) || v.Notes != old.Notes || !reflect.DeepEqual(v.Source, old.Source) || !reflect.DeepEqual(v.Evidence, old.Evidence) {
			return v, errors.New("该操作号已保存其他内容")
		}
		return old, nil
	}
	history, err := repo.LabRows(v.Project, "")
	if err != nil {
		return v, err
	}
	next, err := domain.NextLabRevision(history, v, now)
	if err != nil {
		return next, err
	}
	return next, repo.AppendLab(next)
}
