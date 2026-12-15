package projects

import (
	"encoding/json"
	"testing"

	"dashbord/internal/store"
)

func TestNoteTreeAndBatchArchive(t *testing.T) {
	st, _, h := newProjectsRouter(t)

	rootNote, err := st.CreateNote(store.Note{Title: "Alpha 文档", Content: "# Alpha"})
	if err != nil {
		t.Fatal(err)
	}
	childNote, err := st.CreateNote(store.Note{ParentID: rootNote.ID, Title: "架构设计", Content: "arch"})
	if err != nil {
		t.Fatal(err)
	}
	grandChild, err := st.CreateNote(store.Note{ParentID: childNote.ID, Title: "数据库设计", Content: "db"})
	if err != nil {
		t.Fatal(err)
	}

	p1, err := st.CreateProject(store.Project{Name: "Alpha", Slug: "alpha", Kind: store.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	p2, err := st.CreateProject(store.Project{Name: "Beta", Slug: "beta", Kind: store.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}

	// Unlinked note tree initially.
	rec := doReq(t, h, "GET", "/api/projects-hub/"+p1.ID+"/note-tree", nil)
	if rec.Code != 200 {
		t.Fatalf("note-tree unlinked failed: %d %s", rec.Code, rec.Body.String())
	}
	var tree struct {
		Status   string            `json:"status"`
		Root     *ProjectNoteNode  `json:"root"`
		Children []ProjectNoteNode `json:"children"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &tree)
	if tree.Status != "unlinked" || len(tree.Children) != 0 {
		t.Fatalf("expected unlinked, got %+v", tree)
	}

	// Link root note -> should return root + child + grandchild in order.
	_, err = st.UpdateProjectMeta(p1.ID, store.ProjectMeta{NoteID: &rootNote.ID})
	if err != nil {
		t.Fatal(err)
	}
	rec = doReq(t, h, "GET", "/api/projects-hub/"+p1.ID+"/note-tree", nil)
	if rec.Code != 200 {
		t.Fatalf("note-tree linked failed: %d %s", rec.Code, rec.Body.String())
	}
	tree = struct {
		Status   string            `json:"status"`
		Root     *ProjectNoteNode  `json:"root"`
		Children []ProjectNoteNode `json:"children"`
	}{}
	_ = json.Unmarshal(rec.Body.Bytes(), &tree)
	if tree.Status != "linked" || tree.Root == nil || tree.Root.ID != rootNote.ID || len(tree.Children) != 2 || tree.Children[1].ID != grandChild.ID || tree.Children[1].Depth != 2 {
		t.Fatalf("unexpected linked note tree: %+v", tree)
	}

	// Batch archive & unarchive.
	rec = doReq(t, h, "POST", "/api/projects-hub/batch", map[string]any{
		"action": "archive",
		"ids":    []string{p1.ID, p2.ID},
	})
	if rec.Code != 200 {
		t.Fatalf("batch archive failed: %d %s", rec.Code, rec.Body.String())
	}
	got1, _ := st.GetProject(p1.ID)
	got2, _ := st.GetProject(p2.ID)
	if !got1.Archived || !got2.Archived {
		t.Fatalf("expected both archived, got %v %v", got1.Archived, got2.Archived)
	}
	rec = doReq(t, h, "POST", "/api/projects-hub/batch", map[string]any{
		"action": "unarchive",
		"ids":    []string{p1.ID},
	})
	if rec.Code != 200 {
		t.Fatalf("batch unarchive failed: %d %s", rec.Code, rec.Body.String())
	}
	got1, _ = st.GetProject(p1.ID)
	if got1.Archived {
		t.Fatalf("expected p1 unarchived")
	}
}
