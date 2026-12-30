// 章节检查点只在本机使用。完成意味着可以核对，尚不代表用户采纳、通过练习或完成学习。
package domain

import "slices"

// Current 接收最新资料，返回能否沿用此次定位和处理模板，无外部错误。改进度、书名或标签均不要求重算。
func (j ChapterJob) Current(m MaterialState) bool {
	return m.Status == "active" && m.Material == j.Material && m.Value.Source == j.Source && j.Template == ChapterTemplate && j.Scope == "local-text"
}

// SameRequest 接收相同操作号的新计划，返回是否为同一范围的重试，无错误。优先级和执行进度可以在创建后变化，不参与回执。
func (j ChapterJob) SameRequest(other ChapterJob) bool {
	if j.Digest != other.Digest || len(j.Parts) != len(other.Parts) {
		return false
	}
	for i, p := range j.Parts {
		if p.Key != other.Parts[i].Key || p.Line != other.Parts[i].Line {
			return false
		}
	}
	return true
}

// Reuse 接收同一执行者和资料的未过期历史。仅复制成功检查点，不复用旧行号、原始顺序或人工选择，无返回值及外部错误。
func (j *ChapterJob) Reuse(history []ChapterJob) {
	found := map[string]*ChapterResult{}
	for _, old := range history {
		if old.Material != j.Material || old.Mode != j.Mode || old.Template != j.Template || old.Scope != j.Scope || old.Source != j.Source {
			continue
		}
		for _, p := range old.Parts {
			if p.Result != nil {
				found[p.Key] = p.Result
			}
		}
	}
	for i, p := range j.Parts {
		if r := found[p.Key]; r != nil && p.Result == nil {
			j.Parts[i].Result = r
			j.Parts[i].Reused = true
			j.Reused++
			j.Done++
		}
	}
	if j.Done == j.Total {
		j.State = "ready"
	}
}

// Change 接收控制动作、已见控制版本、指定分片和最新资料。返回无效或过期控制错误。清理由存储层移除正文及结果，只保留限期取消回执。
// 后台推进不增加人工控制版本，避免页面看到第 3 章时却无法暂停已经开始的第 4 章。
func (j *ChapterJob) Change(action string, control, index int, m MaterialState) error {
	if j.Control != control {
		return ChapterIssue("任务已被其他窗口修改，请刷新核对")
	}
	switch action {
	case "pause":
		if j.State != "running" && j.State != "queued" {
			return ChapterIssue("当前任务无法暂停")
		}
		j.State, j.Reason = "paused", "手动暂停"
	case "resume":
		if !slices.Contains([]string{"paused", "waiting", "failed"}, j.State) || !j.Current(m) {
			return ChapterIssue("资料版本已变化或任务无法继续，请重新预览")
		}
		j.State, j.Reason = "queued", ""
	case "priority":
		if j.State == "ready" {
			return ChapterIssue("章节已处理完成")
		}
		j.Priority = !j.Priority
	case "redo":
		if !j.Current(m) || j.State != "ready" || index < 0 || index >= len(j.Parts) || j.Parts[index].Result == nil {
			return ChapterIssue("请核对当前章节和版本")
		}
		if j.Parts[index].Reused {
			j.Reused--
		}
		j.Parts[index].Reused = false
		j.Parts[index].Result = nil
		j.Done--
		j.State, j.Reason = "queued", ""
	default:
		return ChapterIssue("未知资料任务操作")
	}
	j.Control++
	return nil
}

// Advance 接收最新资料，只计算首个缺失检查点。返回状态或空分片错误。发现换版时暂停并保留旧依据，不能把旧结果绑定新位置。
func (j *ChapterJob) Advance(m MaterialState) error {
	if j.State != "queued" && j.State != "running" {
		return ChapterIssue("当前任务未排队")
	}
	if !j.Current(m) {
		j.State, j.Reason = "waiting", "原资料或处理规则已变化，请重新预览"
		return nil
	}
	for i, p := range j.Parts {
		if p.Result != nil {
			continue
		}
		if p.Text == "" {
			return ChapterIssue("缺少章节正文")
		}
		j.Parts[i].Result = p.extract(j.Mode)
		j.Done++
		j.State = "running"
		if j.Done == j.Total {
			j.State = "ready"
		}
		return nil
	}
	return ChapterIssue("未找到待处理章节")
}
