// 发布进度只描述本机已有的执行证据，不能证明远端对象今天仍存在，也不能据此重新执行。
package release

// CanContinue 接收 prior（回执所属计划）、local、remote（标签证据）及 platform（平台状态），返回是否允许沿用已完成步骤。
// 相同项目、目标、版本和提交下可从本机标签扩展为推送或平台发布。已有平台请求时必须使用原计划，避免重复创建或覆盖草稿选项。
func (p Plan) CanContinue(prior Plan, local, remote bool, platform string) bool {
	if prior.ProjectID != p.ProjectID || prior.Target != p.Target || prior.Version != p.Version || prior.SHA != p.SHA ||
		!local || prior.Progress(local, remote, platform) == "unknown" || remote && !p.Push {
		return false
	}
	return platform == "" || prior == p
}

// Progress 接收 local、remote（是否有标签回执）和 platform（平台请求回执），返回该计划可展示的状态。
// 计划可能来自其他设备，缺少回执不能推断执行失败。草稿与预发布不能展示成正式发布，无异常。
func (p Plan) Progress(local, remote bool, platform string) string {
	switch {
	case remote && (!local || !p.Push) || platform != "" && (!p.Create || !remote):
		return "unknown"
	case platform == "pending":
		return "pending"
	case platform == "done" && p.Draft:
		return "draft"
	case platform == "done" && p.Prerelease:
		return "prerelease"
	case platform == "done":
		return "published"
	case platform != "":
		return "unknown"
	case remote:
		return "remote"
	case local:
		return "local"
	default:
		return "planned"
	}
}
