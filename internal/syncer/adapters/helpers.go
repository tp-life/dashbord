package adapters

import (
	"encoding/json"
	"time"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
	modnotes "github.com/tp-life/dashbord/modules/notes"
	modprojects "github.com/tp-life/dashbord/modules/projects"
)

type NotesAdapter = modnotes.NotesAdapter

func NewNotesAdapter(st *store.Store) *NotesAdapter {
	return modnotes.NewNotesAdapter(st.NotesStore())
}

type ProjectsAdapter = modprojects.ProjectsAdapter

func NewProjectsAdapter(st *store.Store) *ProjectsAdapter {
	return modprojects.NewProjectsAdapter(st.ProjectsStore())
}

func truncTimePtr(t *time.Time) *time.Time {
	return syncer.TruncTimePtr(t)
}

type lwwEntitySpec = syncer.LWWEntitySpec

func applyStandardLWW(sp lwwEntitySpec) (syncer.ApplyResult, error) {
	return syncer.ApplyStandardLWW(sp)
}

func marshalAndHash(v any) (json.RawMessage, string) {
	return syncer.MarshalAndHash(v)
}
