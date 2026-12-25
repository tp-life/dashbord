package practice

import (
	"testing"
	"time"

	"dashbord/modules/practice/contract"
)

func TestResolveProblemsTextMatching(t *testing.T) {
	problems := []PracticeProblem{
		{Slug: "two-sum", FrontendID: "1", Title: "Two Sum", TitleCN: "两数之和", Difficulty: "Easy"},
		{Slug: "lru-cache", FrontendID: "146", Title: "LRU Cache", TitleCN: "LRU 缓存", Difficulty: "Medium"},
		{Slug: "trapping-rain-water", FrontendID: "42", Title: "Trapping Rain Water", TitleCN: "接雨水", Difficulty: "Hard"},
		{Slug: "best-time-to-buy-and-sell-stock", FrontendID: "121", Title: "Best Time to Buy and Sell Stock", TitleCN: "买卖股票的最佳时机", Difficulty: "Easy"},
		{Slug: "best-time-to-buy-and-sell-stock-ii", FrontendID: "122", Title: "Best Time to Buy and Sell Stock II", TitleCN: "买卖股票的最佳时机 II", Difficulty: "Medium"},
		{Slug: "subsets", FrontendID: "78", Title: "Subsets", TitleCN: "子集", Difficulty: "Medium"},
		{Slug: "merge-k-sorted-lists", FrontendID: "23", Title: "Merge k Sorted Lists", TitleCN: "合并 K 个升序链表", Difficulty: "Hard"},
	}
	idx := buildProblemResolveIndex(problems, map[string]bool{"two-sum": true})

	tests := []struct {
		name   string
		text   string
		strict bool
		want   []string
	}{
		{
			name:   "multiple Chinese titles with spacing variation",
			text:   "今日刷题：先做两数之和，再攻克 LRU缓存 和 买卖股票的最佳时机 II",
			strict: true,
			want:   []string{"two-sum", "lru-cache", "best-time-to-buy-and-sell-stock-ii"},
		},
		{
			name:   "practice source kind without explicit hint keyword",
			text:   "完成两数之和、接雨水与合并K个升序链表",
			strict: false,
			want:   []string{"two-sum", "trapping-rain-water", "merge-k-sorted-lists"},
		},
		{
			name:   "explicit LC numbers and slugs",
			text:   "复盘 LeetCode 146 和 LC#42，顺便重做 two-sum",
			strict: true,
			want:   []string{"lru-cache", "trapping-rain-water", "two-sum"},
		},
		{
			name:   "leetcode URL in generic todo",
			text:   "看下 https://leetcode.cn/problems/merge-k-sorted-lists/description/ 思路",
			strict: true,
			want:   []string{"merge-k-sorted-lists"},
		},
		{
			name:   "numbered titles in generic todo",
			text:   "今天要复习 146. LRU 缓存 和 42. 接雨水",
			strict: true,
			want:   []string{"lru-cache", "trapping-rain-water"},
		},
		{
			name:   "quoted titles in generic todo",
			text:   "把《接雨水》和「两数之和」写一遍",
			strict: true,
			want:   []string{"trapping-rain-water", "two-sum"},
		},
		{
			name:   "2-rune title bounded in practice context",
			text:   "刷题：子集、两数之和",
			strict: true,
			want:   []string{"subsets", "two-sum"},
		},
		{
			name:   "2-rune title not matched inside unrelated Chinese phrase",
			text:   "刷题：检查分子集合结构",
			strict: true,
			want:   nil,
		},
		{
			name:   "no false positives on numbers and durations",
			text:   "今天刷 2 道算法题，预计 45 分钟，目标完成 100%",
			strict: false,
			want:   nil,
		},
		{
			name:   "no false positives on unrelated todo",
			text:   "写周报：整理 3 个项目进度，14:00 开会",
			strict: true,
			want:   nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := idx.matchText(tc.text, tc.strict)
			if len(got) != len(tc.want) {
				t.Fatalf("matchText(%q, strict=%v) = %+v, want slugs %v", tc.text, tc.strict, got, tc.want)
			}
			for i, w := range tc.want {
				if got[i].Slug != w {
					t.Errorf("match[%d].Slug = %q, want %q", i, got[i].Slug, w)
				}
			}
		})
	}

	// Verify DoneToday propagation.
	m := idx.matchText("刷两数之和和接雨水", false)
	if len(m) != 2 || !m[0].DoneToday || m[1].DoneToday {
		t.Fatalf("unexpected DoneToday flags: %+v", m)
	}
	_ = time.Now()
	_ = contract.ProblemMatch{}
}
