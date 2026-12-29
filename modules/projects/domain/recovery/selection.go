// 局部恢复以项目聚合或单个计划项为边界。只决定记录身份和依赖，不接触备份载荷、传输或持久化。
package recovery

import "errors"

// Selection 的 Write 只包含用户确认写入的身份。Reuse 中的现存父项用于核对关系，不能被旧副本覆盖。
type Selection struct {
	Write      map[Key]bool
	Reuse      map[Key]bool
	External   int
	Unresolved bool
}

// Select 接收 target（目标身份）、source 和 local（已解析的两端记录），返回待写集合或身份、依赖错误。
// 来源必须能自行证明归属。即使本机碰巧存在同名父项，也不能借此修复一份不完整的来源。
func Select(target Key, source, local []Item) (Selection, error) {
	var empty Selection
	src, err := index(source)
	if err != nil {
		return empty, err
	}
	dst, err := index(local)
	if err != nil {
		return empty, err
	}
	root, ok := src[target]
	if !ok || root.Skip {
		return empty, errors.New("所选记录不在当前备份中，请重新选择")
	}
	out := Selection{Write: map[Key]bool{target: true}, Reuse: map[Key]bool{}}
	switch target.Kind {
	case "group":
		// 只恢复组本身。原项目当前引用决定归属，不能借恢复组覆盖后来分配的成员。
	case "project":
		// 单项目恢复包含所有自有计划记录。部署保留弱引用，只统计有关联的实例，不取得其他所有者的写入权限。
		for k, it := range src {
			// 缺少外部所有者时无法判断实例是否关联当前项目，不能把未知数量显示为零。
			if it.Kind == "deployment" && it.Unavailable {
				out.Unresolved = true
				continue
			}
			if it.Skip || it.Project != root.ID {
				continue
			}
			switch k.Kind {
			case "project_deletion":
				return empty, errors.New("备份中的项目与永久清理基线冲突")
			case "milestone", "task", "release_plan", "task_deletion", "milestone_deletion":
				// 同一项目的任务只能引用本次项目快照中的里程碑，不能借用未包含的本机同名记录。
				if it.Milestone != "" {
					m, exists := src[Key{"milestone", it.Milestone}]
					if !exists || m.Skip || m.Project != root.ID {
						return empty, errors.New("项目备份的任务缺少对应里程碑")
					}
				}
				out.Write[k] = true
			case "deployment":
				out.External++
			}
		}
	case "task", "milestone":
		deps := []Key{{"project", root.Project}}
		if root.Milestone != "" {
			deps = append(deps, Key{"milestone", root.Milestone})
		}
		for _, k := range deps {
			parent, ok := src[k]
			if !ok || parent.Skip || (k.Kind == "milestone" && parent.Project != root.Project) {
				return empty, errors.New("备份缺少所属项目或里程碑，或里程碑归属不一致")
			}
			// 只补齐缺失父项。单项恢复不能通过覆盖同一标识下的另一项目的里程碑，间接移动未选任务。
			if current, ok := dst[k]; ok {
				if current.Skip || (k.Kind == "milestone" && current.Project != root.Project) {
					return empty, errors.New("本机父项归属不一致，无法局部恢复")
				}
				out.Reuse[k] = true
			} else {
				out.Write[k] = true
			}
		}
	default:
		return empty, errors.New("该类型不能单独恢复")
	}
	// 局部选择会从后续比较中移除未选中的项目基线。先检查整份来源和本机已占用的身份，
	// 防止旧备份把已清理任务改绑到其他项目，或借用已清理的父项来绕过保护。
	for _, records := range [][]Item{source, local} {
		for _, proof := range records {
			// 组只作为弱引用参与单项目恢复。缺项可等待后续同步，存在永久凭证时不能重建身份或原关联。
			if !proof.Skip && proof.Kind == "group_deletion" && (out.Write[Key{"group", proof.ID}] || (target.Kind == "project" && root.Group == proof.ID)) {
				return empty, errors.New("项目组已永久清理，无法恢复原标识或关联")
			}
			if proof.Skip || proof.Kind != "project_deletion" {
				continue
			}
			parent := Key{"project", proof.ID}
			if out.Write[parent] || out.Reuse[parent] {
				return empty, errors.New("所属项目已永久清理，无法恢复原标识")
			}
			for _, key := range proof.Retired {
				if out.Write[key] || out.Reuse[key] {
					return empty, errors.New("所选记录与项目清理基线冲突，请核对来源")
				}
			}
		}
	}
	return out, nil
}

// Includes 接收 kind（实体类型）及 ids（原对象和可选副本的标识），返回是否命中本次写入或依赖范围，无错误。
// 备份中的清理基线与同标识的正文互斥，不能仅按清理记录的类型筛选而漏掉原任务或里程碑的冲突。
func (s Selection) Includes(kind string, ids ...string) bool {
	for _, id := range ids {
		if id == "" {
			continue
		}
		key := Key{Kind: kind, ID: id}
		if s.Write[key] || s.Reuse[key] {
			return true
		}
		switch kind {
		case "group", "task", "milestone", "project":
			if s.Write[Key{Kind: kind + "_deletion", ID: id}] {
				return true
			}
		}
	}
	return false
}
