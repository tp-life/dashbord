// 手工交接范围只用于说明预期改动位置及复核偏差。目录不是权限凭据，不能用于访问设备上的任意文件。
package disclosure

import (
	"errors"
	"strings"
	"unicode"

	"dashbord/modules/hostkit/safetext"
)

// HandoffDirectories 保存用户明确填写的仓库相对目录。空集合沿用原来的全仓人工核对，不自动勾选任何资料。
type HandoffDirectories []string

// RulePaths 接收交接目标目录集合，返回按首次出现顺序排列的根及祖先规则路径，或范围校验错误。
// 只接受规范的字面路径，不清理越界片段、不展开通配符。多个目标可以共享父目录，父规则只展示一次。
func (dirs HandoffDirectories) RulePaths() ([]string, error) {
	if len(dirs) > 5 {
		return nil, errors.New("交接最多指定五个目标目录")
	}
	paths := []string{"AGENTS.md"}
	seen := map[string]bool{}
	targets := map[string]bool{}
	for _, dir := range dirs {
		if targets[dir] || !AllowedPath(dir) || strings.Count(dir, "/") >= 8 {
			return nil, errors.New("目标目录须为不重复的仓库相对路径，最多八层，不含隐藏或敏感目录")
		}
		targets[dir] = true
		// 目录直接进入 Markdown 基线。只保留可读名称，排除链接、转义、行分隔符和双向控制符。
		for _, r := range dir {
			if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) && !strings.ContainsRune("/ ._-+@", r) {
				return nil, errors.New("目录名只支持文字、数字、空格、点、下划线、连字符、加号和 @")
			}
		}
		prefix := ""
		for _, part := range strings.Split(dir, "/") {
			prefix += part + "/"
			name := prefix + "AGENTS.md"
			if !seen[name] {
				// 拼接后可能触发长标识过滤。不得展示经过替换的路径，让两份适用范围不同的规则混淆。
				if safetext.Clean(name) != name {
					return nil, errors.New("目标规则路径无法安全展示")
				}
				seen[name] = true
				paths = append(paths, name)
			}
		}
	}
	return paths, nil
}

// Outside 接收已过滤的相对文件路径（string），返回是否超出所有指定目录，无异常。
// 必须完整匹配目录边界。目录自身变成文件、同名前缀的兄弟目录都值得另行核实。
func (dirs HandoffDirectories) Outside(file string) bool {
	for _, dir := range dirs {
		if strings.HasPrefix(file, dir+"/") {
			return false
		}
	}
	return len(dirs) != 0
}
