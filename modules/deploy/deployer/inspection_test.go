// 通过部署模块自身的本机静态站点夹具区分被动观察与显式探活，不使用真实目标机器。
package deployer_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"dashbord/modules/deploy/deployer"
	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/monitor"
)

// TestReleaseObservation 接收 t（*testing.T），无返回值。观察窗只采样一次时也要核对响应后指向，不得用重试遮蔽首次失败。
func TestReleaseObservation(t *testing.T) {
	eng, st, d, _ := releaseFixture(t)
	link := filepath.Join(d.RemoteDir, "current")
	var requests, mode atomic.Int32
	// 接收响应写入器与请求，无返回值。通过原子变量切换样本，避免处理请求的协程与测试线程产生数据竞态。
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		switch mode.Swap(0) {
		case 1:
			w.WriteHeader(http.StatusServiceUnavailable)
		case 2:
			if err := os.Remove(link); err != nil {
				t.Error(err)
			}
		}
	}))
	defer endpoint.Close()
	d.HealthCheckType, d.HealthCheckTarget = "http", endpoint.URL
	before, err := st.UpdateDeployment(d.ID, *d)
	if err != nil {
		t.Fatal(err)
	}
	r, err := eng.Deploy(t.Context(), d.ID, deployer.DeployOptions{SkipBuild: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, sample := range []int32{0, 1, 2} {
		requests.Store(0)
		mode.Store(sample)
		err := eng.ObserveRelease(t.Context(), before, r, time.Nanosecond)
		if (err != nil) != (sample != 0) || requests.Load() != 1 {
			t.Fatalf("观察样本 %d 请求次数 %d 结果 %v", sample, requests.Load(), err)
		}
	}
}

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
	// 使用旧页面的路径摘要时必须在拨号及探活之前拒绝，不能因为主机标识相同就使用新的连接参数。
	if _, err := monitor.InspectInstanceChecked(ctx, st, nil, current, deployer.InspectHealth, "stale"); !errors.Is(err, delivery.ErrTargetChanged) || requests.Load() != 0 {
		t.Fatal("旧路径触发探活或未返回目标变化错误", err)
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

// TestDeployRecordsImmediateRuntimeSignal 验证发版成功后无需再次手动巡检，RuntimeSignals 即可立即读到运行中、指向一致及健康通过证据。
func TestDeployRecordsImmediateRuntimeSignal(t *testing.T) {
	eng, st, d, _ := releaseFixture(t)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer endpoint.Close()

	d.HealthCheckType, d.HealthCheckTarget = "http", endpoint.URL
	if _, err := st.UpdateDeployment(d.ID, *d); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Deploy(t.Context(), d.ID, deployer.DeployOptions{SkipBuild: true}, nil); err != nil {
		t.Fatal(err)
	}
	after, err := st.GetDeployment(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	signals, err := st.RuntimeSignals(t.Context(), []deploymodel.Deployment{*after}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	sig := signals[d.ID]
	if !sig.Reachable || sig.Status != "running" || sig.Pointer != "matched" || sig.Health != "passed" || sig.CheckedAt == nil {
		t.Fatalf("expected immediate post-deploy runtime signal, got %+v", sig)
	}
}
