package github

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// RegisterCapabilities publishes GitHub's cached inbox summary and Star repository search
// capabilities (`github.inbox_summary.v1`, `github.stars_search.v1`) without exposing PAT tokens.
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}
	m.provideLegacyRestore(b)

	_ = b.Provide(
		"github",
		module.CapabilitySpec{
			ID:              "github.inbox_summary.v1",
			Title:           "读取 GitHub 动态收件箱快照",
			Description:     "返回已缓存的未读通知、待 Review PR、关注仓库 Issue 与新版本发布动态（绝不暴露 GitHub Token）",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "读取 GitHub 通知、PR 与版本动态摘要",
		},
		func(_ context.Context, _ broker.Caller, _ json.RawMessage) (any, error) {
			return m.cachedInbox(), nil
		},
	)

	_ = b.Provide(
		"github",
		module.CapabilitySpec{
			ID:              "github.stars_search.v1",
			Title:           "检索 GitHub Star 仓库与个人标签备注",
			Description:     "按关键词、编程语言、自定义标签或关注更新状态筛选已缓存的 Star 仓库与个人批注",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "检索 GitHub Star 列表及自定义标签备注",
		},
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req struct {
				Query       string `json:"query,omitempty"`
				Language    string `json:"language,omitempty"`
				Tag         string `json:"tag,omitempty"`
				WatchedOnly bool   `json:"watched_only,omitempty"`
				Limit       int    `json:"limit,omitempty"`
			}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &req); err != nil {
					return nil, err
				}
			}
			limit := req.Limit
			if limit <= 0 {
				limit = 50
			}
			if limit > 200 {
				limit = 200
			}
			stars, err := m.Store.ListGitHubStars()
			if err != nil {
				return nil, err
			}
			metas, err := m.Store.ListGitHubStarMeta()
			if err != nil {
				return nil, err
			}
			metaByID := make(map[int64]GitHubStarMeta, len(metas))
			for _, mt := range metas {
				metaByID[mt.RepoID] = mt
			}

			q := strings.ToLower(strings.TrimSpace(req.Query))
			lang := strings.ToLower(strings.TrimSpace(req.Language))
			tag := strings.ToLower(strings.TrimSpace(req.Tag))

			type starItem struct {
				GitHubStar
				UserTags []string `json:"user_tags,omitempty"`
				UserNote string   `json:"user_note,omitempty"`
				Watch    bool     `json:"watch,omitempty"`
			}
			out := make([]starItem, 0, limit)
			for _, s := range stars {
				mt := metaByID[s.RepoID]
				if req.WatchedOnly && !mt.Watch {
					continue
				}
				if lang != "" && strings.ToLower(strings.TrimSpace(s.Language)) != lang {
					continue
				}
				if tag != "" {
					matchedTag := false
					for _, ut := range mt.Tags {
						if strings.ToLower(strings.TrimSpace(ut)) == tag {
							matchedTag = true
							break
						}
					}
					if !matchedTag {
						continue
					}
				}
				if q != "" {
					hit := strings.Contains(strings.ToLower(s.FullName), q) ||
						strings.Contains(strings.ToLower(s.Description), q) ||
						strings.Contains(strings.ToLower(mt.Note), q)
					if !hit {
						for _, tp := range s.Topics {
							if strings.Contains(strings.ToLower(tp), q) {
								hit = true
								break
							}
						}
					}
					if !hit {
						continue
					}
				}
				out = append(out, starItem{
					GitHubStar: s,
					UserTags:   mt.Tags,
					UserNote:   mt.Note,
					Watch:      mt.Watch,
				})
				if len(out) >= limit {
					break
				}
			}
			return map[string]any{"items": out}, nil
		},
	)
}
