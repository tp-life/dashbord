package practice

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/tp-life/workbench/broker"
)

// RegisterCapabilities 接收宿主能力总线 b，登记学习服务与可选日程消费关系，无返回值。未装配总线时保留独立学习。
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}
	m.provideContracts(b)
	b.DeclareConsumer(m.ID(), previewStudySlot)
	b.DeclareConsumer(m.ID(), reserveStudySlot)
	man := m.Manifest()

	_ = b.Provide(
		"practice",
		man.MustCapability("practice.today.v1"),
		func(_ context.Context, _ broker.Caller, _ json.RawMessage) (any, error) {
			now := m.now()
			plan := m.buildTodayPlan(now)
			dueProbs, dueCards := m.countDue(now)
			// 直接复用同一计划的连续天数，避免重复读取外部活动和两次统计跨越午夜。
			streak := plan.Streak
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
		man.MustCapability("practice.create_card.v1"),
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
