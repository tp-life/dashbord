// Package changes 定义项目聚合内可以独立合并的字段和必须共同选择的业务状态。
// 领域只接受版本比较结果与值摘要，不读取同步账本、设备协议或数据库。
package changes

// Group 由同一业务操作必须一起保留的字段组成。名称固定用于跨版本比对，不能根据展示顺序生成。
type Group struct {
	Name   string
	Fields []string
}

// Groups 接收 kind（实体类型），返回只供读取的独立字段组。未知实体返回空切片，无错误。
// 回收版本由生命周期规则合并，归属和原始身份不允许在合并中改写。未列出的字段由适配器保守处理。
func Groups(kind string) []Group {
	switch kind {
	case "task":
		return taskGroups
	case "milestone":
		return milestoneGroups
	case "group":
		return groupFields
	case "project":
		return projectGroups
	default:
		return nil
	}
}

// 状态、完成时间、关闭依据及列内位置共同决定卡片的工作流状态，不能把另一列的排序位置套到当前列。
// 截止时间、全天标记与提前提醒同样构成完整的时间意图，显式清空也属于一次修改。
var taskGroups = []Group{
	{"title", []string{"title"}},
	{"description", []string{"description"}},
	{"priority", []string{"priority"}},
	{"milestone", []string{"milestone_id"}},
	{"schedule", []string{"due_at", "all_day", "remind_minutes"}},
	{"workflow", []string{"status", "sort_order", "done_at", "closed_by_commit"}},
}

// 里程碑的手动完成开关不依赖标题、任务数量或截止日期。
var milestoneGroups = []Group{
	{"title", []string{"title"}},
	{"description", []string{"description"}},
	{"schedule", []string{"due_at", "remind_minutes"}},
	{"done", []string{"done"}},
	{"position", []string{"sort_order"}},
}

// 项目仓库身份和授权关联整体选择，避免把账号带到另一仓库。发布配置和脚本也按完整集合处理，
// 不按数组下标拼接不同设备中的环境变量和命令。名称与部署短名分别由用户维护。
var projectGroups = []Group{
	{"membership", []string{"group_id"}},
	{"name", []string{"name"}},
	{"description", []string{"description"}},
	{"tags", []string{"tags"}},
	{"links", []string{"links"}},
	{"note", []string{"note_id"}},
	{"pinned", []string{"pinned"}},
	{"archived", []string{"archived"}},
	{"repository", []string{"repo_remote", "github_repo", "default_branch", "git_account_id"}},
	{"scripts", []string{"scripts"}},
	{"delivery", []string{"slug", "kind", "service_type", "build_command", "artifact_mappings", "ignore_patterns", "shared_paths", "default_remote_dir", "default_exec_start", "post_extract_cmd", "keep_releases", "default_docker_config", "default_env_vars"}},
}

// 组名称与解散批次独立合并，生命周期由专用规则处理。
var groupFields = []Group{{"name", []string{"name"}}}

// Difference 是一个字段组相对于共同祖先的两个变化及当前值摘要。Clock 比较本地与远端编辑版本。
type Difference struct {
	Local, Remote               string
	LocalChanged, RemoteChanged bool
	Clock                       int
}

// Choose 无参数，返回是否采用远端字段、是否要保留冲突以及证据是否一致，无异常。
// 同值不制造冲突，单边变化优先于时钟。双方都改动才使用字段版本，完全相同的时钟按摘要固定次序。
// 两端都声称没修改，内容却不一致，说明共同基线不可用，交给上层保留完整版本。
func (d Difference) Choose() (remote, conflict, valid bool) {
	switch {
	case d.Local == d.Remote:
		return false, false, true
	case !d.LocalChanged && !d.RemoteChanged:
		return false, false, false
	case !d.LocalChanged:
		return true, false, true
	case !d.RemoteChanged:
		return false, false, true
	default:
		return d.Clock < 0 || d.Clock == 0 && d.Local < d.Remote, true, true
	}
}
