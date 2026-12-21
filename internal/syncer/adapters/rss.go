package adapters

import (
	"dashbord/internal/store"
	modrss "github.com/tp-life/dashbord/modules/rss"
)

// NewRSSAdapter delegates to standalone modules/rss's RSSAdapter.
func NewRSSAdapter(st *store.Store) *modrss.RSSAdapter {
	return modrss.NewRSSAdapter(st.RSSStore())
}
