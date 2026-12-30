// 全域检索消费端只接收来源提供的版本化摘要，不依赖各来源的实现、表或协议包。
package search

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"dashbord/modules/hostkit/safetext"
	"dashbord/modules/hostkit/textkit"
)

// indexSourceV1 是检索端定义的进程内插槽，仅在宿主发现模块时装配，不提供对外 HTTP 路由。
type indexSourceV1 interface {
	// SearchIndexV1 接收上下文、关键词、必需标签、条数上限与模型使用标记，返回 JSON 数组或来源错误。
	SearchIndexV1(context.Context, string, []string, int, bool) ([]byte, error)
}

// indexEntry 只接受显示和定位所需的字段。来源、跳转目标和相关度不能由消息自行指定。
type indexEntry struct {
	Kind     string   `json:"kind"`
	ID       string   `json:"id"`
	Parent   string   `json:"parent_id"`
	Title    string   `json:"title"`
	Subtitle string   `json:"subtitle"`
	Updated  string   `json:"updated_at"`
	Tags     []string `json:"tags"`
}

// destination 接收 owner（string，宿主登记标识），按本地允许的来源和实体类型返回分组与链接。
// 无错误，未知组合及缺少父标识的子项返回空，不允许通过回复注入任意路由。
func (hit indexEntry) destination(owner string) (string, UiLink) {
	if strings.TrimSpace(hit.ID) == "" || strings.ContainsAny(hit.ID+hit.Parent, "\r\n\x00") {
		return "", UiLink{}
	}
	if (hit.Kind == "annotation" || hit.Kind == "route") && strings.TrimSpace(hit.Parent) == "" {
		return "", UiLink{}
	}
	switch owner + "/" + hit.Kind {
	case "schedule/event":
		return "日程", UiLink{Module: "schedule", Tab: "agenda", Ref: hit.ID}
	case "schedule/todo":
		return "待办", UiLink{Module: "schedule", Tab: "todos", Ref: "todo:" + hit.ID}
	case "rss/article":
		return "阅读", UiLink{Module: "rss", Ref: "article:" + hit.ID}
	case "books/book":
		return "书籍", UiLink{Module: "books", Ref: hit.ID}
	case "books/annotation":
		return "书摘划线", UiLink{Module: "books", Ref: hit.Parent}
	case "collect/item":
		return "收藏", UiLink{Module: "collect", Ref: hit.ID}
	case "assets/item":
		return "素材", UiLink{Module: "assets", Tab: "item/" + hit.ID}
	case "codelab/repo":
		return "源码仓库", UiLink{Module: "codelab", Tab: "repo:" + hit.ID, Ref: "repo:" + hit.ID}
	case "codelab/route":
		return "导读路线", UiLink{Module: "codelab", Tab: "repo:" + hit.Parent, Ref: "route:" + hit.ID}
	case "practice/card":
		return "记忆卡片", UiLink{Module: "practice", Tab: "cards", Ref: "card:" + hit.ID}
	case "practice/problem":
		return "练习题目", UiLink{Module: "practice", Tab: "problem:" + hit.ID, Ref: "problem:" + hit.ID}
	case "github/star":
		return "GitHub Star", UiLink{Module: "github", Tab: "stars", Ref: hit.ID}
	case "hot/item":
		return "热点", UiLink{Module: "hot", Ref: hit.ID}
	case "warnings/warning":
		return "自我警示", UiLink{Module: "warnings", Ref: hit.ID}
	case "frp/proxy":
		return "FRP 隧道", UiLink{Module: "network", Tab: "frp-tunnels", Ref: hit.ID}
	case "devtools/collection":
		return "调试集合", UiLink{Module: "devtools", Tab: "http", Ref: hit.ID}
	case "devtools/request":
		return "接口请求", UiLink{Module: "devtools", Tab: "http", Ref: hit.ID}
	case "local/service":
		return "本机服务", UiLink{Module: "local", Tab: "services", Ref: hit.ID}
	}
	return "", UiLink{}
}

// indexProvider 接收 owner（string，来源）和 slot（indexSourceV1，本地插槽），返回提供者，无初始化错误。
func indexProvider(owner string, slot indexSourceV1) Provider {
	var aliases []string
	for name, target := range aliasToModule {
		if target == owner && name != owner {
			aliases = append(aliases, name)
		}
	}
	slices.Sort(aliases)
	// 查询函数接收 ctx（context.Context，调用权限与超时）和 q（SearchQuery），返回归一化结果或脱敏错误。
	// 每个来源独占一份标签切片，避免并发查询时修改其他来源的过滤条件。
	return funcProvider{id: owner, aliases: aliases, fn: func(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
		limit := perModLimit(q)
		if limit < 1 || !ModuleVisible(ctx, owner) {
			return nil, nil
		}
		raw, err := slot.SearchIndexV1(ctx, q.Term, slices.Clone(q.Tags), limit, q.ForAI)
		if err != nil {
			return nil, err
		}
		var entries []indexEntry
		if len(raw) > 2<<20 || json.Unmarshal(raw, &entries) != nil || entries == nil || len(entries) > limit {
			return nil, errors.New("检索来源响应无效")
		}
		out := make([]SearchHit, 0, len(entries))
		for _, entry := range entries {
			category, link := entry.destination(owner)
			if category == "" || !textkit.ContainsAll(entry.Tags, q.Tags) {
				continue
			}
			if q.ForAI {
				// 模型检索只接收经脱敏的显示文本。先处理整段，再限制预览长度，避免截断凭据标志。
				entry.Title = safetext.Clean(entry.Title)
				entry.Subtitle = safetext.Clean(entry.Subtitle)
				for i, tag := range entry.Tags {
					entry.Tags[i] = safetext.Clean(tag)
				}
			}
			title := textkit.Preview(entry.Title, 200)
			if title == "" {
				title = "无标题"
			}
			sub := textkit.Preview(entry.Subtitle, 200)
			out = append(out, SearchHit{Entity: EntityRef{Module: owner, Type: entry.Kind, ID: entry.ID},
				Title: title, Subtitle: sub, Tags: entry.Tags, Category: category, Link: link, UpdatedAt: entry.Updated,
				Score: scoreText(q.Term, title, sub)})
		}
		return out, ctx.Err()
	}}
}
