package collect

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"dashbord/internal/broker"
	"dashbord/internal/features"
	"dashbord/internal/module"
	"dashbord/internal/store"
)

// RegisterCapabilities publishes collect's versioned capabilities (`collect.quick_save.v1`,
// `collect.get_card.v1`, `collect.local_file.v1`) and extension slots (`collect.item.actions`).
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}

	b.RegisterSlot("collect", module.SlotSpec{
		ID:          "collect.item.actions",
		Title:       "收藏条目详情动作槽",
		Kind:        "action",
		Description: "在收藏详情与批量菜单中注入跨模块动作（如整理为笔记、发送至自定义插件）",
	})

	b.ContributeSlot("collect", module.SlotContribution{
		Target: "rss.article.actions",
		ID:     "clip-article-snapshot",
		Label:  "收入收藏夹",
		Icon:   "bookmark",
		Kind:   "action",
	})
	b.ContributeSlot("collect", module.SlotContribution{
		Target: "notes.toolbar.actions",
		ID:     "save-note-excerpt",
		Label:  "加入收藏回顾",
		Icon:   "bookmark",
		Kind:   "action",
	})

	_ = b.Provide(
		"collect",
		module.CapabilitySpec{
			ID:              "collect.quick_save.v1",
			Title:           "快速写入收藏条目",
			Description:     "将链接、精选摘录或阅读快照保存至收藏夹并自动触发多端同步与元数据补全",
			Effect:          "write",
			Visibility:      "public",
			PermissionLabel: "向收藏夹新增链接或摘录条目",
		},
		func(_ context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
			var in store.CollectItemInput
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if in.Source == "" && caller.ID != "" {
				in.Source = caller.ID
			}
			if in.Meta == nil {
				in.Meta = map[string]any{}
			}
			it, existed, err := m.st.CreateCollectItem(in)
			if err != nil {
				return nil, err
			}
			if !existed {
				m.changed("收藏: " + it.Title)
				m.kickWorker()
			}
			return map[string]any{"item": it, "existed": existed}, nil
		},
	)

	_ = b.ProvideWithLocal(
		"collect",
		module.CapabilitySpec{
			ID:              "collect.get_card.v1",
			Title:           "读取收藏条目渲染卡片",
			Description:     "按收藏 ID 返回标题、链接、备注与摘要供笔记静态发布或跨模块引用使用",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "按 ID 读取单条收藏摘要信息",
		},
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req broker.CollectCardRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			title, u, kind, note, content, src, ok := m.GetCollectForRender(strings.TrimSpace(req.ID))
			return broker.CollectCardResult{
				Title: title, URL: u, Kind: kind, Note: note, Content: content, Source: src, Found: ok,
			}, nil
		},
		func(_ context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(broker.CollectCardRequest)
			if !ok {
				return nil, errors.New("invalid CollectCardRequest")
			}
			title, u, kind, note, content, src, found := m.GetCollectForRender(strings.TrimSpace(req.ID))
			return broker.CollectCardResult{
				Title: title, URL: u, Kind: kind, Note: note, Content: content, Source: src, Found: found,
			}, nil
		},
	)

	_ = b.ProvideWithLocal(
		"collect",
		module.CapabilitySpec{
			ID:              "collect.local_file.v1",
			Title:           "定位本机已缓存收藏媒体文件",
			Description:     "供阅读与书架转写工作台按 SHA-256 寻址本机收藏音视频文件（仅限编译期模块）",
			Effect:          "read",
			Visibility:      "compiled_only",
			RequiredHostCap: features.CapFileBrowser,
		},
		nil,
		func(_ context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(broker.CollectLocalFileRequest)
			if !ok {
				return nil, errors.New("invalid CollectLocalFileRequest")
			}
			p, found := m.LocalFile(req.SHA)
			return broker.CollectLocalFileResult{Path: p, Found: found}, nil
		},
	)
}
