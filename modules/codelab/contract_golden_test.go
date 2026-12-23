package codelab

import (
	"path/filepath"
	"testing"

	"github.com/tp-life/workbench/moduletest"

	"dashbord/modules/codelab/contract"
)

// The wire shape of every typed codelab capability is locked (a .v1 capability only gains optional fields).
func TestContractGoldenJSON(t *testing.T) {
	golden := func(name string, v any) {
		t.Helper()
		moduletest.GoldenJSON(t, filepath.Join("testdata", "contract", name+".json"), v)
	}
	golden(contract.ActivityV1.ID+".req", contract.ActivityReq{})
	golden(contract.ActivityV1.ID+".res", contract.Activity{DoneAt: []int64{1766478600}})
}
