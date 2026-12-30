// 人工交接只产生可编辑文本与只读候选。代理回报是未经验证的数据，不能授权工具、修改任务状态或触发命令。
package disclosure

import (
	"errors"
	"regexp"
	"strings"

	"dashbord/modules/hostkit/safetext"
)

var revisionID = regexp.MustCompile(`^(?:[a-f0-9]{40}|[a-f0-9]{64})$`)

// HandoffResult 描述人工交接的版本化回报。仅使用完整提交标识，测试结果仍需另行本机复验。
type HandoffResult struct {
	Version int      `json:"version"`
	Task    string   `json:"task_id"`
	Base    string   `json:"base_sha"`
	Summary string   `json:"summary"`
	Files   []string `json:"files"`
	Commits []string `json:"commits"`
	Tests   []string `json:"tests"`
	Pending []string `json:"pending"`
	Risks   []string `json:"risks"`
}

// Check 接收任务标识、交接起始提交（string），返回协议、归属、大小或内容错误。无任何文件系统或命令调用。
// 不接受缩写、网址、范围表达式或重复提交。后续基础设施还要独立核对真实仓库可达性。
func (r HandoffResult) Check(task, base string) error {
	if r.Version != 1 || task == "" || task != r.Task || base != r.Base || !revisionID.MatchString(base) {
		return errors.New("请核对交接版本、任务和起始提交")
	}
	if strings.TrimSpace(r.Summary) == "" || len(r.Summary) > 8000 || len(r.Files) > 200 || len(r.Commits) > 50 || len(r.Tests) > 50 || len(r.Pending) > 50 || len(r.Risks) > 50 {
		return errors.New("缺少摘要或回报超出单次核对上限")
	}
	// 相同文件重复出现会让逐项核对产生歧义，不能借重复条目掩盖实际缺失的文件。
	files := map[string]bool{}
	for _, file := range r.Files {
		if files[file] || !AllowedPath(file) {
			return errors.New("回报包含重复或不可展示的文件路径")
		}
		files[file] = true
	}
	seen := map[string]bool{}
	for _, id := range r.Commits {
		if !revisionID.MatchString(id) || len(id) != len(base) || id == base || seen[id] {
			return errors.New("提交标识无效、重复或等于起点")
		}
		seen[id] = true
	}
	for _, items := range [][]string{{r.Summary}, r.Tests, r.Pending, r.Risks} {
		for _, line := range items {
			if strings.TrimSpace(line) == "" || len(line) > 8000 || safetext.Clean(line) != line {
				return errors.New("请删除回报中的空项、敏感内容或超长文本")
			}
		}
	}
	return nil
}

// CheckSelection 接收 template（交接模板）和 selected（人工勾选的完整提交），返回选择越界或重复错误。
// 只读审阅永不生成编辑候选。即使本机还有其他提交，也只能从此次已验证的代理声明中逐项选择。
func (r HandoffResult) CheckSelection(template string, selected []string) error {
	if template != "feature" && template != "fix" || len(selected) == 0 || len(selected) > len(r.Commits) {
		return errors.New("请选择开发或修复回报中已审阅的提交")
	}
	available := map[string]bool{}
	for _, id := range r.Commits {
		available[id] = true
	}
	for _, id := range selected {
		if !available[id] || !revisionID.MatchString(id) {
			return errors.New("勾选的提交重复或不在代理回报内")
		}
		delete(available, id)
	}
	return nil
}

// BriefText 接收编辑后的 Markdown（string），返回脱敏后的预览或长度错误。
// 先过滤完整文本再生成由服务端固定的回报样例，防止把 Git 标识的特殊处理扩展到自由输入中的密钥。
func BriefText(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" || len(text) > 24000 || strings.Count(text, "\n") > 400 {
		return "", errors.New("简报不能为空，且最多 24000 字节、401 行")
	}
	return safetext.Clean(text), nil
}
