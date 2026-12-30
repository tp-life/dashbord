// 复习休假用例在同一工作单元中处理幂等提交和版本核对，时间由外部时钟注入。
package application

import (
	"dashbord/modules/practice/domain"
	"errors"
	"slices"
	"time"
)

// BreakRepository 是休假历史的事务端口，远端合入独立处理，避免再次发出本地变更。
type BreakRepository interface {
	// BreakHistory 无参数，返回当前可见的全部修订或读取错误。
	BreakHistory() ([]domain.BreakRevision, error)
	// AppendBreak 接收已校验的修订，返回写入及出站意图错误。
	AppendBreak(domain.BreakRevision) error
}

// ChangeBreak 接收事务仓储、用户选择和当前时刻，返回不可变回执或冲突、持久化错误。
// 回执丢失的请求优先核对旧操作，不因跨过自动恢复时间重复写入或错误拒绝。
func ChangeBreak(repo BreakRepository, cmd domain.BreakRequest, now time.Time) (domain.BreakRevision, error) {
	var zero domain.BreakRevision
	rows, err := repo.BreakHistory()
	if err != nil {
		return zero, err
	}
	for _, r := range rows {
		if r.ID != cmd.ID {
			continue
		}
		if r.Mode != cmd.Mode || r.Zone != cmd.Zone || r.Return != cmd.Return || r.Cards != cmd.Cards || r.Problems != cmd.Problems || !slices.Equal(r.Parents, cmd.Parents) {
			return zero, errors.New("休假操作号已经用于另一份安排")
		}
		return r, nil
	}
	r, err := domain.ReplayBreaks(rows, now, cmd.Zone).Next(cmd, now)
	if err != nil {
		return zero, err
	}
	return r, repo.AppendBreak(r)
}
