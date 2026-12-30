// 授权摘要需要区分实际配置变更和运行现场变化，不依赖数据库时间戳分辨率。
package deployer

import (
	"testing"
	"time"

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

// TestReleaseEvidenceBinding 接收 t（*testing.T），无返回值。预检等级、跳板凭据或本机密钥可用性变化均不能沿用旧确认。
func TestReleaseEvidenceBinding(t *testing.T) {
	now := time.Now()
	d := &deploymodel.Deployment{ID: "d", ProjectID: "p", HostID: "h"}
	p := &records.Project{ID: "p"}
	jump := &deploymodel.Host{ID: "j", Password: "first"}
	h := &deploymodel.Host{ID: "h", Status: "online", LastCheckedAt: &now, DiskUsage: 60, JumpChain: []*deploymodel.Host{jump}}
	original, _, err := BindReleaseTarget(d, p, h)
	if err != nil {
		t.Fatal(err)
	}
	h.CPUUsage, h.DiskUsage, h.UpdatedAt, jump.UpdatedAt = 70, 62, now, now
	if got, _, err := BindReleaseTarget(d, p, h); err != nil || got != original {
		t.Fatal("同级巡检刷新使确认失效", err)
	}
	jump.Password = "second"
	if got, _, err := BindReleaseTarget(d, p, h); err != nil || got == original {
		t.Fatal("跳板凭据替换未识别", err)
	}
	jump.Password, jump.KeyFileMissing = "first", true
	if _, _, err := BindReleaseTarget(d, p, h); err == nil {
		t.Fatal("缺失跳板密钥仍允许预览")
	}
	jump.KeyFileMissing, h.DiskUsage = false, 90
	if got, _, err := BindReleaseTarget(d, p, h); err != nil || got == original {
		t.Fatal("磁盘预警仍使用原确认", err)
	}
	h.DiskUsage = 100
	if _, _, err := BindReleaseTarget(d, p, h); err == nil {
		t.Fatal("磁盘已满仍允许预览")
	}
	stale := now.Add(-6 * time.Minute)
	h.DiskUsage, h.LastCheckedAt = 60, &stale
	if got, _, err := BindReleaseTarget(d, p, h); err != nil || got == original {
		t.Fatal("巡检过期仍使用原确认", err)
	}
}
