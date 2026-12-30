// 算法专题的迁移练习独立于演示数据。题目首次开卷时随原有训练事件保存，无需模型、代码执行器或额外同步实体。
package domain

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

// AlgorithmPool 公开固定题号、本机未开卷号和独立首练统计。题面、提示、答案和解析严格按原训练的阶段披露。
type AlgorithmPool struct {
	Key         string   `json:"key"`
	Name        string   `json:"name"`
	Items       []string `json:"items"`
	Fresh       []string `json:"fresh"`
	Completed   int      `json:"completed"`
	Independent int      `json:"independent"`
	// 只返回已交卷且符合独立首练条件的作答号。客户端据此定位首练并选择口述题，无须从自评或题名猜测。
	Proofs []string `json:"proofs,omitempty"`
}

// algorithmSet 是内置版本的私有定义，题号与题目逐一固定，调整显示顺序不应改变历史题义。
type algorithmSet struct {
	key, name string
	questions []DrillEvent
}

// algorithmSets 无参数，返回全新的内置题及身份。内容变更必须发布新题号，不能重用已随历史试卷同步的编号。
func algorithmSets() []algorithmSet {
	// blank 接收固定后缀、题干、整数答案、提示与解析，返回不可变首版。使用固定时间使离线双端首次开卷的题目摘要一致。
	blank := func(suffix, prompt, key, hint, reason string) DrillEvent {
		q := Exercise{Kind: "blank", Prompt: prompt, Key: key, Hint: hint, Reason: reason}
		return DrillEvent{DrillCommand: DrillCommand{ID: "1dc593be-6bc3-445a-904b-4b6d3181" + suffix, Action: "exercise", Exercise: &q}, At: 1767225600, Seq: 1}
	}
	return []algorithmSet{
		{"dp", "动态规划", []DrillEvent{
			blank("0101", "巡检七个相邻站点的收益依次为 5、1、1、6、3、2、8。不能连续选相邻站点，最多获得多少收益？", "19", "比较选末站与不选末站的最佳前缀。", "各前缀最大收益为 5、5、6、11、11、13、19。选择第 1、4、7 站。"),
			blank("0102", "有 4 个连续时段，净收益为 -5、-2、-8、-1。不能连续两个时段开机，也允许完全不开机。最大净收益是多少？", "0", "空前缀代表一个合法方案。", "放弃每个负收益时段都不会变差，所有前缀的最优值都为零。"),
			blank("0103", "三段实验必须至少执行一段，不能执行相邻段。净收益为 -6、-3、-4。最大净收益是多少？", "-3", "题目改变了空方案的合法性。", "单选中间段收益最高。唯一可选的双段组合为第一和第三段，收益为 -10，不能返回空方案的零。"),
		}},
		{"binary", "二分查找", []DrillEvent{
			blank("0201", "有序日志时间为 [1, 3, 3, 3, 8, 10]。下标从 0 开始，第一条时间不小于 3 的日志下标是多少？", "1", "遇到相等值仍要寻找更靠左的可行位置。", "第 0 项小于 3，第 1 项首次达到 3。"),
			blank("0202", "分档上限为 [2, 4, 7, 7]，从 0 编号。查找首个大于等于 9 的档位，如不存在返回档位数。应返回多少？", "4", "检查右端点是否能取数组长度。", "四个值都小于目标，半开区间在下标 4 处收缩为空。"),
			blank("0203", "事件时间为 [2, 2, 4, 7, 7, 9, 11]。用两个二分边界计算时间在闭区间 [2, 7] 内的事件数。", "5", "右端要找第一个严格大于上限的下标。", "首个不小于 2 的下标为 0，首个大于 7 的下标为 5，差值为 5。"),
		}},
		{"window", "滑动窗口", []DrillEvent{
			blank("0301", "每小时新增订单数为 [4, 1, 5, 6, 2, 3]，连续三个小时最多新增多少单？", "13", "每次右移时减去刚移出的值。", "四个窗口的总数依次为 10、12、13、11。"),
			blank("0302", "净流量依次是 [-6, -2, -4, -5]。必须保留连续两个时段，最大合计净流量是多少？", "-6", "不能采用空窗口。", "三个合法窗口的和为 -8、-6、-9，初值不能设为零。"),
			blank("0303", "某传感器读数为 [1, 4, 2, 5, 0, 3]。连续三次的和不小于 7 的窗口共有几个？允许重叠。", "4", "相等也要计入，每次只移动一个位置。", "窗口和为 7、11、7、8，四个都满足阈值。"),
		}},
		{"sort", "插入排序", []DrillEvent{
			blank("0401", "升序插入排序处理 [2, 5, 9, 3]。把末项 3 插入已排好序的前缀时，有几个前缀元素需要右移？", "2", "只移动严格大于待插入值的元素。", "9 和 5 依次右移，3 插在 2 与 5 之间。"),
			blank("0402", "稳定升序插入排序处理 [1, 3, 3, 8, 3]。把最后的 3 插入前缀后，它的新下标是多少？从 0 开始。", "3", "相同键之间应保持原顺序。", "只移动 8，原有两个 3 位于下标 1 和 2，新来的 3 位于下标 3。"),
			blank("0403", "用直接插入排序把 [4, 3, 2, 1] 升序排列。只统计前缀元素右移，完整排序共右移多少次？", "6", "每个新元素都小于整个已排序前缀。", "插入 3、2、1 各需右移 1、2、3 次，总共 6 次。"),
		}},
		{"bfs", "图的广度优先搜索", []DrillEvent{
			blank("0501", "无向网络的边为 A-B、A-C、B-D、D-E、C-E，每条边需 1 秒。从 A 到 E 最少需要几秒？", "2", "按距起点的边数逐层扩展。", "从 A 经 C 到 E 只需两条边，A 与 E 不直接相邻。"),
			blank("0502", "单向通路为 A→B、C→B、C→D、D→A。从 A 到 D 的最少边数是多少？不可达填 -1。", "-1", "入边不能当成出边使用。", "从 A 只能到 B，B 没有出边，队列清空仍未到达 D。"),
			blank("0503", "无向边为 A-B、A-C、B-D、C-D、D-E、C-F。从 A 出发，最短距离恰好为 2 的不同顶点有几个？", "2", "同一顶点首次入队时即标记。", "距离为 1 的是 B 和 C，距离为 2 的是 D 和 F。D 通过两条路径到达也只能计一次。"),
		}},
		{"list", "链表双指针", []DrillEvent{
			blank("0601", "无环单链表从头到尾为 9→4→8→2→1，慢指针和快指针从头同时出发，每轮分别走一、两步。快指针不能再走两步时，慢指针所指的值是多少？", "8", "只有快指针能完整走两步时才移动。", "两轮后快指针到达尾节点，慢指针指向第三个节点 8。"),
			blank("0602", "链表 7→8→9→3→4→5 有两个中间节点。若要求返回前一个中间节点，应返回哪个值？", "9", "从 0 开始时，目标下标为长度减一再整除二。", "中间两个值是 9 和 3，取前者为 9。"),
			blank("0603", "长度为 8 的无环链表，快指针从第二个节点出发，慢指针从第一个出发。只要快指针和它的下一节点非空，就同时走两步和一步。停下时慢指针的下标是多少？从 0 编号。", "3", "快指针的起始下标是 1。", "快指针依次位于 1、3、5、7，慢指针共走三步。"),
		}},
		{"tree", "二叉树路径", []DrillEvent{
			blank("0701", "完全二叉树按层序存放 [4, 8, 3, -2, 1, 9, 2]。从根到某个叶子，路径上节点值之和最大是多少？", "16", "根只能选择一个子树延伸，不能同时走两边。", "四条路径的和依次为 10、13、16、9，最佳路径为 4→3→9。"),
			blank("0702", "根节点值 -3，左孩子 -6，右孩子 -4，两个孩子都是叶子。必须从根走到叶子，最大路径和是多少？", "-7", "不能将空路径当成候选。", "两条路径分别得 -9 和 -7，不能在根提前结束。"),
			blank("0703", "完全二叉树层序为 [1, 6, -3, -2]。要求从根走到叶子，最大路径和是多少？", "5", "节点 6 只有左孩子，不能直接结束。", "路径 1→6→-2 合计 5，路径 1→-3 合计 -2。"),
		}},
	}
}

// DrillSeeds 无参数，返回全部保留的内置题号与首版，供写入、导入去重、远端合入统一校验。返回值可安全修改。
func DrillSeeds() []DrillEvent {
	all := ChannelQuestions()
	for _, set := range algorithmSets() {
		all = append(all, set.questions...)
	}
	return all
}

// AlgorithmPools 接收报告时刻 now（time.Time），返回本机可选题与已交卷的首练依据，无外部错误。题目在开卷时落库，即使未交卷、只看过题面也不能再当作陌生题。
// 离线另一端可能同时开卷，因此不以未见状态推断独立掌握；乱序同步未齐时禁止开启。
func (b DrillBoard) AlgorithmPools(now time.Time) []AlgorithmPool {
	// 只认最早开卷的会话及其首份提交。重练、提示后答对和复测均不补记为首次独立通过。
	// 双端离线并发开卷或同一作答分叉时以时间、稳定编号排序，保证回放与恢复不受消息到达次序影响。
	first := make(map[string]DrillEvent)
	for _, event := range b.Events {
		if event.Action != "start" || event.Set == nil {
			continue
		}
		for _, id := range event.Set.Items {
			prev, ok := first[id]
			if !ok || event.At < prev.At || event.At == prev.At && event.ID < prev.ID {
				first[id] = event
			}
		}
	}
	answers := make(map[string]*Submission)
	for _, row := range b.Attempts {
		id := row.Question.ID
		if row.Session != first[id].ID || row.Status == "future" {
			continue
		}
		prev := answers[id]
		if prev == nil || row.At < prev.At || row.At == prev.At && row.ID < prev.ID {
			answers[id] = row
		}
	}
	// 必须先确定首份作答，随后再核对交卷。前缀分叉时，不能因为另一条分支先交卷就跳过较早的失败。
	submitted := b.Submitted(now.Unix())
	var pools []AlgorithmPool
	for _, set := range algorithmSets() {
		pool := AlgorithmPool{Key: set.key, Name: set.name, Fresh: []string{}}
		for _, q := range set.questions {
			pool.Items = append(pool.Items, q.ID)
			if a := answers[q.ID]; a != nil && submitted[a.ID] != nil && !a.Diagnostic && !b.Incomplete {
				pool.Completed++
				// 参考答案、辅助、不确定和超时均不能形成迁移依据。后续复测仍可解决错题，但不追补首练通过。
				if a.Status == "passed" && !a.Previewed && !a.Retest && a.Help == 0 && !a.Unsure && !a.Overtime && (a.Grade == "good" || a.Grade == "easy") {
					pool.Proofs = append(pool.Proofs, a.ID)
					pool.Independent = len(pool.Proofs)
				}
			}
			if _, seen := b.Events[q.ID]; !seen && !b.Incomplete {
				pool.Fresh = append(pool.Fresh, q.ID)
			}
		}
		pools = append(pools, pool)
	}
	return pools
}

// CheckPattern 接收专题键、开卷命令与当前时间，返回考试限制、版本变化或题序错误。只核对用户所见题号，不静默替换。
func (b DrillBoard) CheckPattern(key string, cmd DrillCommand, now time.Time) error {
	if err := b.CheckTopicAccess(now); err != nil {
		return err
	}
	if cmd.Action != "start" || cmd.Set == nil || cmd.Set.Spot || len(cmd.Set.Items) == 0 {
		return errors.New("请确认专题开卷内容")
	}
	if key == "weekly" {
		week := b.AlgorithmWeek(now)
		// 服务端日期跨周或试卷被换题时不能以旧预览开考。周赛为个人复盘，无排行榜、不绑定单个知识点。
		if cmd.Set.Mode != "exam" || cmd.Set.Minutes != week.Minutes || cmd.Set.Title != week.Title || cmd.Set.Scene != week.Scene || cmd.Set.Concept != "" || !slices.Equal(cmd.Set.Items, week.Items) {
			return errors.New("周赛已换期或试卷有变化，请刷新后核对")
		}
		return nil
	}
	if key == "mixed" && cmd.Set.Mode == "strict" && cmd.Set.Concept == "" && len(cmd.Set.Items) == 3 {
		// 只核对用户抽出的三个不同模式，不接受同一专题的多道题或其他题库的编号。
		count := 0
		for _, p := range b.AlgorithmPools(now) {
			if len(p.Fresh) > 0 && slices.Contains(cmd.Set.Items, p.Fresh[0]) {
				count++
			}
		}
		if count == 3 {
			return nil
		}
	}
	if cmd.Set.Mode == "strict" {
		for _, p := range b.AlgorithmPools(now) {
			if p.Key == key && len(cmd.Set.Items) <= len(p.Fresh) && slices.Equal(cmd.Set.Items, p.Fresh[:len(cmd.Set.Items)]) {
				return nil
			}
		}
	}
	return errors.New("专题题目已开卷或选择已变化，请重新核对未练题目")
}

// IsAlgorithmSeed 接收题目版本号，返回它是否属于保留的算法练习。仅按确切编号判断，未知或自建题返回假。
func IsAlgorithmSeed(id string) bool {
	for _, set := range algorithmSets() {
		for _, q := range set.questions {
			if q.ID == id {
				return true
			}
		}
	}
	return false
}

// AlgorithmWeek 接收当前时间，按统一的 UTC 周一零点返回本周四题与倒计时。仅计算题号，不写入会话，无外部错误。
// 以固定纪元和有序题库轮转。每周换起始模式，同一模式的三道题依次出现。新版本如改变题库，旧场仍按已保存题序重放。
func (b DrillBoard) AlgorithmWeek(now time.Time) DrillSet {
	year, week := now.UTC().ISOWeek()
	offset := int((now.UTC().Unix() - 4*86400) / (7 * 86400))
	if offset < 0 {
		offset = 0
	}
	sets := algorithmSets()
	paper := DrillSet{Title: fmt.Sprintf("算法周赛 · %d 年第 %02d 周", year, week), Scene: "算法周赛", Mode: "exam", Minutes: 10}
	for i := 0; i < 4; i++ {
		index := (offset + i) % len(sets)
		items := sets[index].questions
		paper.Items = append(paper.Items, items[(offset+index)%len(items)].ID)
	}
	return paper
}
