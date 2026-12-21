package adapters

import (
	"dashbord/internal/store"
	modassets "github.com/tp-life/dashbord/modules/assets"
)

// NewAssetsAdapter delegates to standalone modules/assets' AssetsAdapter.
func NewAssetsAdapter(st *store.Store) *modassets.AssetsAdapter {
	return modassets.NewAssetsAdapter(st.AssetsStore())
}
