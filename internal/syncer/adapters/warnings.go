package adapters

import (
	"dashbord/internal/store"
	modwarnings "github.com/tp-life/dashbord/modules/warnings"
)

// NewWarningsAdapter delegates to standalone modules/warnings' WarningsAdapter.
func NewWarningsAdapter(st *store.Store) *modwarnings.WarningsAdapter {
	return modwarnings.NewWarningsAdapter(st.WarningsStore())
}
