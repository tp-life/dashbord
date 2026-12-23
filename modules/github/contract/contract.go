// Package contract is github's (Star 管理) public capability contract: IDs and request/response
// shapes only.
package contract

import (
	"encoding/json"

	"github.com/tp-life/workbench/broker"
)

// ModuleID is the provider module's ID.
const ModuleID = "github"

// RestoreLegacySettingsV1 restores a `github_settings` record found in a 开发 (devtools) snapshot
// taken before GitHub became its own sync module (compiled_only; sync restore path, records no
// sync change).
var RestoreLegacySettingsV1 = broker.Cap[RestoreLegacySettingsReq, RestoreLegacySettingsRes]("github.restore_legacy_settings.v1")

// RestoreLegacySettingsReq carries the legacy record's payload verbatim.
type RestoreLegacySettingsReq struct {
	Payload json.RawMessage `json:"payload"`
}

// RestoreLegacySettingsRes is empty.
type RestoreLegacySettingsRes struct{}
