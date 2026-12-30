// 资料定位和分支回归。不同类型只接受自己的定位，不能把上一种类型留下的隐含位置带入新版本。
package domain

import "testing"

// TestMaterialSourcePositions 接收测试上下文 t，无返回值。合法位置丢失、区间倒置、本机绝对路径或混用字段时失败。
func TestMaterialSourcePositions(t *testing.T) {
	for _, source := range []MaterialSource{
		{Format: "pdf", Page: 42, Edition: "第二版"},
		{Format: "video", StartMS: 60345, EndMS: 61234, Anchor: "字幕第 61 段"},
		{Format: "audio", EndMS: 2000},
		{Format: "repository", Edition: "rev-7", Path: "cmd/main.go", Symbol: "run", Line: 10, LastLine: 18},
	} {
		if err := source.validate(); err != nil {
			t.Fatal("拒绝有效位置", source, err)
		}
	}
	for _, source := range []MaterialSource{
		{Format: "video", StartMS: 1000, EndMS: 999}, {Format: "audio", EndMS: -1}, {Format: "pdf", StartMS: 100},
		{Format: "web", Line: 4}, {Format: "snippet", Line: 20, LastLine: 17}, {Format: "book", Page: -1},
		{Format: "repository", Path: "/Users/me/key"}, {Format: "repository", Path: "../secrets"},
		{Format: "repository", Path: "C:\\repo\\main.go"}, {Format: "repository", Path: "pkg/../../local"},
	} {
		if err := source.validate(); err == nil {
			t.Fatal("错误接受定位", source)
		}
	}
}

// TestMaterialConcurrentPosition 接收测试上下文 t，无返回值。更新版本时已经核对的停点应随同一分支保留，独立标签不能触发伪冲突。
func TestMaterialConcurrentPosition(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000001"
	root := MaterialRevision{MaterialCommand: MaterialCommand{ID: id, Material: id, Value: MaterialValue{Title: "材料", Source: MaterialSource{Format: "book"}, Progress: MaterialProgress{State: "new"}}}, Seq: 1, At: 10}
	left := root
	left.ID, left.Parents, left.Seq = "00000000-0000-4000-8000-000000000002", []string{id}, 2
	right := left
	right.ID = "00000000-0000-4000-8000-000000000003"
	left.Value.Source.Edition = "修订版"
	left.Value.Progress = MaterialProgress{State: "reading", Resume: "第二节"}
	right.Value.Tags = []string{"专题"}
	states, err := MaterialHistory([]MaterialRevision{left, root, right, left})
	if err != nil || len(states) != 1 || states[0].Status != "active" || states[0].Value.Progress.Resume != "第二节" || len(states[0].Value.Tags) != 1 || len(states[0].History) != 3 {
		t.Fatal("版本和停点被拆开或重复", states, err)
	}
	right.Value.Progress.Resume = "第 9 页"
	states, err = MaterialHistory([]MaterialRevision{root, left, right})
	if err != nil || states[0].Status != "conflict" {
		t.Fatal("选择了设备时间或页码较大的停点", states, err)
	}
}
