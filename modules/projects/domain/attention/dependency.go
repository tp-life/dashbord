// 临期提醒与人工推进后的核对使用同一个前置判定。仅接受项目领域的约束快照，不持有查询权限。
package attention

import (
	"slices"

	"dashbord/modules/projects/domain/board"
)

// DependencyKind 接收 near（是否临期）、gate（当前依赖结果）及 history（历次越过时的条件，不含原因）。
// 返回关注类别，空值表示无需提醒，无错误。一个任务在依赖相关分类中只占一个位置。
// 已取消的前置由看板判定为未交付。不可见或循环关系优先核对，不能推断已解除或披露缺失目标。
func DependencyKind(near bool, gate board.Gate, history []board.Gate) string {
	if gate.Unknown {
		return "unresolved"
	}
	if gate.Clear() {
		return ""
	}
	// 只比较当时确实越过的标志或同一个前置。后来新增的另一项约束不能冒充原来的越过依据。
	// 条件可能解除后再次出现，界面仅陈述当前命中，不推断风险持续时间。
	for _, prior := range history {
		if prior.Blocked && gate.Blocked || prior.Waiting && gate.Waiting {
			return "override"
		}
		for _, id := range prior.Pending {
			if _, ok := slices.BinarySearch(gate.Pending, id); ok {
				return "override"
			}
		}
	}
	if near && len(gate.Pending) > 0 {
		return "dependency"
	}
	return ""
}
