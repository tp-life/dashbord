package adapters_test

import (
	"path/filepath"
	"testing"

	"github.com/tp-life/workbench"
	"github.com/tp-life/workbench/features"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/moduletest"
	wbsyncer "github.com/tp-life/workbench/syncer"

	"dashbord/internal/store"
	"dashbord/internal/syncer/adapters"
	"dashbord/modules/notes"
	modschedule "dashbord/modules/schedule"
	modwarnings "dashbord/modules/warnings"
)

// wiredDevice is the business modules of one test device registered on a kernel App over the
// device's database, as cmd/dashbord does: cross-module cleanup (notes.purged, …) and reads
// (notes.meta.v1, …) then work across the stores the sync adapters write through.
type wiredDevice struct {
	app      *workbench.App
	notes    *notes.Module
	schedule *modschedule.Module
	warnings *modwarnings.Module
}

func wireDevice(t *testing.T, d *testDevice) *wiredDevice {
	t.Helper()
	wb, err := d.st.WorkbenchStore()
	if err != nil {
		t.Fatal(err)
	}
	app, _ := moduletest.NewHost(t, "adapters", workbench.WithExistingStore(wb), workbench.WithHostSchema(), workbench.WithFeatures(
		features.Feature{ID: "notes", Title: "笔记", DefaultEnabled: true},
		features.Feature{ID: "schedule", Title: "日程", DefaultEnabled: true},
		features.Feature{ID: "warnings", Title: "警示", DefaultEnabled: true},
	))
	d.st.SetPublisher(app.Bus().Publish)
	w := &wiredDevice{
		app:      app,
		notes:    notes.NewWithStore(d.st.NotesStore(), filepath.Join(d.dir, "notes-assets")),
		schedule: modschedule.New(wb, nil, nil),
		warnings: modwarnings.NewWithStore(d.st.WarningsStore()),
	}
	if err := app.Register([]module.Module{w.notes, w.schedule, w.warnings}...); err != nil {
		t.Fatalf("register: %v", err)
	}
	return w
}

// settle waits until every bus subscriber has handled what was published so far.
func (w *wiredDevice) settle() { w.app.Bus().Wait() }

// newPrefsAdapter is the "preferences" adapter as cmd/dashbord assembles it: the host's items plus
// those notes and schedule contribute (App.PrefSpecs).
func newPrefsAdapter(st *store.Store) *wbsyncer.PreferencesAdapter {
	specs := append(st.NotesStore().PrefSpecs(), st.ScheduleStore().PrefSpecs()...)
	return adapters.NewPreferencesAdapter(st, specs...)
}
