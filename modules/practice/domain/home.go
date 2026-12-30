// 工作台只投影学习事实，不拥有目标、掌握证据或活动。每项都可从当前学习库重建，无需同步或备份副本。
package domain

import (
	"cmp"
	"slices"
	"time"
)

// HomeGoal 仅携带路线入口和有效进度。跳过数独立显示，绝不计作完成或掌握。
type HomeGoal struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Deadline string `json:"deadline,omitempty"`
	Done     int    `json:"done"`
	Skipped  int    `json:"skipped"`
	Total    int    `json:"total"`
	Next     string `json:"next,omitempty"`
	Learning bool   `json:"learning"`
}

// HomeGoals 接收目标投影及有序学习事件，返回可继续的目标列表，无副作用或外部错误。
// 已开始的步骤优先于未学步骤，已跳过、前置未达成、暂停、回收以及需核对分支的目标或节点不派发。
func HomeGoals(goals []Projection, history []StudyEvent) []HomeGoal {
	progress := RouteProgress(goals, history)
	rows := []HomeGoal{}
	for _, p := range goals {
		if p.Goal.Status != "active" || len(p.Conflicts) > 0 {
			continue
		}
		row := HomeGoal{ID: p.ID, Title: p.Goal.Title, Deadline: p.Goal.Deadline, Total: len(p.Goal.Nodes)}
		for _, node := range p.Goal.Nodes {
			switch progress[p.ID][node.ID].State {
			case "done":
				row.Done++
			case "skipped":
				row.Skipped++
			case "learning":
				if !row.Learning {
					row.Next = node.Title
					row.Learning = true
				}
			case "ready":
				if row.Next == "" {
					row.Next = node.Title
				}
			}
		}
		rows = append(rows, row)
	}
	// 按进行中、待开始、待核对验收排序。没有期限排在同组末尾，最后用目标号固定同一天跨设备显示顺序。
	slices.SortFunc(rows, compareHomeGoal)
	return rows
}

// compareHomeGoal 接收两条工作台目标，返回排序先后关系，负值表示前一条优先。只比较已验证的日期文本，无错误。
func compareHomeGoal(a, b HomeGoal) int {
	if a.Learning != b.Learning {
		if a.Learning {
			return -1
		}
		return 1
	}
	if (a.Next == "") != (b.Next == "") {
		if a.Next != "" {
			return -1
		}
		return 1
	}
	if (a.Deadline == "") != (b.Deadline == "") {
		if a.Deadline != "" {
			return -1
		}
		return 1
	}
	return cmp.Or(cmp.Compare(a.Deadline, b.Deadline), cmp.Compare(a.ID, b.ID))
}

// HomeConcept 表示一个场景中的回顾提示。只公开该目标使用的名称，避免从归档目标带出别名和资料位置。
type HomeConcept struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Scene string `json:"scene"`
	Step  string `json:"step"`
	Level int    `json:"level"`
}

// HomeConcepts 接收读事务内生成的图谱及目标快照，返回最多五项回忆提示，无外部错误。
// 只从已开始、已完成或已有证据的可用路线选择。知识合并保留原证据归属，不把旧概念分数挪到新概念。
func (graph KnowledgeMap) HomeConcepts(goals []Projection) []HomeConcept {
	names := map[[2]string]string{}
	for _, g := range goals {
		if g.Goal.Status != "active" || len(g.Conflicts) > 0 {
			continue
		}
		for _, node := range g.Goal.Nodes {
			names[[2]string{g.ID, node.ID}] = node.Concept
		}
	}
	seen := map[[2]string]bool{}
	rows := []HomeConcept{}
	for _, point := range graph.Points {
		if graph.Redirects[point.ID] != "" {
			continue
		}
		for _, use := range point.Uses {
			name := names[[2]string{use.Goal, use.Node}]
			key := [2]string{point.ID, use.Scene}
			if name == "" || seen[key] || use.State == "skipped" || use.State == "blocked" || use.State == "ready" && use.Level == 0 {
				continue
			}
			seen[key] = true
			rows = append(rows, HomeConcept{ID: point.ID, Name: name, Scene: use.Scene, Step: use.Step, Level: use.Level})
		}
	}
	// 优先复述缺少证据的知识点。相同知识点在不同学科独立评价，不以其他场景的高分覆盖当前提示。
	slices.SortFunc(rows, compareHomeConcept)
	return rows[:min(len(rows), 5)]
}

// compareHomeConcept 接收同一快照的两个场景提示，返回按证据等级、概念号、场景升序的比较值，无错误。
func compareHomeConcept(a, b HomeConcept) int {
	return cmp.Or(cmp.Compare(a.Level, b.Level), cmp.Compare(a.ID, b.ID), cmp.Compare(a.Scene, b.Scene))
}

// HomeDay 是单个规划日的活动总数，不带来源、作答正文、累计激励或档案操作标识。
type HomeDay struct {
	Date  string `json:"date"`
	Count int    `json:"count"`
}

// HomeDays 接收规划时区下的当前时刻及可见活动计数，返回从九周前的周一到今天的日历，无错误。
// 按当地日历递增而非每次增加二十四小时，夏令时切换不漏日。未来日期不绘制为空白学习日。
func HomeDays(now time.Time, days map[string]int) []HomeDay {
	n := 63 + (int(now.Weekday())+6)%7
	rows := make([]HomeDay, 0, n+1)
	for i := n; i >= 0; i-- {
		day := now.AddDate(0, 0, -i).Format(time.DateOnly)
		rows = append(rows, HomeDay{Date: day, Count: days[day]})
	}
	return rows
}
