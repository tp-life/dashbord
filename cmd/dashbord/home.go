// 工作台组合根负责装配组件声明和布局默认值，用户保存的选择由宿主偏好独立管理。
package main

import (
	"context"
	"slices"

	"dashbord/internal/connector"
	"dashbord/internal/store"

	"github.com/tp-life/workbench/module"
	wbworkspace "github.com/tp-life/workbench/workspace"
)

// homeSystemBlocks declares the host-owned workbench blocks (onboarding, alerts, external
// integrations slot, tasks, activity feed). Feature modules — and the trending/weekly widgets —
// contribute their own blocks via module.HomeContributor.
func homeSystemBlocks() []module.HomeBlockSpec {
	return []module.HomeBlockSpec{
		{ID: "getting-started", Title: "开始使用", Priority: 10, DefaultSpan: 12, Lead: true},
		{ID: "alerts", Title: "告警状态", Priority: 20, DefaultSpan: 12},
		{ID: wbworkspace.ConnectorsSlot, Title: "外部集成", Priority: 240, DefaultSpan: 4},
		{ID: "tasks", Title: "后台任务", Priority: 250, DefaultSpan: 6, DefaultSide: true},
		{ID: "activity", Title: "最近活动", Priority: 260, DefaultSpan: 6, DefaultSide: true},
	}
}

// legacyFixedHomeBlocks keep their default slot when a layout saved before the home-only widgets
// existed is upgraded (they used to be pinned widgets rather than movable module cards).
var legacyFixedHomeBlocks = []string{"schedule", "notes", "rss"}

// optionalHomeV1 由提供组件的模块声明初次隐藏的块。宿主只收集本模块已经注册的标识。
type optionalHomeV1 interface {
	module.HomeContributor
	// OptionalHomeBlocksV1 无参数，返回可选组件标识列表，纯声明不读库，无错误。
	OptionalHomeBlocksV1() []string
}

// homeLayoutDefaults 仅装饰工作台布局读取，不修改侧栏导航、偏好存储及同步载荷。
type homeLayoutDefaults struct {
	wbworkspace.LayoutStore
	optional []string
}

// GetWorkbenchLayout 无参数，返回考虑可选块的布局或底层读取错误。单次读取后在内存应用默认值，不加锁、不开启额外事务。
// 布局的 Order 包括已隐藏项，因此标识已在 Order 中时，Hidden 缺少它就表示用户已选择展示。
func (s homeLayoutDefaults) GetWorkbenchLayout() (store.WorkbenchLayout, error) {
	layout, err := s.LayoutStore.GetWorkbenchLayout()
	if err != nil {
		return layout, err
	}
	for _, id := range s.optional {
		if !slices.Contains(layout.Order, id) && !slices.Contains(layout.Hidden, id) {
			layout.Hidden = append(layout.Hidden, id)
		}
	}
	return layout, nil
}

// newHome 接收宿主存储 st、可空连接器管理器 conns 和内置模块集合 builtins，返回工作台引擎。未声明可选组件的模块使用原布局，无外部写入或错误。
func newHome(st *store.Store, conns *connector.Manager, builtins ...module.Module) *flagshipHome {
	var extras wbworkspace.ExtraSource
	if conns != nil {
		extras = conns
	}
	layouts := homeLayoutDefaults{LayoutStore: st}
	for _, m := range builtins {
		if provider, ok := m.(optionalHomeV1); ok {
			ids := provider.OptionalHomeBlocksV1()
			for _, block := range provider.HomeBlocks() {
				if slices.Contains(ids, block.ID) {
					layouts.optional = append(layouts.optional, block.ID)
				}
			}
		}
	}
	h := wbworkspace.NewHome(layouts, extras, builtins...)
	h.LegacyFixedBlocks = legacyFixedHomeBlocks
	if conns != nil {
		h.ExtraStates = func(ctx context.Context) any {
			if s := conns.States(ctx); s != nil {
				return s
			}
			return []connector.State{}
		}
	}
	return &flagshipHome{Home: h, layouts: layouts}
}
