// 决策中的任务关系是可移植的纯文本弱引用，人工补充的普通说明和旧任务编号仍按原文保留。
package knowledge

import (
	"errors"
	"regexp"
	"strings"
)

// TaskRefs 只保存一个项目内的任务稳定标识。编号可变，不能用作同步或导航依据。
type TaskRefs struct {
	Project string
	IDs     []string
}

const taskMarker = "项目任务@"

var stableID = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
var errReference = errors.New("请核对关联任务标识、数量和所属项目")

// validKey 接收字符串标识，返回是否为规范且非空的稳定键。无错误，禁止混入换行、链接和路径。
func validKey(id string) bool {
	return stableID.MatchString(id) && id != "00000000-0000-0000-0000-000000000000"
}

// DecisionDraft 接收 title（草稿标题）与 refs（用户选择的项目任务），返回固定模板或格式错误。
// 生成和手工编辑共用同一解析规则，确保不能写入其他章节或把非规范标识当作可解析引用。
func DecisionDraft(title string, refs TaskRefs) (string, error) {
	if len(refs.IDs) == 0 || len(refs.IDs) > 12 || !validKey(refs.Project) {
		return "", errReference
	}
	body, err := Draft("adr", title)
	if err != nil {
		return "", err
	}
	lines := []string{body}
	for _, id := range refs.IDs {
		if !validKey(id) {
			return "", errReference
		}
		lines = append(lines, "- "+taskMarker+refs.Project+"/"+id)
	}
	result := strings.Join(lines, "\n") + "\n"
	if _, err := DecisionTasks(result); err != nil {
		return "", err
	}
	return result, nil
}

// IsDecision 接收正文字符串，返回是否属于决策展示范围。无错误，不能据此授予采纳或替代权限。
func IsDecision(body string) bool {
	first, _, _ := strings.Cut(strings.TrimSpace(body), "\n")
	first = strings.TrimSpace(first)
	return first == "# 架构决策草稿" || first == "# 架构决策 · 已采纳"
}

// DecisionTasks 接收草稿或已采纳正文字符串，返回按文中顺序排列的弱引用或格式错误。
// 旧记录可没有结构化引用。已使用标记的行必须完整且位于关联任务节，避免损坏的引用悄悄跳过人工复核。
func DecisionTasks(body string) (TaskRefs, error) {
	var refs TaskRefs
	seen := map[string]bool{}
	inTasks := false
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "## ") {
			inTasks = line == "## 关联任务"
		}
		if !strings.Contains(line, taskMarker) {
			continue
		}
		pair, ok := strings.CutPrefix(line, "- "+taskMarker)
		project, id, split := strings.Cut(pair, "/")
		if !inTasks || !ok || !split || !validKey(project) || !validKey(id) || seen[id] || len(refs.IDs) >= 12 || refs.Project != "" && refs.Project != project {
			return TaskRefs{}, errReference
		}
		refs.Project = project
		refs.IDs = append(refs.IDs, id)
		seen[id] = true
	}
	return refs, nil
}
