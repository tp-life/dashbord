// 工作台可选块只在尚未配置时默认隐藏，显隐与位置均由原有布局存储负责。
package main

import (
	"reflect"
	"testing"

	"dashbord/internal/store"
	wbworkspace "github.com/tp-life/workbench/workspace"
)

// savedHomeLayout 模拟单次持久层读取。嵌入空接口让任何额外写入直接导致测试失败。
type savedHomeLayout struct {
	wbworkspace.LayoutStore
	saved store.WorkbenchLayout
}

// GetWorkbenchLayout 无参数，返回传入的布局值和空错误。额外写入由空接口阻止。
func (s savedHomeLayout) GetWorkbenchLayout() (store.WorkbenchLayout, error) { return s.saved, nil }

// TestHomeOptionalDefaults 接收测试上下文 t，无返回值。默认隐藏、恢复默认、已有显隐或侧栏设置被覆盖时失败。
func TestHomeOptionalDefaults(t *testing.T) {
	for _, tc := range []struct {
		name                string
		order, hidden, want []string
	}{
		{"空布局或恢复默认", nil, nil, []string{"tips"}},
		{"旧布局升级", []string{"today"}, []string{"today"}, []string{"today", "tips"}},
		{"显式显示", []string{"tips", "today"}, nil, nil},
		{"显式隐藏", []string{"today", "tips"}, []string{"tips"}, []string{"tips"}},
	} {
		saved := store.WorkbenchLayout{Order: tc.order, Hidden: tc.hidden}
		if len(tc.order) > 0 {
			saved.Spans = map[string]int{"today": 4}
			saved.Side = []string{"today"}
		}
		layouts := homeLayoutDefaults{LayoutStore: savedHomeLayout{saved: saved}, optional: []string{"tips"}}
		got, err := layouts.GetWorkbenchLayout()
		want := saved
		want.Hidden = tc.want
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: %v %v", tc.name, got, err)
		}
	}
}

// TestHomeOptionalLegacyEdit 接收测试上下文 t，无返回值。旧编辑只改变客户端认识的组件，丢失宽度、显隐或排序时失败。
func TestHomeOptionalLegacyEdit(t *testing.T) {
	saved := store.WorkbenchLayout{
		Order:  []string{"today", "review", "summary", "extra", "other"},
		Hidden: []string{"summary"},
		Spans:  map[string]int{"review": 4, "summary": 8, "other": 6},
		Side:   []string{"review"},
	}
	layouts := homeLayoutDefaults{LayoutStore: savedHomeLayout{saved: saved}, optional: []string{"review", "summary", "new"}}
	edit := wbworkspace.Layout{Order: []string{"other", "today"}, Hidden: []string{"other"}, Spans: map[string]int{"today": 6}}
	changed, err := layouts.completeOptional(&edit)
	want := wbworkspace.Layout{
		Order:  []string{"other", "today", "review", "summary"},
		Hidden: []string{"other", "summary", "new"},
		Spans:  map[string]int{"today": 6, "review": 4, "summary": 8},
		Side:   []string{"review"},
	}
	if !changed || err != nil || !reflect.DeepEqual(edit, want) {
		t.Fatalf("旧布局合并错误 %v %v", edit, err)
	}
}

// TestHomeOptionalExplicitEdit 接收测试上下文 t，无返回值。恢复默认和明确的调整必须原样提交，若额外访问存储则测试直接失败。
func TestHomeOptionalExplicitEdit(t *testing.T) {
	layouts := homeLayoutDefaults{optional: []string{"a", "b", "c", "d"}}
	for _, edit := range []wbworkspace.Layout{
		{},
		{Order: []string{"a", "b", "c", "d"}},
		{Order: []string{"a"}, Hidden: []string{"b"}, Side: []string{"c"}, Spans: map[string]int{"d": 4}},
	} {
		if changed, err := layouts.completeOptional(&edit); changed || err != nil {
			t.Fatalf("覆盖用户显式选择 %v %v", edit, err)
		}
	}
}
