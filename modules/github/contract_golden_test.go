package github

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/tp-life/workbench/moduletest"

	"dashbord/modules/github/contract"
)

// The wire shape of every typed github capability is locked (a .v1 capability only gains optional fields).
func TestContractGoldenJSON(t *testing.T) {
	golden := func(name string, v any) {
		t.Helper()
		moduletest.GoldenJSON(t, filepath.Join("testdata", "contract", name+".json"), v)
	}
	golden(contract.RestoreLegacySettingsV1.ID+".req", contract.RestoreLegacySettingsReq{Payload: json.RawMessage(`{"token":"t"}`)})
	golden(contract.RestoreLegacySettingsV1.ID+".res", contract.RestoreLegacySettingsRes{})
}
