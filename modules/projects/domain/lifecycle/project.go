// 项目回收是一层可撤销的可见性限制。子项保留各自的版本与业务归属，父项恢复不重写子项。
package lifecycle

import (
	"strings"
	"time"
)

// Member 记录回收当时的子项及任务原归属。独立批次只用于核对，不授权父操作恢复该对象。
type Member struct {
	Kind        string `json:"kind"`
	ID          string `json:"id"`
	Iteration   string `json:"iteration,omitempty"`
	Milestone   string `json:"milestone,omitempty"`
	Independent string `json:"independent,omitempty"`
}

// ProjectBatch 是项目自有的可携带批次。恢复后只保留操作版本，避免旧消息复活已经结束的批次。
type ProjectBatch struct {
	State
	Members []Member `json:"members,omitempty"`
}

// Validate 无参数，返回非法协议、标识重复或关系不完整错误。空值表示从未回收。
// 校验使用批次自身的成员，远端任务或里程碑可能尚未到达，不能以本机当前集合替代快照。
func (b *ProjectBatch) Validate() error {
	if b == nil {
		return nil
	}
	if b.State.Validate() != nil || (b.RecycledAt == nil && len(b.Members) > 0) {
		return ErrInvalid
	}
	seen := make(map[[2]string]bool, len(b.Members))
	for _, m := range b.Members {
		key := [2]string{m.Kind, m.ID}
		if strings.TrimSpace(m.ID) == "" || seen[key] || (m.Kind != "task" && m.Kind != "iteration" && m.Kind != "requirement" && m.Kind != "milestone" && m.Kind != "release_plan" && m.Kind != "run_profile" && m.Kind != "workflow") || (m.Kind != "task" && (m.Milestone != "" || m.Iteration != "")) || len(m.Iteration) > 256 || strings.TrimSpace(m.Iteration) != m.Iteration || ((m.Kind == "release_plan" || m.Kind == "run_profile" || m.Kind == "workflow") && m.Independent != "") {
			return ErrInvalid
		}
		seen[key] = true
	}
	for _, m := range b.Members {
		if m.Milestone != "" && !seen[[2]string{"milestone", m.Milestone}] {
			return ErrInvalid
		}
	}
	return nil
}

// Change 接收 batch（用户确认的恢复批次，空表示回收）、nextID（新回收标识）、now（操作时间）和 members（当前子项）。
// 返回新项目批次或失效确认、非法关联错误。恢复只解除父项遮挡，不能据历史快照覆盖新归属或重新创建缺失项。
func (b *ProjectBatch) Change(batch, nextID string, now time.Time, members []Member) (*ProjectBatch, error) {
	if err := b.Validate(); err != nil {
		return nil, err
	}
	var state *State
	if b != nil {
		state = &b.State
	}
	var next *State
	var err error
	if batch == "" {
		next, err = state.Recycle(nextID, now)
	} else {
		next, err = state.Restore(batch)
		members = nil
	}
	if err != nil {
		return nil, err
	}
	result := &ProjectBatch{State: *next, Members: members}
	return result, result.Validate()
}

// LatestProject 接收两个已校验的项目批次 a、b，返回较新的完整批次，无错误。批次与成员必须一起选择。
func LatestProject(a, b *ProjectBatch) *ProjectBatch {
	if a == nil {
		return b
	}
	if b == nil || Latest(&a.State, &b.State) == &a.State {
		return a
	}
	return b
}

// Differences 以 current（当前子项及归属）和原始批次比较，返回新增、缺失、改绑或独立状态变化的对象总数，无错误。
// 每个稳定标识最多计一次。这个数量用于提示，不能授权重建已经缺失的对象。
func (b *ProjectBatch) Differences(current []Member) int {
	old := make(map[[2]string]Member, len(b.Members))
	for _, r := range b.Members {
		old[[2]string{r.Kind, r.ID}] = r
	}
	n := 0
	for _, r := range current {
		key := [2]string{r.Kind, r.ID}
		if old[key] != r {
			n++
		}
		delete(old, key)
	}
	return n + len(old)
}
