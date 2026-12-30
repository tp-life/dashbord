// 不同专项可使用相同的本地操作编号。移除影响按分类与来源组重算，不能把比较摘要变成作答导出入口。
package domain

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestGrowthComparisonImpact 接收测试上下文 t（*testing.T），无返回值。构造跨页的版本、同名英语练习和同秒并发替换。
// 检查首末替补、移除后不足两条、同日替换的确认摘要以及档案移除不修改原始专业记录。泄露原文或分组错位即失败。
func TestGrowthComparisonImpact(t *testing.T) {
	now := time.Date(2026, 12, 29, 18, 0, 0, 0, time.UTC)
	input := GrowthInput{Language: []LanguageEntry{
		{ID: "word", Root: "word", Kind: "word", Word: "cache", At: now.Unix() - 200},
		{ID: "one", Root: "word", Kind: "dictation", Answer: "私有回答", At: now.Unix() - 100},
		{ID: "two", Root: "word", Kind: "dictation", Answer: "私有回答", At: now.Unix() - 1},
		{ID: "three", Root: "word", Kind: "writing", Answer: "私有回答", At: now.Unix() - 2},
	}}
	for i, id := range []string{"one", "two", "three"} {
		input.Labs = append(input.Labs, LabRevision{ID: id, Project: "word/dictation", At: now.Unix() - int64(150-i*75), Source: LabSource{Title: "cache", Files: []LabFile{{Name: "main.go", Text: "私有源码"}}}})
	}
	for i := range 45 {
		id := "other-" + string(rune('A'+i))
		input.Labs = append(input.Labs, LabRevision{ID: id, Project: id, At: now.Unix() - 50, Source: LabSource{Title: "其他版本"}})
	}
	full := input.Archive(now)
	// find 接收活动分类和原编号（string），返回完整投影中的实际记录。测试样本未出现时中止。
	find := func(kind, id string) GrowthRow {
		t.Helper()
		for _, row := range full.Rows {
			if row.Kind == kind && row.ID == id {
				return row
			}
		}
		t.Fatal("缺少档案行", kind, id)
		return GrowthRow{}
	}
	if changes := full.ComparisonImpacts([]GrowthRow{find("lab", "two"), find("language", "three")}); len(changes) != 0 {
		t.Fatal("移除中间版本或单次作答误报首末变化", changes)
	}
	selected := []GrowthRow{find("language", "two"), find("lab", "three")}
	changes := full.ComparisonImpacts(selected)
	if len(changes) != 2 || changes[0].Kind != "lab" || changes[0].After != 2 || !changes[0].LatestChanged || changes[0].FirstChanged || changes[1].Kind != "language" || changes[1].After != 1 {
		t.Fatal(changes)
	}
	raw, err := json.Marshal(changes)
	if err != nil || changes[0].Binding == "" || strings.Contains(string(raw), changes[0].Binding) || strings.Contains(string(raw), "私有") {
		t.Fatal("移除预览暴露内部数据", string(raw), err)
	}
	before, after := input.RemovalImpact(full, selected, now)
	if before.Count-after.Count != 2 || len(input.Archive(now).Rows) != before.Count || len(input.Labs) != 48 || len(input.Language) != 4 {
		t.Fatal("预览修改原记录", before, after)
	}
	input.Labs[1].ID = "replacement"
	updated := input.Archive(now).ComparisonImpacts(selected)
	if len(updated) != 2 || updated[0].Latest != changes[0].Latest || updated[0].Binding == changes[0].Binding {
		t.Fatal("同秒替换未使确认失效", updated)
	}
}
