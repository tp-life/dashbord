package projects

import (
	"path/filepath"
	"testing"

	"github.com/tp-life/workbench/moduletest"

	"dashbord/modules/projects/contract"
)

// The wire shape of every typed projects capability is locked (a .v1 capability only gains optional fields).
func TestContractGoldenJSON(t *testing.T) {
	golden := func(name string, v any) {
		t.Helper()
		moduletest.GoldenJSON(t, filepath.Join("testdata", "contract", name+".json"), v)
	}
	golden(contract.LocalRefsV1.ID+".req", contract.LocalRefsReq{ID: "p1"})
	golden(contract.EventDeleted+".event", contract.DeletedEvent{ProjectID: "p1", FromSync: true})
	golden(contract.LocalRefsV1.ID+".res", contract.LocalRefs{Projects: []contract.LocalRef{{ID: "p1", Name: "项目", LocalDir: "~/code/p"}}})
}
