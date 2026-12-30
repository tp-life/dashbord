// 主机墓碑的回归场景只依赖独立部署仓储和本机夹具，模拟主机与实例分批恢复。
package deploystore

import (
	"context"
	"testing"
)

// TestHostRemovalKeepsReferences 接收 t（*testing.T，测试上下文），无返回值。
// 主机丢失时误连、丢失实例或历史、产生回环、恢复同标识后仍不能解析时均失败。
func TestHostRemovalKeepsReferences(t *testing.T) {
	f := openFixture(t)
	p := Project{ID: "api", Name: "api", Slug: "api", ServiceType: "binary"}
	f.projects[p.ID] = p
	// 用两个连续跳板检查最外层失效。仅丢一跳时也绝不能返回可执行的半条链。
	for _, row := range []HostSyncRow{
		{ID: "outer", Host: "edge.test", Username: "ops"},
		{ID: "inner", Host: "jump.test", Username: "ops", JumpHostID: "outer"},
		{ID: "target", Host: "node.test", Username: "ops", JumpHostID: "inner"},
	} {
		if err := f.st.SyncUpsertHost(row, false); err != nil {
			t.Fatal(err)
		}
	}
	d, err := f.st.CreateDeployment(Deployment{HostID: "outer", ProjectID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	release, err := f.st.CreateRelease(Release{DeploymentID: d.ID, Version: "old", Status: "success"})
	if err != nil {
		t.Fatal(err)
	}
	if err = f.st.DeleteDeploymentIfUnchanged(*d, true); err == nil {
		t.Fatal("批量撤回误删已开始发布的实例")
	}
	if err = f.st.SetHostLocalKeyPath("outer", "/device/key"); err != nil {
		t.Fatal(err)
	}
	if err = f.wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = f.st.SyncDeleteHost("outer"); err != nil {
			t.Fatal(err)
		}
	}
	if h, err := f.st.GetHost("target"); err == nil || h != nil {
		t.Fatal("跳板缺失仍可连接")
	}
	hosts, err := f.st.ListHosts()
	if err != nil || len(hosts) != 2 {
		t.Fatal("缺失跳板影响列表", err)
	}
	for _, h := range hosts {
		if !h.JumpUnavailable || h.JumpHostID == "" || len(h.JumpChain) != 0 {
			t.Fatal("跳板标识丢失或返回了部分链路", h.ID)
		}
	}
	if missing, err := f.st.GetDeployment(d.ID); err != nil || !missing.HostMissing || missing.RuntimeStatus != "unknown" {
		t.Fatal("失效实例未保留", err)
	}
	if err = f.st.DeleteDeployment(d.ID); err == nil {
		t.Fatal("机器缺席时清除了发布依据")
	}
	if list, err := f.st.ListReleases(d.ID, 1); err != nil || len(list) != 1 || list[0].ID != release.ID {
		t.Fatal("主机墓碑丢失发布历史", err)
	}
	if n, running, unknown, err := f.st.ProjectImpact(context.Background(), p.ID); err != nil || n != 1 || running != 0 || unknown != 1 {
		t.Fatal("回收预检未提示失效关联", err)
	}
	if row, err := f.st.GetDeploymentForSync(d.ID); err != nil || row.HostID != "outer" {
		t.Fatal("备份丢失原机器标识", err)
	}
	if len(f.deleted) != 0 || f.st.GetHostLocalKeyPath("outer") != "/device/key" {
		t.Fatal("远端删除影响本机事件或覆盖路径")
	}
	if err = f.st.SyncUpsertHost(HostSyncRow{ID: "outer", Host: "edge.test", Username: "ops"}, false); err != nil {
		t.Fatal(err)
	}
	if h, err := f.st.GetHost("target"); err != nil || len(h.JumpChain) != 2 || h.JumpChain[0].ID != "outer" {
		t.Fatal("跳板未按原标识恢复", err)
	}
	if restored, err := f.st.GetDeployment(d.ID); err != nil || restored.HostMissing {
		t.Fatal("部署未按原标识恢复", err)
	}
	for _, mod := range []string{SyncModHosts, SyncModProjects} {
		if n, err := f.wb.PendingOutboxCount(mod); err != nil || n != 0 {
			t.Fatal("合入或恢复产生额外出站", mod, n, err)
		}
	}
}
