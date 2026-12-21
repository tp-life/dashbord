package adapters

import (
	"dashbord/internal/store"
	modgithub "github.com/tp-life/dashbord/modules/github"
)

// NewGitHubAdapter delegates to standalone modules/github's GitHubAdapter.
func NewGitHubAdapter(st *store.Store) *modgithub.GitHubAdapter {
	return modgithub.NewGitHubAdapter(st.GitHubStore())
}
