// 脚本时间线只记录一次运行的当前事实。命令、参数、日志与目录不属于可检索内容，也不能用于推断测试覆盖率。
package script

import (
	"strings"
	"time"
	"unicode"

	"dashbord/modules/hostkit/safetext"
)

// RunActivity 只接收允许参与本机摘要计算的字段。工作流中的步骤由工作流检查点独立说明。
type RunActivity struct {
	Name, Status, LocalCI string
	Started               time.Time
	Finished              *time.Time
	TimedOut              bool
}

// Summary 根据运行快照返回可检索标题、发生时刻与有效标记，无异常。
// 运行中按启动时间，结束后以终态时间替换原记录。缺失或矛盾的时间不补成现在，以免复盘时错置事件。
func (r RunActivity) Summary() (string, time.Time, bool) {
	if r.Started.IsZero() {
		return "", time.Time{}, false
	}
	at := r.Started
	var state string
	switch r.Status {
	case "running":
		if r.Finished != nil || r.TimedOut {
			return "", time.Time{}, false
		}
		state = "运行中"
	case "success", "error", "cancelled":
		if r.Finished == nil || r.Finished.Before(r.Started) {
			return "", time.Time{}, false
		}
		at = *r.Finished
		switch r.Status {
		case "success":
			if r.TimedOut {
				return "", time.Time{}, false
			}
			state = "成功"
		case "cancelled":
			state = "已停止"
		case "error":
			state = "失败"
			if r.TimedOut {
				state = "超时失败"
			}
		}
	default:
		return "", time.Time{}, false
	}
	// 只用固定用途标签。检查成功不表示相应提交或推送已实际执行，绝不展示操作目标或批准状态。
	kind := "脚本"
	switch r.LocalCI {
	case "":
	case "manual":
		kind = "本地 CI 手动检查"
	case "commit":
		kind = "本地 CI 提交前检查"
	case "amend":
		kind = "本地 CI 修改提交前检查"
	case "push":
		kind = "本地 CI 推送前检查"
	default:
		return "", time.Time{}, false
	}
	// 名称可由仓库或用户提供。先过滤完整名称，再决定是否显示，禁止截取敏感片段或对已隐藏文字做搜索。
	name := strings.TrimSpace(r.Name)
	if name == "" || len(r.Name) > 256 || strings.IndexFunc(r.Name, unicode.IsControl) >= 0 || safetext.Clean(r.Name) != r.Name || HasInlineCredential(r.Name) {
		name = "名称已隐藏"
	}
	return kind + " · " + name + " · " + state, at.UTC(), true
}
