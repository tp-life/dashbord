package syncer

import (
	"time"

	"dashbord/internal/store"
	wbsyncer "github.com/tp-life/dashbord/pkg/workbench/syncer"
)

type (
	HLC   = wbsyncer.HLC
	Clock = wbsyncer.Clock
)

func ParseHLC(s string) (HLC, bool)                            { return wbsyncer.ParseHLC(s) }
func CompareHLC(a, b string) int                               { return wbsyncer.CompareHLC(a, b) }
func NewClock(deviceID string) *Clock                          { return wbsyncer.NewClock(deviceID) }
func EffectiveLocalHLC(base *store.SyncState, devID string) string {
	return wbsyncer.EffectiveLocalHLC(base, devID)
}
func RecordTime(rec ChangeRecord) time.Time { return wbsyncer.RecordTime(rec) }
func HLCTime(hlc string) time.Time          { return wbsyncer.HLCTime(hlc) }
