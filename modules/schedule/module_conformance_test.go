package schedule

import (
	"testing"

	"github.com/tp-life/dashbord/pkg/workbench/broker"
	"github.com/tp-life/dashbord/pkg/workbench/events"
	"github.com/tp-life/dashbord/pkg/workbench/module"
	"github.com/tp-life/dashbord/pkg/workbench/moduletest"
	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
)

func TestScheduleModuleFrameworkConformance(t *testing.T) {
	moduletest.VerifyModule(t, moduletest.Spec{
		Factory: func(t *testing.T, wb *wbstore.Store, bus *events.Bus, brk *broker.Broker) module.Module {
			return New(wb, bus, brk)
		},
		ExpectedModuleID: "schedule",
		SampleGETRoute:   "/api/schedule/settings",
		ExpectedCapabilities: []string{
			"schedule.list_events.v1",
			"schedule.create_event.v1",
			"schedule.list_todos.v1",
			"schedule.create_todo.v1",
			"schedule.complete_todo.v1",
			"schedule.upcoming.v1",
			"schedule.today_focus.v1",
		},
	})
}
