// 授权摘要需要区分实际配置变更和运行现场变化，不依赖数据库时间戳分辨率。
package deployer

import (
	"testing"

	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
)

// TestReviewConfigurationBinding 接收 t（*testing.T），无返回值。相同配置时间下修改环境变量或跳板均必须撤销原授权。
func TestReviewConfigurationBinding(t *testing.T) {
	d := &deploymodel.Deployment{ID: "d", ProjectID: "p", HostID: "h", EnvVars: []deploymodel.EnvVar{{Key: "example", Value: "old"}}}
	p := &records.Project{ID: "p"}
	jump := &deploymodel.Host{ID: "gateway", Host: "first"}
	h := &deploymodel.Host{ID: "h", JumpChain: []*deploymodel.Host{jump}}
	original, err := BindTarget(d, p, h)
	if err != nil {
		t.Fatal(err)
	}
	d.RuntimeStatus = "running"
	h.CPUUsage = 70
	if got, err := BindTarget(d, p, h); err != nil || got != original {
		t.Fatal("运行指标使授权失效")
	}
	d.EnvVars[0].Value = "changed"
	if got, err := BindTarget(d, p, h); err != nil || got == original {
		t.Fatal("实例配置发生变化后原授权仍可用")
	}
	d.EnvVars[0].Value = "old"
	jump.Host = "another"
	if got, err := BindTarget(d, p, h); err != nil || got == original {
		t.Fatal("跳板变化后原授权仍可用")
	}
}
