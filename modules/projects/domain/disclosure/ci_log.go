// 作业诊断只能使用一次明确选择的脱敏日志区间。展示行号从当前服务端快照的第一行开始，包含空行和隐藏占位行。
package disclosure

import (
	"errors"
	"strings"
)

// CILogRange 的两端均从一开始且包含在内。禁止把搜索结果的相对位置或浏览器提供的文字作为来源。
type CILogRange struct {
	From int `json:"from"`
	To   int `json:"to"`
}

// Valid 无参数，返回行号是否在服务端最多 5000 行、单次最多 120 行的范围内，无异常。
// 先限定两端再计算长度，避免使用极大整数绕过上限或触发切片越界。
func (r CILogRange) Valid() bool {
	return r.From >= 1 && r.From <= r.To && r.To <= 5000 && r.To-r.From < 120
}

// Excerpt 接收 text（服务端完整脱敏结果）及 truncated（上游或行数截断标记），返回连续原行或范围错误。
// 尾部换行是结束符，不额外生成一行。内容超限整段拒绝，不能用另一段尾部替换用户核对的选区。
func (r CILogRange) Excerpt(text string, truncated bool) (string, error) {
	if truncated || !r.Valid() {
		return "", errors.New("请从未截断的日志中连续选择最多 120 行")
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if r.To > len(lines) {
		return "", errors.New("选中的日志行已不存在，请刷新后重新选择")
	}
	selected := strings.Join(lines[r.From-1:r.To], "\n")
	if len(selected) > 12000 {
		return "", errors.New("所选日志超过 12000 字节，请缩小范围")
	}
	if strings.TrimSpace(strings.ReplaceAll(selected, "[已隐去]", "")) == "" {
		return "", errors.New("所选日志只有空行或隐藏内容")
	}
	return selected, nil
}
