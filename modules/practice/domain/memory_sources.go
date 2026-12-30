// 导师依据只引用学习域内可见的历史操作。统计建议随本机授权范围即时重建，不把原题、卡面或衍生结论复制到长期正文。
package domain

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// MemorySource 绑定用户核对的稳定记录和摘要版本。仅允许直接引用学习事实，不递归引用其他推断。
type MemorySource struct {
	GoalRecord
	Version string `json:"version"`
}

// SourceStamp 接收稳定来源 ref、发生秒 at、展示摘要 title、原评级 grade 及来源目标 target，返回可比对版本，无外部读取和错误。
func SourceStamp(ref GoalRecord, at int64, title, grade, target string) string {
	return stableKey("memory-source-v1", ref.Kind, ref.ID, fmt.Sprint(at), title, grade, target)
}

// validateSources 接收一个分支的来源列表，拒绝重复、无效或超过十条的引用。未同步齐的引用可保留，但不能自动取得使用权。
func validateSources(refs []MemorySource) error {
	if len(refs) > 10 {
		return errors.New("每条记忆最多关联十条学习记录")
	}
	seen := map[GoalRecord]bool{}
	for _, ref := range refs {
		if err := ref.GoalRecord.Validate(); err != nil {
			return err
		}
		if _, err := hex.DecodeString(ref.Version); err != nil || len(ref.Version) != 64 || strings.ToLower(ref.Version) != ref.Version || seen[ref.GoalRecord] {
			return errors.New("依据版本不完整或同一记录被重复选择")
		}
		seen[ref.GoalRecord] = true
	}
	return nil
}

// MemoryBasis 只在当前请求内使用。Allowed 先由本机许可过滤，Visible 仅含通过版本与来源检查的原评级。空评级的专注会话不计作独立通过。
type MemoryBasis struct {
	Allowed map[MemorySource]bool
	Visible map[MemorySource]string
}

// Rebuild 接收复核后的来源列表，返回有效来源、有依据的统计及不确定的练习建议。失去许可的记录不参与分母，无可用项时不生成推断。
func (b MemoryBasis) Rebuild(refs []MemorySource) ([]MemorySource, string) {
	var valid []MemorySource
	difficult, rated, focus := 0, 0, 0
	for _, r := range refs {
		grade, ok := b.Visible[r]
		if !ok || !b.Allowed[r] {
			continue
		}
		valid = append(valid, r)
		if r.Kind == "session" {
			focus++
			continue
		}
		switch grade {
		case "hard", "again":
			difficult++
			rated++
		case "good", "easy":
			rated++
		}
	}
	if len(valid) == 0 {
		return nil, ""
	}
	summary := fmt.Sprintf("所选记录中有 %d 次专注，%d 次有效评级，其中 %d 次困难或需重练。", focus, rated, difficult)
	// 只对明确的原评级给出训练建议。没有独立作答、辅助程度和跨日证据时，不能从评分推导出已掌握。
	switch {
	case difficult > 0:
		summary += "可优先复盘困难项，再独立重做。"
	case rated > 0:
		summary += "可换一道陌生题核对迁移能力。"
	default:
		summary += "可先闭卷复述，再核对理解。"
	}
	return valid, summary
}

// Selection 接收本机可用依据，返回选择器版本和可外发的统计片段。任何有效来源增减均使上一轮预览、追问和选择失效，旧手填记忆保持原版本。
func (m Memory) Selection(b MemoryBasis) (MemoryRef, string) {
	ref := MemoryRef{ID: m.ID, Version: m.Version()}
	if len(m.Heads) != 1 || len(m.Heads[0].Records) == 0 {
		return ref, ""
	}
	valid, note := b.Rebuild(m.Heads[0].Records)
	if len(valid) == 0 {
		return MemoryRef{}, ""
	}
	parts := []string{"memory-selection-v1", ref.Version}
	for _, r := range valid {
		parts = append(parts, r.Version)
	}
	ref.Version = stableKey(parts...)
	return ref, note
}

// RecallWithBasis 接收用户所选版本、用途、目标、禁止项、时间和当前合法依据，返回独立陈述与最小化统计，失效或范围变动时拒绝整次请求。
func (m Memory) RecallWithBasis(ref MemoryRef, purpose, goal string, banned map[string]bool, now int64, b MemoryBasis) (string, error) {
	current, note := m.Selection(b)
	if current.ID == "" || current != ref {
		return "", errors.New("记忆或依据已变化，请重新选择")
	}
	text, err := m.CheckScope(MemoryRef{ID: m.ID, Version: m.Version()}, purpose, goal, banned, now)
	if err != nil {
		return "", err
	}
	if note != "" {
		text += "\n学习记录推断（不确定）：" + note
	}
	return text, nil
}
