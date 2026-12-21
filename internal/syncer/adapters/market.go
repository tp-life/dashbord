package adapters

import (
	"dashbord/internal/store"
	modmarket "github.com/tp-life/dashbord/modules/market"
)

// NewMarketAdapter delegates to standalone modules/market's MarketAdapter.
func NewMarketAdapter(st *store.Store) *modmarket.MarketAdapter {
	return modmarket.NewMarketAdapter(st.MarketStore())
}
