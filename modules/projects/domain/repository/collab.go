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
	return platformObjectKey("issue", project, provider, base, repo, issue)
}

// DevelopmentID 接收类别 kind、项目 project、平台 provider、实例 base 以及平台仓库和对象数字标识，返回稳定键。
// 只有评审与构建可以被选择，缺失身份时返回空串，禁止把表单关联当作议题导入操作。
func DevelopmentID(kind, project, provider, base string, repo, object int64) string {
	if kind != "review" && kind != "ci" {
		return ""
	}
	return platformObjectKey(kind, project, provider, base, repo, object)
}

// platformObjectKey 接收对象类别、项目、平台、实例和两个数字标识，返回按类别隔离的稳定键。无效身份返回空串。
// 议题继续使用原有命名空间和相同输入顺序，避免升级后重复创建已经导入的任务。
func platformObjectKey(kind, project, provider, base string, repo, object int64) string {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && u.Scheme != "http") || project == "" || provider == "" || repo <= 0 || object <= 0 {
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
	h := sha256.Sum256([]byte(fmt.Sprintf("projects.%s.v1\x00%s\x00%s\x00%s\x00%d\x00%d", kind, project, provider, instance, repo, object)))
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
