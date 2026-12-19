package projects

import (
	"context"
	"encoding/json"
	"strings"

	"dashbord/internal/broker"
	"dashbord/internal/module"
)

// RegisterCapabilities publishes projects' cross-module read capabilities (`projects.list.v1`)
// onto CapabilityBroker so plugins, external connectors, and sibling modules can query managed
// project metadata without direct Go struct coupling or shell access.
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}

	b.RegisterSlot("projects", module.SlotSpec{
		ID:          "projects.detail.actions",
		Title:       "项目详情页扩展操作",
		Kind:        "action",
		Description: "在项目概览顶部工具栏注入跨模块动作（如关联笔记、触发巡检或外部连接器动作）",
	})

	_ = b.Provide(
		"projects",
		module.CapabilitySpec{
			ID:              "projects.list.v1",
			Title:           "查询受管项目目录摘要",
			Description:     "按关键词检索非归档项目的名称、类型、远端仓库标识与当前分支状态（不含凭据与本机绝对路径敏感细节）",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "读取项目列表与分支状态摘要",
		},
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var in struct {
				Query           string `json:"query"`
				IncludeArchived bool   `json:"include_archived"`
			}
			if len(raw) > 0 {
				_ = json.Unmarshal(raw, &in)
			}
			q := strings.ToLower(strings.TrimSpace(in.Query))
			list, err := m.st.ListProjects()
			if err != nil {
				return nil, err
			}
			out := make([]broker.ProjectSummaryItem, 0, len(list))
			for _, p := range list {
				if p.Archived && !in.IncludeArchived {
					continue
				}
				if q != "" && !strings.Contains(strings.ToLower(p.Name), q) && !strings.Contains(strings.ToLower(p.GithubRepo), q) {
					continue
				}
				item := broker.ProjectSummaryItem{
					ID:         p.ID,
					Name:       p.Name,
					Kind:       string(p.Kind),
					GithubRepo: p.GithubRepo,
					Branch:     p.DefaultBranch,
					Archived:   p.Archived,
				}
				if p.Git != nil {
					if p.Git.Branch != "" {
						item.Branch = p.Git.Branch
					}
					item.Dirty = p.Git.Dirty()
				}
				out = append(out, item)
			}
			return map[string]any{"projects": out}, nil
		},
	)
}
