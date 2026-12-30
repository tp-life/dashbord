// 宿主级同步夹具按所有者装配适配器，业务模块的独立测试不依赖此文件。
package adapters_test

import (
	"encoding/json"
	"testing"

	"dashbord/internal/store"
	modassets "dashbord/modules/assets"
	modbooks "dashbord/modules/books"
	modcodelab "dashbord/modules/codelab"
	modcollect "dashbord/modules/collect"
	deploystore "dashbord/modules/deploy/store"
	moddevtools "dashbord/modules/devtools"
	modfrp "dashbord/modules/frp"
	modgithub "dashbord/modules/github"
	modhot "dashbord/modules/hot"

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
func newNotesAdapter(st *store.Store) *modnotes.NotesAdapter {
	return modnotes.NewNotesAdapter(st.NotesStore())
}

// newPracticeAdapter 接收 t（testing.TB）与 st（*store.Store，临时宿主库），返回练习同步适配器。
// 设备注册在同步前串行执行。内核以版本事务安装所有者的待登记表，迁移失败立刻停止测试，重复装配不重建表。
func newPracticeAdapter(t testing.TB, st *store.Store) *modpractice.PracticeAdapter {
	t.Helper()
	wb, err := st.WorkbenchStore()
	if err != nil {
		t.Fatal(err)
	}
	if err = wb.MigrateModule("practice", modpractice.Migrations()); err != nil {
		t.Fatal(err)
	}
	return modpractice.NewPracticeAdapter(st.PracticeStore())
}

// newProjectsAdapter 使用 t（testing.TB）在 st（*store.Store）上模拟宿主注册项目模块。
// 返回已迁移的适配器。测试库只含冻结的 v1，串行应用模块迁移失败时终止测试。
func newProjectsAdapter(t testing.TB, st *store.Store) *modprojects.ProjectsAdapter {
	t.Helper()
	wb, err := st.WorkbenchStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := wb.MigrateModule("projects", (&modprojects.Module{}).Migrations()); err != nil {
		t.Fatal(err)
	}
	// 该夹具模拟含部署的完整发行版。独立项目仓储默认不具备实例访问能力，不能依赖工厂隐式创建提供者。
	adapter := modprojects.NewProjectsAdapter(st.ProjectsStore())
	adapter.BindDeploymentSyncV1(deploystore.NewHostsAdapter(st.DeployStore()).DeploymentPartitionV1())
	return adapter
}
func newRSSAdapter(st *store.Store) *modrss.RSSAdapter {
	return modrss.NewRSSAdapter(st.RSSStore())
}
func newWarningsAdapter(st *store.Store) *modwarnings.WarningsAdapter {
	return modwarnings.NewWarningsAdapter(st.WarningsStore())
}
