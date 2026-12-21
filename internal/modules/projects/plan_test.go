package projects

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"dashbord/internal/crypto"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/dashbord/modules/schedule"
	wbevents "github.com/tp-life/dashbord/pkg/workbench/events"
)

func testStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "test.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestParseTaskRefs(t *testing.T) {
	cases := map[string][]TaskRef{
		"登录页 #3":                         {{Number: 3}},
		"fixes #12, refs #4":             {{Number: 12, Closes: true}, {Number: 4}},
		"Closes: #7":                     {{Number: 7, Closes: true}},
		"修复 #5 并关闭#6":                    {{Number: 5, Closes: true}, {Number: 6, Closes: true}},
		"完成 #2":                          {{Number: 2, Closes: true}},
		"color &#123; url/#4 #0 x#9 ":    nil,
		"#8 at start\nbody: resolved #8": {{Number: 8, Closes: true}},
	}
	for msg, want := range cases {
		if got := parseTaskRefs(msg); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %+v want %+v", msg, got, want)
		}
	}
}

func TestPlanStoreAndCalendar(t *testing.T) {
	st := testStore(t)
	p, err := st.CreateProject(store.Project{Name: "demo", LocalDir: "/tmp/demo", Kind: store.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	loc := time.FixedZone("CST", 8*3600)
	m := New(st)
	m.Loc = loc

	day := time.Date(2030, 3, 10, 0, 0, 0, 0, loc)
	ms, err := st.CreateMilestone(store.Milestone{ProjectID: p.ID, Title: "v1", DueAt: &day, RemindMinutes: -1})
	if err != nil {
		t.Fatal(err)
	}
	t1, err := st.CreateTask(store.Task{ProjectID: p.ID, Title: "登录页", MilestoneID: ms.ID, DueAt: &day, AllDay: true, RemindMinutes: -1})
	if err != nil {
		t.Fatal(err)
	}
	at := day.Add(15 * time.Hour)
	t2, err := st.CreateTask(store.Task{ProjectID: p.ID, Title: "接口", DueAt: &at, RemindMinutes: 10})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTask(store.Task{ProjectID: p.ID, Title: "无日期"}); err != nil {
		t.Fatal(err)
	}
	if t1.Number != 1 || t2.Number != 2 || t1.Status != store.TaskTodo {
		t.Fatalf("numbers: %d %d %s", t1.Number, t2.Number, t1.Status)
	}
	// Other project's milestone cannot be used.
	p2, _ := st.CreateProject(store.Project{Name: "other", Kind: store.ProjectKindCode})
	if _, err := st.CreateTask(store.Task{ProjectID: p2.ID, Title: "x", MilestoneID: ms.ID}); err == nil {
		t.Fatal("cross-project milestone accepted")
	}

	cal := m.CalendarSource()
	items, err := cal.CalendarItems(day, day.AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 {
		t.Fatalf("items: %+v", items)
	}
	byID := map[string]schedule.ExternalItem{}
	for _, it := range items {
		byID[it.ID] = it
	}
	if it := byID["task:"+t1.ID]; !it.AllDay || !it.EndAt.Equal(day.AddDate(0, 0, 1)) || it.Title != "#1 登录页" || it.ProjectName != "demo" {
		t.Fatalf("all-day task: %+v", it)
	}
	if it := byID["task:"+t2.ID]; it.AllDay || !it.EndAt.Equal(at.Add(30*time.Minute)) {
		t.Fatalf("timed task: %+v", it)
	}
	if _, ok := byID["milestone:"+ms.ID]; !ok {
		t.Fatal("milestone missing")
	}

	// Reminders go through the schedule module and are recorded once.
	bus := wbevents.New()
	var got []wbevents.Event
	bus.Tap(func(ev wbevents.Event) {
		if ev.Type == schedule.EventTypeScheduleReminder {
			got = append(got, ev)
		}
	})
	wb, err := st.WorkbenchStore()
	if err != nil {
		t.Fatal(err)
	}
	sm := schedule.New(wb, bus, nil)
	sm.Loc, sm.External = loc, cal
	now := at.Add(-9 * time.Minute)
	sm.SetClock(func() time.Time { return now })
	sm.CheckReminders()
	sm.CheckReminders()
	if len(got) != 1 || got[0].Summary != "demo · #2 接口" || got[0].Link == nil || got[0].Link.Module != "projects" {
		t.Fatalf("reminders: %+v", got)
	}

	// Occurrences include project items next to normal events.
	occ, err := sm.Occurrences(day, day.AddDate(0, 0, 1))
	if err != nil || len(occ) != 3 || occ[0].Source == "" {
		t.Fatalf("occurrences: %v %+v", err, occ)
	}

	// Board move and done stamps.
	if err := st.MoveTasks(p.ID, store.TaskDone, []string{t2.ID}); err != nil {
		t.Fatal(err)
	}
	if d, _ := st.GetTask(t2.ID); d.Status != store.TaskDone || d.DoneAt == nil {
		t.Fatalf("move: %+v", d)
	}
	upd := *t1
	upd.Status = store.TaskDoing
	if d, err := st.UpdateTask(t1.ID, upd); err != nil || d.Status != store.TaskDoing || d.DoneAt != nil {
		t.Fatalf("update: %v %+v", err, d)
	}

	// Deleting the milestone keeps its tasks; deleting the project removes everything.
	if err := st.DeleteMilestone(ms.ID); err != nil {
		t.Fatal(err)
	}
	if d, _ := st.GetTask(t1.ID); d.MilestoneID != "" {
		t.Fatalf("milestone not detached: %+v", d)
	}
	if err := st.DeleteProject(p.ID); err != nil {
		t.Fatal(err)
	}
	if left, _ := st.ListTasks(store.TaskFilter{ProjectID: p.ID}); len(left) != 0 {
		t.Fatalf("tasks left: %d", len(left))
	}
}

func TestLinkCommits(t *testing.T) {
	_, work := newRepos(t)
	st := testStore(t)
	ctx := context.Background()
	m := New(st)

	p, err := st.CreateProject(store.Project{Name: "w", LocalDir: work, Kind: store.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	// "second #3" in history predates the task: the first snapshot is only a baseline.
	for i := 0; i < 3; i++ {
		if _, err := st.CreateTask(store.Task{ProjectID: p.ID, Title: "t"}); err != nil {
			t.Fatal(err)
		}
	}
	m.Refresh(ctx, p)
	if t3, _ := st.GetTaskByNumber(p.ID, 3); len(t3.Commits) != 0 {
		t.Fatalf("baseline linked old history: %+v", t3.Commits)
	}

	write(t, filepath.Join(work, "x.txt"), "x\n")
	run(t, work, "add", ".")
	run(t, work, "commit", "-m", "work on #1")
	write(t, filepath.Join(work, "y.txt"), "y\n")
	run(t, work, "add", ".")
	run(t, work, "commit", "-m", "fixes #2", "-m", "also #1")
	m.Refresh(ctx, p)

	t1, _ := st.GetTaskByNumber(p.ID, 1)
	t2, _ := st.GetTaskByNumber(p.ID, 2)
	if len(t1.Commits) != 2 || t1.Status != store.TaskTodo {
		t.Fatalf("t1: %+v", t1)
	}
	if len(t2.Commits) != 1 || t2.Status != store.TaskDone || t2.ClosedByCommit == "" || !t2.Commits[0].Closes {
		t.Fatalf("t2: %+v", t2)
	}
	// Refreshing again does not duplicate links.
	m.Refresh(ctx, p)
	if again, _ := st.GetTaskByNumber(p.ID, 1); len(again.Commits) != 2 {
		t.Fatalf("duplicated: %d", len(again.Commits))
	}
}

func TestListAllTasksEndpoint(t *testing.T) {
	st := testStore(t)
	m := New(st)
	r := chi.NewRouter()
	m.Mount(r)

	p1, err := st.CreateProject(store.Project{Name: "Alpha", Kind: store.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	p2, err := st.CreateProject(store.Project{Name: "Beta", Kind: store.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	ms, err := st.CreateMilestone(store.Milestone{ProjectID: p1.ID, Title: "M1", RemindMinutes: -1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTask(store.Task{ProjectID: p1.ID, MilestoneID: ms.ID, Title: "Open A", Status: store.TaskTodo}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTask(store.Task{ProjectID: p1.ID, Title: "Done A", Status: store.TaskDone}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTask(store.Task{ProjectID: p2.ID, Title: "Doing B", Status: store.TaskDoing}); err != nil {
		t.Fatal(err)
	}

	get := func(path string) []AggregatedTask {
		t.Helper()
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s -> %d: %s", path, rec.Code, rec.Body.String())
		}
		var out struct {
			Tasks []AggregatedTask `json:"tasks"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Tasks
	}

	openTasks := get("/projects-hub/tasks?status=open")
	if len(openTasks) != 2 {
		t.Fatalf("open tasks len = %d, want 2: %+v", len(openTasks), openTasks)
	}
	if openTasks[0].ProjectName != "Alpha" || openTasks[0].MilestoneTitle != "M1" {
		t.Fatalf("enriched names missing: %+v", openTasks[0])
	}

	doneTasks := get("/projects-hub/tasks?status=done")
	if len(doneTasks) != 1 || doneTasks[0].Title != "Done A" {
		t.Fatalf("done tasks mismatch: %+v", doneTasks)
	}

	allP1 := get("/projects-hub/tasks?status=all&project_id=" + p1.ID)
	if len(allP1) != 2 {
		t.Fatalf("all p1 tasks len = %d, want 2", len(allP1))
	}
}
