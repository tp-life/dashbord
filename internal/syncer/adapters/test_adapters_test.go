package adapters_test

import (
	"encoding/json"

	"dashbord/internal/store"
	modassets "dashbord/modules/assets"
	modbooks "dashbord/modules/books"
	modcodelab "dashbord/modules/codelab"
	modcollect "dashbord/modules/collect"
	moddevtools "dashbord/modules/devtools"
	modfrp "dashbord/modules/frp"
	modgithub "dashbord/modules/github"
	modhot "dashbord/modules/hot"
	modmarket "dashbord/modules/market"
	modnotes "dashbord/modules/notes"
	modpractice "dashbord/modules/practice"
	modprojects "dashbord/modules/projects"
	modrss "dashbord/modules/rss"
	modwarnings "dashbord/modules/warnings"
)

func newAssetsAdapter(st *store.Store) *modassets.AssetsAdapter {
	return modassets.NewAssetsAdapter(st.AssetsStore())
}
func newBooksAdapter(st *store.Store) *modbooks.BooksAdapter {
	return modbooks.NewBooksAdapter(st.BooksStore())
}
func newCodelabAdapter(st *store.Store) *modcodelab.CodelabAdapter {
	return modcodelab.NewCodelabAdapter(st.CodelabStore())
}
func newCollectAdapter(st *store.Store) *modcollect.CollectAdapter {
	return modcollect.NewCollectAdapter(st.CollectStore())
}
func newDevtoolsAdapter(st *store.Store) *moddevtools.DevtoolsAdapter {
	ad := moddevtools.NewDevtoolsAdapter(st.DevtoolsStore())
	ad.LegacyGitHubRestore = func(payload json.RawMessage) error {
		var cfg modgithub.GitHubWatchSettings
		if err := json.Unmarshal(payload, &cfg); err != nil {
			return err
		}
		return st.GitHubStore().SyncSaveGitHubWatchSettings(cfg)
	}
	return ad
}
func newFrpAdapter(st *store.Store) *modfrp.FrpAdapter {
	return modfrp.NewFrpAdapter(st.FrpStore())
}
func newGitHubAdapter(st *store.Store) *modgithub.GitHubAdapter {
	return modgithub.NewGitHubAdapter(st.GitHubStore())
}
func newHotAdapter(st *store.Store) *modhot.HotAdapter {
	return modhot.NewHotAdapter(st.HotStore())
}
func newMarketAdapter(st *store.Store) *modmarket.MarketAdapter {
	return modmarket.NewMarketAdapter(st.MarketStore())
}
func newNotesAdapter(st *store.Store) *modnotes.NotesAdapter {
	return modnotes.NewNotesAdapter(st.NotesStore())
}
func newPracticeAdapter(st *store.Store) *modpractice.PracticeAdapter {
	return modpractice.NewPracticeAdapter(st.PracticeStore())
}
func newProjectsAdapter(st *store.Store) *modprojects.ProjectsAdapter {
	return modprojects.NewProjectsAdapter(st.ProjectsStore())
}
func newRSSAdapter(st *store.Store) *modrss.RSSAdapter {
	return modrss.NewRSSAdapter(st.RSSStore())
}
func newWarningsAdapter(st *store.Store) *modwarnings.WarningsAdapter {
	return modwarnings.NewWarningsAdapter(st.WarningsStore())
}
