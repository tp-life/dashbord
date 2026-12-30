// 运行变量在执行设备逐层解析。领域层不访问系统环境和存储，只处理调用者提供的名称与值。
package script

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// VariableLayers 的映射用键是否存在区分缺失和空字符串。临时输入优先级最高，不能被保存为定义。
type VariableLayers struct {
	System, Project, Device, Tree, Temporary map[string]string
}

// VariableSource 是可展示的逐项解释，不含原值、长度或内容摘要。
type VariableSource struct {
	Key        string   `json:"key"`
	Fixed      bool     `json:"fixed,omitempty"`
	Source     string   `json:"source"`
	Present    bool     `json:"present"`
	Empty      bool     `json:"empty"`
	Overridden []string `json:"overridden,omitempty"`
	Device     bool     `json:"device"`
	Tree       bool     `json:"tree"`
}

// ValidateInput 按 key（目标名称）、value（执行时的实际值）和 remove（是否删除旧覆盖）返回校验错误。
// 只允许向明确声明的目标注入值。配置删除了变量后仍允许用户移除设备遗留项，防止凭据永久滞留。
func (p Profile) ValidateInput(key, value string, remove bool) error {
	if !envName.MatchString(key) || !remove && !slices.Contains(p.Env, key) {
		return errors.New("只能设置当前配置声明的变量")
	}
	if len(value) > 16384 || strings.ContainsRune(value, 0) {
		return errors.New("输入值过长或含非法字符")
	}
	return nil
}

// Variables 接收 in（本机各层值），返回仅含声明项的进程环境、按定义排序的来源和输入错误。
// 运行配置的别名只查询系统与项目原始值，禁止递归引用。显式引用丢失时不能静默回退到同名凭据。
// 缺失作为可展示状态保留，供编辑器补值。实际启动必须通过 RequireVariables。
func (p Profile) Variables(in VariableLayers) (map[string]string, []VariableSource, error) {
	for key, value := range in.Temporary {
		if err := p.ValidateInput(key, value, false); err != nil {
			return nil, nil, err
		}
	}
	values := map[string]string{}
	rows := make([]VariableSource, 0, len(p.Env))
	for _, key := range p.Env {
		row := VariableSource{Key: key, Source: "未设置"}
		// apply 接收来源标签和映射查询结果，无返回值。命中空值同样遮盖之前的值，未设置则不改变当前优先级。
		apply := func(label string, layer map[string]string) {
			value, ok := layer[key]
			if !ok {
				return
			}
			if row.Present {
				row.Overridden = append(row.Overridden, row.Source)
			}
			values[key] = value
			row.Source, row.Present = label, true
		}
		apply("系统", in.System)
		apply("项目", in.Project)
		if ref := p.Refs[key]; ref != "" {
			if row.Present {
				row.Overridden = append(row.Overridden, row.Source)
			}
			delete(values, key)
			row.Source, row.Present = "运行配置引用 "+ref+" 未设置", false
			value, ok := in.Project[ref]
			origin := "项目"
			if !ok {
				value, ok = in.System[ref]
				origin = "系统"
			}
			if ok {
				values[key] = value
				row.Source, row.Present = "运行配置引用 "+origin+"."+ref, true
			}
		}
		_, row.Device = in.Device[key]
		_, row.Tree = in.Tree[key]
		apply("设备", in.Device)
		apply("工作树", in.Tree)
		apply("本次输入", in.Temporary)
		if row.Present {
			if err := p.ValidateInput(key, values[key], false); err != nil {
				return nil, nil, err
			}
			row.Empty = values[key] == ""
		}
		rows = append(rows, row)
	}
	return values, rows, nil
}

// RequireVariables 按 rows（已解析的来源）返回第一个缺项错误。明确的空字符串表示用户选择覆盖，允许传递。
func RequireVariables(rows []VariableSource) error {
	for _, row := range rows {
		if !row.Present {
			return fmt.Errorf("缺少变量 %s，请在执行设备配置", row.Key)
		}
	}
	return nil
}
