// Package script 定义一个项目内自定义命令的身份规则。检测到的构建目标不属于这份用户脚本集合。
package script

import (
	"errors"
	"strings"
)

// Identity 只含项目内的稳定标识和可改名的展示名称，不携带执行内容或环境变量。
type Identity struct {
	ID   string
	Name string
}

// Validate 接收 items（同一项目下的身份集合），返回缺失或重复错误，无副作用。
// 名称用于选择，标识用于绑定环境变量和执行历史。两者必须分别唯一，不能靠数组位置消除歧义。
func Validate(items []Identity) error {
	names, ids := map[string]bool{}, map[string]bool{}
	for _, item := range items {
		name := strings.TrimSpace(item.Name)
		if item.ID == "" || name == "" {
			return errors.New("自定义命令缺少名称或标识")
		}
		if ids[item.ID] {
			return errors.New("自定义命令标识重复，请重新核对命令")
		}
		if names[name] {
			return errors.New("自定义命令名称重复，请先改名")
		}
		names[name], ids[item.ID] = true, true
	}
	return nil
}

// Assign 接收 current（当前集合）、draft（编辑草稿）、legacy（是否兼容旧的无标识内部调用），返回与草稿顺序对应的既有标识。
// 空值表示由仓储分配新身份。禁止客户端伪造、复用已删除对象或借用其他项目的身份，未知标识返回错误。
func Assign(current, draft []Identity, legacy bool) ([]string, error) {
	byName, known := map[string]string{}, map[string]bool{}
	for _, item := range current {
		byName[item.Name] = item.ID
		known[item.ID] = true
	}
	out := make([]string, len(draft))
	for i, item := range draft {
		if item.ID != "" && !known[item.ID] {
			return nil, errors.New("命令已被删除或替换，请刷新后重试")
		}
		out[i] = item.ID
		// 新界面省略标识只表示新增，即便这次提交恰好删除了同名的旧命令，也不能继承其凭据。
		if item.ID == "" && legacy {
			out[i] = byName[item.Name]
		}
	}
	return out, nil
}

// CheckUpgrade 接收 current（已保存身份）和 next（普通同步选中的原始身份），返回版本降级错误。
// 新版编辑器整组提交标识。已经升级的集合收到无标识项时无法区分改名、替换与旧端丢字段，
// 不得猜测凭据归属。空集合仍表示明确删除，用户主动核对历史快照走独立的恢复路径。
func CheckUpgrade(current, next []Identity) error {
	for _, item := range current {
		if item.ID == "" {
			continue
		}
		for _, candidate := range next {
			if candidate.ID == "" {
				return errors.New("同步来源缺少自定义命令标识，请升级来源设备并核对命令后重试")
			}
		}
		break
	}
	return nil
}
