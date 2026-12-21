package adapters

import (
	"encoding/json"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
	modpractice "github.com/tp-life/dashbord/modules/practice"
)

// NewPracticeAdapter delegates to standalone modules/practice's PracticeAdapter.
func NewPracticeAdapter(st *store.Store) *modpractice.PracticeAdapter {
	return modpractice.NewPracticeAdapter(st.PracticeStore())
}

// makeRec is retained for adapters still in internal/syncer/adapters (e.g. codelab.go).
func makeRec(entityType, entityID string, payload any) syncer.ChangeRecord {
	raw, _ := json.Marshal(payload)
	h, _ := syncer.CanonicalHash(payload)
	return syncer.ChangeRecord{EntityType: entityType, EntityID: entityID, Hash: h, Payload: raw}
}
