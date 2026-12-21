package adapters

import (
	"dashbord/internal/store"
	modfrp "github.com/tp-life/dashbord/modules/frp"
)

// NewFrpAdapter delegates to standalone modules/frp's FrpAdapter.
func NewFrpAdapter(st *store.Store) *modfrp.FrpAdapter {
	return modfrp.NewFrpAdapter(st.FrpStore())
}
