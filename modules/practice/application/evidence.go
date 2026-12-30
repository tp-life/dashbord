// 能力记录用例在一个事务快照内检查知识点、事实引用和期望版本，提交后才由宿主通知其他视图。
package application

import (
	"dashbord/modules/practice/domain"
	"errors"
	"reflect"
	"time"
)

// EvidenceRepository 只提供当前工作单元可见的资料。远端乱序导入走独立适配器，不能再次登记出站操作。
type EvidenceRepository interface {
	// FindEvidence 按操作号读取已确认记录，缺失返回空，查询故障返回错误。
	FindEvidence(string) (*domain.Evidence, error)
	// EvidenceHistory 返回指定知识点的全部修订或读取错误，空标识表示全部。
	EvidenceHistory(string) ([]domain.Evidence, error)
	// CanRecord 判断指定知识点是否仍被有效目标使用，返回查询或投影错误。
	CanRecord(string) (bool, error)
	// Training 返回可引用的题卡事实及查询错误，不包含私密卡片。
	Training() (domain.TrainingFacts, error)
	// AppendEvidence 将记录与出站意图一起写入事务，返回写入错误。
	AppendEvidence(domain.Evidence) error
}

// SubmitEvidence 接收事务仓储、待提交操作和权威时间，返回最终记录或身份、并发、来源和持久化错误。
// 服务端决定发生时间及修订序号，首次响应丢失后使用同一操作号读取原始回执。
func SubmitEvidence(repo EvidenceRepository, e domain.Evidence, now time.Time) (domain.Evidence, error) {
	old, err := repo.FindEvidence(e.ID)
	if err != nil {
		return e, err
	}
	if old != nil {
		e.Seq, e.At = old.Seq, old.At
		if !reflect.DeepEqual(e, *old) {
			return e, errors.New("操作号已用于其他证据，请检查原记录")
		}
		return *old, nil
	}
	e.At = now.UTC().Unix()
	e.Seq = 1
	if e.Root == e.ID {
		if err = e.Validate(); err != nil {
			return e, err
		}
		ok, err := repo.CanRecord(e.Concept)
		if err != nil {
			return e, err
		}
		if !ok {
			return e, errors.New("知识点已移除，请重新关联学习目标")
		}
		if e.Ref != "" {
			facts, err := repo.Training()
			if err != nil {
				return e, err
			}
			if !facts.Available(e) {
				return e, errors.New("原始记录不可用，请检查来源及同步状态")
			}
		}
	}
	history, err := repo.EvidenceHistory(e.Concept)
	if err != nil {
		return e, err
	}
	found := false
	for _, c := range domain.EvidenceCases(history) {
		if e.ID == e.Root && e.Ref != "" && c.Entry.Ref == e.Ref && c.Entry.Scene == e.Scene && c.Entry.Kind == e.Kind && c.Status != "withdrawn" {
			return e, errors.New("该场景已关联这条记录，无须再次添加")
		}
		if c.Entry.ID == e.Root {
			found = true
			e, err = c.Next(e)
			if err != nil {
				return e, err
			}
			break
		}
	}
	if e.Root != e.ID && !found {
		return e, errors.New("找不到原始提交，请先同步")
	}
	return e, repo.AppendEvidence(e)
}
