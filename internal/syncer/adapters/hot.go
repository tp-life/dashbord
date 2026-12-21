package adapters

import (
	"dashbord/internal/store"
	modhot "github.com/tp-life/dashbord/modules/hot"
)

// NewHotAdapter delegates to standalone modules/hot's HotAdapter.
func NewHotAdapter(st *store.Store) *modhot.HotAdapter {
	return modhot.NewHotAdapter(st.HotStore())
}
