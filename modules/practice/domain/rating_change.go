// 评分更正属于原复习事件，保留不可变的首次评分，不把纠错计作新的记忆练习。
package domain

import (
	"cmp"
	"errors"
	"reflect"
	"slices"
	"strings"
)

// RatingChange 的父编号指向确认时用户看到的全部未覆盖修订。深度仅约束引用关系，不用设备时间裁决。
type RatingChange struct {
	ID      string   `json:"id"`
	Parents []string `json:"parents,omitempty"`
	Depth   int      `json:"depth"`
	Grade   string   `json:"grade"`
	Reason  string   `json:"reason"`
}

// RatingChanges 按操作号保存历史。不可用的父版本或同号异文会拒绝整个事件，不产生部分排期。
type RatingChanges []RatingChange

// Merge 接收另一端完整修订序列，返回稳定排序后的并集或格式、引用及身份冲突错误。
// 一次更正最多关联已知分支，父层级必须严格更早，禁止循环和把缺失的历史默认为已核对。
func (all RatingChanges) Merge(other RatingChanges) (RatingChanges, error) {
	byID := map[string]RatingChange{}
	var result RatingChanges
	for _, list := range []RatingChanges{all, other} {
		for _, r := range list {
			if r.ID == "" || len(r.ID) > 64 || r.Depth < 1 || len(r.Parents) > 128 || !slices.IsSorted(r.Parents) || NormalizeGrade(r.Grade) != r.Grade || strings.TrimSpace(r.Reason) == "" || len(r.Reason) > 1024 {
				return nil, errors.New("评分更正的操作号、等级、依据或父版本无效")
			}
			if len(r.Parents) == 0 {
				r.Parents = nil
			}
			if prev, ok := byID[r.ID]; ok {
				if !reflect.DeepEqual(prev, r) {
					return nil, errors.New("评分更正操作号已被其他内容使用")
				}
				continue
			}
			byID[r.ID] = r
			result = append(result, r)
		}
	}
	if len(result) > 128 {
		return nil, errors.New("单次评分更正记录过多，请核对重复提交")
	}
	for _, r := range result {
		depth := 1
		for i, parent := range r.Parents {
			p, ok := byID[parent]
			if !ok || (i > 0 && r.Parents[i-1] == parent) || p.Depth >= r.Depth {
				return nil, errors.New("评分更正的依据版本无效")
			}
			depth = max(depth, p.Depth+1)
		}
		if depth != r.Depth {
			return nil, errors.New("评分更正的版本顺序不正确")
		}
	}
	slices.SortFunc(result, func(a, b RatingChange) int {
		if a.Depth != b.Depth {
			return cmp.Compare(a.Depth, b.Depth)
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return result, nil
}

// Effective 接收原始四档自评字符串，返回用于重放的唯一等级及待核对的末端版本号，无错误。
// 两端离线给出不同更正时保留所有依据，暂用更低一档，避免凭设备时间推迟复习。用户可追加一条共同裁决。
func (all RatingChanges) Effective(original string) (string, []string) {
	covered := map[string]bool{}
	for _, r := range all {
		for _, parent := range r.Parents {
			covered[parent] = true
		}
	}
	var heads []string
	rank := map[string]int{"again": 0, "hard": 1, "good": 2, "easy": 3}
	grade := original
	for _, r := range all {
		if covered[r.ID] {
			continue
		}
		if len(heads) == 0 || rank[r.Grade] < rank[grade] {
			grade = r.Grade
		}
		heads = append(heads, r.ID)
	}
	slices.Sort(heads)
	return grade, heads
}

// Append 接收前端核对的更正与首次评分，返回新历史或过期错误。原操作重试可以确认，不能借用旧父号替其他设备裁决。
func (all RatingChanges) Append(change RatingChange, original string) (RatingChanges, error) {
	_, heads := all.Effective(original)
	if len(change.Parents) == 0 {
		change.Parents = nil
	}
	for _, old := range all {
		if reflect.DeepEqual(change, old) {
			return all, nil
		}
	}
	if !slices.Equal(change.Parents, heads) {
		return nil, errors.New("评分已在另一处更正，请重新核对各分支")
	}
	return all.Merge(RatingChanges{change})
}
