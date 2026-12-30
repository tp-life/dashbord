// Package knowledge 管理笔记所有者提供的固定知识模板和决策记录格式，不依赖项目类型、数据库或传输协议。
package knowledge

import (
	"errors"
	"strings"
)

// 固定模板不包含用户资料，随程序分发。用户填写的实例一律是普通笔记，随笔记同步、加锁和备份。
var sections = map[string][]string{
	"overview": {"目标与范围", "关键角色", "系统边界", "环境与依赖", "常用资料"},
	"design":   {"问题与目标", "用户场景", "方案", "边界条件", "验收标准"},
	"meeting":  {"时间与参与人", "议题", "结论", "待办与负责人", "后续跟进"},
	"api":      {"用途与版本", "请求与权限", "返回字段", "错误与重试", "调用样例"},
	"runbook":  {"适用范围", "准备与权限", "操作步骤", "验证方法", "回退步骤"},
	"incident": {"影响范围", "时间线", "证据与原因", "处置经过", "恢复验证", "后续任务"},
	"adr":      {"背景", "约束", "备选方案", "取舍", "结论", "后果", "关联任务"},
}

// Draft 根据 kind（协议模板类别）和 title（单行标题）生成可直接编辑的 Markdown 草稿，返回标题或模板错误。
// 调用方只能选固定结构，无法注入采纳状态、既有笔记标识、文件路径或任意覆盖请求。
func Draft(kind, title string) (string, error) {
	list, ok := sections[kind]
	if !ok || strings.TrimSpace(title) == "" || len(title) > 512 || strings.ContainsAny(title, "\r\n\x00") {
		return "", errors.New("模板或标题无效")
	}
	first := "# " + strings.TrimSpace(title)
	if kind == "adr" {
		first = "# 架构决策草稿"
	}
	lines := []string{first}
	for _, name := range list {
		lines = append(lines, "## "+name)
	}
	return strings.Join(lines, "\n\n") + "\n", nil
}

// Adopt 接收 draft、body、previous（草稿标识、已复核正文和可选前序记录标识，均为字符串），
// 返回独立的采纳正文或章节错误。标识由笔记服务校验，调用方不能绕过步骤直接把任意 Markdown 标为采纳。
func Adopt(draft, body, previous string) (string, error) {
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n")), "\n")
	if draft == "" || draft == previous || lines[0] != "# 架构决策草稿" {
		return "", errors.New("仅能采纳架构决策草稿")
	}
	expected := sections["adr"]
	count := 0
	filled := false
	// 逐段验证，要求顺序唯一且每项都有说明。无关联任务也要用户明确写明，空白模板不得直接进入决策历史。
	for _, line := range lines[1:] {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "## ") {
			if count >= len(expected) || line != "## "+expected[count] || count > 0 && !filled {
				return "", errors.New("请按模板顺序完整填写各节")
			}
			count++
			filled = false
		} else {
			if count == 0 {
				return "", errors.New("请从背景开始填写")
			}
			filled = true
		}
	}
	if count != len(expected) || !filled {
		return "", errors.New("请补齐决策内容及关联任务，无关联时填写无")
	}
	head := "# 架构决策 · 已采纳\n\n[原始草稿](#notes/" + draft + ")"
	if previous != "" {
		head += " · [替代的决策](#notes/" + previous + ")"
	}
	lines[0] = head
	return strings.Join(lines, "\n") + "\n", nil
}
