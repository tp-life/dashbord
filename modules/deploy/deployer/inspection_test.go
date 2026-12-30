// 通过部署模块自身的本机静态站点夹具区分被动观察与显式探活，不使用真实目标机器。
package deployer_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"dashbord/modules/deploy/deployer"
	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/monitor"
)

// TestManualInspection 接收 t（*testing.T，临时站点上下文），无返回值。
// 被动检查触发请求、手动探活重复访问、混淆目录和记录版本或把失败响应解释为成功时报告失败。
func TestManualInspection(t *testing.T) {
	_, st, d, _ := releaseFixture(t)
	var requests atomic.Int32
	// 处理 w（HTTP 响应）与未使用的请求，只返回失败状态码，计数器同时供测试线程读取，无返回值与错误。
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer endpoint.Close()
	d.HealthCheckType, d.HealthCheckTarget = "http", endpoint.URL
	d, err := st.UpdateDeployment(d.ID, *d)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(d.RemoteDir, "releases", "actual")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, filepath.Join(d.RemoteDir, "current")); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateDeploymentRuntime(d.ID, "previous", "running", "", true); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	current, err := monitor.CheckDeploymentStatus(ctx, st, d.ID)
	if err != nil || requests.Load() != 0 {
		t.Fatal("普通巡检不应访问探活地址", err)
	}
	current, err = monitor.InspectInstance(ctx, st, nil, current, deployer.InspectHealth)
	if err != nil || requests.Load() != 1 {
		t.Fatal("手动检查应只请求一次", err)
	}
	views, err := st.RuntimeSignals(ctx, []deploymodel.Deployment{*current}, time.Now().UTC())
	v := views[d.ID]
	if err != nil || v.Pointer != "drift" || v.Status != "running" || v.Health != "failed" || current.CurrentRelease != "previous" {
		t.Fatal(v, err)
	}
}
