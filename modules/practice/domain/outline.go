// 学习路线目录是目标修订中的值对象，阶段、章节和步骤均有稳定标识。
// 随 practice 既有 goal 和 revision 实体同步与恢复，目录索引、进度汇总和筛选状态可重建，不另存偏好。
package domain

import (
	"cmp"
	"errors"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"
)

// RouteStage 只承载阶段名称与身份。列表下标决定展示顺序，不参与步骤身份、前置关系和成绩计算。
type RouteStage struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// RouteChapter 用阶段编号而非名称关联父级。章节跨阶段移动时所含步骤、知识点和已记录的学习会话均不变。
type RouteChapter struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Stage string `json:"stage"`
}

// validateOutline 无参数，返回目录重复、越界和悬空引用错误。旧目标没有目录时所有步骤都是未分组，禁止按步骤名猜测层级。
func (g Goal) validateOutline() error {
	if len(g.Stages) > 200 || len(g.Chapters) > 200 {
		return errors.New("每条路线最多设置 200 个阶段和 200 个章节")
	}
	ids := map[string]bool{}
	for _, n := range g.Nodes {
		ids[n.ID] = true
	}
	stages, chapters := map[string]bool{}, map[string]bool{}
	// register 接收目录标识和标题，返回格式错误。跨层级也保持标识唯一，报告范围和历史导航不会发生歧义。
	register := func(id, title string) error {
		if id == "" || len(id) > 128 || strings.TrimSpace(id) != id || ids[id] {
			return errors.New("阶段、章节和步骤需要互不重复的有效标识")
		}
		if strings.TrimSpace(title) == "" || utf8.RuneCountInString(title) > 120 {
			return errors.New("阶段和章节名称需填写 1 至 120 字")
		}
		ids[id] = true
		return nil
	}
	for _, s := range g.Stages {
		if err := register(s.ID, s.Title); err != nil {
			return err
		}
		stages[s.ID] = true
	}
	for _, c := range g.Chapters {
		if err := register(c.ID, c.Title); err != nil {
			return err
		}
		if !stages[c.Stage] {
			return errors.New("章节「" + c.Title + "」所属阶段不存在")
		}
		chapters[c.ID] = true
	}
	for _, n := range g.Nodes {
		if n.Chapter != "" && !chapters[n.Chapter] {
			return errors.New("步骤「" + n.Title + "」所属章节不存在，请重新选择")
		}
	}
	return nil
}

// OrderedNodes 无参数，按阶段、章内顺序返回节点列表，未分组的放在最后。同章步骤保持原顺序，历史数据不重排、不写回。
func (g Goal) OrderedNodes() []Node {
	if len(g.Chapters) == 0 {
		return slices.Clone(g.Nodes)
	}
	rank := map[string]int{}
	for _, s := range g.Stages {
		for _, c := range g.Chapters {
			if c.Stage == s.ID {
				rank[c.ID] = len(rank)
			}
		}
	}
	rank[""] = len(rank)
	out := slices.Clone(g.Nodes)
	// 同章比较返回相等，稳定排序使用户的上下移动只在本章生效。
	slices.SortStableFunc(out, func(a, b Node) int { return cmp.Compare(rank[a.Chapter], rank[b.Chapter]) })
	return out
}

// mergeRows 接收当前、基线、修订三份有序列表，标识提取函数 key、字段合并函数 apply 和冲突标记。
// 返回新列表，绝不原地排序历史。删除与编辑同一记录或两端互相矛盾的顺序变更交给用户裁决。
func mergeRows[T any](current, before, after []T, key func(T) string, apply func(*T, T, T, *bool), conflict *bool) []T {
	if reflect.DeepEqual(before, after) {
		return current
	}
	if reflect.DeepEqual(current, before) {
		return after
	}
	// split 接收一份已校验的有序值列表，返回标识顺序和按标识索引的副本，不产生外部错误。
	split := func(rows []T) ([]string, map[string]T) {
		ids := make([]string, 0, len(rows))
		index := map[string]T{}
		for _, row := range rows {
			id := key(row)
			ids = append(ids, id)
			index[id] = row
		}
		return ids, index
	}
	order, local := split(current)
	oldOrder, old := split(before)
	nextOrder, next := split(after)
	// 独立插入不应互相覆盖。对同一空隙按稳定编号合并，两端都改了原记录次序时仍保留冲突分支。
	if !slices.Equal(order, oldOrder) && !slices.Equal(nextOrder, oldOrder) && !slices.Equal(order, nextOrder) {
		var ok bool
		if order, ok = mergeInsertions(order, oldOrder, nextOrder); !ok {
			*conflict = true
			return current
		}
	} else {
		mergeValue(&order, oldOrder, nextOrder, conflict)
	}
	for id, b := range old {
		c, kept := local[id]
		v, edited := next[id]
		if !edited && kept && !reflect.DeepEqual(b, c) || !kept && edited && !reflect.DeepEqual(b, v) {
			*conflict = true
		}
	}
	var result []T
	for _, id := range order {
		c, kept := local[id]
		b, existing := old[id]
		v, edited := next[id]
		if !kept {
			c = v
		} else if !existing && edited && !reflect.DeepEqual(c, v) {
			*conflict = true
		} else if existing && edited {
			apply(&c, b, v, conflict)
		}
		result = append(result, c)
	}
	return result
}

// mergeOutline 接收基线 b、变更 v 和冲突标记，合并到当前目标副本。名称和归属可独立合并，最后还需整体验证悬空引用和依赖环。
func (g *Goal) mergeOutline(b, v Goal, conflict *bool) {
	// 各层提取自身的永久编号，不能根据名称匹配。输入为对应记录，返回字符串，无错误。
	stageID := func(s RouteStage) string { return s.ID }
	chapterID := func(c RouteChapter) string { return c.ID }
	nodeID := func(n Node) string { return n.ID }
	// 阶段合并只比较名称，顺序由 mergeRows 独立处理。参数依次为当前副本、基线、变更和冲突标记，无返回值。
	stage := func(c *RouteStage, old, next RouteStage, bad *bool) { mergeValue(&c.Title, old.Title, next.Title, bad) }
	// 章节合并允许另一端同时移动和改名，参数为当前副本、两份章节和冲突标记，无返回值。
	chapter := func(c *RouteChapter, old, next RouteChapter, bad *bool) {
		mergeValue(&c.Title, old.Title, next.Title, bad)
		mergeValue(&c.Stage, old.Stage, next.Stage, bad)
	}
	g.Stages = mergeRows(g.Stages, b.Stages, v.Stages, stageID, stage, conflict)
	g.Chapters = mergeRows(g.Chapters, b.Chapters, v.Chapters, chapterID, chapter, conflict)
	g.Nodes = mergeRows(g.Nodes, b.Nodes, v.Nodes, nodeID, mergeNode, conflict)
}

// RouteSection 是报告范围的只读索引。成员只记录节点编号，移动章节后新报告据当前修订重算，已保存报告继续保留原摘要。
type RouteSection struct {
	ID      string
	Title   string
	Members map[string]bool
}

// Sections 无参数，返回按目录顺序排列的非空阶段和章节。旧路线仍可选单步报告，不构造不存在的阶段。
func (g Goal) Sections() []RouteSection {
	var out []RouteSection
	byChapter := map[string][]string{}
	for _, n := range g.Nodes {
		byChapter[n.Chapter] = append(byChapter[n.Chapter], n.ID)
	}
	for _, s := range g.Stages {
		stage := RouteSection{ID: s.ID, Title: "阶段 · " + s.Title, Members: map[string]bool{}}
		var chapters []RouteSection
		for _, c := range g.Chapters {
			if c.Stage != s.ID || len(byChapter[c.ID]) == 0 {
				continue
			}
			chapter := RouteSection{ID: c.ID, Title: "章节 · " + s.Title + " / " + c.Title, Members: map[string]bool{}}
			for _, id := range byChapter[c.ID] {
				chapter.Members[id] = true
				stage.Members[id] = true
			}
			chapters = append(chapters, chapter)
		}
		if len(chapters) > 0 {
			out = append(out, stage)
			out = append(out, chapters...)
		}
	}
	return out
}

// mergeInsertions 接收当前、基线及远端三组有序标识，返回合并顺序和能否无歧义合并。
// 每个基线项作为左右两段的分界。若任一侧移动或删除过分界、同一新增身份被放在不同位置，则交回人工裁决。
func mergeInsertions(left, base, right []string) ([]string, bool) {
	anchors := map[string]bool{}
	for _, id := range base {
		anchors[id] = true
	}
	used := map[string]bool{}
	out := make([]string, 0, len(left)+len(right))
	for i := 0; i <= len(base); i++ {
		// 两端当前都不是分界项时按编号挑选下一个，不重排任一端内部连续新增的多个步骤。
		for len(left) > 0 && !anchors[left[0]] || len(right) > 0 && !anchors[right[0]] {
			var id string
			switch {
			case len(left) > 0 && len(right) > 0 && left[0] == right[0]:
				id, left, right = left[0], left[1:], right[1:]
			case len(right) == 0 || anchors[right[0]] || len(left) > 0 && !anchors[left[0]] && left[0] < right[0]:
				id, left = left[0], left[1:]
			default:
				id, right = right[0], right[1:]
			}
			if used[id] {
				return nil, false
			}
			used[id] = true
			out = append(out, id)
		}
		if i == len(base) {
			break
		}
		if len(left) == 0 || len(right) == 0 || left[0] != base[i] || right[0] != base[i] {
			return nil, false
		}
		out = append(out, base[i])
		left, right = left[1:], right[1:]
	}
	return out, len(left) == 0 && len(right) == 0
}
