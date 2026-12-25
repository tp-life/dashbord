package push

import (
	"testing"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/moduletest"
	wbstore "github.com/tp-life/workbench/store"
)

func TestPushModuleFrameworkConformance(t *testing.T) {
	moduletest.VerifyModule(t, moduletest.Spec{
		Factory: func(t *testing.T, wb *wbstore.Store, bus *events.Bus, _ *broker.Broker) module.Module {
			return New(wb, bus, "https://dash.example.com")
		},
		ExpectedModuleID: "push",
		SampleGETRoute:   "/api/push/key",
	})
}
