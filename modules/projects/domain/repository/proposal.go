// 合并请求建单规则。只允许已推送到当前仓库的分支，不能把本地引用、其他仓库或命令当成目标。
package repository

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ReviewProposal 表示用户拟创建的同仓库合并请求。正文沿用 ReviewIntent.Body，避免两个来源不一致。
type ReviewProposal struct {
	From  string `json:"source_branch"`
	To    string `json:"target_branch"`
	Title string `json:"title"`
	Draft bool   `json:"draft"`
}

// ReviewBranch 接收 name（远端分支短名），返回是否可用于建单。无副作用或异常。
// 保留合法的分层分支名，拒绝冒号、路径跳转、引用表达式和可能被二次解码的转义路径。
func ReviewBranch(name string) bool {
	if name == "" || name == "@" || strings.HasPrefix(name, "-") || strings.HasPrefix(name, "refs/") ||
		strings.ContainsAny(name, " ~^:?*[\\%") || strings.Contains(name, "..") || strings.Contains(name, "@{") ||
		strings.HasSuffix(name, ".") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

// Validate 接收 body（原始正文）和 allowDraft（平台能否明确创建草稿），返回业务拒绝原因或 nil。
// 禁止在不支持远端草稿的实例自动改发正式请求。标题不能隐式裁剪，保证预览与外发一致。
func (p ReviewProposal) Validate(body string, allowDraft bool) error {
	if !ReviewBranch(p.From) || !ReviewBranch(p.To) || p.From == p.To {
		return errors.New("请选择同一仓库中两个不同的有效分支")
	}
	if p.Title == "" || strings.TrimSpace(p.Title) != p.Title || strings.IndexFunc(p.Title, unicode.IsControl) >= 0 || utf8.RuneCountInString(p.Title) > 255 {
		return errors.New("标题需为单行，首尾不含空白且不超过 255 个字符")
	}
	if len(body) > 60000 || strings.ContainsRune(body, 0) {
		return errors.New("正文不能包含空字符或超过 60000 字节")
	}
	if p.Draft && !allowDraft {
		return errors.New("当前平台无法确保创建远端草稿，请保存在本机或前往平台")
	}
	return nil
}
