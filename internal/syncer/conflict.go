package syncer

import (
	"dashbord/internal/store"
	wbsyncer "github.com/tp-life/dashbord/pkg/workbench/syncer"
)

type (
	DecisionKind        = wbsyncer.DecisionKind
	DecideInput         = wbsyncer.DecideInput
	Decision            = wbsyncer.Decision
	ConflictBuildParams = wbsyncer.ConflictBuildParams
)

const (
	DecisionSkip        = wbsyncer.DecisionSkip
	DecisionConverge    = wbsyncer.DecisionConverge
	DecisionApplyRemote = wbsyncer.DecisionApplyRemote
	DecisionDeleteLocal = wbsyncer.DecisionDeleteLocal
	DecisionKeepLocal   = wbsyncer.DecisionKeepLocal
	DecisionMerge       = wbsyncer.DecisionMerge
)

func DecideEntity(in DecideInput) Decision                         { return wbsyncer.DecideEntity(in) }
func NewConflictRecord(p ConflictBuildParams) *store.SyncConflict  { return wbsyncer.NewConflictRecord(p) }
func RedactPayloadForUI(raw string) any                            { return wbsyncer.RedactPayloadForUI(raw) }
