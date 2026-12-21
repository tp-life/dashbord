package adapters

import (
	"encoding/json"
	"time"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
)

func truncTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC().Truncate(time.Second)
	return &u
}

type lwwEntitySpec struct {
	Module             string
	EntityType         string
	Rec                syncer.ChangeRecord
	Base               *store.SyncState
	Opts               syncer.ApplyOpts
	LoadLocal          func() (exists bool, hash string, raw json.RawMessage, label string, err error)
	RemoteLabel        func() string
	ApplyRemote        func() (applied bool, err error)
	DeleteLocal        func() error
	DeleteLocalApplied func() (applied bool, err error)
	DeferWhenUnapplied bool
}

// applyStandardLWW executes unified three-way HLC LWW + Edit-Wins over Delete + Conflict Center backup.
func applyStandardLWW(sp lwwEntitySpec) (syncer.ApplyResult, error) {
	exists, localHash, localRaw, localLabel, err := sp.LoadLocal()
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	dec := syncer.DecideEntity(syncer.DecideInput{
		Rec:           sp.Rec,
		Base:          sp.Base,
		LocalExists:   exists,
		LocalHash:     localHash,
		LocalDeviceID: sp.Opts.LocalDeviceID,
	})

	pickLabel := func() string {
		if localLabel != "" {
			return localLabel
		}
		if sp.RemoteLabel != nil {
			if rl := sp.RemoteLabel(); rl != "" {
				return rl
			}
		}
		return sp.EntityType + "/" + sp.Rec.EntityID
	}

	switch dec.Kind {
	case syncer.DecisionSkip:
		return syncer.ApplyResult{Applied: false}, nil

	case syncer.DecisionConverge:
		h := sp.Rec.Hash
		if sp.Rec.Deleted {
			h = "deleted"
		}
		return syncer.ApplyResult{Applied: true, NewHash: h, NewHLC: dec.BestHLC}, nil

	case syncer.DecisionDeleteLocal:
		if sp.DeleteLocalApplied != nil {
			applied, err := sp.DeleteLocalApplied()
			if err != nil {
				return syncer.ApplyResult{}, err
			}
			if !applied {
				return syncer.ApplyResult{Applied: false, Deferred: sp.DeferWhenUnapplied}, nil
			}
		} else if sp.DeleteLocal != nil {
			if err := sp.DeleteLocal(); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: sp.Rec.HLC, NotifyChange: true}, nil

	case syncer.DecisionKeepLocal:
		var conf *store.SyncConflict
		if dec.Conflict {
			var remRaw json.RawMessage
			if !sp.Rec.Deleted {
				remRaw = sp.Rec.Payload
			}
			conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
				Module:           sp.Module,
				EntityType:       sp.EntityType,
				EntityID:         sp.Rec.EntityID,
				Kind:             dec.ConflictKind,
				Winner:           "local",
				Label:            pickLabel(),
				LocalPayload:     localRaw,
				RemotePayload:    remRaw,
				LocalHLC:         dec.LocalHLC,
				RemoteHLC:        sp.Rec.HLC,
				RemoteDeviceName: sp.Rec.DeviceName,
			})
		}
		baseHash := sp.Rec.Hash
		if sp.Rec.Deleted {
			baseHash = "deleted"
		}
		return syncer.ApplyResult{
			Applied:   false,
			NeedsPush: true,
			NewHash:   baseHash,
			NewHLC:    sp.Rec.HLC,
			Conflict:  conf,
		}, nil

	case syncer.DecisionApplyRemote:
		applied, err := sp.ApplyRemote()
		if err != nil {
			return syncer.ApplyResult{}, err
		}
		if !applied {
			return syncer.ApplyResult{Applied: false, Deferred: sp.DeferWhenUnapplied}, nil
		}
		var conf *store.SyncConflict
		if dec.Conflict {
			conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
				Module:           sp.Module,
				EntityType:       sp.EntityType,
				EntityID:         sp.Rec.EntityID,
				Kind:             dec.ConflictKind,
				Winner:           "remote",
				Label:            pickLabel(),
				LocalPayload:     localRaw,
				RemotePayload:    sp.Rec.Payload,
				LocalHLC:         dec.LocalHLC,
				RemoteHLC:        sp.Rec.HLC,
				RemoteDeviceName: sp.Rec.DeviceName,
			})
		}
		return syncer.ApplyResult{
			Applied:      true,
			NewHash:      sp.Rec.Hash,
			NewHLC:       sp.Rec.HLC,
			Conflict:     conf,
			NotifyChange: true,
		}, nil
	}
	return syncer.ApplyResult{Applied: false}, nil
}

func marshalAndHash(v any) (json.RawMessage, string) {
	raw, _ := json.Marshal(v)
	h, _ := syncer.CanonicalHash(v)
	return raw, h
}
