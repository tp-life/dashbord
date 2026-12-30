// 配置对照只产生名称与变更类型。密钥、文件正文和值的摘要都不能成为页面、任务日志或审计记录的一部分。
package delivery

import (
	"regexp"
	"sort"
)

// Change 表达一个配置项在两个版本间的差异，不允许携带新旧值。
type Change struct {
	Group string `json:"group"`
	Name  string `json:"name,omitempty"`
	Kind  string `json:"kind"`
}

// 仅允许普通变量标识符显示在页面。文件名、路径和不规范的变量名可能直接含有凭据。
var variableName = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_]*$")

// CompareEntries 接收 group（展示分组）、before、after（两个版本的键值集合）和 variables（是否为环境变量）。
// 返回按键稳定排列的脱敏差异，空值与删除严格区分，无错误。非变量项只展示变更类型。
func CompareEntries(group string, before, after map[string]string, variables bool) []Change {
	keys := make([]string, 0, len(before)+len(after))
	for key := range before {
		keys = append(keys, key)
	}
	for key := range after {
		if _, exists := before[key]; !exists {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	changes := make([]Change, 0)
	for _, key := range keys {
		old, was := before[key]
		next, has := after[key]
		change := Change{Group: group}
		if variables && variableName.MatchString(key) {
			change.Name = key
		}
		switch {
		case !was:
			change.Kind = "新增"
		case !has:
			change.Kind = "移除"
		case old != next:
			change.Kind = "变更"
		default:
			continue
		}
		changes = append(changes, change)
	}
	return changes
}
