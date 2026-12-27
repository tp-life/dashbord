package push

import "github.com/tp-life/workbench/module"

// Manifest marks push as infrastructure: routes and event subscriptions, no UI module of its own.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "提醒推送",
		Description:     "Web Push 浏览器推送通道，订阅日程提醒与行情预警事件",
		Kind:            module.KindSystem,
		Enabled:         true,
		State:           "ok",
		Subscribes:      []string{EventTypeScheduleReminder, EventTypeMarketAlert},
	}
}
