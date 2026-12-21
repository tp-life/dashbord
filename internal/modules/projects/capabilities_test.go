package projects

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"dashbord/internal/broker"
	"dashbord/internal/crypto"
	"dashbord/internal/events"
	"dashbord/internal/module"
	"dashbord/internal/store"
)

func TestProjectsCapabilitiesFullFidelity(t *testing.T) {
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "k"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	m := New(st)
	m.Events = events.New()

	b := broker.New(nil, nil, nil)
	m.RegisterCapabilities(b)

	proj, err := st.CreateProject(store.Project{
		Name:     "Dashbord Host",
		Slug:     "dashbord-host",
		LocalDir: "/Users/secret/code/dashbord",
		Kind:     "code",
	})
	if err != nil {
		t.Fatal(err)
	}
	ghRepo := "tp-life/dashbord"
	if _, err := st.UpdateProjectMeta(proj.ID, store.ProjectMeta{GithubRepo: &ghRepo}); err != nil {
		t.Fatal(err)
	}

	pluginCaller := broker.Caller{
		ID:     "kanban-helper",
		Kind:   module.KindPlugin,
		Grants: []string{"cap:projects.get.v1", "cap:projects.create_task.v1", "cap:projects.list_tasks.v1"},
	}

	// 1. projects.create_task.v1 creates numbered task and updates open_tasks count.
	taskRaw, err := b.Call(context.Background(), pluginCaller, "projects.create_task.v1", json.RawMessage(`{
		"project_id": "`+proj.ID+`",
		"title": "补齐全部模块能力导出",
		"priority": 3
	}`))
	if err != nil {
		t.Fatalf("projects.create_task.v1 failed: %v", err)
	}
	createdTask := taskRaw.(*store.Task)
	if createdTask.Number != 1 || createdTask.Title != "补齐全部模块能力导出" {
		t.Fatalf("unexpected created task: %+v", createdTask)
	}

	// 2. projects.get.v1 strips local_dir for external plugins while returning open_tasks count.
	getRaw, err := b.Call(context.Background(), pluginCaller, "projects.get.v1", json.RawMessage(`{"id":"`+proj.ID+`"}`))
	if err != nil {
		t.Fatalf("projects.get.v1 failed: %v", err)
	}
	getMap := getRaw.(map[string]any)
	if _, hasLocalDir := getMap["local_dir"]; hasLocalDir {
		t.Fatal("external caller must not receive host local_dir from projects.get.v1")
	}
	if getMap["open_tasks"].(int) != 1 || getMap["github_repo"].(string) != "tp-life/dashbord" {
		t.Fatalf("unexpected projects.get.v1 payload: %#v", getMap)
	}

	// 3. projects.list_tasks.v1 returns enriched AggregatedTask list.
	tasksRaw, err := b.Call(context.Background(), pluginCaller, "projects.list_tasks.v1", json.RawMessage(`{
		"project_id": "`+proj.ID+`",
		"status": "open"
	}`))
	if err != nil {
		t.Fatalf("projects.list_tasks.v1 failed: %v", err)
	}
	tasks := tasksRaw.(map[string]any)["tasks"].([]AggregatedTask)
	if len(tasks) != 1 || tasks[0].ProjectName != "Dashbord Host" {
		t.Fatalf("unexpected projects.list_tasks.v1 result: %+v", tasks)
	}
}
