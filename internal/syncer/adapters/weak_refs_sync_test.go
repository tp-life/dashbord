package adapters_test

import (
	"context"
	"testing"

	"github.com/tp-life/workbench/syncer"

	"dashbord/internal/store"
	"dashbord/modules/notes"
	modprojects "dashbord/modules/projects"
	modschedule "dashbord/modules/schedule"
)

// Deleting a project or a note on one device unlinks the todos referencing it on both: the device
// that deleted records the unlink (schedule handles projects.deleted / notes.purged), the other
// unlinks its copy when the tombstone arrives without recording anything, and a second sync then
// uploads nothing.
func TestWeakRefCleanupAcrossDevices(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModProjects: true, store.SyncModSchedule: true, store.SyncModNotes: true}
	devA := newProjectsTestDevice(t, be, "Mac-A", mods)
	devB := newProjectsTestDevice(t, be, "Linux-B", mods)
	wiredA, wiredB := wireDevice(t, devA), wireDevice(t, devB)
	ctx := context.Background()
	syncAll := func(devs ...*testDevice) {
		t.Helper()
		for _, d := range devs {
			if _, err := d.eng.RunSync(ctx, nil); err != nil {
				t.Fatal(err)
			}
		}
	}

	p, err := devA.st.ProjectsStore().CreateProject(modprojects.Project{Name: "web", Slug: "web", Kind: modprojects.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	n, err := devA.st.NotesStore().CreateNote(notes.Note{Title: "方案"})
	if err != nil {
		t.Fatal(err)
	}
	td, err := devA.st.ScheduleStore().CreateScheduleTodo(modschedule.ScheduleTodo{Title: "上线", ProjectID: p.ID, NoteID: n.ID, AllDay: true})
	if err != nil {
		t.Fatal(err)
	}
	syncAll(devA, devB)
	if got, err := devB.st.ScheduleStore().GetScheduleTodo(td.ID); err != nil || got.ProjectID != p.ID || got.NoteID != n.ID {
		t.Fatalf("B todo before delete: %+v %v", got, err)
	}

	if err := devA.st.ProjectsStore().DeleteProject(p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.st.NotesStore().DeleteNote(n.ID); err != nil {
		t.Fatal(err)
	}
	wiredA.settle()
	if got, _ := devA.st.ScheduleStore().GetScheduleTodo(td.ID); got.ProjectID != "" || got.NoteID != "" {
		t.Fatalf("A todo still linked: %+v", got)
	}
	syncAll(devA, devB)
	wiredB.settle()
	if got, err := devB.st.ScheduleStore().GetScheduleTodo(td.ID); err != nil || got.ProjectID != "" || got.NoteID != "" {
		t.Fatalf("B todo still linked: %+v %v", got, err)
	}

	be.ResetStats()
	syncAll(devB, devA, devB)
	if be.UploadedBytes != 0 {
		t.Fatalf("second sync uploaded %d bytes", be.UploadedBytes)
	}

	// A remote tombstone alone (the todo update not synced yet) also unlinks B's copy, locally.
	p2, _ := devA.st.ProjectsStore().CreateProject(modprojects.Project{Name: "api", Slug: "api", Kind: modprojects.ProjectKindCode})
	td2, _ := devB.st.ScheduleStore().CreateScheduleTodo(modschedule.ScheduleTodo{Title: "接口", AllDay: true})
	syncAll(devA, devB)
	if _, err := devB.st.ScheduleStore().UpdateScheduleTodo(td2.ID, modschedule.ScheduleTodo{Title: "接口", ProjectID: p2.ID, AllDay: true}); err != nil {
		t.Fatal(err)
	}
	syncAll(devB, devA)
	if err := devA.st.ProjectsStore().DeleteProject(p2.ID); err != nil {
		t.Fatal(err)
	}
	wiredA.settle()
	syncAll(devA, devB)
	wiredB.settle()
	syncAll(devB, devA)
	wiredA.settle()
	for _, d := range []*testDevice{devA, devB} {
		if got, err := d.st.ScheduleStore().GetScheduleTodo(td2.ID); err != nil || got.ProjectID != "" {
			t.Fatalf("todo still linked after remote delete: %+v %v", got, err)
		}
	}
	be.ResetStats()
	syncAll(devB, devA, devB)
	if be.UploadedBytes != 0 {
		t.Fatalf("second sync after remote delete uploaded %d bytes", be.UploadedBytes)
	}
}
