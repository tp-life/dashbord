// Package recovery 按稳定身份比较项目备份和本机内容。只处理归属、公开摘要和数量，不依赖同步传输、数据库或凭据明文。
package recovery

import (
	"errors"
	"strings"
)

// Key 用类型和稳定标识共同确定身份，避免项目和任务恰好使用同一标识时相互覆盖。
type Key struct{ Kind, ID string }

// Item 表示一条已经由所有者验证过的记录。Public 排除凭据，Full 仅在来源含凭据且本机允许时用于比较。
type Item struct {
	Key
	Project, Milestone, Iteration, Slug, ParentTask string
	// Group 只在项目中保存，单项目恢复允许目标尚未到达。
	Group             string
	Number            int
	Public, Full      string
	Credentials, Skip bool
	// Unavailable 表示外部所有者无法核对该分区。整模块恢复必须阻止，局部恢复只可选择自有记录。
	Unavailable bool
	// Retired 只用于整批项目清理基线，核对成员时不能仅凭展示名称或现有项目归属。
	Retired []Key
}

// Row 分类型统计实际恢复范围。仅本机存在的记录保留，恢复不会依据缺项推断删除。
type Row struct {
	Label   string `json:"label"`
	Add     int    `json:"add"`
	Replace int    `json:"replace"`
	Same    int    `json:"same"`
	Keep    int    `json:"keep"`
	Skip    int    `json:"skip"`
}

// Report 是可交给确认界面的脱敏结果，不包含业务标识或可被猜测的内容摘要。
type Report struct {
	Rows                []Row    `json:"rows"`
	Blockers            []string `json:"blockers"`
	Notices             []string `json:"notices"`
	IncomingCredentials int      `json:"incoming_credentials"`
	ApplyCredentials    int      `json:"apply_credentials"`
}

// index 接收 items（来源或本机记录），返回唯一身份索引。拒绝空标识或同一身份的多份版本，避免顺序影响最终内容。
func index(items []Item) (map[Key]Item, error) {
	out := make(map[Key]Item, len(items))
	for _, it := range items {
		if _, ok := out[it.Key]; ok || it.ID == "" || it.Kind == "" {
			return nil, errors.New("项目恢复记录缺少标识或存在重复")
		}
		out[it.Key] = it
	}
	return out, nil
}

// Compare 接收 source、local（已解析的来源和本机记录）及 allow（本机授权），返回分组差异或标识、类型错误。
// 同时核对完整来源及保留本机独有项后的归属，防止历史任务借用本机父项或覆盖另一任务的编号。
func Compare(source, local []Item, allow bool) (Report, error) {
	return compare(source, local, allow, false)
}

// CompareSelection 接收 source（经过 Select 筛选的写入范围）、local（本机记录）及 allow（凭据权限）。
// 返回差异或身份错误。单项可复用已核对的本机父项，整模块恢复仍要求来源自足。
func CompareSelection(source, local []Item, allow bool) (Report, error) {
	return compare(source, local, allow, true)
}

// compare 接收来源和本机记录、凭据开关及 reuse（是否允许保留本机父项）。返回冲突和计数，未知类型或重复身份报错。
// 只在关联查询时考虑复用父项，不把它们计为即将覆盖的来源记录。
func compare(source, local []Item, allow, reuse bool) (Report, error) {
	var out Report
	src, err := index(source)
	if err != nil {
		return out, err
	}
	dst, err := index(local)
	if err != nil {
		return out, err
	}
	// parent 接收 k（关联身份），返回实际采用的父项及是否存在。缺失交给下方规则统一列出，不产生额外错误。
	parent := func(k Key) (Item, bool) {
		it, ok := src[k]
		if !ok && reuse {
			it, ok = dst[k]
		}
		return it, ok
	}
	labels := []struct{ kind, label string }{{"group", "项目组"}, {"group_deletion", "项目组清理基线"}, {"project", "项目"}, {"project_deletion", "项目清理基线"}, {"iteration", "迭代"}, {"iteration_deletion", "迭代清理基线"}, {"requirement", "需求"}, {"requirement_deletion", "需求清理基线"}, {"milestone", "里程碑"}, {"task", "任务"}, {"task_deletion", "任务清理基线"}, {"milestone_deletion", "里程碑清理基线"}, {"release_plan", "版本计划"}, {"run_profile", "运行配置版本"}, {"workflow", "工作流版本"}, {"deploy_environment", "部署环境"}, {"deployment", "部署实例"}, {"git_account", "历史账号"}}
	rows := map[string]*Row{}
	for _, l := range labels {
		rows[l.kind] = &Row{Label: l.label}
	}
	for k := range dst {
		next, ok := src[k]
		if ok && !next.Skip {
			continue
		}
		if rows[k.Kind] == nil {
			return out, errors.New("本机含未知项目类型")
		}
		rows[k.Kind].Keep++
	}
	var missing, weak, missingGroup, changedOwner, changedPlan, unavailable, deletedConflict bool
	// 在记录排序前合并两侧已永久占用的身份。恢复不能将已清理的子项移到其他项目，
	// 也不能通过同一份备份的另一条记录覆盖本机仍保留的正文。
	retired := map[Key]string{}
	for _, records := range []map[Key]Item{src, dst} {
		for _, proof := range records {
			if proof.Skip || proof.Kind != "project_deletion" {
				continue
			}
			for _, key := range proof.Retired {
				if owner := retired[key]; owner != "" && owner != proof.ID {
					deletedConflict = true
				}
				retired[key] = proof.ID
				if live, ok := src[key]; ok && !live.Skip {
					deletedConflict = true
				}
				if live, ok := dst[key]; ok && !live.Skip {
					deletedConflict = true
				}
			}
		}
	}
	for k, it := range src {
		row := rows[k.Kind]
		if row == nil {
			return out, errors.New("来源含未知项目类型")
		}
		if it.Unavailable {
			unavailable = true
			row.Skip++
			continue
		}
		if it.Skip {
			row.Skip++
			continue
		}
		old, exists := dst[k]
		// 删除事实永久占用原项目和计划项身份。旧备份不能重新创建该身份，带基线的备份也不能删除本机计划项。
		// 同时核对来源内部的互斥性，避免写入次序决定最终结果。
		switch k.Kind {
		case "group", "group_deletion", "project", "project_deletion", "task", "iteration", "requirement", "milestone", "task_deletion", "iteration_deletion", "requirement_deletion", "milestone_deletion":
			other := Key{k.Kind + "_deletion", k.ID}
			if strings.HasSuffix(k.Kind, "_deletion") {
				other.Kind = strings.TrimSuffix(k.Kind, "_deletion")
				if exists && old.Full != it.Full {
					deletedConflict = true
				}
			}
			if row, ok := src[other]; ok && !row.Skip {
				deletedConflict = true
			}
			if row, ok := dst[other]; ok && !row.Skip {
				deletedConflict = true
			}
		}
		useSecrets := allow && it.Credentials
		if it.Credentials {
			out.IncomingCredentials++
		}
		if useSecrets {
			out.ApplyCredentials++
		}
		switch {
		case !exists:
			row.Add++
		case (useSecrets && it.Full == old.Full) || (!useSecrets && it.Public == old.Public):
			row.Same++
		default:
			row.Replace++
		}
		// 任务和里程碑的项目归属不可通过恢复改写。部署只持有弱引用，缺项目时保留实例管理能力。
		if exists && (k.Kind == "iteration" || k.Kind == "requirement" || k.Kind == "task" || k.Kind == "milestone") && old.Project != it.Project {
			changedOwner = true
		}
		// 版本计划按内容确定身份。相同标识对应不同内容时，写入器也会拒绝覆盖。
		if exists && (k.Kind == "release_plan" || k.Kind == "run_profile" || k.Kind == "workflow") && old.Full != it.Full {
			changedPlan = true
		}
		if k.Kind != "project" && k.Kind != "group" && !strings.HasSuffix(k.Kind, "_deletion") {
			project, ok := parent(Key{"project", it.Project})
			if !ok || project.Skip {
				if k.Kind == "deployment" || k.Kind == "deploy_environment" {
					weak = true
				} else {
					missing = true
				}
			}
		}
		if it.Group != "" {
			key := Key{"group_deletion", it.Group}
			if d, ok := src[key]; ok && !d.Skip {
				deletedConflict = true
			}
			if d, ok := dst[key]; ok && !d.Skip {
				deletedConflict = true
			}
			// 项目和项目组允许乱序到达，组缺失时保留原标识，预览提示用户可单独补回。
			if g, ok := parent(Key{"group", it.Group}); !ok || g.Skip {
				missingGroup = true
			}
		}
		// 允许离线缺少迭代，但可解析的归属必须属于同一项目。
		if it.Iteration != "" {
			if target, ok := parent(Key{"iteration", it.Iteration}); ok && !target.Skip && target.Project != it.Project {
				missing = true
			}
		}
		if it.Milestone != "" {
			m, ok := parent(Key{"milestone", it.Milestone})
			if !ok || m.Skip || m.Project != it.Project {
				missing = true
			}
		}
	}
	// 逐条写入时，尚未更新的本机行仍占用原编号和别名。即使最终状态无重复，交换编号也可能触发自动重排。
	// 先登记全部本机占用，再叠加来源，仅允许同一个标识再次使用自己占用的位置。
	type slot struct {
		project string
		number  int
	}
	numbers := map[slot]string{}
	slugs := map[string]string{}
	var collision bool
	for _, items := range [][]Item{local, source} {
		for _, it := range items {
			if it.Skip {
				continue
			}
			switch it.Kind {
			case "task":
				pos := slot{it.Project, it.Number}
				if id := numbers[pos]; id != "" && id != it.ID {
					collision = true
				}
				numbers[pos] = it.ID
			case "project":
				if it.Slug == "" {
					continue
				}
				if id := slugs[it.Slug]; id != "" && id != it.ID {
					collision = true
				}
				slugs[it.Slug] = it.ID
			}
		}
	}
	for _, l := range labels {
		r := rows[l.kind]
		if r.Add+r.Replace+r.Same+r.Skip+r.Keep != 0 {
			out.Rows = append(out.Rows, *r)
		}
	}
	// 恢复保护不能顺带解除本机独有项目的引用。该项目未被本次来源覆盖时提前报告，避免提交时才由触发器拒绝。
	for k, it := range dst {
		if it.Group == "" || it.Skip {
			continue
		}
		if d, ok := src[Key{"group_deletion", it.Group}]; ok && !d.Skip {
			if replacement, included := src[k]; !included || replacement.Skip {
				deletedConflict = true
			}
		}
	}
	// 核对恢复后的实际图。来源中改了父级的任务也可能是某条仅本机保留记录的父项，不能只检查来源一侧。
	invalidParent, missingParent := false, false
	// 只遍历会被写入的来源行和不会被替换的本机行。跳过项不能掩盖本机已有关系。
	for side, items := range []map[Key]Item{src, dst} {
		for key, child := range items {
			if key.Kind != "task" || child.Skip || child.ParentTask == "" {
				continue
			}
			if side == 1 {
				if current, ok := src[key]; ok && !current.Skip {
					continue
				}
			}
			parentKey := Key{"task", child.ParentTask}
			target, incoming := src[parentKey]
			if !incoming || target.Skip {
				if side == 1 {
					continue
				}
				target = dst[parentKey]
			}
			if target.ID == "" || target.Skip {
				missingParent = true
				continue
			}
			if target.Project != child.Project || target.ParentTask != "" || target.ID == child.ID {
				invalidParent = true
			}
		}
	}
	if invalidParent {
		out.Blockers = append(out.Blockers, "恢复后存在跨项目或多层父子关系，请先核对父任务。")
	}
	if missingParent {
		out.Notices = append(out.Notices, "部分父任务暂不可用，将保留原标识，不会代为创建任务。")
	}
	if deletedConflict {
		out.Blockers = append(out.Blockers, "项目组、项目或计划项与永久清理基线冲突，请保留本机记录并核对来源。")
	}
	if unavailable {
		out.Blockers = append(out.Blockers, "部署模块无法核对实例。请恢复部署能力，或单独选择项目、任务或里程碑。")
	}
	if missing {
		out.Blockers = append(out.Blockers, "来源缺少所属项目或里程碑，或任务与里程碑归属不一致。")
	}
	if changedOwner {
		out.Blockers = append(out.Blockers, "同一任务或里程碑在两端属于不同项目。")
	}
	if changedPlan {
		out.Blockers = append(out.Blockers, "同一版本计划的内容不一致，不能覆盖已确认的计划。")
	}
	if collision {
		out.Blockers = append(out.Blockers, "任务编号或项目别名冲突，请先核对本机记录。")
	}
	if missingGroup {
		out.Notices = append(out.Notices, "部分项目缺少对应项目组。保留组标识并暂时显示为未分组，可单独恢复原组。")
	}
	if weak {
		out.Notices = append(out.Notices, "有部署环境或实例引用来源中未包含的项目，请另行核对关联。")
	}
	out.Notices = append(out.Notices, "保留本机独有记录和仓库目录，不启动部署、脚本或其他进程。")
	return out, nil
}
