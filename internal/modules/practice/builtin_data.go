package practice

import "dashbord/internal/store"

// BuiltinProblemSeed provides rich fallback metadata, starter template, samples and statement
// so the module works completely offline or when LeetCode CN rate-limits.
type BuiltinProblemSeed struct {
	Problem      store.PracticeProblem
	HTML         string
	CodeTemplate string
	Samples      []TestCase
}

// BuiltinDesignTopic is one of the 30 classic System Design interview prompts.
type BuiltinDesignTopic struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Category   string   `json:"category"`
	Difficulty string   `json:"difficulty"`
	Hints      []string `json:"hints"`
}

func BuiltinLists() []store.PracticeList {
	return []store.PracticeList{
		{
			ID:   "lc:hot100",
			Name: "LeetCode Hot 100",
			Kind: "builtin",
			Slugs: []string{
				"two-sum", "group-anagrams", "longest-consecutive-sequence", "move-zeroes",
				"container-with-most-water", "3sum", "trapping-rain-water",
				"longest-substring-without-repeating-characters", "subarray-sum-equals-k",
				"maximum-subarray", "merge-intervals", "rotate-array", "product-of-array-except-self",
				"reverse-linked-list", "linked-list-cycle", "merge-two-sorted-lists",
				"lru-cache", "binary-tree-inorder-traversal", "maximum-depth-of-binary-tree",
				"invert-binary-tree", "binary-tree-level-order-traversal", "validate-binary-search-tree",
				"lowest-common-ancestor-of-a-binary-tree", "number-of-islands", "course-schedule",
				"implement-trie-prefix-tree", "permutations", "subsets", "search-in-rotated-sorted-array",
				"valid-parentheses", "min-stack", "daily-temperatures", "kth-largest-element-in-an-array",
				"climbing-stairs", "house-robber", "coin-change", "word-break",
				"longest-increasing-subsequence", "edit-distance",
			},
		},
		{
			ID:   "lc:top150",
			Name: "面试经典 150 题",
			Kind: "builtin",
			Slugs: []string{
				"merge-sorted-array", "remove-element", "majority-element", "best-time-to-buy-and-sell-stock",
				"jump-game", "two-sum", "valid-parentheses", "merge-two-sorted-lists", "lru-cache",
				"maximum-depth-of-binary-tree", "invert-binary-tree", "binary-tree-level-order-traversal",
				"number-of-islands", "course-schedule", "implement-trie-prefix-tree", "search-in-rotated-sorted-array",
				"kth-largest-element-in-an-array", "climbing-stairs", "house-robber", "coin-change",
				"word-break", "longest-increasing-subsequence", "edit-distance", "merge-intervals",
			},
		},
		{
			ID:   "lc:lcr",
			Name: "剑指 Offer (LCR)",
			Kind: "builtin",
			Slugs: []string{
				"two-sum", "reverse-linked-list", "merge-two-sorted-lists", "min-stack",
				"maximum-subarray", "climbing-stairs", "binary-tree-level-order-traversal",
				"invert-binary-tree", "validate-binary-search-tree", "kth-largest-element-in-an-array",
				"longest-substring-without-repeating-characters", "search-in-rotated-sorted-array",
				"number-of-islands", "coin-change", "lru-cache",
			},
		},
	}
}

func BuiltinProblems() []BuiltinProblemSeed {
	return []BuiltinProblemSeed{
		{
			Problem: store.PracticeProblem{
				Slug: "two-sum", FrontendID: "1", Title: "Two Sum", TitleCN: "两数之和",
				Difficulty: "Easy", Tags: []string{"数组", "哈希表"},
				Meta: `{"name":"twoSum","params":[{"name":"nums","type":"integer[]"},{"name":"target","type":"integer"}],"return":{"type":"integer[]"}}`,
			},
			HTML:         "<p>给定一个整数数组 <code>nums</code> 和一个整数目标值 <code>target</code>，请你在该数组中找出 <strong>和为目标值 target</strong> 的那两个整数，并返回它们的数组下标。</p><pre><strong>输入：</strong>nums = [2,7,11,15], target = 9\n<strong>输出：</strong>[0,1]</pre>",
			CodeTemplate: "func twoSum(nums []int, target int) []int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[2,7,11,15]\n9", Expected: "[0,1]"},
				{Name: "示例 2", Input: "[3,2,4]\n6", Expected: "[1,2]"},
				{Name: "示例 3", Input: "[3,3]\n6", Expected: "[0,1]"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "longest-substring-without-repeating-characters", FrontendID: "3", Title: "Longest Substring Without Repeating Characters", TitleCN: "无重复字符的最长子串",
				Difficulty: "Medium", Tags: []string{"哈希表", "字符串", "滑动窗口"},
				Meta: `{"name":"lengthOfLongestSubstring","params":[{"name":"s","type":"string"}],"return":{"type":"integer"}}`,
			},
			HTML:         "<p>给定一个字符串 <code>s</code>，请你找出其中不含有重复字符的 <strong>最长子串</strong> 的长度。</p>",
			CodeTemplate: "func lengthOfLongestSubstring(s string) int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "\"abcabcbb\"", Expected: "3"},
				{Name: "示例 2", Input: "\"bbbbb\"", Expected: "1"},
				{Name: "示例 3", Input: "\"pwwkew\"", Expected: "3"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "container-with-most-water", FrontendID: "11", Title: "Container With Most Water", TitleCN: "盛最多水的容器",
				Difficulty: "Medium", Tags: []string{"数组", "双指针", "贪心"},
				Meta: `{"name":"maxArea","params":[{"name":"height","type":"integer[]"}],"return":{"type":"integer"}}`,
			},
			HTML:         "<p>给定一个长度为 <code>n</code> 的整数数组 <code>height</code>。找出其中的两条线，使得它们与 x 轴共同构成的容器可以容纳最多的水。</p>",
			CodeTemplate: "func maxArea(height []int) int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[1,8,6,2,5,4,8,3,7]", Expected: "49"},
				{Name: "示例 2", Input: "[1,1]", Expected: "1"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "3sum", FrontendID: "15", Title: "3Sum", TitleCN: "三数之和",
				Difficulty: "Medium", Tags: []string{"数组", "双指针", "排序"},
				Meta: `{"name":"threeSum","params":[{"name":"nums","type":"integer[]"}],"return":{"type":"list<list<integer>>"}}`,
			},
			HTML:         "<p>给你一个整数数组 <code>nums</code>，判断是否存在三元组 <code>[nums[i], nums[j], nums[k]]</code> 满足三数之和为 0，返回所有不重复的三元组。</p>",
			CodeTemplate: "func threeSum(nums []int) [][]int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[-1,0,1,2,-1,-4]", Expected: "[[-1,-1,2],[-1,0,1]]"},
				{Name: "示例 2", Input: "[0,1,1]", Expected: "[]"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "valid-parentheses", FrontendID: "20", Title: "Valid Parentheses", TitleCN: "有效的括号",
				Difficulty: "Easy", Tags: []string{"栈", "字符串"},
				Meta: `{"name":"isValid","params":[{"name":"s","type":"string"}],"return":{"type":"boolean"}}`,
			},
			HTML:         "<p>给定一个只包括 <code>'('</code>，<code>')'</code>，<code>'{'</code>，<code>'}'</code>，<code>'['</code>，<code>']'</code> 的字符串 <code>s</code>，判断字符串是否有效。</p>",
			CodeTemplate: "func isValid(s string) bool {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "\"()\"", Expected: "true"},
				{Name: "示例 2", Input: "\"()[]{}\"", Expected: "true"},
				{Name: "示例 3", Input: "\"(]\"", Expected: "false"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "merge-two-sorted-lists", FrontendID: "21", Title: "Merge Two Sorted Lists", TitleCN: "合并两个有序链表",
				Difficulty: "Easy", Tags: []string{"链表", "递归"},
				Meta: `{"name":"mergeTwoLists","params":[{"name":"list1","type":"ListNode"},{"name":"list2","type":"ListNode"}],"return":{"type":"ListNode"}}`,
			},
			HTML:         "<p>将两个升序链表合并为一个新的 <strong>升序</strong> 链表并返回。</p>",
			CodeTemplate: "/**\n * Definition for singly-linked list.\n * type ListNode struct {\n *     Val int\n *     Next *ListNode\n * }\n */\nfunc mergeTwoLists(list1 *ListNode, list2 *ListNode) *ListNode {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[1,2,4]\n[1,3,4]", Expected: "[1,1,2,3,4,4]"},
				{Name: "示例 2", Input: "[]\n[]", Expected: "[]"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "search-in-rotated-sorted-array", FrontendID: "33", Title: "Search in Rotated Sorted Array", TitleCN: "搜索旋转排序数组",
				Difficulty: "Medium", Tags: []string{"数组", "二分查找"},
				Meta: `{"name":"search","params":[{"name":"nums","type":"integer[]"},{"name":"target","type":"integer"}],"return":{"type":"integer"}}`,
			},
			HTML:         "<p>给你旋转后的升序数组 <code>nums</code> 和整数 <code>target</code>，请设计时间复杂度为 <code>O(log n)</code> 的算法搜索目标值下标。</p>",
			CodeTemplate: "func search(nums []int, target int) int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[4,5,6,7,0,1,2]\n0", Expected: "4"},
				{Name: "示例 2", Input: "[4,5,6,7,0,1,2]\n3", Expected: "-1"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "trapping-rain-water", FrontendID: "42", Title: "Trapping Rain Water", TitleCN: "接雨水",
				Difficulty: "Hard", Tags: []string{"栈", "数组", "双指针", "动态规划", "单调栈"},
				Meta: `{"name":"trap","params":[{"name":"height","type":"integer[]"}],"return":{"type":"integer"}}`,
			},
			HTML:         "<p>给定 <code>n</code> 个非负整数表示每个宽度为 1 的柱子的高度图，计算按此排列的柱子下雨之后能接多少雨水。</p>",
			CodeTemplate: "func trap(height []int) int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[0,1,0,2,1,0,1,3,2,1,2,1]", Expected: "6"},
				{Name: "示例 2", Input: "[4,2,0,3,2,5]", Expected: "9"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "permutations", FrontendID: "46", Title: "Permutations", TitleCN: "全排列",
				Difficulty: "Medium", Tags: []string{"数组", "回溯"},
				Meta: `{"name":"permute","params":[{"name":"nums","type":"integer[]"}],"return":{"type":"list<list<integer>>"}}`,
			},
			HTML:         "<p>给定一个不含重复数字的数组 <code>nums</code>，返回其所有可能的全排列。</p>",
			CodeTemplate: "func permute(nums []int) [][]int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[1,2,3]", Expected: "[[1,2,3],[1,3,2],[2,1,3],[2,3,1],[3,1,2],[3,2,1]]"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "group-anagrams", FrontendID: "49", Title: "Group Anagrams", TitleCN: "字母异位词分组",
				Difficulty: "Medium", Tags: []string{"数组", "哈希表", "字符串", "排序"},
				Meta: `{"name":"groupAnagrams","params":[{"name":"strs","type":"string[]"}],"return":{"type":"list<list<string>>"}}`,
			},
			HTML:         "<p>给你一个字符串数组，请你将字母异位词组合在一起。</p>",
			CodeTemplate: "func groupAnagrams(strs []string) [][]string {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[\"eat\",\"tea\",\"tan\",\"ate\",\"nat\",\"bat\"]", Expected: "[[\"bat\"],[\"nat\",\"tan\"],[\"ate\",\"eat\",\"tea\"]]"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "maximum-subarray", FrontendID: "53", Title: "Maximum Subarray", TitleCN: "最大子数组和",
				Difficulty: "Medium", Tags: []string{"数组", "分治", "动态规划"},
				Meta: `{"name":"maxSubArray","params":[{"name":"nums","type":"integer[]"}],"return":{"type":"integer"}}`,
			},
			HTML:         "<p>给你一个整数数组 <code>nums</code>，请你找出一个具有最大和的连续子数组，返回其最大和。</p>",
			CodeTemplate: "func maxSubArray(nums []int) int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[-2,1,-3,4,-1,2,1,-5,4]", Expected: "6"},
				{Name: "示例 2", Input: "[1]", Expected: "1"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "jump-game", FrontendID: "55", Title: "Jump Game", TitleCN: "跳跃游戏",
				Difficulty: "Medium", Tags: []string{"贪心", "数组", "动态规划"},
				Meta: `{"name":"canJump","params":[{"name":"nums","type":"integer[]"}],"return":{"type":"boolean"}}`,
			},
			HTML:         "<p>给你一个非负整数数组 <code>nums</code>，判断你是否能够到达最后一个下标。</p>",
			CodeTemplate: "func canJump(nums []int) bool {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[2,3,1,1,4]", Expected: "true"},
				{Name: "示例 2", Input: "[3,2,1,0,4]", Expected: "false"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "merge-intervals", FrontendID: "56", Title: "Merge Intervals", TitleCN: "合并区间",
				Difficulty: "Medium", Tags: []string{"数组", "排序"},
				Meta: `{"name":"merge","params":[{"name":"intervals","type":"integer[][]"}],"return":{"type":"integer[][]"}}`,
			},
			HTML:         "<p>以数组 <code>intervals</code> 表示若干个区间的集合，合并所有重叠的区间。</p>",
			CodeTemplate: "func merge(intervals [][]int) [][]int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[[1,3],[2,6],[8,10],[15,18]]", Expected: "[[1,6],[8,10],[15,18]]"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "climbing-stairs", FrontendID: "70", Title: "Climbing Stairs", TitleCN: "爬楼梯",
				Difficulty: "Easy", Tags: []string{"动态规划", "记忆化搜索"},
				Meta: `{"name":"climbStairs","params":[{"name":"n","type":"integer"}],"return":{"type":"integer"}}`,
			},
			HTML:         "<p>假设你正在爬楼梯。需要 <code>n</code> 阶你才能到达楼顶。每次你可以爬 1 或 2 个台阶。有多少种不同的方法可以爬到楼顶？</p>",
			CodeTemplate: "func climbStairs(n int) int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "2", Expected: "2"},
				{Name: "示例 2", Input: "3", Expected: "3"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "edit-distance", FrontendID: "72", Title: "Edit Distance", TitleCN: "编辑距离",
				Difficulty: "Medium", Tags: []string{"字符串", "动态规划"},
				Meta: `{"name":"minDistance","params":[{"name":"word1","type":"string"},{"name":"word2","type":"string"}],"return":{"type":"integer"}}`,
			},
			HTML:         "<p>给你两个单词 <code>word1</code> 和 <code>word2</code>，请返回将 <code>word1</code> 转换成 <code>word2</code> 所使用的最少操作数（插入、删除、替换）。</p>",
			CodeTemplate: "func minDistance(word1 string, word2 string) int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "\"horse\"\n\"ros\"", Expected: "3"},
				{Name: "示例 2", Input: "\"intention\"\n\"execution\"", Expected: "5"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "subsets", FrontendID: "78", Title: "Subsets", TitleCN: "子集",
				Difficulty: "Medium", Tags: []string{"位运算", "数组", "回溯"},
				Meta: `{"name":"subsets","params":[{"name":"nums","type":"integer[]"}],"return":{"type":"list<list<integer>>"}}`,
			},
			HTML:         "<p>给你一个整数数组 <code>nums</code>，数组中的元素互不相同。返回该数组所有可能的子集（幂集）。</p>",
			CodeTemplate: "func subsets(nums []int) [][]int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[1,2,3]", Expected: "[[],[1],[2],[1,2],[3],[1,3],[2,3],[1,2,3]]"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "binary-tree-inorder-traversal", FrontendID: "94", Title: "Binary Tree Inorder Traversal", TitleCN: "二叉树的中序遍历",
				Difficulty: "Easy", Tags: []string{"栈", "树", "二叉树", "深度优先搜索"},
				Meta: `{"name":"inorderTraversal","params":[{"name":"root","type":"TreeNode"}],"return":{"type":"list<integer>"}}`,
			},
			HTML:         "<p>给定一个二叉树的根节点 <code>root</code>，返回它的 <strong>中序</strong> 遍历。</p>",
			CodeTemplate: "/**\n * Definition for a binary tree node.\n * type TreeNode struct {\n *     Val int\n *     Left *TreeNode\n *     Right *TreeNode\n * }\n */\nfunc inorderTraversal(root *TreeNode) []int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[1,null,2,3]", Expected: "[1,3,2]"},
				{Name: "示例 2", Input: "[]", Expected: "[]"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "validate-binary-search-tree", FrontendID: "98", Title: "Validate Binary Search Tree", TitleCN: "验证二叉搜索树",
				Difficulty: "Medium", Tags: []string{"树", "深度优先搜索", "二叉搜索树", "二叉树"},
				Meta: `{"name":"isValidBST","params":[{"name":"root","type":"TreeNode"}],"return":{"type":"boolean"}}`,
			},
			HTML:         "<p>给你一个二叉树的根节点 <code>root</code>，判断其是否是一个有效的二叉搜索树。</p>",
			CodeTemplate: "func isValidBST(root *TreeNode) bool {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[2,1,3]", Expected: "true"},
				{Name: "示例 2", Input: "[5,1,4,null,null,3,6]", Expected: "false"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "binary-tree-level-order-traversal", FrontendID: "102", Title: "Binary Tree Level Order Traversal", TitleCN: "二叉树的层序遍历",
				Difficulty: "Medium", Tags: []string{"树", "广度优先搜索", "二叉树"},
				Meta: `{"name":"levelOrder","params":[{"name":"root","type":"TreeNode"}],"return":{"type":"list<list<integer>>"}}`,
			},
			HTML:         "<p>给你二叉树的根节点 <code>root</code>，返回其节点值的 <strong>层序遍历</strong>。</p>",
			CodeTemplate: "func levelOrder(root *TreeNode) [][]int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[3,9,20,null,null,15,7]", Expected: "[[3],[9,20],[15,7]]"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "maximum-depth-of-binary-tree", FrontendID: "104", Title: "Maximum Depth of Binary Tree", TitleCN: "二叉树的最大深度",
				Difficulty: "Easy", Tags: []string{"树", "深度优先搜索", "广度优先搜索", "二叉树"},
				Meta: `{"name":"maxDepth","params":[{"name":"root","type":"TreeNode"}],"return":{"type":"integer"}}`,
			},
			HTML:         "<p>给定一个二叉树 <code>root</code>，返回其最大深度。</p>",
			CodeTemplate: "func maxDepth(root *TreeNode) int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[3,9,20,null,null,15,7]", Expected: "3"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "best-time-to-buy-and-sell-stock", FrontendID: "121", Title: "Best Time to Buy and Sell Stock", TitleCN: "买卖股票的最佳时机",
				Difficulty: "Easy", Tags: []string{"数组", "动态规划"},
				Meta: `{"name":"maxProfit","params":[{"name":"prices","type":"integer[]"}],"return":{"type":"integer"}}`,
			},
			HTML:         "<p>给定一个数组 <code>prices</code>，它的第 i 个元素表示一支给定股票第 i 天的价格。你只能选择某一天买入并选择未来某一天卖出，计算最大利润。</p>",
			CodeTemplate: "func maxProfit(prices []int) int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[7,1,5,3,6,4]", Expected: "5"},
				{Name: "示例 2", Input: "[7,6,4,3,1]", Expected: "0"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "longest-consecutive-sequence", FrontendID: "128", Title: "Longest Consecutive Sequence", TitleCN: "最长连续序列",
				Difficulty: "Medium", Tags: []string{"并查集", "数组", "哈希表"},
				Meta: `{"name":"longestConsecutive","params":[{"name":"nums","type":"integer[]"}],"return":{"type":"integer"}}`,
			},
			HTML:         "<p>给定一个未排序的整数数组 <code>nums</code>，找出数字连续的最长序列长度，要求时间复杂度 O(n)。</p>",
			CodeTemplate: "func longestConsecutive(nums []int) int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[100,4,200,1,3,2]", Expected: "4"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "word-break", FrontendID: "139", Title: "Word Break", TitleCN: "单词拆分",
				Difficulty: "Medium", Tags: []string{"字典树", "记忆化搜索", "哈希表", "字符串", "动态规划"},
				Meta: `{"name":"wordBreak","params":[{"name":"s","type":"string"},{"name":"wordDict","type":"list<string>"}],"return":{"type":"boolean"}}`,
			},
			HTML:         "<p>给你一个字符串 <code>s</code> 和一个字符串列表 <code>wordDict</code> 作为字典。请你判断是否可以利用字典中出现的单词拼接出 <code>s</code>。</p>",
			CodeTemplate: "func wordBreak(s string, wordDict []string) bool {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "\"leetcode\"\n[\"leet\",\"code\"]", Expected: "true"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "lru-cache", FrontendID: "146", Title: "LRU Cache", TitleCN: "LRU 缓存",
				Difficulty: "Medium", Tags: []string{"设计", "哈希表", "链表", "双向链表"},
				Meta: `{"classname":"LRUCache","constructor":{"params":[{"name":"capacity","type":"integer"}]},"methods":[{"name":"get","params":[{"name":"key","type":"integer"}],"return":{"type":"integer"}},{"name":"put","params":[{"name":"key","type":"integer"},{"name":"value","type":"integer"}],"return":{"type":"void"}}],"systemdesign":true}`,
			},
			HTML:         "<p>请你设计并实现一个满足 <strong>LRU (最近最少使用) 缓存</strong> 约束的数据结构。函数 <code>get</code> 和 <code>put</code> 必须以 <code>O(1)</code> 的平均时间复杂度运行。</p>",
			CodeTemplate: "type LRUCache struct {\n    \n}\n\nfunc Constructor(capacity int) LRUCache {\n    \n}\n\nfunc (this *LRUCache) Get(key int) int {\n    \n}\n\nfunc (this *LRUCache) Put(key int, value int) {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[\"LRUCache\",\"put\",\"put\",\"get\",\"put\",\"get\",\"put\",\"get\",\"get\",\"get\"]\n[[2],[1,1],[2,2],[1],[3,3],[2],[4,4],[1],[3],[4]]", Expected: "[null,null,null,1,null,-1,null,-1,3,4]"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "min-stack", FrontendID: "155", Title: "Min Stack", TitleCN: "最小栈",
				Difficulty: "Medium", Tags: []string{"栈", "设计"},
				Meta: `{"classname":"MinStack","constructor":{"params":[]},"methods":[{"name":"push","params":[{"name":"val","type":"integer"}],"return":{"type":"void"}},{"name":"pop","params":[],"return":{"type":"void"}},{"name":"top","params":[],"return":{"type":"integer"}},{"name":"getMin","params":[],"return":{"type":"integer"}}],"systemdesign":true}`,
			},
			HTML:         "<p>设计一个支持 <code>push</code>、<code>pop</code>、<code>top</code> 操作，并能在常数时间内检索到最小元素的栈。</p>",
			CodeTemplate: "type MinStack struct {\n    \n}\n\nfunc Constructor() MinStack {\n    \n}\n\nfunc (this *MinStack) Push(val int) {\n    \n}\n\nfunc (this *MinStack) Pop() {\n    \n}\n\nfunc (this *MinStack) Top() int {\n    \n}\n\nfunc (this *MinStack) GetMin() int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[\"MinStack\",\"push\",\"push\",\"push\",\"getMin\",\"pop\",\"top\",\"getMin\"]\n[[],[-2],[0],[-3],[],[],[],[]]", Expected: "[null,null,null,null,-3,null,0,-2]"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "majority-element", FrontendID: "169", Title: "Majority Element", TitleCN: "多数元素",
				Difficulty: "Easy", Tags: []string{"数组", "哈希表", "分治", "计数"},
				Meta: `{"name":"majorityElement","params":[{"name":"nums","type":"integer[]"}],"return":{"type":"integer"}}`,
			},
			HTML:         "<p>给定一个大小为 <code>n</code> 的数组 <code>nums</code>，返回其中的多数元素（出现次数大于 ⌊n/2⌋）。</p>",
			CodeTemplate: "func majorityElement(nums []int) int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[3,2,3]", Expected: "3"},
				{Name: "示例 2", Input: "[2,2,1,1,1,2,2]", Expected: "2"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "house-robber", FrontendID: "198", Title: "House Robber", TitleCN: "打家劫舍",
				Difficulty: "Medium", Tags: []string{"数组", "动态规划"},
				Meta: `{"name":"rob","params":[{"name":"nums","type":"integer[]"}],"return":{"type":"integer"}}`,
			},
			HTML:         "<p>相邻的房屋装有相互连通的防盗系统，给定代表每个房屋存放金额的非负整数数组，计算不触动警报装置的情况下一夜之内能偷窃到的最高金额。</p>",
			CodeTemplate: "func rob(nums []int) int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[1,2,3,1]", Expected: "4"},
				{Name: "示例 2", Input: "[2,7,9,3,1]", Expected: "12"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "number-of-islands", FrontendID: "200", Title: "Number of Islands", TitleCN: "岛屿数量",
				Difficulty: "Medium", Tags: []string{"深度优先搜索", "广度优先搜索", "并查集", "数组", "矩阵"},
				Meta: `{"name":"numIslands","params":[{"name":"grid","type":"character[][]"}],"return":{"type":"integer"}}`,
			},
			HTML:         "<p>给你一个由 <code>'1'</code>（陆地）和 <code>'0'</code>（水）组成的二维网格，请你计算网格中岛屿的数量。</p>",
			CodeTemplate: "func numIslands(grid [][]byte) int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[[\"1\",\"1\",\"1\",\"1\",\"0\"],[\"1\",\"1\",\"0\",\"1\",\"0\"],[\"1\",\"1\",\"0\",\"0\",\"0\"],[\"0\",\"0\",\"0\",\"0\",\"0\"]]", Expected: "1"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "reverse-linked-list", FrontendID: "206", Title: "Reverse Linked List", TitleCN: "反转链表",
				Difficulty: "Easy", Tags: []string{"链表", "递归"},
				Meta: `{"name":"reverseList","params":[{"name":"head","type":"ListNode"}],"return":{"type":"ListNode"}}`,
			},
			HTML:         "<p>给你单链表的头节点 <code>head</code>，请你反转链表，并返回反转后的链表。</p>",
			CodeTemplate: "/**\n * Definition for singly-linked list.\n * type ListNode struct {\n *     Val int\n *     Next *ListNode\n * }\n */\nfunc reverseList(head *ListNode) *ListNode {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[1,2,3,4,5]", Expected: "[5,4,3,2,1]"},
				{Name: "示例 2", Input: "[1,2]", Expected: "[2,1]"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "course-schedule", FrontendID: "207", Title: "Course Schedule", TitleCN: "课程表",
				Difficulty: "Medium", Tags: []string{"深度优先搜索", "广度优先搜索", "图", "拓扑排序"},
				Meta: `{"name":"canFinish","params":[{"name":"numCourses","type":"integer"},{"name":"prerequisites","type":"integer[][]"}],"return":{"type":"boolean"}}`,
			},
			HTML:         "<p>你这个学期必须选修 <code>numCourses</code> 门课程，先修课程按数组 <code>prerequisites</code> 给出，判断是否可能完成所有课程的学习。</p>",
			CodeTemplate: "func canFinish(numCourses int, prerequisites [][]int) bool {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "2\n[[1,0]]", Expected: "true"},
				{Name: "示例 2", Input: "2\n[[1,0],[0,1]]", Expected: "false"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "implement-trie-prefix-tree", FrontendID: "208", Title: "Implement Trie (Prefix Tree)", TitleCN: "实现 Trie (前缀树)",
				Difficulty: "Medium", Tags: []string{"设计", "字典树", "哈希表", "字符串"},
				Meta: `{"classname":"Trie","constructor":{"params":[]},"methods":[{"name":"insert","params":[{"name":"word","type":"string"}],"return":{"type":"void"}},{"name":"search","params":[{"name":"word","type":"string"}],"return":{"type":"boolean"}},{"name":"startsWith","params":[{"name":"prefix","type":"string"}],"return":{"type":"boolean"}}],"systemdesign":true}`,
			},
			HTML:         "<p>请你实现 <code>Trie</code> 类，支持 <code>insert</code>、<code>search</code>、<code>startsWith</code>。</p>",
			CodeTemplate: "type Trie struct {\n    \n}\n\nfunc Constructor() Trie {\n    \n}\n\nfunc (this *Trie) Insert(word string) {\n    \n}\n\nfunc (this *Trie) Search(word string) bool {\n    \n}\n\nfunc (this *Trie) StartsWith(prefix string) bool {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[\"Trie\",\"insert\",\"search\",\"search\",\"startsWith\",\"insert\",\"search\"]\n[[],[\"apple\"],[\"apple\"],[\"app\"],[\"app\"],[\"app\"],[\"app\"]]", Expected: "[null,null,true,false,true,null,true]"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "kth-largest-element-in-an-array", FrontendID: "215", Title: "Kth Largest Element in an Array", TitleCN: "数组中的第 K 个最大元素",
				Difficulty: "Medium", Tags: []string{"数组", "分治", "快速选择", "排序", "堆"},
				Meta: `{"name":"findKthLargest","params":[{"name":"nums","type":"integer[]"},{"name":"k","type":"integer"}],"return":{"type":"integer"}}`,
			},
			HTML:         "<p>给定整数数组 <code>nums</code> 和整数 <code>k</code>，请返回数组中第 <code>k</code> 个最大的元素。</p>",
			CodeTemplate: "func findKthLargest(nums []int, k int) int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[3,2,1,5,6,4]\n2", Expected: "5"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "invert-binary-tree", FrontendID: "226", Title: "Invert Binary Tree", TitleCN: "翻转二叉树",
				Difficulty: "Easy", Tags: []string{"树", "深度优先搜索", "广度优先搜索", "二叉树"},
				Meta: `{"name":"invertTree","params":[{"name":"root","type":"TreeNode"}],"return":{"type":"TreeNode"}}`,
			},
			HTML:         "<p>给你一棵二叉树的根节点 <code>root</code>，翻转这棵二叉树，并返回其根节点。</p>",
			CodeTemplate: "func invertTree(root *TreeNode) *TreeNode {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[4,2,7,1,3,6,9]", Expected: "[4,7,2,9,6,3,1]"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "product-of-array-except-self", FrontendID: "238", Title: "Product of Array Except Self", TitleCN: "除自身以外数组的乘积",
				Difficulty: "Medium", Tags: []string{"数组", "前缀和"},
				Meta: `{"name":"productExceptSelf","params":[{"name":"nums","type":"integer[]"}],"return":{"type":"integer[]"}}`,
			},
			HTML:         "<p>给你一个整数数组 <code>nums</code>，返回数组 <code>answer</code>，其中 <code>answer[i]</code> 等于 <code>nums</code> 中除 <code>nums[i]</code> 之外其余各元素的乘积，不能使用除法。</p>",
			CodeTemplate: "func productExceptSelf(nums []int) []int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[1,2,3,4]", Expected: "[24,12,8,6]"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "longest-increasing-subsequence", FrontendID: "300", Title: "Longest Increasing Subsequence", TitleCN: "最长递增子序列",
				Difficulty: "Medium", Tags: []string{"数组", "二分查找", "动态规划"},
				Meta: `{"name":"lengthOfLIS","params":[{"name":"nums","type":"integer[]"}],"return":{"type":"integer"}}`,
			},
			HTML:         "<p>给你一个整数数组 <code>nums</code>，找到其中最长严格递增子序列的长度。</p>",
			CodeTemplate: "func lengthOfLIS(nums []int) int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[10,9,2,5,3,7,101,18]", Expected: "4"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "coin-change", FrontendID: "322", Title: "Coin Change", TitleCN: "零钱兑换",
				Difficulty: "Medium", Tags: []string{"广度优先搜索", "数组", "动态规划"},
				Meta: `{"name":"coinChange","params":[{"name":"coins","type":"integer[]"},{"name":"amount","type":"integer"}],"return":{"type":"integer"}}`,
			},
			HTML:         "<p>给你一个整数数组 <code>coins</code> 表示不同面额的硬币，以及一个整数 <code>amount</code> 表示总金额。计算并返回可以凑成总金额所需的最少硬币个数。</p>",
			CodeTemplate: "func coinChange(coins []int, amount int) int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[1,2,5]\n11", Expected: "3"},
				{Name: "示例 2", Input: "[2]\n3", Expected: "-1"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "subarray-sum-equals-k", FrontendID: "560", Title: "Subarray Sum Equals K", TitleCN: "和为 K 的子数组",
				Difficulty: "Medium", Tags: []string{"数组", "哈希表", "前缀和"},
				Meta: `{"name":"subarraySum","params":[{"name":"nums","type":"integer[]"},{"name":"k","type":"integer"}],"return":{"type":"integer"}}`,
			},
			HTML:         "<p>给你一个整数数组 <code>nums</code> 和一个整数 <code>k</code>，请你统计并返回该数组中和为 <code>k</code> 的子数组的个数。</p>",
			CodeTemplate: "func subarraySum(nums []int, k int) int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[1,1,1]\n2", Expected: "2"},
				{Name: "示例 2", Input: "[1,2,3]\n3", Expected: "2"},
			},
		},
		{
			Problem: store.PracticeProblem{
				Slug: "daily-temperatures", FrontendID: "739", Title: "Daily Temperatures", TitleCN: "每日温度",
				Difficulty: "Medium", Tags: []string{"栈", "数组", "单调栈"},
				Meta: `{"name":"dailyTemperatures","params":[{"name":"temperatures","type":"integer[]"}],"return":{"type":"integer[]"}}`,
			},
			HTML:         "<p>给定一个整数数组 <code>temperatures</code> 表示每天的温度，返回一个数组 <code>answer</code>，其中 <code>answer[i]</code> 是指对于第 i 天，下一个更高温度出现在几天后。</p>",
			CodeTemplate: "func dailyTemperatures(temperatures []int) []int {\n    \n}",
			Samples: []TestCase{
				{Name: "示例 1", Input: "[73,74,75,71,69,72,76,73]", Expected: "[1,1,4,2,1,1,0,0]"},
			},
		},
	}
}

// BuiltinDesignTopics returns 30 classic system design interview prompts.
func BuiltinDesignTopics() []BuiltinDesignTopic {
	return []BuiltinDesignTopic{
		{ID: "url-shortener", Title: "短链系统 (URL Shortener)", Category: "基础服务", Difficulty: "Easy", Hints: []string{"发号器/Base62", "读多写少缓存", "301 vs 302"}},
		{ID: "rate-limiter", Title: "分布式限流器 (Rate Limiter)", Category: "基础服务", Difficulty: "Medium", Hints: []string{"令牌桶/滑动窗口", "Redis Lua 原子操作", "本地+中心混合限流"}},
		{ID: "distributed-id", Title: "分布式唯一 ID 生成器 (Snowflake)", Category: "基础服务", Difficulty: "Medium", Hints: []string{"时钟回拨", "号段模式 vs Snowflake", "单调递增与趋势递增"}},
		{ID: "news-feed", Title: "社交 Feed 流 (Twitter / 微博)", Category: "社交内容", Difficulty: "Hard", Hints: []string{"推拉结合 (Fan-out)", "大V热点处理", "游标分页"}},
		{ID: "chat-im", Title: "即时通讯系统 (IM / 微信)", Category: "社交内容", Difficulty: "Hard", Hints: []string{"长连接网关", "消息可靠性与乱序", "读扩散群聊与离线推送"}},
		{ID: "flash-sale", Title: "高并发秒杀系统 (Flash Sale)", Category: "电商交易", Difficulty: "Hard", Hints: []string{"多层削峰", "防超卖与库存扣减", "热点 Key 与异步下单"}},
		{ID: "object-storage", Title: "对象存储系统 (S3 / OSS)", Category: "存储基础设施", Difficulty: "Hard", Hints: []string{"元数据与数据分离", "纠删码/多副本", "分片上传与一致性"}},
		{ID: "distributed-kv", Title: "分布式 KV 存储 (Dynamo / etcd)", Category: "存储基础设施", Difficulty: "Hard", Hints: []string{"一致性哈希/分片", "Raft vs Gossip+Quorum", "LSM-Tree 与 WAL"}},
		{ID: "message-queue", Title: "分布式消息队列 (Kafka)", Category: "中间件", Difficulty: "Hard", Hints: []string{"顺序写与零拷贝", "ISR 副本同步", "消费组重平衡与幂等"}},
		{ID: "search-autocomplete", Title: "搜索自动补全 (Typeahead)", Category: "搜索推荐", Difficulty: "Medium", Hints: []string{"Trie + TopK 缓存", "离线权重聚合", "前缀分片"}},
		{ID: "web-crawler", Title: "分布式网络爬虫", Category: "基础设施", Difficulty: "Medium", Hints: []string{"URL 去重 (BloomFilter)", "礼貌策略与优先级队列", "内容指纹去重"}},
		{ID: "notification-system", Title: "多渠道通知推送平台", Category: "基础服务", Difficulty: "Medium", Hints: []string{"优先级队列", "去重与限频", "重试与死信队列"}},
		{ID: "distributed-cache", Title: "分布式缓存系统 (Redis Cluster)", Category: "中间件", Difficulty: "Hard", Hints: []string{"哈希槽路由", "穿透/击穿/雪崩", "淘汰策略与持久化"}},
		{ID: "task-scheduler", Title: "分布式定时任务调度系统", Category: "基础设施", Difficulty: "Hard", Hints: []string{"时间轮/延迟队列", "主从选主与分片", "幂等与失败转移"}},
		{ID: "payment-system", Title: "高可靠支付与账务系统", Category: "电商交易", Difficulty: "Hard", Hints: []string{"复式记账", "幂等键与状态机", "对账与最终一致性"}},
		{ID: "video-streaming", Title: "视频点播与直播平台 (YouTube / B 站)", Category: "音视频", Difficulty: "Hard", Hints: []string{"转码流水线 (DAG)", "HLS/DASH 与 CDN", "弹幕高并发分发"}},
		{ID: "ride-hailing", Title: "网约车匹配系统 (Uber / 滴滴)", Category: "LBS", Difficulty: "Hard", Hints: []string{"GeoHash / S2 / QuadTree", "高频位置上报", "订单派单与状态机"}},
		{ID: "nearby-search", Title: "附近的人 / 门店搜索 (LBS)", Category: "LBS", Difficulty: "Medium", Hints: []string{"空间索引", "读写分离", "动态半径扩展"}},
		{ID: "metrics-monitoring", Title: "指标监控与告警系统 (Prometheus)", Category: "可观测性", Difficulty: "Hard", Hints: []string{"TSDB 压缩 (Gorilla)", "Pull vs Push", "高基数标签治理"}},
		{ID: "log-aggregation", Title: "分布式日志收集与检索 (ELK)", Category: "可观测性", Difficulty: "Medium", Hints: []string{"Agent 采集与缓冲", "倒排索引分片", "冷热数据生命周期"}},
		{ID: "google-docs", Title: "多人实时协同文档 (Google Docs)", Category: "协同工具", Difficulty: "Hard", Hints: []string{"OT vs CRDT", "操作日志与快照", "光标广播"}},
		{ID: "cloud-drive", Title: "网盘与多端文件同步 (Dropbox)", Category: "存储基础设施", Difficulty: "Hard", Hints: []string{"分块哈希与秒传", "增量同步", "冲突副本处理"}},
		{ID: "ticket-booking", Title: "票务选座与抢票系统 (12306)", Category: "电商交易", Difficulty: "Hard", Hints: []string{"区间余票模型", "分布式锁与预占超时", "热点车次隔离"}},
		{ID: "ad-click-aggregator", Title: "实时广告点击统计系统", Category: "大数据", Difficulty: "Hard", Hints: []string{"流式窗口聚合", "去重与精确一次", "热更新报表"}},
		{ID: "top-k-trending", Title: "实时热榜 / Top-K 统计系统", Category: "大数据", Difficulty: "Medium", Hints: []string{"Count-Min Sketch + 堆", "滑动时间窗口", "多级聚合"}},
		{ID: "api-gateway", Title: "高可用 API 网关", Category: "基础设施", Difficulty: "Medium", Hints: []string{"动态路由与热加载", "熔断/降级/限流", "鉴权与可观测性"}},
		{ID: "feature-flag", Title: "配置中心与灰度发布平台", Category: "基础设施", Difficulty: "Medium", Hints: []string{"长轮询/推拉结合", "分桶哈希与规则引擎", "版本回滚与本地兜底"}},
		{ID: "distributed-lock", Title: "分布式锁与租约服务", Category: "中间件", Difficulty: "Medium", Hints: []string{"Fencing Token", "租约续期 (Watchdog)", "Redlock 争议与 Raft"}},
		{ID: "online-judge", Title: "在线判题系统 (Online Judge)", Category: "基础服务", Difficulty: "Medium", Hints: []string{"容器/cgroups 隔离", "编译运行队列", "判题结果缓存"}},
		{ID: "recommendation-feed", Title: "个性化推荐系统架构", Category: "搜索推荐", Difficulty: "Hard", Hints: []string{"召回-粗排-精排-重排", "实时特征存储", "冷启动与去重"}},
	}
}
