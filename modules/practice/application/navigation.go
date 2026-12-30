// 学习导航用例。事务由组合层提供，入口规则、版本竞争与并发合并均由领域聚合处理。
package application

import (
	"dashbord/modules/practice/domain"
	"errors"
)

// NavigationRepository 限定用例只能读取本模块的导航历史和追加修订，不依赖宿主设置或业务模块。
type NavigationRepository interface {
	// NavigationHistory 接收可选操作号，返回对应修订或完整历史，失败返回读取错误。
	NavigationHistory(string) ([]domain.NavigationRevision, error)
	// AppendNavigation 接收已校验的修订，返回事务写入或出站登记错误。
	AppendNavigation(domain.NavigationRevision) error
}

// ChangeNavigation 接收事务仓储和用户意图，返回最新导航投影或错误。先识别丢失回执的重试，重试返回当前状态而非过时的原投影。
func ChangeNavigation(repo NavigationRepository, cmd domain.NavigationCommand) (domain.NavigationState, error) {
	history, err := repo.NavigationHistory("")
	if err != nil {
		return domain.NavigationState{}, err
	}
	state, err := domain.ReplayNavigation(history)
	if err != nil {
		return domain.NavigationState{}, err
	}
	for _, r := range history {
		if r.ID != cmd.ID {
			continue
		}
		if !r.Matches(cmd) {
			return domain.NavigationState{}, errors.New("该导航操作号已用于其他修改")
		}
		return state, nil
	}
	next, err := state.Next(cmd)
	if err != nil {
		return domain.NavigationState{}, err
	}
	if err := repo.AppendNavigation(next); err != nil {
		return domain.NavigationState{}, err
	}
	return domain.ReplayNavigation(append(history, next))
}
