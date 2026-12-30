// 抽查资格按已交卷事实重建，不保存候选清单。开卷后题序和关联知识点随原有训练事件同步、备份。
package domain

import (
	"cmp"
	"errors"
	"slices"
)

// SpotPool 描述同一知识点和场景下独立通过的题目版本，不含正确答案、原始作答或其他用户资料。
type SpotPool struct {
	Concept string   `json:"concept"`
	Scene   string   `json:"scene"`
	Items   []string `json:"items"`
}

// SpotPools 无参数，返回可随机抽查的版本池，无存储错误。调用前已由 ResolveReviews 合并当前量表、申诉及复测结果。
// 这里的通过仅对具体题目版本有效，不代表整项知识已达到应用或精通等级。
func (b DrillBoard) SpotPools() []SpotPool {
	pools := []SpotPool{}
	if b.Incomplete {
		return pools
	}
	current := map[string]bool{}
	for _, q := range b.Catalog {
		current[q.ID] = true
	}
	// 同一版本已经在另一份未交卷的训练中时暂缓抽查，防止交叉揭晓答案。未交卷的作答不作为抽查资格依据。
	finished := map[string]bool{}
	for _, s := range b.Sessions {
		if s.Current != nil {
			for _, id := range s.Set.Items {
				delete(current, id)
			}
			continue
		}
		for _, id := range s.Results {
			finished[id] = true
		}
	}
	type candidate struct{ concept, scene, version string }
	passed := map[candidate]bool{}
	blocked := map[candidate]bool{}
	for _, s := range b.Attempts {
		if s.Diagnostic || !current[s.Question.ID] || !finished[s.ID] {
			continue
		}
		k := candidate{s.Concept, s.Scene, s.Question.ID}
		if s.Status == "passed" && s.Help == 0 && !s.Overtime && !s.Unsure {
			passed[k] = true
			continue
		}
		// 等待复核、再次失败、辅助和申诉都不能被旧通过掩盖。已经沿原失败链复测解决的记录可以保留。
		if !s.Resolved {
			blocked[k] = true
		}
	}
	groups := map[[2]string][]string{}
	for k := range passed {
		if blocked[k] {
			continue
		}
		key := [2]string{k.concept, k.scene}
		groups[key] = append(groups[key], k.version)
	}
	for k, items := range groups {
		slices.Sort(items)
		pools = append(pools, SpotPool{Concept: k[0], Scene: k[1], Items: items})
	}
	// 比较两个抽查池，按稳定标识和场景排序，避免刷新时切换用户已选择的范围。
	slices.SortFunc(pools, func(a, c SpotPool) int {
		return cmp.Or(cmp.Compare(a.Concept, c.Concept), cmp.Compare(a.Scene, c.Scene))
	})
	return pools
}

// CheckSpot 接收本机待开卷的训练设置 set，返回候选过期或范围不匹配错误。仅在新建时复核，历史抽查不能因后续失败或改版被追溯删除。
func (b DrillBoard) CheckSpot(set DrillSet) error {
	for _, pool := range b.SpotPools() {
		if pool.Concept != set.Concept || pool.Scene != set.Scene {
			continue
		}
		for _, id := range set.Items {
			if _, ok := slices.BinarySearch(pool.Items, id); !ok {
				return errors.New("抽查题目已修订、正在练习或需重新复测，请刷新后再抽取")
			}
		}
		return nil
	}
	return errors.New("该场景暂无可抽查的独立通过题目，请刷新后核对")
}
