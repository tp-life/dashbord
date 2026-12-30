// 比较只解释用户明确选择的两个端点，不采用共同祖先、隐式上游或隐藏的暂存区替换。
package repository

import (
	"errors"
	"strings"
	"unicode"
)

// CompareEnd 描述一个来源。分支和标签使用完整命名空间，提交只接受完整对象号或当前 HEAD。
type CompareEnd struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref,omitempty"`
}

// Check 无参数，返回非法来源错误。限制引用的解释范围，防止同名标签、分支及修订表达式改变用户选择。
func (e CompareEnd) Check() error {
	ref := e.Ref
	switch e.Kind {
	case "index", "worktree":
		if ref == "" {
			return nil
		}
	case "commit":
		if ref == "HEAD" || ((len(ref) == 40 || len(ref) == 64) && strings.Trim(ref, "0123456789abcdef") == "") {
			return nil
		}
	case "branch", "tag":
		// 拒绝引用运算符、reflog 语法及特殊目录组件。实际存在性由本机仓库适配器核对。
		prefixes := []string{"refs/heads/", "refs/remotes/"}
		if e.Kind == "tag" {
			prefixes = []string{"refs/tags/"}
		}
		for _, prefix := range prefixes {
			if !strings.HasPrefix(ref, prefix) || len(ref) <= len(prefix) || len(ref) > 4096 || strings.ContainsAny(ref, " ~^:?*[\\") || strings.Contains(ref, "..") || strings.Contains(ref, "@{") || strings.IndexFunc(ref, unicode.IsControl) >= 0 {
				continue
			}
			for _, part := range strings.Split(ref, "/") {
				if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".") || strings.HasSuffix(part, ".lock") {
					return errors.New("引用路径无效")
				}
			}
			return nil
		}
	}
	return errors.New("请选择提交、分支、标签、索引或工作树")
}

// CompareDirection 接收 base（左侧基准）与 target（右侧目标），返回是否要反转仓库原生方向与校验错误。
// 仓库原生方向为提交到索引、提交到工作树或索引到工作树。两个不可变来源直接使用用户指定的顺序。
func CompareDirection(base, target CompareEnd) (bool, error) {
	if err := base.Check(); err != nil {
		return false, err
	}
	if err := target.Check(); err != nil {
		return false, err
	}
	if base == target {
		return false, errors.New("请为基准和目标选择不同来源")
	}
	return base.Kind == "worktree" || base.Kind == "index" && target.Kind != "worktree", nil
}
