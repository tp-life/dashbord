// Package presentation 定义项目界面预设和可覆盖入口。显示偏好不参与鉴权，也不改变项目与工作树的生命周期。
package presentation

import "errors"

const (
	Light    = "light"
	Standard = "standard"
	Full     = "full"
	Inherit  = "inherit"
	Show     = "show"
	Hide     = "hide"
)

var (
	ErrInvalid = errors.New("项目显示选项无效，请重新读取")
	ErrChanged = errors.New("项目显示设置已更新，请重新读取后调整")
)

// Feature 的 ID 是偏好实体身份，Since 表示从哪一档预设开始默认显示。基础导航保留，防止用户关闭所有恢复入口。
type Feature struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Since string `json:"since"`
}

// Features 无参数，返回新的有序入口目录，不抛出异常。仅登记已落地的入口，未装配的能力不能由偏好启用。
func Features() []Feature {
	return []Feature{
		{"changes", "工作区改动", Light}, {"commits", "提交历史", Light}, {"branches", "分支", Light},
		{"collab", "平台协作", Standard}, {"scripts", "运行命令", Standard}, {"services", "本机服务", Standard},
		{"release", "版本发布", Standard}, {"ci", "持续集成", Standard}, {"deploy", "项目部署", Standard},
		{"operations", "运维侧栏与巡检", Full}, {"extensions", "扩展面板与操作", Full},
		{"assist", "智能摘要与任务拆解", Full},
	}
}

// Default 接收 id（偏好标识），返回初始值和是否支持。无记录的老用户继续显示全部已装配入口。
func Default(id string) (string, bool) {
	if id == "preset" {
		return Full, true
	}
	for _, feature := range Features() {
		if feature.ID == id {
			return Inherit, true
		}
	}
	return "", false
}

// Label 接收 id（偏好标识），返回冲突中心的本地名称。未知项使用固定名称，不展示远端输入。
func Label(id string) string {
	for _, feature := range Features() {
		if feature.ID == id {
			return "项目显示 · " + feature.Label
		}
	}
	return "项目功能预设"
}

// Valid 接收 id、value（偏好身份与显式值），返回是否符合协议。拒绝空串及任意路由、模块或命令文本。
func Valid(id, value string) bool {
	if id == "preset" {
		return value == Light || value == Standard || value == Full
	}
	_, known := Default(id)
	return known && (value == Show || value == Hide || value == Inherit)
}

// Validate 接收 values（含预设及所有显式覆盖的编辑基线），返回协议错误。缺项不能隐式清除新版本增加的入口。
func Validate(values map[string]string) error {
	if len(values) != len(Features())+1 {
		return ErrInvalid
	}
	for id, value := range values {
		if !Valid(id, value) {
			return ErrInvalid
		}
	}
	return nil
}
