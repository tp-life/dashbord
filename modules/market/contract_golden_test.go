package market

import (
	"path/filepath"
	"testing"

	"github.com/tp-life/workbench/moduletest"

	"dashbord/modules/market/contract"
)

// The wire shape of every typed market capability is locked (a .v1 capability only gains optional fields).
func TestContractGoldenJSON(t *testing.T) {
	golden := func(name string, v any) {
		t.Helper()
		moduletest.GoldenJSON(t, filepath.Join("testdata", "contract", name+".json"), v)
	}
	golden(contract.NoteSnapshotV1.ID+".req", contract.SnapshotReq{Ref: "cn:600519", Period: "1d"})
	golden(contract.NoteSnapshotV1.ID+".res", contract.Snapshot{
		Ref: "cn:600519", Name: "贵州茅台", Code: "600519", Exchange: "SH", Period: "1d", Price: "1500.00", Change: "+12.00",
		ChangePct: 0.81, Time: "2026-12-23 15:00", Series: []float64{1488, 1500}, Base: 1488, UpGreen: false,
	})
}
