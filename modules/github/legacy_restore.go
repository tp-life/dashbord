package github

import (
	"context"
	"encoding/json"

	"github.com/tp-life/workbench/broker"

	"dashbord/modules/github/contract"
)

// provideLegacyRestore lets 开发's sync adapter hand back GitHub settings that pre-split devtools
// snapshots still carry (github.restore_legacy_settings.v1).
func (m *Module) provideLegacyRestore(b *broker.Broker) {
	_ = contract.RestoreLegacySettingsV1.Provide(b, contract.ModuleID, m.Manifest().MustCapability(contract.RestoreLegacySettingsV1.ID),
		func(_ context.Context, _ broker.Caller, req contract.RestoreLegacySettingsReq) (contract.RestoreLegacySettingsRes, error) {
		var cfg GitHubWatchSettings
		if err := json.Unmarshal(req.Payload, &cfg); err != nil {
			return contract.RestoreLegacySettingsRes{}, err
		}
		return contract.RestoreLegacySettingsRes{}, m.Store.SyncSaveGitHubWatchSettings(cfg)
	})
}
