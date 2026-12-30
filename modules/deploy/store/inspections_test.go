// 巡检结果仅存在本机，用临时部署数据库核对配置版本、出站和近期回执的范围。
package deploystore

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/tp-life/workbench/syncer"

	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/records"
)

// TestLocalProcessInspection 接收 t（*testing.T，独立数据库），无返回值。验证刚修改自启的进程能被巡检，
// 迟到的绑定和自启写入不能覆盖当前配置。各步骤串行模拟旧请求晚到，无需启动真实进程。
func TestLocalProcessInspection(t *testing.T) {
	f := openFixture(t)
	f.projects["p"] = Project{ID: "p", Name: "本机", Slug: "local"}
	d, err := f.st.CreateDeployment(Deployment{ProjectID: "p", HostID: LocalHostID, ProcessMode: "process", ExecStart: "./local"})
	if err != nil {
		t.Fatal(err)
	}
	before, err := f.wb.ListSyncOutbox(SyncModProjects)
	if err != nil {
		t.Fatal(err)
	}
	unbound := *d
	if err := f.st.UpdateLocalProcess(d, "service", false); err != nil {
		t.Fatal(err)
	}
	linked := *d
	if err := f.st.UpdateLocalProcess(d, "service", true); err != nil {
		t.Fatal(err)
	}
	if err := f.st.UpdateLocalProcess(&unbound, "other", false); !errors.Is(err, ErrDeploymentChanged) {
		t.Fatal("过期绑定覆盖了已登记的服务", err)
	}
	if err := f.st.UpdateLocalProcess(&linked, "service", false); !errors.Is(err, ErrDeploymentChanged) {
		t.Fatal("旧配置覆盖了自启意图", err)
	}
	sample := delivery.Inspection{Started: time.Now().UTC(), Reachable: true, Status: "running"}
	if err := f.st.RecordInspection(*d, sample, "运行中"); err != nil {
		t.Fatal(err)
	}
	current, err := f.st.GetDeployment(d.ID)
	if err != nil || !current.AutoStart || current.LocalServiceID != "service" || !current.UpdatedAt.Equal(d.UpdatedAt) {
		t.Fatal("进程设置或回执版本不一致", err)
	}
	if after, err := f.wb.ListSyncOutbox(SyncModProjects); err != nil || len(after) != len(before) {
		t.Fatal("本机进程变更不应触发同步", err)
	}
}

// TestHostInterruptionInvalidatesInspection 接收 t（*testing.T），无返回值。模拟单独探测主机时离线、恢复及重启，旧探活不得复活。
func TestHostInterruptionInvalidatesInspection(t *testing.T) {
	f := openFixture(t)
	f.projects["p"] = Project{ID: "p", Name: "服务", Slug: "site", ServiceType: "frontend"}
	h, err := f.st.CreateHost(HostInput{Name: "server", Host: "192.0.2.2", Username: "user"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := f.st.CreateDeployment(Deployment{ProjectID: "p", HostID: h.ID, ProcessMode: "static"})
	if err != nil {
		t.Fatal(err)
	}
	// 接收状态和启动标识（字符串），无返回值。每轮只更新主机，不附带实例巡检，写入失败终止用例。
	probe := func(status, boot string) {
		t.Helper()
		if _, err := f.st.UpdateHostProbe(h.ID, "", "", boot, "", 0, 0, 0, InstalledTools{}, status, ""); err != nil {
			t.Fatal(err)
		}
	}
	probe("online", "boot1")
	at := time.Now().UTC().Add(-time.Minute)
	sample := delivery.Inspection{Started: at, Status: "running", Reachable: true, Pointer: "matched", Health: "passed", HealthAt: at}
	if err := f.st.RecordInspection(*d, sample, "运行中"); err != nil {
		t.Fatal(err)
	}
	d, err = f.st.GetDeployment(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	probe("offline", "")
	probe("online", "boot1")
	// 无参数，返回当前实例的本机证据；读取错误直接终止，避免误把查询失败当作已失效。
	read := func() delivery.RuntimeSignal {
		t.Helper()
		signals, err := f.st.RuntimeSignals(t.Context(), []Deployment{*d}, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		return signals[d.ID]
	}
	if got := read(); got.CheckedAt != nil || got.Health != "" || got.InterruptedAt.IsZero() {
		t.Fatal("重新在线后旧探活重新出现", got)
	}
	sample.Started = at.Add(time.Second)
	if err := f.st.RecordInspection(*d, sample, "迟到"); !errors.Is(err, ErrDeploymentChanged) {
		t.Fatal("迟到探活未被拒绝", err)
	}
	sample.Started, sample.Health, sample.HealthAt = time.Now().UTC(), "", time.Time{}
	if err := f.st.RecordInspection(*d, sample, "新巡检"); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.Status != "running" || got.Health != "" {
		t.Fatal("恢复后混用了上次探活", got)
	}
	probe("online", "boot2")
	if got := read(); got.CheckedAt != nil {
		t.Fatal("重启后保留旧运行状态", got)
	}
}

// TestInstanceInspection 接收 t（*testing.T，数据库夹具），无返回值。
// 迟到检查覆盖新版本、写入同步待办、过期后仍显示在线、实例串用历史或错误累计均报告失败。
func TestInstanceInspection(t *testing.T) {
	f := openFixture(t)
	f.projects["project"] = Project{ID: "project", Name: "站点", Slug: "site", ServiceType: "frontend"}
	host, err := f.st.CreateHost(HostInput{Name: "server", Host: "192.0.2.2", Username: "user"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := f.st.CreateDeployment(Deployment{ProjectID: "project", HostID: host.ID, ProcessMode: "static"})
	if err != nil {
		t.Fatal(err)
	}
	before, err := f.wb.ListSyncOutbox(SyncModProjects)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	sample := delivery.Inspection{Started: now, Reachable: true, Status: "running", Health: "failed", HealthAt: now}
	if err = f.st.RecordInspection(*d, sample, "运行中"); err != nil {
		t.Fatal(err)
	}
	if err = f.st.RecordInspection(*d, sample, "迟到"); !errors.Is(err, ErrDeploymentChanged) {
		t.Fatal("重复采样应拒绝", err)
	}
	current, err := f.st.GetDeployment(d.ID)
	if err != nil || !current.UpdatedAt.Equal(d.UpdatedAt) || current.RuntimeStatus != "running" {
		t.Fatal("错误推进配置版本", err)
	}
	rows, err := f.wb.ListSyncOutbox(SyncModProjects)
	if err != nil || len(before) != len(rows) {
		t.Fatal("巡检记录不应出站", err)
	}
	// 每条回执单独插入，测试库没有并发写入，不跨越其他查询持有事务。窗口外、未来或成功记录不计入失败。
	for _, item := range []struct {
		status string
		offset time.Duration
	}{
		{"failed", -time.Hour}, {"unverified", -time.Hour}, {"failed", -25 * time.Hour}, {"failed", time.Hour}, {"success", -time.Hour},
	} {
		finish := now.Add(item.offset)
		if _, err := f.st.CreateRelease(Release{DeploymentID: d.ID, Action: "deploy", Status: item.status, StartedAt: finish.Add(-time.Minute), FinishedAt: &finish}); err != nil {
			t.Fatal(err)
		}
	}
	views, err := f.st.RuntimeSignals(context.Background(), []Deployment{*current}, now)
	v := views[d.ID]
	if err != nil || v.Failed != 1 || v.Unverified != 1 || v.Health != "failed" || v.Status != "running" {
		t.Fatal(v, err)
	}
	current.InstanceName = "new"
	edited, err := f.st.UpdateDeployment(current.ID, *current)
	if err != nil {
		t.Fatal(err)
	}
	sample.Started = now.Add(time.Second)
	if err = f.st.RecordInspection(*d, sample, "旧版"); !errors.Is(err, ErrDeploymentChanged) {
		t.Fatal("旧配置检查覆盖新配置", err)
	}
	views, err = f.st.RuntimeSignals(context.Background(), []Deployment{*edited}, sample.Started)
	if err != nil || views[d.ID].CheckedAt != nil || views[d.ID].Failed != 1 {
		t.Fatal("配置改变后只应保留交付记录", err)
	}
	// 同步入口和运行仓储是不同对象。即使原样恢复同一份实例配置，也必须依靠数据库版本丢弃旧证据。
	adapter := NewDeploymentSyncV1(f.wb)
	snapshot, err := adapter.ExportAll(context.Background(), syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.RecordInspection(*edited, sample, "运行中"); err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.RestoreSnapshot(context.Background(), snapshot, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	restored, err := f.st.GetDeployment(edited.ID)
	if err != nil {
		t.Fatal(err)
	}
	views, err = f.st.RuntimeSignals(context.Background(), []Deployment{*restored}, sample.Started)
	if err != nil || views[d.ID].CheckedAt != nil {
		t.Fatal("不能在快照恢复后沿用旧的健康证明", err)
	}
}

// TestHostProbeScope 接收 t（*testing.T，独立数据库），无返回值。模拟旧请求晚到及同地址更换端口，
// 旧结果改写资源、重置在线状态、继续显示运行或触发同步时失败。按固定采样顺序串行写入，不依赖睡眠。
func TestHostProbeScope(t *testing.T) {
	f := openFixture(t)
	f.projects["p"] = Project{ID: "p", Name: "服务", Slug: "site", ServiceType: "frontend"}
	input := HostInput{Name: "server", Host: "192.0.2.2", Port: 22, Username: "operator", AuthType: "password"}
	h, err := f.st.CreateHost(input)
	if err != nil {
		t.Fatal(err)
	}
	d, err := f.st.CreateDeployment(Deployment{ProjectID: "p", HostID: h.ID, ProcessMode: "static"})
	if err != nil {
		t.Fatal(err)
	}
	before, err := f.wb.ListSyncOutbox(SyncModHosts)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(-time.Minute)
	latest := records.HostProbe{Started: at, Status: "online", CPU: 42, Family: "debian", BootTime: "boot", IPs: []string{"192.0.2.10"}, Components: &HostComponents{}}
	saved, err := f.st.RecordHostProbe(*h, latest)
	if err != nil || saved.LastCheckedAt == nil || !saved.LastCheckedAt.Equal(at) || saved.OSFamily != "debian" || len(saved.TailscaleIPs) != 1 {
		t.Fatal("未原子保存本轮机器采样", err)
	}
	sample := delivery.Inspection{Started: at, Reachable: true, Status: "running", Health: "passed", HealthAt: at}
	if err = f.st.RecordInspection(*d, sample, "运行中"); err != nil {
		t.Fatal(err)
	}
	older := records.HostProbe{Started: at.Add(-time.Second), Status: "offline"}
	if _, err = f.st.RecordHostProbe(*h, older); !errors.Is(err, ErrDeploymentChanged) {
		t.Fatal("迟到的离线样本覆盖了新检查", err)
	}
	current, err := f.st.GetHost(h.ID)
	if err != nil || current.Status != "online" || current.CPUUsage != 42 {
		t.Fatal("迟到结果更改机器读数", err)
	}
	if after, err := f.wb.ListSyncOutbox(SyncModHosts); err != nil || len(after) != len(before) {
		t.Fatal("巡检写入了主机同步队列", err)
	}
	input.Port = 2222
	changed, err := f.st.UpdateHost(h.ID, input)
	if err != nil || changed.Status != "unknown" || changed.LastCheckedAt != nil {
		t.Fatal("换端口后保留旧机器的在线证据", err)
	}
	latest.Started = at.Add(time.Second)
	if _, err = f.st.RecordHostProbe(*h, latest); !errors.Is(err, ErrDeploymentChanged) {
		t.Fatal("旧端口的机器采样写入新档案", err)
	}
	sample.Started = latest.Started
	if err = f.st.RecordInspection(*d, sample, "旧端口"); !errors.Is(err, ErrDeploymentChanged) {
		t.Fatal("旧端口的实例采样写入新档案", err)
	}
	fresh, err := f.st.GetDeployment(d.ID)
	if err != nil || fresh.MatchesInspectionHost(h) || !fresh.MatchesInspectionHost(changed) {
		t.Fatal("实例没有使用新端口核对目标", err)
	}
	views, err := f.st.RuntimeSignals(t.Context(), []Deployment{*fresh}, time.Now().UTC())
	if err != nil || views[d.ID].CheckedAt != nil {
		t.Fatal("换端口后仍把原目标视为运行中", err)
	}
}

// TestRecoveryStopEvidence 接收 t（*testing.T，临时仓储），无返回值。串行写入已停止和随后故障两次采样，
// 验证状态不一致或主机中断时只撤下正向证据，不能丢失停服记录。各次写入独立提交，不跨采样持锁。
func TestRecoveryStopEvidence(t *testing.T) {
	f := openFixture(t)
	f.projects["p"] = Project{ID: "p", Name: "api", Slug: "api", ServiceType: "binary"}
	h, err := f.st.CreateHost(HostInput{Name: "server", Host: "192.0.2.2", Username: "user"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := f.st.CreateDeployment(Deployment{ProjectID: "p", HostID: h.ID, ProcessMode: "systemd", AutoStart: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	stop := now.Add(-time.Minute)
	for i, status := range []string{"stopped", "failed"} {
		sample := delivery.Inspection{Started: stop.Add(time.Duration(i) * 30 * time.Second), Status: status, Reachable: true, UnitState: "enabled", Pointer: "matched"}
		if err := f.st.RecordInspection(*d, sample, status); err != nil {
			t.Fatal(err)
		}
	}
	// 接收 current（Deployment，列表投影），返回同一目标的本地证据。读取错误或撤权依据丢失时终止。
	read := func(current Deployment) delivery.RuntimeSignal {
		t.Helper()
		signals, err := f.st.RuntimeSignals(t.Context(), []Deployment{current}, now)
		if err != nil || !signals[d.ID].StoppedAt.Equal(stop) {
			t.Fatal("停服证据丢失", err, signals[d.ID])
		}
		return signals[d.ID]
	}
	d.RuntimeStatus = "running"
	if read(*d).CheckedAt != nil {
		t.Fatal("状态不符时返回了可用证据")
	}
	d.RuntimeStatus = "failed"
	if got := read(*d); got.Status != "failed" || got.UnitState != "enabled" {
		t.Fatal("未返回最新的运行事实", got)
	}
	f.st.inspections.interruptHost(h.ID, now)
	if got := read(*d); got.CheckedAt != nil || !got.InterruptedAt.Equal(now) {
		t.Fatal("主机中断后仍返回故障样本", got)
	}
}
