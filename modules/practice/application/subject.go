// 学科模板用例协调私有版本、目标和训练。每次修订只新增事实；实例与模板分别归属原聚合。
package application

import (
	"context"
	"dashbord/modules/practice/domain"
	"errors"
	"reflect"
	"time"
)

// SubjectRepository 是模板命令所需的本地端口。开卷时所有读写均使用同一个事务实例。
type SubjectRepository interface {
	DrillRepository
	// SubjectRows 接收版本号，空串读取全部，返回已提交版本列表或读取错误。
	SubjectRows(string) ([]domain.SubjectEdition, error)
	// AppendSubject 接收不可变版本，返回插入和登记出站的错误。
	AppendSubject(domain.SubjectEdition) error
}

// subjectVersion 接收本地模板仓储与唯一版本号，返回确认过的修订或缺失错误。绝不自动切到另一个版本。
func subjectVersion(repo SubjectRepository, id string) (domain.SubjectEdition, error) {
	var zero domain.SubjectEdition
	if id == "" {
		return zero, errors.New("请先选择学科模板版本")
	}
	rows, err := repo.SubjectRows(id)
	if err != nil {
		return zero, err
	}
	if len(rows) != 1 {
		return zero, errors.New("模板版本未同步，请稍后重试")
	}
	return rows[0], nil
}

// SaveSubject 接收事务仓储、声明性草案和当前时间，返回保存的不可变版本或校验错误。
// 允许从旧版新开分支，任何分支均不覆盖其他设备。序号与时间由服务端补充，原样重试返回首次回执。
func SaveSubject(repo SubjectRepository, e domain.SubjectEdition, now time.Time) (domain.SubjectEdition, error) {
	if e.ID == "" {
		return e, errors.New("请提供操作号")
	}
	e.Seq, e.At, e.Root = 1, now.Unix(), e.ID
	if len(e.Tags) == 0 {
		e.Tags = nil
	}
	for i, s := range e.Plan.Steps {
		if len(s.Exercise.Options) == 0 {
			e.Plan.Steps[i].Exercise.Options = nil
		}
	}
	if e.Parent != "" {
		parent, err := subjectVersion(repo, e.Parent)
		if err != nil {
			return e, err
		}
		e.Seq, e.Root = parent.Seq+1, parent.Root
	}
	if err := e.Validate(); err != nil {
		return e, err
	}
	old, err := repo.SubjectRows(e.ID)
	if err != nil {
		return e, err
	}
	if len(old) > 0 {
		e.At = old[0].At
		if !reflect.DeepEqual(e, old[0]) {
			return e, errors.New("此操作号已经用于另一版模板")
		}
		return e, nil
	}
	board, err := repo.DrillBoard()
	if err != nil {
		return e, err
	}
	if err = board.CheckTopicAccess(now); err != nil {
		return e, err
	}
	return e, repo.AppendSubject(e)
}

// LearnSubject 接收请求上下文、仓储、版本、目标号、标题与每日分钟，返回确认结果。版本不可变，读完再交目标事务保存无需持有跨聚合写锁。
func LearnSubject(ctx context.Context, repo interface {
	SubjectRepository
	GoalRepository
}, edition, id, title string, minutes int) error {
	e, err := subjectVersion(repo, edition)
	if err != nil {
		return err
	}
	goal, err := e.SubjectGoal(id, title, minutes)
	if err != nil {
		return err
	}
	return ConfirmGoal(ctx, repo, GoalEdit{ID: id, Operation: id, Goal: goal})
}

// StartSubject 接收事务仓储、模板版本、目标、开卷号、环节下标和服务器时间，返回场次号或前置错误。
// 题目按需生成，首次发布与开卷任一步失败均整体回滚。通用训练仍负责知识点可用性、同号重试和后续成绩。
func StartSubject(repo SubjectRepository, edition, goal, id string, index int, now time.Time) (string, error) {
	e, err := subjectVersion(repo, edition)
	if err != nil {
		return "", err
	}
	p, err := repo.TutorGoal(goal)
	if err != nil {
		return "", err
	}
	b, err := repo.DrillBoard()
	if err != nil {
		return "", err
	}
	q, cmd, err := e.SubjectPaper(p, b, index, id, now)
	if err != nil {
		return "", err
	}
	if old, ok := b.Events[q.ID]; ok {
		if !reflect.DeepEqual(old, q) {
			return "", errors.New("已有同号题目与模板不一致")
		}
	} else if err = repo.AppendDrill(q); err != nil {
		return "", err
	}
	started, err := SubmitDrill(repo, cmd, now)
	return started.ID, err
}
