package market

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/tp-life/workbench/broker"

	"dashbord/modules/market/contract"
)

// RegisterCapabilities publishes `market.note_snapshot.v1` and `market.watchlist.v1` so notes,
// plugins, and external connectors query live quote snapshots and watchlists via CapabilityBroker.
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}
	m.contributeCalendar(b)
	man := m.Manifest()

	_ = contract.NoteSnapshotV1.Provide(b, contract.ModuleID, man.MustCapability(contract.NoteSnapshotV1.ID),
		func(ctx context.Context, _ broker.Caller, req contract.SnapshotReq) (contract.Snapshot, error) {
			return m.exportNoteSnapshot(ctx, strings.TrimSpace(req.Ref), strings.TrimSpace(req.Period))
		})

	_ = b.Provide(
		"market",
		man.MustCapability("market.watchlist.v1"),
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

func (m *Module) exportNoteSnapshot(ctx context.Context, rawRef, period string) (contract.Snapshot, error) {
	s, err := m.NoteSnapshot(ctx, rawRef, period)
	if err != nil {
		return contract.Snapshot{}, err
	}
	return contract.Snapshot{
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
