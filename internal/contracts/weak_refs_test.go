package contracts_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/features"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/moduletest"

	"dashbord/internal/store"
	collectmod "dashbord/modules/collect"
	"dashbord/modules/deploy"
	"dashbord/modules/deploy/deployer"
	frpmod "dashbord/modules/frp"
	"dashbord/modules/hostkit/cmdkit"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/localsvc"
	"dashbord/modules/market"
	"dashbord/modules/notes"
	"dashbord/modules/projects"
	"dashbord/modules/rss"
	"dashbord/modules/schedule"
	"dashbord/modules/warnings"
)

// Cross-module weak references (no foreign keys between modules): the owner of a record publishes
// notes.purged / notes.refs_changed / projects.deleted / deploy.host_deleted, the referencing
// modules clean up their own tables, and reads of another module's records go through its
// capabilities. The modules are wired as cmd/dashbord does, over one flagship database.
type weakRefsEnv struct {
	app   *workbench.App
	st    *store.Store
	notes *notes.Module
	sched *schedule.Module
	coll  *collectmod.Module
	mkt   *market.Module
	r     chi.Router
}

func newWeakRefsEnv(t *testing.T) weakRefsEnv {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), cip)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	wb, err := st.WorkbenchStore()
	if err != nil {
		t.Fatal(err)
	}
	app, _ := moduletest.NewHost(t, "weakrefs", workbench.WithExistingStore(wb), workbench.WithHostSchema(), workbench.WithFeatures(
		features.Feature{ID: "notes", Title: "笔记", DefaultEnabled: true},
		features.Feature{ID: "schedule", Title: "日程", DefaultEnabled: true},
		features.Feature{ID: "projects", Title: "项目", DefaultEnabled: true},
		features.Feature{ID: "collect", Title: "收藏", DefaultEnabled: true},
		features.Feature{ID: "rss", Title: "阅读", DefaultEnabled: true},
		features.Feature{ID: "market", Title: "行情", DefaultEnabled: true},
	))
	st.SetPublisher(app.Bus().Publish)

	local, err := localsvc.NewWithStore(st.LocalServicesStore(), filepath.Join(dir, "local"))
	if err != nil {
		t.Fatal(err)
	}
	recs := st.DeployRecords()
	e := weakRefsEnv{
		app: app, st: st,
		notes: notes.NewWithStore(st.NotesStore(), filepath.Join(dir, "notes-assets")),
		sched: schedule.New(wb, nil, nil),
		coll:  collectmod.NewWithStore(st.CollectStore(), dir),
		mkt:   market.NewWithStore(st.MarketStore(), nil),
		r:     chi.NewRouter(),
	}
	mods := []module.Module{
		e.notes, e.sched, e.coll, e.mkt, warnings.NewWithStore(st.WarningsStore()), rss.NewWithStore(st.RSSStore()),
		projects.NewWithStore(st.ProjectsStore()), local, deploy.NewServer(recs, &deployer.Engine{Store: recs}),
		frpmod.NewWithStore(st.FrpStore(), cmdkit.NewExecRunner(nil), nil, recs, dir),
	}
	if err := app.Register(mods...); err != nil {
		t.Fatalf("register: %v", err)
	}
	if problems := app.ValidateTopology(); len(problems) > 0 {
		t.Fatalf("topology problems: %v", problems)
	}
	e.r.Route("/api", func(r chi.Router) {
		for _, m := range mods {
			m.Mount(r)
		}
	})
	return e
}

func (e weakRefsEnv) do(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.r.ServeHTTP(rec, req)
	return rec
}

// settle waits until every bus subscriber has handled what was published so far.
func (e weakRefsEnv) settle() { e.app.Bus().Wait() }

func (e weakRefsEnv) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	wb, _ := e.st.WorkbenchStore()
	var n int
	if err := wb.DB().QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

// outbox counts pending sync changes for one entity.
func (e weakRefsEnv) outbox(t *testing.T, mod, entityType, id string, deleted bool) int {
	t.Helper()
	return e.count(t, `SELECT COUNT(*) FROM sync_outbox WHERE module=? AND entity_type=? AND entity_id=? AND deleted=?`, mod, entityType, id, deleted)
}

func (e weakRefsEnv) clearOutbox(t *testing.T) {
	t.Helper()
	wb, _ := e.st.WorkbenchStore()
	if _, err := wb.DB().Exec(`DELETE FROM sync_outbox`); err != nil {
		t.Fatal(err)
	}
}

func TestWeakRefsNotePurge(t *testing.T) {
	e := newWeakRefsEnv(t)
	ns, ss, cs := e.notes.Store(), e.st.ScheduleStore(), e.st.CollectStore()

	link := func(title string) (noteID, todoID, itemID string) {
		n, err := ns.CreateNote(notes.Note{Title: title})
		if err != nil {
			t.Fatal(err)
		}
		td, err := ss.CreateScheduleTodo(schedule.ScheduleTodo{Title: "跟进 " + title, NoteID: n.ID, AllDay: true})
		if err != nil {
			t.Fatal(err)
		}
		it, _, err := cs.CreateCollectItem(collectmod.CollectItemInput{Kind: "link", Title: title, URL: "https://e.com/" + title})
		if err != nil {
			t.Fatal(err)
		}
		if err := cs.AddCollectDerivedNote(it.ID, n.ID); err != nil {
			t.Fatal(err)
		}
		return n.ID, td.ID, it.ID
	}

	// A deletion made here unlinks the todo and the collect item and records both for sync.
	noteID, todoID, itemID := link("本机删除")
	e.settle()
	e.clearOutbox(t)
	if _, err := ns.DeleteNote(noteID); err != nil {
		t.Fatal(err)
	}
	e.settle()
	if td, err := ss.GetScheduleTodo(todoID); err != nil || td.NoteID != "" {
		t.Fatalf("todo still linked: %+v %v", td, err)
	}
	if links, _ := cs.ListCollectNoteLinks(itemID); len(links) != 0 {
		t.Fatalf("collect links kept: %+v", links)
	}
	if e.outbox(t, "schedule", "todo", todoID, false) != 1 || e.outbox(t, "collect", "item", itemID, false) != 1 {
		t.Fatal("local unlink not recorded for sync")
	}

	// A remote tombstone unlinks the local copies without recording anything (no sync loop).
	noteID, todoID, _ = link("远端删除")
	e.settle()
	e.clearOutbox(t)
	if err := ns.SyncDeleteNote(noteID); err != nil {
		t.Fatal(err)
	}
	e.settle()
	if td, _ := ss.GetScheduleTodo(todoID); td.NoteID != "" {
		t.Fatalf("todo still linked after remote purge: %+v", td)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM sync_outbox WHERE module IN ('schedule','collect')`); n != 0 {
		t.Fatalf("remote purge re-emitted %d sync changes", n)
	}

	// Emptying the trash (single purge included) announces every purged note.
	n, _ := ns.CreateNote(notes.Note{Title: "回收站"})
	td, _ := ss.CreateScheduleTodo(schedule.ScheduleTodo{Title: "回收站待办", NoteID: n.ID, AllDay: true})
	if _, _, err := ns.TrashNote(n.ID, "dev"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ns.PurgeNote(n.ID); err != nil {
		t.Fatal(err)
	}
	e.settle()
	if got, _ := ss.GetScheduleTodo(td.ID); got.NoteID != "" {
		t.Fatalf("todo still linked after trash purge: %+v", got)
	}
}

func TestWeakRefsNoteContentIndexes(t *testing.T) {
	e := newWeakRefsEnv(t)
	ns, cs := e.notes.Store(), e.st.CollectStore()
	it, _, err := cs.CreateCollectItem(collectmod.CollectItemInput{Kind: "link", Title: "嵌入", URL: "https://e.com/embed"})
	if err != nil {
		t.Fatal(err)
	}
	ws := e.st.WarningsStore()
	w, err := ws.CreateWarning(warnings.Warning{Text: "别熬夜"})
	if err != nil {
		t.Fatal(err)
	}
	n, err := ns.CreateNote(notes.Note{Title: "索引"})
	if err != nil {
		t.Fatal(err)
	}
	body := `<div data-collect="` + it.ID + `"></div><div data-warning="` + w.ID + `"></div>`
	rec := e.do(t, http.MethodPut, "/api/notes/"+n.ID, `{"title":"索引","content":`+jsonString(body)+`}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("update note: %d %s", rec.Code, rec.Body.String())
	}
	e.settle()
	if e.count(t, `SELECT COUNT(*) FROM collect_note_links WHERE item_id=? AND note_id=? AND kind='embed'`, it.ID, n.ID) != 1 {
		t.Fatal("collect embed not indexed")
	}
	if e.count(t, `SELECT COUNT(*) FROM warning_note_refs WHERE note_id=? AND warning_id=?`, n.ID, w.ID) != 1 {
		t.Fatal("warning ref not indexed")
	}

	// Removing the embeds drops the entries again.
	rec = e.do(t, http.MethodPut, "/api/notes/"+n.ID, `{"title":"索引","content":"<p>空</p>"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("update note: %d %s", rec.Code, rec.Body.String())
	}
	e.settle()
	if e.count(t, `SELECT COUNT(*) FROM collect_note_links WHERE note_id=?`, n.ID) != 0 || e.count(t, `SELECT COUNT(*) FROM warning_note_refs WHERE note_id=?`, n.ID) != 0 {
		t.Fatal("embed index kept removed references")
	}

	// A full rebuild reads notes through notes.scan_content.v1.
	if _, err := ns.UpdateNote(n.ID, notes.NotePatch{Content: &body}); err != nil {
		t.Fatal(err)
	}
	e.settle()
	wb, _ := e.st.WorkbenchStore()
	_, _ = wb.DB().Exec(`DELETE FROM collect_note_links`)
	e.coll.Store().RebuildAllCollectNoteEmbeds()
	if e.count(t, `SELECT COUNT(*) FROM collect_note_links WHERE item_id=? AND note_id=?`, it.ID, n.ID) != 1 {
		t.Fatal("rebuild missed the embed")
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestWeakRefsProjectDelete(t *testing.T) {
	e := newWeakRefsEnv(t)
	ps, ss, ls := e.st.ProjectsStore(), e.st.ScheduleStore(), e.st.LocalServicesStore()
	recs := e.st.DeployRecords()

	p, err := ps.CreateProject(projects.Project{Name: "web", Slug: "web", Kind: projects.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	h, err := recs.CreateHost(model.HostInput{Name: "prod", Host: "10.0.0.9", Port: 22, Username: "root", AuthType: "password", Password: "x"})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := recs.CreateDeployment(model.Deployment{ProjectID: p.ID, HostID: h.ID, InstanceName: "prod", RemoteDir: "/srv/web", ProcessMode: "systemd", ServiceName: "web"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := recs.CreateArtifact(model.Artifact{ProjectID: p.ID, Version: "v1", SourceType: "upload", FilePath: "web.tgz"}); err != nil {
		t.Fatal(err)
	}
	svc, err := ls.CreateLocalService(localsvc.LocalService{Name: "web · dev", Kind: localsvc.LocalKindProcess, ProjectID: p.ID, Spec: localsvc.LocalServiceSpec{Command: "sleep 1"}})
	if err != nil {
		t.Fatal(err)
	}
	td, err := ss.CreateScheduleTodo(schedule.ScheduleTodo{Title: "上线", ProjectID: p.ID, AllDay: true})
	if err != nil {
		t.Fatal(err)
	}
	e.settle()
	e.clearOutbox(t)

	if err := ps.DeleteProject(p.ID); err != nil {
		t.Fatal(err)
	}
	e.settle()
	if e.count(t, `SELECT COUNT(*) FROM deployments WHERE project_id=?`, p.ID) != 0 || e.count(t, `SELECT COUNT(*) FROM artifacts WHERE project_id=?`, p.ID) != 0 {
		t.Fatal("deployments / artifacts kept")
	}
	if e.outbox(t, "projects", "deployment", dep.ID, true) != 1 {
		t.Fatal("deployment tombstone not recorded")
	}
	if got, _ := ls.GetLocalService(svc.ID); got == nil || got.ProjectID != "" {
		t.Fatalf("local service still linked: %+v", got)
	}
	if got, _ := ss.GetScheduleTodo(td.ID); got.ProjectID != "" {
		t.Fatalf("todo still linked: %+v", got)
	}
	if e.outbox(t, "schedule", "todo", td.ID, false) != 1 {
		t.Fatal("todo unlink not recorded")
	}

	// A remote tombstone cleans up the same way without recording anything.
	p2, _ := ps.CreateProject(projects.Project{Name: "api", Slug: "api", Kind: projects.ProjectKindCode})
	td2, _ := ss.CreateScheduleTodo(schedule.ScheduleTodo{Title: "接口", ProjectID: p2.ID, AllDay: true})
	dep2, err := recs.CreateDeployment(model.Deployment{ProjectID: p2.ID, HostID: h.ID, InstanceName: "api", RemoteDir: "/srv/api", ProcessMode: "systemd", ServiceName: "api"})
	if err != nil {
		t.Fatal(err)
	}
	e.settle()
	e.clearOutbox(t)
	if err := ps.SyncDeleteProject(p2.ID); err != nil {
		t.Fatal(err)
	}
	e.settle()
	if got, _ := ss.GetScheduleTodo(td2.ID); got.ProjectID != "" {
		t.Fatalf("todo still linked after remote delete: %+v", got)
	}
	if e.count(t, `SELECT COUNT(*) FROM deployments WHERE id=?`, dep2.ID) != 0 {
		t.Fatal("deployment kept after remote delete")
	}
	if n := e.count(t, `SELECT COUNT(*) FROM sync_outbox WHERE module IN ('schedule','projects')`); n != 0 {
		t.Fatalf("remote delete re-emitted %d sync changes", n)
	}
}

func TestWeakRefsHostDelete(t *testing.T) {
	e := newWeakRefsEnv(t)
	recs := e.st.DeployRecords()
	h, err := recs.CreateHost(model.HostInput{Name: "edge", Host: "10.0.0.7", Port: 22, Username: "root", AuthType: "password", Password: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if err := recs.UpsertFrpServer(&model.FrpServer{HostID: h.ID, Addr: "10.0.0.7", BindPort: 7000}); err != nil {
		t.Fatal(err)
	}
	if err := recs.DeleteHost(h.ID); err != nil {
		t.Fatal(err)
	}
	e.settle()
	if e.count(t, `SELECT COUNT(*) FROM frp_servers WHERE host_id=?`, h.ID) != 0 {
		t.Fatal("frp server of the deleted host kept")
	}
}

func TestWeakRefsNoteLookups(t *testing.T) {
	e := newWeakRefsEnv(t)
	ns := e.notes.Store()
	n, err := ns.CreateNote(notes.Note{Title: "茅台", Content: "关注理由"})
	if err != nil {
		t.Fatal(err)
	}
	ms := e.mkt.Store()
	if err := ms.LinkMarketNote("cn:sh600519", n.ID); err != nil {
		t.Fatal(err)
	}
	rec := e.do(t, http.MethodGet, "/api/market/notes?ref=cn:sh600519", "")
	var linked struct {
		Notes []notes.Note `json:"notes"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &linked)
	if rec.Code != http.StatusOK || len(linked.Notes) != 1 || linked.Notes[0].Title != "茅台" || linked.Notes[0].Excerpt == "" || linked.Notes[0].Content != "" {
		t.Fatalf("linked notes: %d %s", rec.Code, rec.Body.String())
	}
	if counts, _ := ms.MarketNoteCounts(); counts["cn:sh600519"] != 1 {
		t.Fatalf("counts = %v", counts)
	}

	// Collect blobs referenced only from a note stay referenced; with notes off the answer is
	// unknown and nothing may be collected.
	sha := strings.Repeat("ab", 32)
	img := "![](/api/collect/blobs/" + sha + ")"
	if _, err := ns.UpdateNote(n.ID, notes.NotePatch{Content: &img}); err != nil {
		t.Fatal(err)
	}
	cs := e.coll.Store()
	if refs, complete := cs.ReferencedCollectBlobsChecked(); !complete || !refs[sha] {
		t.Fatalf("note blob ref missing: complete=%v refs=%v", complete, refs)
	}
	if err := e.app.Features().Set("notes", false); err != nil {
		t.Fatal(err)
	}
	if _, complete := cs.ReferencedCollectBlobsChecked(); complete {
		t.Fatal("blob references reported complete while notes is off")
	}
	if !cs.CollectBlobReferenced(strings.Repeat("ef", 32)) {
		t.Fatal("an unknown answer must keep blobs")
	}
	rec = e.do(t, http.MethodGet, "/api/market/notes?ref=cn:sh600519", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"notes":[]`) {
		t.Fatalf("linked notes with notes off: %d %s", rec.Code, rec.Body.String())
	}
	if err := e.app.Features().Set("notes", true); err != nil {
		t.Fatal(err)
	}

	// Deleting the note drops it from the instrument's list.
	if _, err := ns.DeleteNote(n.ID); err != nil {
		t.Fatal(err)
	}
	e.settle()
	rec = e.do(t, http.MethodGet, "/api/market/notes?ref=cn:sh600519", "")
	if !strings.Contains(rec.Body.String(), `"notes":[]`) {
		t.Fatalf("deleted note still listed: %s", rec.Body.String())
	}
}
