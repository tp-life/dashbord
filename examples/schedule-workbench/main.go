// Command schedule-workbench mounts the standalone, directly reusable `modules/schedule` module
// onto the pure Workbench Host Kernel (`pkg/workbench`) for 1:1 side-by-side comparison against
// classic Dashbord (`127.0.0.1:9527`) without touching `~/.dashbord/dashbord.db`:
//
//   - Default Listen Addr : 127.0.0.1:9547
//   - Isolated Data Dir   : ~/.schedule-workbench/ (schedule-workbench.db, schedule-workbench.lock, master.key)
//   - Env Override Prefix : SCHEDULE_WORKBENCH_ADDR, SCHEDULE_WORKBENCH_DATA_DIR, SCHEDULE_WORKBENCH_PROFILE
package main

import (
	"context"
	"errors"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/tp-life/dashbord/examples/schedule-workbench/webui"
	"github.com/tp-life/dashbord/modules/schedule"
	"github.com/tp-life/dashbord/pkg/workbench"
	"github.com/tp-life/dashbord/pkg/workbench/datadir"
	"github.com/tp-life/dashbord/pkg/workbench/store"
)

var version = "0.1.0"

func main() {
	app, err := workbench.New(workbench.BrandConfig{
		AppID:        "schedule-workbench",
		AppName:      "Workbench · 日程验证台",
		Tagline:      "基于纯 Workbench 微内核与独立复用模块 modules/schedule 1:1 重构的日程、GTD 待办与目标规划台",
		Version:      version,
		DefaultAddr:  "127.0.0.1:9547",
		PrimaryColor: "#3b6cf6",
		WebFS:        webui.FS(),
	})
	if errors.Is(err, datadir.ErrLocked) {
		log.Printf("%v", err)
		os.Exit(datadir.ExitLocked)
	}
	if errors.Is(err, store.ErrSchemaTooNew) || errors.Is(err, store.ErrModuleSchemaTooNew) {
		log.Printf("%v", err)
		os.Exit(datadir.ExitSchemaTooNew)
	}
	if err != nil {
		log.Fatalf("init schedule-workbench: %v", err)
	}

	sched := schedule.New(app.Store(), app.Events(), app.Broker())
	if err := app.Register(sched); err != nil {
		log.Fatalf("register schedule module: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := app.Run(ctx); err != nil {
		log.Fatalf("schedule-workbench stopped with error: %v", err)
	}
}
