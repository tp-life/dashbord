// 本文件用阻断外部调用的替身验证旧版批量恢复入口。测试无需真实主机。
package deploy

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
)

// recoveryProbe 记录旧接口是否尝试控制任意实例，避免测试真的连接机器。
type recoveryProbe struct {
	records.Records
	attempts atomic.Int32
}

// ListDeployments 忽略项目与主机筛选（两个 string），返回模拟实例列表和 nil。
// 模拟主动停止、未知状态、离线及期望状态未经确认的实例，均不具备批量启动条件。
func (p *recoveryProbe) ListDeployments(string, string) ([]deploymodel.Deployment, error) {
	return []deploymodel.Deployment{
		{ID: "stopped", RuntimeStatus: "stopped", AutoStart: true},
		{ID: "unknown", RuntimeStatus: "unknown"},
		{ID: "offline", RuntimeStatus: "failed", HostStatus: "offline"},
		{ID: "maintenance", RuntimeStatus: "failed", HostStatus: "online", AutoStart: true},
	}, nil
}

// GetDeployment 接受 id（string，目标实例），返回空实例与固定错误以终止任何后续连接。
// 并发控制可能同时进入此处，计数使用原子操作，无须访问数据库。
func (p *recoveryProbe) GetDeployment(id string) (*deploymodel.Deployment, error) {
	p.attempts.Add(1)
	return nil, errors.New("禁止启动 " + id)
}

// TestRecoveryRequiresVerifiedIntent 接受 t（*testing.T），无返回值。
// 当未确认的批量请求启动目标或返回成功时失败，覆盖损坏请求退化成全量的情况。
func TestRecoveryRequiresVerifiedIntent(t *testing.T) {
	for _, body := range []string{"{}", `{"host_id":"host"}`, "{"} {
		probe := &recoveryProbe{}
		s := &Server{Store: probe}
		w := httptest.NewRecorder()
		s.handleRecoverStopped(w, httptest.NewRequest(http.MethodPost, "/recover-stopped", strings.NewReader(body)))
		if w.Code != http.StatusConflict || probe.attempts.Load() != 0 {
			t.Errorf("未核实的请求得到 %d 并尝试控制 %d 个实例", w.Code, probe.attempts.Load())
		}
	}
}
