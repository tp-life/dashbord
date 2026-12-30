// 评审领域只处理用户看到的请求身份、版本与动作。平台字段和凭据由适配器解释。
package repository

import (
	"errors"
	"strings"
)

// ReviewIntent 是单次评审选择。对象标识以十进制字符串传递，避免浏览器舍入大整数。
type ReviewIntent struct {
	Anchor   *ReviewAnchor   `json:"anchor,omitempty"`
	Proposal *ReviewProposal `json:"proposal,omitempty"`
	Source   string          `json:"source_key"`
	Object   string          `json:"object_id"`
	Head     string          `json:"head_sha"`
	Action   string          `json:"action"`
	Body     string          `json:"body"`
}

// ReviewVersion 是一次读取的版本。目标分支推进、改投其他分支、转为草稿均使之前的确认失效。
type ReviewVersion struct {
	Head     string `json:"head_sha"`
	Base     string `json:"base_sha"`
	From     string `json:"source_branch"`
	To       string `json:"target_branch"`
	Title    string `json:"title"`
	Open     bool   `json:"open"`
	Draft    bool   `json:"draft"`
	CanMerge bool   `json:"can_merge"`
	AuthorID int64  `json:"author_id,string"`
}

// Validate 接收 v（远端版本）及 actor（认证用户编号），返回拒绝原因或 nil。
// 评论保留原始空白。其他动作不能夹带正文，以免界面以为平台已经接收未发送的内容。
func (in ReviewIntent) Validate(v ReviewVersion, actor int64) error {
	if actor <= 0 || !v.Open || v.Head != in.Head || v.Head == "" || v.Base == "" || v.From == "" || v.To == "" {
		return errors.New("评审已过期或缺少分支版本，请刷新后重新核对")
	}
	if (in.Action == "inline") != (in.Anchor != nil) {
		return errors.New("行内审查需要独立的行定位")
	}
	if a := in.Anchor; a != nil && (a.Base != v.Base || a.Head != v.Head || a.Line < 1 || a.Page < 1 || a.Page > 10000 || a.Context == "") {
		return errors.New("行内审查位置已过期，请刷新差异并重新定位")
	}
	if in.Action == "comment" || in.Action == "inline" {
		if strings.TrimSpace(in.Body) == "" || len(in.Body) > 60000 || strings.ContainsRune(in.Body, 0) {
			return errors.New("评论不能为空、包含空字符或超过 60000 字节")
		}
		return nil
	}
	if in.Body != "" {
		return errors.New("只有评论可以附带正文")
	}
	switch in.Action {
	case "close":
		return nil
	case "approve":
		if v.Draft || v.AuthorID <= 0 || v.AuthorID == actor {
			return errors.New("草稿、本人提交或作者不明的请求不能批准")
		}
	case "merge":
		// 未知状态一律等待平台完成检查，禁止利用管理员权限强制跳过保护。
		if v.Draft || !v.CanMerge {
			return errors.New("草稿、检查未完成或平台未确认可合并，请在平台核对")
		}
	default:
		return errors.New("不支持的评审操作")
	}
	return nil
}
