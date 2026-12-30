// 书目核对只使用现有资料元数据。缺失另一侧的回执时禁止撤销，重复或无效关联不能因查重被悄悄改写。
package domain

import (
	"slices"
	"testing"
)

// TestMaterialMatch 接收测试上下文，无返回值。链接误判、覆盖进度、失效引用被复制或部分提交可撤销时失败。
func TestMaterialMatch(t *testing.T) {
	const a = "00000000-0000-4000-8000-000000000001"
	const b = "00000000-0000-4000-8000-000000000002"
	for _, pair := range [][2]string{{"https://site/doc?id=9", "https://site/doc?id=8"}, {"https://site/#/x", "https://site/#/y"}, {"https://site/A", "https://site/a"}} {
		if materialAddress(pair[0]) == materialAddress(pair[1]) {
			t.Fatal("不同内容被当作相同链接", pair)
		}
	}
	if materialAddress("https://SITE:443/video?v=20&t=42") != materialAddress("https://site/video?v=20#t=13") {
		t.Fatal("时间位置影响了文件提示")
	}
	// create 接收测试编号和标题，返回未开始学习的普通书目。非法首版数据会立即中止。
	create := func(id, title string) MaterialRevision {
		t.Helper()
		row, err := NextMaterial(nil, nil, MaterialCommand{ID: id, Material: id, Value: MaterialValue{Title: title, Source: MaterialSource{Format: "repository", Path: "src/a.go", Origin: "demo", Symbol: "Example", Edition: id}, Progress: MaterialProgress{State: "new"}}}, 1)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	left, right := create(a, "示例"), create(b, "另一版")
	right.Value.Tags = []string{"算法"}
	right.Value.Links = []MaterialLink{{Goal: "root", Node: "step"}}
	states, err := MaterialHistory([]MaterialRevision{left, right})
	if err != nil || len(FindMaterialCandidates(states)) != 1 {
		t.Fatal("跨版本定位未匹配", err)
	}
	// 导入预检与资料目录采用同一套候选依据，但从未把定位相似直接认作已导入。
	preview, err := InspectMaterials([]PublicMaterial{{Title: "第三版", Source: right.Value.Source}}, nil, states)
	if err != nil || preview.Rows[0].Status != "conflict" || len(preview.Rows[0].Matches) != 2 {
		t.Fatal(preview, err)
	}
	keep, other := states[0], states[1]
	choice := MaterialMatch{Source: b, Heads: other.Heads, Tags: true, Links: true, Remove: true}
	if _, err = choice.Plan(keep, keep.Heads, other, nil); err == nil {
		t.Fatal("允许复制失效定位")
	}
	goals := []Projection{{ID: "root", Goal: Goal{Nodes: []Node{{ID: "step"}}}}}
	if _, err := choice.Plan(keep, keep.Heads, other, goals); err == nil {
		t.Fatal("不同提交版本被当作可移除的重复项")
	}
	// 后续单独验证同一提交下的引用、进度和原子撤销，不让版次检查遮住其他失败原因。
	right.Value.Source.Edition = left.Value.Source.Edition
	states, err = MaterialHistory([]MaterialRevision{left, right})
	if err != nil {
		t.Fatal(err)
	}
	keep, other = states[0], states[1]
	used := other
	used.Value.Progress.State = "reading"
	if _, err = choice.Plan(keep, keep.Heads, used, goals); err == nil {
		t.Fatal("学习中资料被移除")
	}
	used = other
	used.Citations = []CitationState{{Card: "card"}}
	if _, err = choice.Plan(keep, keep.Heads, used, goals); err == nil {
		t.Fatal("有卡片引用仍可移除")
	}
	rows, err := choice.Plan(keep, keep.Heads, other, goals)
	if err != nil || len(rows) != 2 || !slices.Equal(rows[0].Value.Links, right.Value.Links) || rows[0].Value.Source != left.Value.Source {
		t.Fatal(rows, err)
	}
	for i := range rows {
		half, err := MaterialHistory([]MaterialRevision{left, right, rows[i]})
		h, pending := MaterialMatchHistory(half)
		if err != nil || !pending || len(h) > 0 && len(h[0].Undo) > 0 {
			t.Fatal("不完整记录可撤销", err, h)
		}
	}
	all := append([]MaterialRevision{left, right}, rows...)
	full, err := MaterialHistory(all)
	h, pending := MaterialMatchHistory(full)
	if err != nil || pending || len(h) != 1 || len(h[0].Undo) != 2 {
		t.Fatal("完整保护点不可撤销", h, err)
	}
	half, err := MaterialHistory(append(all, h[0].Undo[0]))
	h, pending = MaterialMatchHistory(half)
	if err != nil || !pending || h[0].Undone || len(h[0].Undo) > 0 {
		t.Fatal("部分撤销错误显示为完成", h, err)
	}
}
