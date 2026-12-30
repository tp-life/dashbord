// 许可回归场景只构造本模块端口的公开响应，不访问真实主机或项目存储。
package deploy

import (
	"context"
	"testing"
	"time"

	"dashbord/modules/deploy/deployer"
	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
)

// permissionSource 模拟已巡检实例和本机可用的项目能力。每次提供独立副本以便调整目标。
type permissionSource struct {
	records.Records
	dep           deploymodel.Deployment
	host          deploymodel.Host
	archived      bool
	interruptedAt time.Time
}

// GetDeployment 接收实例标识字符串，返回单实例副本，无错误。
func (p *permissionSource) GetDeployment(string) (*deploymodel.Deployment, error) {
	d := p.dep
	return &d, nil
}

// GetHost 接收主机标识字符串，返回当前主机副本，无错误。
func (p *permissionSource) GetHost(string) (*deploymodel.Host, error) { h := p.host; return &h, nil }

// GetProject 接收 id（项目标识），返回模拟的项目自动化许可，无错误。
func (p *permissionSource) GetProject(id string) (*records.Project, error) {
	return &records.Project{ID: id, AutomationAllowed: !p.archived}, nil
}

// RuntimeSignals 接收上下文、实例列表及 now（本机时间），返回当前可达的运行证据，无错误。
func (p *permissionSource) RuntimeSignals(_ context.Context, _ []deploymodel.Deployment, now time.Time) (map[string]delivery.RuntimeSignal, error) {
	return map[string]delivery.RuntimeSignal{p.dep.ID: {CheckedAt: &now, Status: "running", Reachable: true, Pointer: "matched", InterruptedAt: p.interruptedAt}}, nil
}

// TestRecoveryTicketScope 接收 t（测试上下文），无返回值。旧确认号重放、指纹变化、停服后续期或归档仍可授权时失败。
func TestRecoveryTicketScope(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	p := &permissionSource{
		dep: deploymodel.Deployment{ID: "i", ProjectID: "p", HostID: "h", UpdatedAt: now, ServiceName: "dashbord-demo", AutoStart: true,
			ProcessMode: "systemd", EnvironmentID: "test", EnvironmentName: "测试", EnvironmentRisk: "test", CurrentRelease: "v1"},
		host: deploymodel.Host{ID: "h", HostKeyFP: "known", Status: "online", LastCheckedAt: &now},
	}
	s := NewServer(p, &deployer.Engine{})
	if _, err := s.recoveryPreview(ctx, "i", nil); err == nil {
		t.Fatal("巡检关闭时发出了许可")
	}
	s.recovery.reset(time.Minute)
	// 离线前的在线标记即使搭配刚返回的实例采样，也不能替代近期机器巡检。
	old := now.Add(-delivery.InspectionLifetime)
	p.host.LastCheckedAt = &old
	if _, err := s.recoveryPreview(ctx, "i", nil); err == nil {
		t.Fatal("使用过期主机证据签发了许可")
	}
	p.host.LastCheckedAt = &now
	// 无参获取预览，返回已明确确认的请求，缺少预览号时直接报告场景失败。
	preview := func() recoveryRequest {
		t.Helper()
		v, err := s.recoveryPreview(ctx, "i", nil)
		if err != nil || v.Ticket == "" {
			t.Fatal("预览失败", err)
		}
		return recoveryRequest{Project: "p", Updated: now, Minutes: 30, Desired: true, Ticket: v.Ticket}
	}
	request := preview()
	p.interruptedAt = time.Now()
	if _, err := s.recoveryPreview(ctx, "i", &request); err == nil {
		t.Fatal("离线后重新上线仍沿用旧预览")
	}
	request = preview()
	p.host.JumpChain = []*deploymodel.Host{{ID: "jump", HostKeyFP: "jump-known"}}
	if _, err := s.recoveryPreview(ctx, "i", &request); err == nil {
		t.Fatal("跳板变化仍可确认")
	}
	request = preview()
	p.host.JumpChain[0].Password = "rotated"
	if _, err := s.recoveryPreview(ctx, "i", &request); err == nil {
		t.Fatal("跳板凭据轮换后仍可确认")
	}
	request = preview()
	p.host.HostKeyFP = "changed"
	if _, err := s.recoveryPreview(ctx, "i", &request); err == nil {
		t.Fatal("指纹变化仍可确认")
	}
	request = preview()
	// 机器巡检会更新主机时间，此变化不能使相同目标失效。
	p.host.UpdatedAt = now.Add(time.Minute)
	if v, err := s.recoveryPreview(ctx, "i", &request); err != nil || !v.Active {
		t.Fatal("未取得许可", err)
	}
	if _, err := s.recoveryPreview(ctx, "i", &request); err == nil {
		t.Fatal("同一确认重复生效")
	}
	finish := s.recovery.interrupt("", recoveryUnit{"h", "dashbord-demo"})
	if _, err := s.recoveryPreview(ctx, "i", nil); err == nil {
		t.Fatal("主机停服中仍能预览")
	}
	finish()
	if _, err := s.recoveryPreview(ctx, "i", &request); err == nil {
		t.Fatal("主机停服后重放旧授权")
	}
	request = preview()
	s.recovery.interrupt("i", recoveryUnit{})()
	if _, err := s.recoveryPreview(ctx, "i", &request); err == nil {
		t.Fatal("实例停服后重放旧预览")
	}
	p.archived = true
	if _, err := s.recoveryPreview(ctx, "i", nil); err == nil {
		t.Fatal("归档后仍可授权")
	}
	p.archived = false
	p.dep.EnvironmentRisk = "production"
	if _, err := s.recoveryPreview(ctx, "i", nil); err == nil {
		t.Fatal("生产环境取得自动许可")
	}
}
