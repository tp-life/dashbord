package deploy

import (
	"path/filepath"
	"testing"

	"github.com/tp-life/workbench/moduletest"

	"dashbord/modules/deploy/contract"
)

// The wire shape of every typed deploy capability is locked (a .v1 capability only gains optional fields).
func TestContractGoldenJSON(t *testing.T) {
	golden := func(name string, v any) {
		t.Helper()
		moduletest.GoldenJSON(t, filepath.Join("testdata", "contract", name+".json"), v)
	}
	golden(contract.HostLookupV1.ID+".req", contract.HostLookupReq{ID: "h1"})
	golden(contract.EventHostDeleted+".event", contract.HostDeletedEvent{HostID: "h1"})
	golden(contract.HostLookupV1.ID+".res", contract.HostLookupRes{Found: true, Name: "prod"})
}
