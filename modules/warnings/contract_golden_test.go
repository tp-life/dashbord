package warnings

import (
	"path/filepath"
	"testing"

	"github.com/tp-life/workbench/moduletest"

	"dashbord/modules/warnings/contract"
)

// The wire shape of every typed warnings capability is locked (a .v1 capability only gains optional fields).
func TestContractGoldenJSON(t *testing.T) {
	golden := func(name string, v any) {
		t.Helper()
		moduletest.GoldenJSON(t, filepath.Join("testdata", "contract", name+".json"), v)
	}
	golden(contract.GetSummaryV1.ID+".req", contract.GetSummaryReq{ID: "w1"})
	golden(contract.GetSummaryV1.ID+".res", contract.Summary{Text: "磁盘将满", Level: "warn", Status: "open", Found: true})
	golden(contract.DetachNoteV1.ID+".req", contract.DetachNoteReq{NoteID: "n1", EmitSync: true})
	golden(contract.DetachNoteV1.ID+".res", contract.DetachNoteRes{OK: true})
}
