// 环境测试使用部署模块自己的项目查询替身与内核账本，不读取其他模块的数据。
package deploystore

import (
	"testing"

	"dashbord/modules/deploy/domain/delivery"
	"github.com/tp-life/workbench/syncer"
)

// TestEnvironmentAssignment 接收 t（*testing.T，独占数据库夹具），无返回值。风险漂移、跨项目改绑、旧弹窗覆盖均判失败。
func TestEnvironmentAssignment(t *testing.T) {
	f := openFixture(t)
	ctx := t.Context()
	f.projects["p"] = Project{ID: "p", Name: "项目", Slug: "app"}
	rows, err := f.st.ListEnvironments("p")
	if err != nil || len(rows) != 4 || rows[0].RequiresConfirmation() || rows[1].RequiresConfirmation() || !rows[2].RequiresConfirmation() || !rows[3].RequiresConfirmation() {
		t.Fatalf("默认环境或确认规则不符 %v %v", rows, err)
	}
	if _, err = f.st.SaveEnvironment(ctx, delivery.Environment{ProjectID: "p", Name: "沙箱"}, ""); err == nil {
		t.Fatal("缺少风险时不允许创建")
	}
	production := rows[3]
	production.Name = "主站"
	renamed, err := f.st.SaveEnvironment(ctx, production, rows[3].Name)
	if err != nil || renamed != production || !renamed.RequiresConfirmation() {
		t.Fatalf("生产更名后风险漂移 %v %v", renamed, err)
	}
	downgraded := renamed
	downgraded.Risk = "test"
	if _, err = f.st.SaveEnvironment(ctx, downgraded, renamed.Name); err == nil {
		t.Fatal("更名不能降低风险")
	}

	// 旧端不带环境字段。主机、项目名称和服务用途都不能作为自动分配的依据。
	legacy := DeploymentSyncRow{ID: "remote", HostID: "host", ProjectID: "p", InstanceName: "production"}
	if err := f.st.SyncUpsertDeployment(legacy, false); err != nil {
		t.Fatal(err)
	}
	d, err := f.st.GetDeployment(legacy.ID)
	if err != nil || d.EnvironmentID != "" || d.EnvironmentRisk != "" {
		t.Fatalf("旧实例应未分配 %v", err)
	}
	for _, invalid := range []delivery.Environment{rows[3], environmentDefaults("other")[0], downgraded} {
		if _, err := f.st.AssignEnvironment(ctx, *d, invalid); err == nil {
			t.Fatal("旧名称、跨项目或伪造风险未被拒绝")
		}
	}
	assigned, err := f.st.AssignEnvironment(ctx, *d, renamed)
	if err != nil || assigned.EnvironmentRisk != "production" || assigned.EnvironmentName != "主站" {
		t.Fatalf("分配生产失败 %v", err)
	}
	if _, err = f.st.AssignEnvironment(ctx, *d, rows[1]); err == nil {
		t.Fatal("旧弹窗覆盖已分配的环境")
	}
	// 更名不会更新实例版本。即使新环境本身没有变化，旧弹窗也不能再解除生产环境或将其替换为测试。
	changed := renamed
	changed.Name = "主站二期"
	if _, err = f.st.SaveEnvironment(ctx, changed, renamed.Name); err != nil {
		t.Fatal(err)
	}
	for _, next := range []delivery.Environment{{}, rows[1]} {
		if _, err = f.st.AssignEnvironment(ctx, *assigned, next); err == nil {
			t.Fatal("原环境已更名，旧分配仍生效")
		}
	}
	if err = f.st.SyncUpsertDeployment(legacy, false); err != nil {
		t.Fatal(err)
	}
	latest, err := f.st.GetDeployment(legacy.ID)
	if err != nil || latest.EnvironmentID != renamed.ID {
		t.Fatalf("旧端省略环境清除了分配 %v", err)
	}
	if _, err = f.st.AssignEnvironment(ctx, *latest, delivery.Environment{}); err != nil {
		t.Fatal(err)
	}
	row, err := f.st.GetDeploymentForSync(legacy.ID)
	if err != nil || row.EnvironmentID == nil || *row.EnvironmentID != "" {
		t.Fatalf("显式解除应导出空串 %v", err)
	}
}

// TestEnvironmentDelayedArrival 接收 t（*testing.T，两个独立设备），无返回值。定义延迟到达、回环和快照原子性不符均报告失败。
func TestEnvironmentDelayedArrival(t *testing.T) {
	a, b := openFixture(t), openFixture(t)
	ctx := t.Context()
	for _, projects := range []map[string]Project{a.projects, b.projects} {
		projects["p"] = Project{ID: "p", Slug: "p", Name: "项目"}
	}
	source, target := NewDeploymentSyncV1(a.wb), NewDeploymentSyncV1(b.wb)
	e, err := a.st.SaveEnvironment(ctx, delivery.Environment{ProjectID: "p", Name: "沙箱", Risk: "test"}, "")
	if err != nil {
		t.Fatal(err)
	}
	def, err := source.ExportEnvironmentV1(ctx, e.ID)
	if err != nil || def == nil {
		t.Fatalf("单项导出失败 %v", err)
	}
	dep, err := deploymentRecord(DeploymentSyncRow{ID: "d", ProjectID: "p", HostID: "remote", EnvironmentID: &e.ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = target.ApplyRemote(ctx, dep, nil, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	pending, err := b.st.GetDeployment("d")
	if err != nil || pending.EnvironmentID != e.ID || pending.EnvironmentRisk != "" {
		t.Fatalf("悬空关联不应推断风险 %v", err)
	}

	// 整批恢复只使用部署事务。先写环境再遇到损坏正文时必须全部撤销。
	bad := dep
	bad.Payload = []byte("{")
	if n, err := target.RestoreSnapshot(ctx, []syncer.ChangeRecord{*def, bad}, syncer.ApplyOpts{}); err == nil || n != 0 {
		t.Fatal("损坏记录未中止恢复")
	}
	if rec, err := target.ExportEnvironmentV1(ctx, e.ID); err != nil || rec != nil {
		t.Fatalf("未回滚失效快照 %v", err)
	}
	if _, err = target.ApplyRemote(ctx, *def, nil, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	resolved, err := b.st.GetDeployment("d")
	if err != nil || resolved.EnvironmentName != e.Name || resolved.EnvironmentRisk != "test" {
		t.Fatalf("延迟到达的环境未解析 %v", err)
	}
	if n, err := b.wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatalf("远端合入产生回环 %d %v", n, err)
	}
}

// TestEnvironmentProjectionIntegrity 接收 t（*testing.T），无返回值。已落盘内置项的风险或名称损坏时，
// 实例仍需可见，但不得由损坏行提供条件自动发布或恢复所需的风险证据。
func TestEnvironmentProjectionIntegrity(t *testing.T) {
	f := openFixture(t)
	f.projects["p"] = Project{ID: "p", Slug: "app", Name: "项目"}
	for _, original := range environmentDefaults("p") {
		def := original
		def.Name += "区"
		saved, err := f.st.SaveEnvironment(t.Context(), def, original.Name)
		if err != nil {
			t.Fatal(err)
		}
		d := DeploymentSyncRow{ID: "instance-" + def.Risk, ProjectID: "p", HostID: "remote", EnvironmentID: &saved.ID}
		if err := f.st.SyncUpsertDeployment(d, false); err != nil {
			t.Fatal(err)
		}
	}
	// 所有实例都已建立，独占夹具一次写入模拟损坏快照。测试环境的空名不能回退为默认测试，
	// 其他内置项被篡改为测试级别时也必须保持未知，不能依据风险列单独放行。
	if _, err := f.wb.DB().Exec(`UPDATE deploy_environments SET risk='test',name=CASE WHEN builtin='test' THEN '' ELSE name END`); err != nil {
		t.Fatal(err)
	}
	for _, original := range environmentDefaults("p") {
		row, err := f.st.GetDeployment("instance-" + original.Risk)
		if err != nil || row.EnvironmentID != original.ID || row.EnvironmentName != "" || row.EnvironmentRisk != "" {
			t.Fatalf("损坏的%s环境仍提供了风险证据或丢失关联 %v", original.Risk, err)
		}
	}
}
