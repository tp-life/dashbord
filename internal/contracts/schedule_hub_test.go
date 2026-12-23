package contracts_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/features"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/moduletest"

	"dashbord/modules/assets"
	"dashbord/modules/books"
	bookscontract "dashbord/modules/books/contract"
	"dashbord/modules/codelab"
	codelabcontract "dashbord/modules/codelab/contract"
	"dashbord/modules/collect"
	collectcontract "dashbord/modules/collect/contract"
	"dashbord/modules/notes"
	notescontract "dashbord/modules/notes/contract"
	"dashbord/modules/practice"
	practicecontract "dashbord/modules/practice/contract"
	"dashbord/modules/projects"
	projectscontract "dashbord/modules/projects/contract"
	"dashbord/modules/rss"
	rsscontract "dashbord/modules/rss/contract"
	"dashbord/modules/schedule"
	schedulecontract "dashbord/modules/schedule/contract"
)

// Phase 2B: the calendar is an extension point every module contributes to, and the read-only
// cross-module lookups (practice summary, note tree, codelab activity, collect ↔ rss, book
// highlights) are contract capabilities: no host adapters.
type hubEnv struct {
	writersEnv
	pm *projects.Module
	bm *books.Module
	cm *collect.Module
}

func newHubEnv(t *testing.T) hubEnv {
	t.Helper()
	app, h := moduletest.NewHost(t, "notes", workbench.WithFeatures(
		features.Feature{ID: "notes", Title: "笔记", DefaultEnabled: true},
		features.Feature{ID: "rss", Title: "阅读", DefaultEnabled: true},
		features.Feature{ID: "schedule", Title: "日程", DefaultEnabled: true},
		features.Feature{ID: "projects", Title: "项目", DefaultEnabled: true},
		features.Feature{ID: "practice", Title: "刷题", DefaultEnabled: true},
		features.Feature{ID: "codelab", Title: "源码", DefaultEnabled: true},
		features.Feature{ID: "collect", Title: "收藏", DefaultEnabled: true},
		features.Feature{ID: "books", Title: "书架", DefaultEnabled: true},
		features.Feature{ID: "assets", Title: "素材", DefaultEnabled: true},
	))
	wb := h.Store()
	dir := t.TempDir()
	e := hubEnv{
		writersEnv: writersEnv{app: app, nm: notes.New(wb, dir), rm: rss.New(wb), sm: schedule.New(wb, nil, nil), r: chi.NewRouter()},
		pm:         projects.New(wb),
		bm:         books.New(wb, dir),
		cm:         collect.New(wb, dir),
	}
	mods := []module.Module{e.nm, e.rm, e.sm, e.pm, practice.New(wb, dir), codelab.New(wb, dir), e.cm, e.bm, assets.New(wb, dir)}
	if err := app.Register(mods...); err != nil {
		t.Fatalf("register: %v", err)
	}
	e.r.Route("/api", func(r chi.Router) {
		for _, m := range mods {
			m.Mount(r)
		}
	})
	return e
}

func TestScheduleHubRegistersWithoutDanglingTopology(t *testing.T) {
	e := newHubEnv(t)
	for _, id := range []string{
		practicecontract.DueSummaryV1.ID, codelabcontract.ActivityV1.ID, projectscontract.LocalRefsV1.ID,
		notescontract.DecryptLockV1.ID, bookscontract.HighlightsV1.ID, collectcontract.GetItemV1.ID,
		rsscontract.ArticleRefV1.ID, rsscontract.FindArticleV1.ID, rsscontract.StarredArticlesV1.ID, rsscontract.ClearLaterV1.ID,
	} {
		if !broker.Available(e.app.Broker(), id) {
			t.Errorf("%s not available after Register", id)
		}
	}
	if problems := e.app.ValidateTopology(); len(problems) > 0 {
		t.Fatalf("topology problems: %v", problems)
	}
}

// A dated project task shows on the calendar through schedule.calendar_items.v1, its reminder is
// recorded through schedule.calendar_reminded.v1, and it leaves the calendar when projects is off.
func TestCalendarAggregatesProjectItems(t *testing.T) {
	e := newHubEnv(t)
	p, err := e.pm.Store().CreateProject(projects.Project{Name: "发布计划"})
	if err != nil {
		t.Fatal(err)
	}
	due := time.Now().UTC().Add(2 * time.Hour).Truncate(time.Minute)
	task, err := e.pm.Store().CreateTask(projects.Task{ProjectID: p.ID, Title: "发版", DueAt: &due, RemindMinutes: 10})
	if err != nil {
		t.Fatal(err)
	}
	from, to := due.Add(-24*time.Hour), due.Add(24*time.Hour)
	find := func() *schedule.Occurrence {
		t.Helper()
		list, err := e.sm.Occurrences(from, to)
		if err != nil {
			t.Fatal(err)
		}
		for i := range list {
			if list[i].Source == "task" && list[i].Ref == task.ID {
				return &list[i]
			}
		}
		return nil
	}
	o := find()
	if o == nil {
		t.Fatal("project task missing from the calendar")
	}
	if o.ProjectName != "发布计划" || o.RemindMinutes != 10 || o.Done {
		t.Fatalf("occurrence = %+v", o)
	}
	items, err := schedulecontract.CalendarItemsV1.Collect(context.Background(), e.app.Broker(), "schedule", schedulecontract.CalendarRange{From: from, To: to})
	if err != nil {
		t.Fatal(err)
	}
	var link *schedulecontract.Link
	for _, r := range items {
		for _, it := range r.Value.Items {
			if r.ContributorID == "projects" && it.Ref == task.ID {
				link = it.Link
			}
		}
	}
	if link == nil || link.Module != "projects" || link.Tab != p.ID || link.Ref != "task:"+task.ID {
		t.Fatalf("contributed link = %+v", link)
	}

	reminded := func(owner string) []broker.ExtensionResult[schedulecontract.CalendarRemindedRes] {
		t.Helper()
		res, err := schedulecontract.CalendarRemindedV1.Collect(context.Background(), e.app.Broker(), "schedule",
			schedulecontract.CalendarReminded{Owner: owner, ID: o.ID, Source: "task", Ref: task.ID, Occurrence: due})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	reminded("plugins") // another owner: projects must not touch its task
	if got, _ := e.pm.Store().GetTask(task.ID); got.RemindedAt != nil {
		t.Fatal("a reminder for another owner marked the project task")
	}
	for _, r := range reminded("projects") {
		if r.Err != nil {
			t.Fatalf("%s: %v", r.ContributorID, r.Err)
		}
	}
	if got, _ := e.pm.Store().GetTask(task.ID); got.RemindedAt == nil || !got.RemindedAt.Equal(due) {
		t.Fatalf("reminded_at = %v, want %v", got.RemindedAt, due)
	}

	if err := e.app.Features().Set("projects", false); err != nil {
		t.Fatal(err)
	}
	if find() != nil {
		t.Fatal("project task still on the calendar with projects disabled")
	}
}

// The planner's practice summary comes from practice.due_summary.v1 and disappears with practice.
func TestPracticeDueSummaryFollowsFeature(t *testing.T) {
	e := newHubEnv(t)
	res, err := practicecontract.DueSummaryV1.Invoke(context.Background(), e.app.Broker(), "schedule", practicecontract.DueSummaryReq{})
	if err != nil {
		t.Fatal(err)
	}
	if res.CardsDue != 0 || len(res.Problems) != 0 {
		t.Fatalf("empty practice summary = %+v", res)
	}
	if err := e.app.Features().Set("practice", false); err != nil {
		t.Fatal(err)
	}
	if _, err := practicecontract.DueSummaryV1.Invoke(context.Background(), e.app.Broker(), "schedule", practicecontract.DueSummaryReq{}); !broker.IsUnavailable(err) {
		t.Fatalf("disabled practice: err = %v", err)
	}
}

// The project note tree reads notes through notes.list.v1 and degrades to "missing" with notes off.
func TestProjectNoteTreeThroughNotesList(t *testing.T) {
	e := newHubEnv(t)
	root, err := e.nm.Store().CreateNote(notes.Note{Title: "项目笔记"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := e.nm.Store().CreateNote(notes.Note{Title: "设计", ParentID: root.ID})
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.pm.Store().CreateProject(projects.Project{Name: "p"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.pm.Store().UpdateProjectMeta(p.ID, projects.ProjectMeta{NoteID: &root.ID}); err != nil {
		t.Fatal(err)
	}
	tree := func() (status string, children []projects.ProjectNoteNode) {
		t.Helper()
		rec := e.do(t, http.MethodGet, "/api/projects-hub/"+p.ID+"/note-tree", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("note-tree: %d %s", rec.Code, rec.Body.String())
		}
		var body struct {
			Status   string                     `json:"status"`
			Children []projects.ProjectNoteNode `json:"children"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Status, body.Children
	}
	status, children := tree()
	if status != "linked" || len(children) != 1 || children[0].ID != child.ID {
		t.Fatalf("tree = %s %+v", status, children)
	}
	if err := e.app.Features().Set("notes", false); err != nil {
		t.Fatal(err)
	}
	if status, _ := tree(); status != "missing" {
		t.Fatalf("notes disabled: status = %s", status)
	}
}

// codelab finds importable projects through projects.local_refs.v1 (local paths included) and
// practice counts codelab progress through codelab.activity.v1.
func TestCodelabAndPracticeLookups(t *testing.T) {
	e := newHubEnv(t)
	p, err := e.pm.Store().CreateProject(projects.Project{Name: "仓库", LocalDir: "~/code/repo"})
	if err != nil {
		t.Fatal(err)
	}
	refs, err := projectscontract.LocalRefsV1.Invoke(context.Background(), e.app.Broker(), "codelab", projectscontract.LocalRefsReq{ID: p.ID})
	if err != nil || len(refs.Projects) != 1 || refs.Projects[0].LocalDir != "~/code/repo" {
		t.Fatalf("local refs = %+v %v", refs, err)
	}
	act, err := codelabcontract.ActivityV1.Invoke(context.Background(), e.app.Broker(), "practice", codelabcontract.ActivityReq{})
	if err != nil || len(act.DoneAt) != 0 {
		t.Fatalf("activity = %+v %v", act, err)
	}
}

// 收藏 saves a 阅读 article through rss.article_ref.v1 and finds it again through rss.find_article.v1.
func TestCollectSavesReaderArticle(t *testing.T) {
	e := newHubEnv(t)
	f, err := e.rm.Store().CreateRSSFeed(rss.RSSFeed{URL: "https://example.com/feed.xml", Title: "Ex"})
	if err != nil {
		t.Fatal(err)
	}
	added, err := e.rm.Store().UpsertRSSArticles(f.ID, []rss.RSSArticle{{GUID: "a", URL: "https://example.com/a", Title: "文章"}})
	if err != nil || len(added) != 1 {
		t.Fatalf("upsert: %v", err)
	}
	aid := added[0].ID
	rec := e.do(t, http.MethodPost, "/api/collect/from-rss/"+aid, `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("from-rss: %d %s", rec.Code, rec.Body.String())
	}
	var item struct {
		Item struct {
			ID     string `json:"id"`
			Source string `json:"source"`
			Title  string `json:"title"`
		} `json:"item"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &item); err != nil {
		t.Fatal(err)
	}
	if item.Item.ID == "" || item.Item.Title != "文章" || len(item.Item.Source) < 5 || item.Item.Source[:4] != "rss:" {
		t.Fatalf("collected item = %s", rec.Body.String())
	}
	rec = e.do(t, http.MethodGet, "/api/collect/items/"+item.Item.ID+"/rss-article", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("rss-article: %d %s", rec.Code, rec.Body.String())
	}
	var found struct {
		ArticleID string `json:"article_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &found)
	if found.ArticleID != aid {
		t.Fatalf("rss-article = %s, want %s", rec.Body.String(), aid)
	}

	got, err := collectcontract.GetItemV1.Invoke(context.Background(), e.app.Broker(), "books", collectcontract.GetItemReq{ID: item.Item.ID})
	if err != nil || !got.Found || got.Item.Title != "文章" {
		t.Fatalf("get_item = %+v %v", got, err)
	}
	if got, err := collectcontract.GetItemV1.Invoke(context.Background(), e.app.Broker(), "books", collectcontract.GetItemReq{ID: "nope"}); err != nil || got.Found {
		t.Fatalf("missing get_item = %+v %v", got, err)
	}
}

// 阅读's highlight list merges book highlights from books.highlights.v1.
func TestReaderHighlightsIncludeBooks(t *testing.T) {
	e := newHubEnv(t)
	sha := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	b, _, err := e.bm.Store().ImportBook(books.Book{FileSHA256: sha, Format: "epub", FileName: "dune.epub", Title: "Dune"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.bm.Store().CreateBookAnnotation(books.BookAnnotation{BookID: b.ID, Kind: "highlight", Color: "yellow", Locator: "epubcfi(/6/2)", Exact: "恐惧是心灵杀手", Chapter: "一"}); err != nil {
		t.Fatal(err)
	}
	rec := e.do(t, http.MethodGet, "/api/rss/highlights", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("highlights: %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Highlights []rss.ReadingHighlight `json:"highlights"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Highlights) != 1 || body.Highlights[0].Kind != "book" || body.Highlights[0].SourceID != b.ID || body.Highlights[0].Title != "Dune" {
		t.Fatalf("highlights = %s", rec.Body.String())
	}
	if err := e.app.Features().Set("books", false); err != nil {
		t.Fatal(err)
	}
	rec = e.do(t, http.MethodGet, "/api/rss/highlights", "")
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != http.StatusOK || len(body.Highlights) != 0 {
		t.Fatalf("books disabled: %d %s", rec.Code, rec.Body.String())
	}
}
