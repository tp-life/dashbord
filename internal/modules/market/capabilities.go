package market

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"dashbord/internal/broker"
	"dashbord/internal/module"
)

// RegisterCapabilities publishes `market.note_snapshot.v1` and `market.watchlist.v1` so notes,
// plugins, and external connectors query live quote snapshots and watchlists via CapabilityBroker.
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}

	_ = b.ProvideWithLocal(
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
			var req broker.MarketSnapshotRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			return m.exportNoteSnapshot(ctx, strings.TrimSpace(req.Ref), strings.TrimSpace(req.Period))
		},
		func(ctx context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(broker.MarketSnapshotRequest)
			if !ok {
				return nil, errors.New("invalid MarketSnapshotRequest")
			}
			return m.exportNoteSnapshot(ctx, strings.TrimSpace(req.Ref), strings.TrimSpace(req.Period))
		},
	)

	_ = b.Provide(
		"market",
		module.CapabilitySpec{
			ID:              "market.watchlist.v1",
			Title:           "读取自选标的观察列表",
			Description:     "按市场板块（cn / hk / us / crypto 或全部）返回用户自选标的代码与排序列表",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "读取自选股票与加密资产列表",
		},
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req struct {
				Board string `json:"board,omitempty"`
			}
			if len(raw) > 0 {
				_ = json.Unmarshal(raw, &req)
			}
			items, err := m.st.ListMarketWatch(strings.TrimSpace(req.Board))
			if err != nil {
				return nil, err
			}
			return map[string]any{"items": items}, nil
		},
	)
}

func (m *Module) exportNoteSnapshot(ctx context.Context, rawRef, period string) (broker.MarketSnapshotDTO, error) {
	s, err := m.NoteSnapshot(ctx, rawRef, period)
	if err != nil {
		return broker.MarketSnapshotDTO{}, err
	}
	return broker.MarketSnapshotDTO{
		Ref:       s.Ref,
		Name:      s.Name,
		Code:      s.Code,
		Exchange:  s.Exchange,
		Period:    s.Period,
		Price:     s.Price,
		Change:    s.Change,
		ChangePct: s.ChangePct,
		Time:      s.Time,
		Series:    s.Series,
		Base:      s.Base,
		UpGreen:   s.UpGreen,
	}, nil
}
