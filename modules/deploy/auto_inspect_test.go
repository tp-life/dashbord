package deploy

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tp-life/workbench/events"

	"dashbord/modules/deploy/deployer"
	"dashbord/modules/deploy/deploytest"
	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
	hostmodel "dashbord/modules/hostkit/model"
)

// TestAutoInspectRunsImmediatelyOnEnable 验证开启后台定时巡检后会立即异步完成首轮探测并更新运行证据，无需干等首个周期。
func TestAutoInspectRunsImmediatelyOnEnable(t *testing.T) {
	st := deploytest.Open(t)
	dir := t.TempDir()
	relDir := filepath.Join(dir, "releases", "v1")
	if err := os.MkdirAll(relDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(relDir, filepath.Join(dir, "current")); err != nil {
		t.Fatal(err)
	}
	p, err := st.CreateProject(records.Project{Name: "site", Slug: "site", ServiceType: "frontend"})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := st.CreateDeployment(deploymodel.Deployment{
		ProjectID:   p.ID,
		HostID:      hostmodel.LocalHostID,
		RemoteDir:   dir,
		ProcessMode: "static",
	})
	if err != nil {
		t.Fatal(err)
	}

	bus := events.New()
	inspected := make(chan struct{}, 1)
	bus.Tap(func(ev events.Event) {
		if ev.Type == "deploy.inspected" {
			select {
			case inspected <- struct{}{}:
			default:
			}
		}
	})

	srv := NewServer(st, &deployer.Engine{Store: st})
	srv.SetEvents(bus)
	srv.AutoInspectMinutes = func() int { return 3 }
	srv.Start()
	defer srv.Close()

	select {
	case <-inspected:
	case <-time.After(3 * time.Second):
		t.Fatal("expected initial auto-inspect round to run immediately upon enable")
	}

	fresh, err := st.GetDeployment(dep.ID)
	if err != nil {
		t.Fatal(err)
	}
	signals, err := st.RuntimeSignals(t.Context(), []deploymodel.Deployment{*fresh}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	sig := signals[dep.ID]
	if !sig.Reachable || sig.Status != "running" {
		t.Fatalf("expected local static deployment to be probed as running, got %+v", sig)
	}
}
