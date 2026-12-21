package practice

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/tp-life/dashbord/pkg/workbench/broker"
	"github.com/tp-life/dashbord/pkg/workbench/module"
)

// RegisterCapabilities publishes practice's daily plan summary and SM-2 flashcard creation
// capabilities (`practice.today.v1`, `practice.create_card.v1`) onto CapabilityBroker.
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}

	_ = b.Provide(
		"practice",
		module.CapabilitySpec{
			ID:              "practice.today.v1",
			Title:           "获取今日算法与知识卡复习计划",
			Description:     "返回多端确定性的今日题目清单、待复习算法题数、待复习 SM-2 卡片数与连续打卡天数",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "读取今日学习与间隔重复复习计划",
		},
		func(_ context.Context, _ broker.Caller, _ json.RawMessage) (any, error) {
			now := m.now()
			plan := m.buildTodayPlan(now)
			dueProbs, dueCards := m.countDue(now)
			streak := m.computeStreak(now)
			return map[string]any{
				"plan":         plan,
				"due_problems": dueProbs,
				"due_cards":    dueCards,
				"streak":       streak,
			}, nil
		},
	)

	_ = b.Provide(
		"practice",
		module.CapabilitySpec{
			ID:              "practice.create_card.v1",
			Title:           "新建间隔重复知识卡片",
			Description:     "向指定牌组新增问答或填空知识卡（禁止覆盖既有卡片 ID），支持记录跨模块来源引用",
			Effect:          "write",
			Visibility:      "public",
			PermissionLabel: "向知识牌组新建复习卡片",
		},
		func(_ context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
			var in PracticeCard
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			in.Front = strings.TrimSpace(in.Front)
			if in.Front == "" {
				return nil, errors.New("卡片正面内容（front）不能为空")
			}
			// Enforce append-only semantics: external callers cannot overwrite existing cards by supplying an ID.
			in.ID, in.CreatedAt, in.FieldTS = "", 0, nil
			if in.SourceKind == "" && caller.ID != "" {
				in.SourceKind = caller.ID
			}
			saved, err := m.Store.SavePracticeCard(in)
			if err != nil {
				return nil, err
			}
			m.emitChanged()
			return saved, nil
		},
	)
}
