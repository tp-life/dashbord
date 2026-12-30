// 版本报告和故障复盘共用同一份 CI 事实口径。这里只处理报告期间和可分享文字，不读取平台、账号或项目存储。
package report

import (
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"dashbord/modules/hostkit/safetext"
)

// IncludesRun 接收 at（平台最后更新时间）、sha（完整运行提交）和 target（可选目标版本提交）。
// 返回是否落入同一统计区间和指定提交，无错误。按报告时区的左闭右开边界计算，不能按下载时间归入故障当天。
func (w Window) IncludesRun(at time.Time, sha, target string) bool {
	return !at.IsZero() && !at.Before(w.From) && at.Before(w.To) && (target == "" || sha == target)
}

// CIStatus 接收平台归一化后的状态与结论字符串，返回保守的中文事实描述，无异常。
// 运行结束不等同于通过，取消、跳过和未知结论不能被当成发布成功或恢复证据。
func CIStatus(status, conclusion string) string {
	switch status {
	case "completed":
		switch conclusion {
		case "success":
			return "成功"
		case "failure", "timed_out", "startup_failure":
			return "失败或超时"
		case "cancelled":
			return "已取消"
		case "skipped":
			return "已跳过"
		}
	case "queued", "in_progress", "waiting", "requested", "pending":
		return "采样时尚未结束"
	}
	return "状态待核对"
}

// 只承认带算法前缀的完整校验摘要，禁止把上游返回的任意字符串放进待采纳报告。
var artifactDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Artifact 为平台元数据的安全投影，不保存下载地址、日志、作业脚本、账号或签名。
// Expires 为空表示到期时间未知。未标记过期也不能证明当前仍允许下载。
type Artifact struct {
	Name    string     `json:"name"`
	Bytes   int64      `json:"bytes"`
	Expired bool       `json:"expired"`
	Expires *time.Time `json:"expires,omitempty"`
	Digest  string     `json:"digest,omitempty"`
}

// ArtifactFact 接收 name（平台产物名）、size（字节数）、digest（平台摘要）、expired（过期标记）、expires（有效期）与 now（采样时刻）。
// 返回可供人工核对的元数据及是否可用，无异常。包含路径、链接、控制符或疑似凭据的名称不展示，也不能写入草稿。
func ArtifactFact(name string, size int64, digest string, expired bool, expires *time.Time, now time.Time) (Artifact, bool) {
	name = strings.TrimSpace(name)
	if name == "" || size < 0 || len(name) > 240 || !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 ||
		strings.ContainsAny(name, "/\\:<>[]`@") || safetext.Clean(name) != name {
		return Artifact{}, false
	}
	if !artifactDigest.MatchString(digest) {
		digest = ""
	}
	return Artifact{Name: name, Bytes: size, Digest: digest, Expired: expired || expires != nil && !now.Before(*expires), Expires: expires}, true
}
