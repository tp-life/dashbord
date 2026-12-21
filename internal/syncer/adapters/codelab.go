package adapters

import (
	"dashbord/internal/store"
	modcodelab "github.com/tp-life/dashbord/modules/codelab"
)

// NewCodelabAdapter delegates to standalone modules/codelab's CodelabAdapter.
func NewCodelabAdapter(st *store.Store) *modcodelab.CodelabAdapter {
	return modcodelab.NewCodelabAdapter(st.CodelabStore())
}
