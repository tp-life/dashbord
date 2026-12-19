package market

import (
	"context"
	"encoding/json"
	"strings"

	"dashbord/internal/broker"
	"dashbord/internal/module"
)

// RegisterCapabilities publishes `market.note_snapshot.v1` so notes, plugins, and connectors can
// query live quote + sparkline snapshots via CapabilityBroker.
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}

	_ = b.Provide(
		"market",
		module.CapabilitySpec{
			ID:              "market.note_snapshot.v1",
			Title:           "获取标的实时报价与趋势快照",
			Description:     "按市场代码与周期返回最新价格、涨跌幅与分时/K 线序列（供笔记嵌入卡片与分析扩展使用）",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "查询股票与加密资产实时行情快照",
		},
		func(ctx context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req struct {
				Ref    string `json:"ref"`
				Period string `json:"period,omitempty"`
			}
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			return m.NoteSnapshot(ctx, strings.TrimSpace(req.Ref), strings.TrimSpace(req.Period))
		},
	)
}
