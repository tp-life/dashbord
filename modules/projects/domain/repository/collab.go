// 项目协作使用来源标识区分外部对象。分支名、可编辑标题、描述与展示编号都不能替代稳定身份。
package repository

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
)

// IssueTaskID 由项目 project、平台 provider、实例 base（均为 string）和平台返回的仓库与议题 ID
// （repo、issue，均为 int64）生成确定性 UUID 字符串。无异常，来源缺失或带认证信息时返回空串。
// 同一来源在两端独立导入应得到相同任务主键。仓库更名、正文修改或议题重新编号不影响该键。
func IssueTaskID(project, provider, base string, repo, issue int64) string {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && u.Scheme != "http") || project == "" || provider == "" || repo <= 0 || issue <= 0 {
		return ""
	}
	u.Host = strings.ToLower(u.Host)
	if (u.Port() == "443" && u.Scheme == "https") || (u.Port() == "80" && u.Scheme == "http") {
		u.Host = strings.TrimSuffix(u.Host, ":"+u.Port())
	}
	instance := strings.TrimRight(u.String(), "/")
	if provider == "github" {
		instance = strings.TrimSuffix(instance, "/api/v3")
	}
	// 使用独立的 UUID v8 名称空间约定，避免与普通创建的随机 ID 或快速输入的操作 ID 混用。
	h := sha256.Sum256([]byte(fmt.Sprintf("projects.issue.v1\x00%s\x00%s\x00%s\x00%d\x00%d", project, provider, instance, repo, issue)))
	h[6] = (h[6] & 15) | 0x80
	h[8] = (h[8] & 63) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", h[:4], h[4:6], h[6:8], h[8:10], h[10:16])
}

// ReviewSource 按 project、provider、base、repo、remote（均为 string）计算检出预览来源，返回摘要字符串。
// 不抛异常。摘要只用于检测列表与执行间的绑定变化，不能代替权限检查或实际抓取后的提交核对。
func ReviewSource(project, provider, base, repo, remote string) string {
	h := sha256.Sum256([]byte(strings.Join([]string{"projects.review.v1", project, provider, base, repo, remote}, "\x00")))
	return hex.EncodeToString(h[:])
}
