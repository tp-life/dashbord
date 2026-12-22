package adapters_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"dashbord/internal/store"
	moddevtools "github.com/tp-life/dashbord/modules/devtools"
	modgithub "github.com/tp-life/dashbord/modules/github"
	"github.com/tp-life/workbench/syncer"
)

func TestGitHubSync(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mk := func(id string, be syncer.Backend) *testDevice {
		d := newTestDevice(t, be, id, map[string]bool{store.SyncModGitHub: true, store.SyncModDevtools: true})
		d.eng.Register(newGitHubAdapter(d.st))
		d.eng.Register(newDevtoolsAdapter(d.st))
		return d
	}
	a, b := mk("dev-a", be), mk("dev-b", be)
	sync := func(ds ...*testDevice) {
		t.Helper()
		for _, d := range ds {
			time.Sleep(2 * time.Millisecond)
			rep, err := d.eng.RunSync(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			for mod, r := range rep.Modules {
				if r.Error != "" {
					t.Fatalf("%s: %s", mod, r.Error)
				}
			}
		}
	}
	save := func(d *testDevice, m modgithub.GitHubStarMeta) {
		t.Helper()
		if _, err := d.st.GitHubStore().SaveGitHubStarMeta(m); err != nil {
			t.Fatal(err)
		}
	}
	state := func(d *testDevice) string {
		l, err := d.st.GitHubStore().ListGitHubStarMeta()
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(l)
	}

	if err := a.st.GitHubStore().SaveGitHubWatchSettings(modgithub.GitHubWatchSettings{WatchedRepos: []string{"o/r"}}); err != nil {
		t.Fatal(err)
	}
	save(a, modgithub.GitHubStarMeta{RepoID: 1, FullName: "o/one", Tags: []string{"go", "cli"}})
	save(a, modgithub.GitHubStarMeta{RepoID: 2, FullName: "o/two", Note: "n"})
	_ = a.st.GitHubStore().SaveGitHubStars([]modgithub.GitHubStar{{RepoID: 1, FullName: "o/one"}}, true)
	sync(a, b)
	if cfg, _ := b.st.GitHubStore().GetGitHubWatchSettings(); len(cfg.WatchedRepos) != 1 || cfg.WatchStarReleases {
		t.Fatalf("settings: %+v", cfg)
	}
	if state(a) != state(b) {
		t.Fatalf("first sync: %s / %s", state(a), state(b))
	}
	if l, _ := b.st.GitHubStore().ListGitHubStars(); len(l) != 0 {
		t.Fatal("star cache was synced")
	}

	// Concurrent offline edits: tags merge as a set, note and watch independently.
	save(a, modgithub.GitHubStarMeta{RepoID: 1, FullName: "o/one", Tags: []string{"go", "from-a"}, Note: "note a"})
	time.Sleep(2 * time.Millisecond)
	save(b, modgithub.GitHubStarMeta{RepoID: 1, FullName: "o/renamed", Tags: []string{"go", "cli", "from-b"}, Watch: true})
	sync(a, b, a)
	want := "[{1 o/renamed [from-a from-b go] note a true} {2 o/two [] n false}]"
	if state(a) != want || state(b) != want {
		t.Fatalf("merge:\n a %s\n b %s", state(a), state(b))
	}
	sync(b, a)
	for _, d := range []*testDevice{a, b} {
		rep, _ := d.eng.RunSync(ctx, nil)
		if r := rep.Modules[store.SyncModGitHub]; r.Pushed != 0 || r.Pulled != 0 {
			t.Fatalf("second sync not empty: %+v", r)
		}
	}

	// Delete on one side, edit on the other: the edit wins. A plain delete propagates.
	save(a, modgithub.GitHubStarMeta{RepoID: 1, FullName: "o/renamed"})
	time.Sleep(2 * time.Millisecond)
	save(b, modgithub.GitHubStarMeta{RepoID: 1, FullName: "o/renamed", Tags: []string{"kept"}})
	save(a, modgithub.GitHubStarMeta{RepoID: 2, FullName: "o/two"})
	sync(a, b, a)
	want = "[{1 o/renamed [kept]  false}]"
	if state(a) != want || state(b) != want {
		t.Fatalf("delete:\n a %s\n b %s", state(a), state(b))
	}

	// Snapshot round trip replaces what is there.
	ad := newGitHubAdapter(a.st)
	snap, err := ad.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	c := mk("dev-c", syncer.NewMemoryBackend())
	save(c, modgithub.GitHubStarMeta{RepoID: 3, FullName: "o/three", Note: "gone"})
	if res, err := newGitHubAdapter(c.st).RestoreSnapshot(ctx, snap, syncer.ApplyOpts{}); err != nil || res.Skipped != 0 || res.Restored != 2 {
		t.Fatalf("restore: %+v %v", res, err)
	}
	if state(c) != want {
		t.Fatalf("restored: %s", state(c))
	}
}

// WebSocket requests use their own entity type; folder deletion and moves reach the other device.
func TestDevtoolsWSRequestSync(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	a, b := newDevtoolsDevice(t, "dev-a", be, false), newDevtoolsDevice(t, "dev-b", be, false)
	sync := func(ds ...*testDevice) {
		for _, d := range ds {
			time.Sleep(2 * time.Millisecond)
			_, _ = d.eng.RunSync(ctx, nil)
		}
	}
	col, _ := a.st.DevtoolsStore().SaveDevtoolsCollection(moddevtools.DevtoolsCollection{Name: "c"})
	col2, _ := a.st.DevtoolsStore().SaveDevtoolsCollection(moddevtools.DevtoolsCollection{Name: "c2"})
	fol, _ := a.st.DevtoolsStore().SaveDevtoolsFolder(moddevtools.DevtoolsFolder{CollectionID: col.ID, Name: "f"})
	ws, err := a.st.DevtoolsStore().SaveDevtoolsRequest(moddevtools.DevtoolsRequest{Kind: "ws", CollectionID: col.ID, FolderID: fol.ID, Name: "w", URL: "ws://x", WS: &moddevtools.DevtoolsWS{PingSec: 30}})
	if err != nil {
		t.Fatal(err)
	}
	hr, _ := a.st.DevtoolsStore().SaveDevtoolsRequest(moddevtools.DevtoolsRequest{CollectionID: col.ID, Name: "h", URL: "http://x"})
	recs, _ := newDevtoolsAdapter(a.st).ExportAll(ctx, syncer.ExportOpts{})
	types := map[string]string{}
	for _, r := range recs {
		types[r.EntityID] = r.EntityType + string(r.Payload)
	}
	if h := types[hr.ID]; h[:8] != "request{" || strings.Contains(h, `"ws"`) || strings.Contains(h, `"kind"`) {
		t.Fatalf("HTTP payload changed: %s", h)
	}
	if w := types[ws.ID]; w[:11] != "ws_request{" {
		t.Fatalf("ws payload: %s", w)
	}
	sync(a, b)

	// A renames and moves to another collection, B edits the WebSocket options.
	wa, _ := a.st.DevtoolsStore().GetDevtoolsRequest(ws.ID, true)
	wa.Name, wa.CollectionID, wa.FolderID = "moved", col2.ID, ""
	_, _ = a.st.DevtoolsStore().SaveDevtoolsRequest(*wa)
	wb, err := b.st.DevtoolsStore().GetDevtoolsRequest(ws.ID, true)
	if err != nil || wb.Kind != "ws" || wb.WS.PingSec != 30 {
		t.Fatalf("ws on b: %+v %v", wb, err)
	}
	wb.WS.Messages = []moddevtools.DevtoolsWSMessage{{ID: "m", Name: "hi", Format: "text", Data: "hi"}}
	_, _ = b.st.DevtoolsStore().SaveDevtoolsRequest(*wb)
	sync(a, b, a)
	for _, d := range []*testDevice{a, b} {
		w, _ := d.st.DevtoolsStore().GetDevtoolsRequest(ws.ID, true)
		if w.Name != "moved" || w.CollectionID != col2.ID || w.WS.PingSec != 30 || len(w.WS.Messages) != 1 {
			t.Fatalf("ws merge: %+v %+v", w, w.WS)
		}
	}
	sync(b)
	rep, _ := a.eng.RunSync(ctx, nil)
	if r := rep.Modules[store.SyncModDevtools]; r.Pushed != 0 || r.Pulled != 0 {
		t.Fatalf("second sync not empty: %+v", r)
	}

	f2, _ := a.st.DevtoolsStore().SaveDevtoolsFolder(moddevtools.DevtoolsFolder{CollectionID: col.ID, Name: "f2"})
	h, _ := a.st.DevtoolsStore().GetDevtoolsRequest(hr.ID, true)
	h.FolderID = f2.ID
	_, _ = a.st.DevtoolsStore().SaveDevtoolsRequest(*h)
	sync(a, b)
	if err := a.st.DevtoolsStore().DeleteDevtoolsFolder(f2.ID); err != nil {
		t.Fatal(err)
	}
	_ = a.st.DevtoolsStore().DeleteDevtoolsRequest(ws.ID)
	sync(a, b, a)
	if l, _ := b.st.DevtoolsStore().ListDevtoolsRequests(""); len(l) != 1 || l[0].FolderID != "" {
		t.Fatalf("after deletes: %+v", l)
	}

	// Backups from before the split carry the GitHub settings in this module.
	old := []syncer.ChangeRecord{{EntityType: "github_settings", EntityID: "devtools_github", Payload: []byte(`{"watched_repos":["x/y"],"watch_star_releases":false,"release_repos":[],"star_release_limit":15}`)}}
	if _, err := newDevtoolsAdapter(b.st).RestoreSnapshot(ctx, old, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if cfg, _ := b.st.GitHubStore().GetGitHubWatchSettings(); len(cfg.WatchedRepos) != 1 {
		t.Fatalf("old backup: %+v", cfg)
	}
}
