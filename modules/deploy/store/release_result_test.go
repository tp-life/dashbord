// 发布结果只同步已确认的远端实例元数据。临时库不会连接测试主机。
package deploystore

import (
	"testing"

	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/hostkit/model"
)

// TestReleaseConcurrentConfiguration 接收 t（*testing.T），无返回值。模拟远端执行结束前编辑同一实例，旧回执只可保存流水。
func TestReleaseConcurrentConfiguration(t *testing.T) {
	f := openFixture(t)
	f.projects["project"] = Project{ID: "project", Name: "站点", Slug: "site", ServiceType: "frontend"}
	dep, err := f.st.CreateDeployment(Deployment{ProjectID: "project", HostID: model.LocalHostID, ProcessMode: "static"})
	if err != nil {
		t.Fatal(err)
	}
	r, err := f.st.CreateRelease(Release{DeploymentID: dep.ID, Status: "running", Action: "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	r.Version = "new"
	if err := f.st.BindRelease(*r); err != nil {
		t.Fatal(err)
	}
	draft := *dep
	draft.InstanceName = "并发编辑"
	edited, err := f.st.UpdateDeployment(dep.ID, draft)
	if err != nil {
		t.Fatal(err)
	}
	// 原版本指向仍相同。完整提交应在事务内撤销，降级提交不得改变新草稿的运行状态。
	r.Status = "success"
	if _, err := f.st.FinishRelease(*r, *dep, &delivery.Runtime{Version: r.Version, Status: "running", Deployed: true}); err == nil {
		t.Fatal("旧回执覆盖新配置")
	}
	r.Status = "unverified"
	if _, err := f.st.FinishRelease(*r, *dep, nil); err != nil {
		t.Fatal(err)
	}
	got, err := f.st.GetDeployment(dep.ID)
	if err != nil || got.InstanceName != draft.InstanceName || !got.UpdatedAt.Equal(edited.UpdatedAt) ||
		got.CurrentRelease != edited.CurrentRelease || got.RuntimeStatus != edited.RuntimeStatus || got.LastStatusMsg != edited.LastStatusMsg {
		t.Fatal(got, err)
	}
}

// TestReleaseRuntimeSync 使用 t（*testing.T）检查两类实例、重复提交和不确定结果。
// 无返回值。事务重放、状态回退、错误的同步模块或本机流水外发都会导致失败。
func TestReleaseRuntimeSync(t *testing.T) {
	f := openFixture(t)
	f.projects["project"] = Project{ID: "project", Name: "站点", Slug: "site", ServiceType: "frontend"}
	h, err := f.st.CreateHost(HostInput{Name: "server", Host: "192.0.2.2", Username: "user"})
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{h.ID, model.LocalHostID} {
		dep, err := f.st.CreateDeployment(Deployment{ProjectID: "project", HostID: host, ProcessMode: "static"})
		if err != nil {
			t.Fatal(err)
		}
		before, err := f.wb.ListSyncOutbox(SyncModProjects)
		if err != nil {
			t.Fatal(err)
		}
		rel, err := f.st.CreateRelease(Release{DeploymentID: dep.ID, Status: "running", Action: "deploy"})
		if err != nil {
			t.Fatal(err)
		}
		rel.ArtifactID, rel.Version = "local-artifact", "release-1"
		if err := f.st.BindRelease(*rel); err != nil {
			t.Fatal(err)
		}
		if err := f.st.BindRelease(*rel); err == nil {
			t.Fatal("重复绑定了执行记录")
		}
		rel.Status = "success"
		runtime := &delivery.Runtime{Version: rel.Version, Status: "running", Deployed: true}
		if _, err := f.st.FinishRelease(*rel, *dep, runtime); err != nil {
			t.Fatal(err)
		}
		if _, err := f.st.FinishRelease(*rel, *dep, runtime); err == nil {
			t.Fatal("重复结束同一执行")
		}
		dep, err = f.st.GetDeployment(dep.ID)
		if err != nil || dep.CurrentRelease != rel.Version || dep.LastDeployedAt == nil {
			t.Fatal(dep, err)
		}
		// 本机核实状态发生变化，远端能够看到的上次确认版本和时间应保持不变。
		pending, err := f.st.CreateRelease(Release{DeploymentID: dep.ID, Status: "running", Action: "deploy"})
		if err != nil {
			t.Fatal(err)
		}
		pending.Status, runtime = delivery.Failure(dep.CurrentRelease, "", true)
		// 非协议正文不得写入终态。拒绝后应仍能在原流水上提交合法结果，且不触发额外出站。
		pending.Recovery = &delivery.RecoveryReport{Failure: "health", Health: "私有地址"}
		if _, err := f.st.FinishRelease(*pending, *dep, runtime); err == nil {
			t.Fatal("未拒绝非协议恢复数据")
		}
		pending.Recovery.Health = "failed"
		if _, err := f.st.FinishRelease(*pending, *dep, runtime); err != nil {
			t.Fatal(err)
		}
		rows, err := f.wb.ListSyncOutbox(SyncModProjects)
		if err != nil {
			t.Fatal(err)
		}
		if host == model.LocalHostID {
			if len(rows) != len(before) {
				t.Fatal("本机发布出站", rows)
			}
			continue
		}
		if len(rows) != len(before)+1 || rows[len(before)].EntityType != "deployment" || rows[len(before)].EntityID != dep.ID {
			t.Fatal(rows)
		}
		exported, err := f.st.GetDeploymentForSync(dep.ID)
		if err != nil || exported.CurrentRelease != rel.Version || exported.LastDeployedAt == nil || !exported.LastDeployedAt.Equal(*dep.LastDeployedAt) {
			t.Fatal(exported, err)
		}
	}
}
