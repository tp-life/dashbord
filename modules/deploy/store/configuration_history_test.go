// 只通过部署模块自己的临时库与同步投影验证配置历史，测试过程不会访问真实主机。
package deploystore

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/records"
	"dashbord/modules/hostkit/sealjson"
)

// TestConfigurationHistory 接收 t（*testing.T，临时数据库上下文），无返回值。
// 明文泄露、未完成回执可见、重复复制成功、覆盖新草稿或出站标识偏离实例均报告失败。
func TestConfigurationHistory(t *testing.T) {
	f := openFixture(t)
	p := Project{ID: "project", Name: "站点", Slug: "site", ServiceType: "frontend"}
	f.projects[p.ID] = p
	h, err := f.st.CreateHost(HostInput{Name: "server", Host: "192.0.2.2", Username: "user"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := f.st.CreateDeployment(Deployment{ProjectID: p.ID, HostID: h.ID, ProcessMode: "static", EnvVars: []EnvVar{{Key: "API_KEY", Value: "secret-before"}}, ConfigFiles: []ConfigFile{{Path: "private.conf", Content: "secret-file"}}})
	if err != nil {
		t.Fatal(err)
	}
	r, err := f.st.CreateRelease(Release{DeploymentID: d.ID, Action: "config_sync", Status: "running"})
	if err != nil {
		t.Fatal(err)
	}
	r.LogOutput = "pre"
	if err = f.st.BindReleaseConfiguration(*r, records.CaptureConfiguration(r.ID, d, &p)); err != nil {
		t.Fatal(err)
	}
	// 直接核对单条落库密文，不持有游标跨调用，避免占用夹具唯一的连接。
	var stored string
	if err = f.wb.DB().QueryRow("SELECT config_snapshot_enc FROM releases WHERE id=?", r.ID).Scan(&stored); err != nil || !strings.HasPrefix(stored, sealjson.Prefix) || strings.Contains(stored, "secret-") {
		t.Fatal("未加密历史", err)
	}
	if _, err = f.st.ReadConfiguration(d.ID, r.ID); err == nil {
		t.Fatal("运行中的配置不应可读")
	}
	r.Status = "success"
	if _, err = f.st.FinishRelease(*r, *d, &delivery.Runtime{Version: r.Version, Status: "running", Deployed: true}); err != nil {
		t.Fatal(err)
	}
	versions, err := f.st.ConfigurationVersions(d.ID, 0, 1)
	if err != nil || len(versions) != 1 || !versions[0].Available || versions[0].ID != r.ID {
		t.Fatal("历史索引不完整", err)
	}
	prior, err := f.st.ReadConfiguration(d.ID, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	d, err = f.st.GetDeployment(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	d.EnvVars = []EnvVar{{Key: "API_KEY", Value: "secret-after"}}
	d.ConfigFiles = nil
	d, err = f.st.UpdateDeployment(d.ID, *d)
	if err != nil {
		t.Fatal(err)
	}
	// 模拟用户核对旧版本时已保存另一份草稿，响应中不应带原值、当前值或文件路径。
	delta, err := json.Marshal(records.ConfigurationChanges(prior, records.CaptureConfiguration("", d, &p)))
	if err != nil || strings.Contains(string(delta), "secret-") || strings.Contains(string(delta), "private.conf") || !strings.Contains(string(delta), "API_KEY") {
		t.Fatal("差异输出不符合约定", err)
	}
	before, err := f.wb.ListSyncOutbox(SyncModProjects)
	if err != nil {
		t.Fatal(err)
	}
	// 同一回执号和范围不代表内容仍可信。篡改传入的副本不能落库，也不能额外登记一次出站。
	altered := prior
	altered.Overrides = []EnvVar{{Key: "API_KEY", Value: "secret-unreviewed"}}
	if _, err = f.st.CopyConfigurationDraft(*d, altered); !errors.Is(err, ErrDeploymentChanged) {
		t.Fatal("接受了与历史密文不一致的配置", err)
	}
	// 模拟同一时间戳对应的另一份离线草稿。变量与文件分别变化时，均不得覆盖数据库中的当前值。
	stale := *d
	stale.EnvVars = []EnvVar{{Key: "API_KEY", Value: "secret-stale"}}
	if _, err = f.st.CopyConfigurationDraft(stale, prior); !errors.Is(err, ErrDeploymentChanged) {
		t.Fatal("接受相同时间戳但内容不同的变量", err)
	}
	stale = *d
	stale.ConfigFiles = []ConfigFile{{Path: "other.conf", Content: "secret-stale"}}
	if _, err = f.st.CopyConfigurationDraft(stale, prior); !errors.Is(err, ErrDeploymentChanged) {
		t.Fatal("接受相同时间戳但内容不同的文件", err)
	}
	saved, err := f.st.CopyConfigurationDraft(*d, prior)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.EnvVars) != 1 || saved.EnvVars[0].Value != "secret-before" || len(saved.ConfigFiles) != 1 || saved.ConfigFiles[0].Content != "secret-file" || saved.LastDeployedAt == nil || !saved.LastDeployedAt.Equal(versions[0].AppliedAt) {
		t.Fatal("草稿恢复不完整或改写了部署时间")
	}
	if _, err = f.st.CopyConfigurationDraft(*d, prior); !errors.Is(err, ErrDeploymentChanged) {
		t.Fatal("过期确认未被拒绝", err)
	}
	rows, err := f.wb.ListSyncOutbox(SyncModProjects)
	if err != nil || len(rows) != len(before)+1 || rows[len(before)].EntityID != d.ID || rows[len(before)].EntityType != "deployment" {
		t.Fatal("草稿应当仅登记一次实例变更", err)
	}
	row, err := f.st.GetDeploymentForSync(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(toDeploymentSyncPayload(*row, false))
	if err != nil || strings.Contains(string(payload), "secret-") || strings.Contains(string(payload), r.ID) {
		t.Fatal("关闭凭据同步后泄露了历史或配置", err)
	}
}
