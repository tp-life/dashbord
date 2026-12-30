// 任务的展示号允许离线碰撞。历史只记录同一项目内曾经分配过的号，不能替代稳定任务标识。
package tasknumber

import (
	"errors"
	"slices"
)

// History 按升序保留不重复的正整数。当前号在任务本身，清理后与历史号一并进入删除凭证。
type History []int

// Merge 接收 other（另一份历史），返回有序并集的独立副本，无异常。快照恢复和并发更号都不能抹去已经出现的旧号。
func (h History) Merge(other History) History {
	result := slices.Concat(h, other)
	slices.Sort(result)
	return slices.Compact(result)
}

// Validate 无参数，返回编号非法或排序错误。最大值限定在网页可无损表示的整数内，避免两个不同的号显示成相同值。
func (h History) Validate() error {
	for i, n := range h {
		if n < 1 || int64(n) > 9007199254740991 || i > 0 && h[i-1] >= n {
			return errors.New("历史任务编号无效")
		}
	}
	return nil
}
