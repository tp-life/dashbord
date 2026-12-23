package github

import (
	"context"
	"encoding/json"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/github/contract"
)

// provideLegacyRestore lets 开发's sync adapter hand back GitHub settings that pre-split devtools
// snapshots still carry (github.restore_legacy_settings.v1).
func (m *Module) provideLegacyRestore(b *broker.Broker) {
	_ = contract.RestoreLegacySettingsV1.Provide(b, contract.ModuleID, module.CapabilitySpec{
		Title:       "恢复旧版开发快照中的 GitHub 设置",
		Description: "GitHub 成为独立同步模块之前，其设置随「开发」快照保存；恢复这类快照时由开发模块转交（仅限编译期模块）",
		Effect:      "write",
		Visibility:  "compiled_only",
	}, func(_ context.Context, _ broker.Caller, req contract.RestoreLegacySettingsReq) (contract.RestoreLegacySettingsRes, error) {
		var cfg GitHubWatchSettings
		if err := json.Unmarshal(req.Payload, &cfg); err != nil {
			return contract.RestoreLegacySettingsRes{}, err
		}
		return contract.RestoreLegacySettingsRes{}, m.Store.SyncSaveGitHubWatchSettings(cfg)
	})
}
