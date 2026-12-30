// Package ci 只描述远端运行的事实和可确认动作。仓库访问、授权期限及 HTTP 路由由应用层和适配器负责。
package ci

import (
	"errors"
	"regexp"
	"time"
)

// Run 固定本次运行与尝试，平台重试可能沿用同一个运行编号，不能单凭编号判断旧预览仍有效。
type Run struct {
	ID, Workflow                    int64
	Attempt                         int
	SHA, Branch, Status, Conclusion string
	Updated                         time.Time
}

var fullCommit = regexp.MustCompile("^(?:[0-9a-f]{40}|[0-9a-f]{64})$")

// Failed 接收 conclusion（平台标准化结果），返回是否有明确失败证据，无异常。缺失或新增枚举都不能算作通过。
func Failed(conclusion string) bool {
	switch conclusion {
	case "failure", "timed_out", "startup_failure":
		return true
	default:
		return false
	}
}

// Check 接收 provider（平台）和 action（操作），返回拒绝原因或 nil。未知结果拒绝重试，未开始的手工步骤不能当作失败。
func (r Run) Check(provider, action string) error {
	if provider != "github" && provider != "gitlab" {
		return errors.New("当前平台只支持查看运行，请到平台操作")
	}
	if r.ID <= 0 || !fullCommit.MatchString(r.SHA) || r.Updated.IsZero() || provider == "github" && (r.Attempt < 1 || r.Workflow <= 0) {
		return errors.New("缺少完整提交、工作流或运行版本，请到平台核对")
	}
	if action == "cancel" {
		switch r.Status {
		case "queued", "in_progress", "pending", "waiting", "requested":
			return nil
		}
		return errors.New("当前运行不可取消")
	}
	if r.Status != "completed" {
		return errors.New("运行尚未结束，请刷新后核对")
	}
	if action == "rerun-failed" && Failed(r.Conclusion) {
		return nil
	}
	if action == "rerun" && provider == "github" && (Failed(r.Conclusion) || r.Conclusion == "success" || r.Conclusion == "cancelled") {
		return nil
	}
	return errors.New("当前平台或运行结果不支持该重试方式，请到平台核对")
}
