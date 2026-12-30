// 发布中心用隔离仓库及两个独立项目库验证只保存、同步恢复、设备证据和计划归属。无需部署模块或真实平台。
package projects

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"dashbord/modules/projects/domain/release"
	"github.com/tp-life/workbench/syncer"
)

// TestReleaseCenterSaveOnly 接收 t（测试上下文），无返回值。重复保存产生额外出站、提前写标签、允许同名异提交或恢复执行凭据时失败。
func TestReleaseCenterSaveOnly(t *testing.T) {
	dir := newFixtureRepo(t)
	wb, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "计划源", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	path := p.ID + "/release"
	var preview ReleasePlan
	if w := taskRequest(t, s, http.MethodGet, path, nil); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &preview) != nil {
		t.Fatal(w.Body.String())
	}
	if err = wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	input := releaseRequest{Source: preview.Source, Head: preview.HeadSHA, Plan: release.Plan{ProjectID: p.ID, Target: preview.Target, Version: "v8.2.1", SHA: preview.HeadSHA, Notes: "交付说明"}}
	// 同一计划的两次保存返回各自请求号，但只保留一个便携标识和一条出站记录。
	for _, request := range []string{"ad68dd42-9865-4a81-8b1d-6dfdd908bca1", "60598bb1-558e-48bd-908d-002a5b031038"} {
		input.RequestID = request
		var receipt map[string]string
		if w := taskRequest(t, s, http.MethodPost, path+"/plans", input); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &receipt) != nil ||
			receipt["id"] != input.Plan.ID() || receipt["request_id"] != request {
			t.Fatal(w.Body.String())
		}
	}
	if fixtureGit(t, dir, "tag", "--list", input.Version) != "" {
		t.Fatal("仅保存时已创建标签")
	}
	changes, err := wb.ListSyncOutbox(SyncModProjects)
	if err != nil || len(changes) != 1 || changes[0].EntityID != input.Plan.ID() {
		t.Fatal("计划出站身份或次数错误", err)
	}
	if w := taskRequest(t, s, http.MethodGet, path+"/center", nil); w.Code != 200 || strings.Contains(w.Body.String(), input.Notes) || strings.Contains(w.Body.String(), dir) || !strings.Contains(w.Body.String(), `"state":"planned"`) {
		t.Fatal(w.Body.String())
	}
	fixtureGit(t, dir, "commit", "--allow-empty", "-m", "不同提交")
	other := input
	other.Head = fixtureGit(t, dir, "rev-parse", "HEAD")
	other.SHA = other.Head
	// 只修改表单提交不能恢复过期授权。重新读预览后才进入同名版本冲突判断。
	if w := taskRequest(t, s, http.MethodPost, path+"/plans", other); w.Code != 409 || !strings.Contains(w.Body.String(), "HEAD") {
		t.Fatal(w.Body.String())
	}
	if w := taskRequest(t, s, http.MethodGet, path, nil); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &preview) != nil || preview.HeadSHA != other.Head {
		t.Fatal(w.Body.String())
	}
	other.Source = preview.Source
	if w := taskRequest(t, s, http.MethodPost, path+"/plans", other); w.Code != 409 || !strings.Contains(w.Body.String(), "不同提交") {
		t.Fatal(w.Body.String())
	}
	// 重新核对当前 HEAD 但保留原始计划提交，验证显式执行才产生本机证据。
	input.Head, input.Source = other.Head, other.Source
	input.RequestID = "d77b37ab-c1e8-4054-833d-9b1dce33f521"
	var executed releaseResult
	if w := taskRequest(t, s, http.MethodPost, path+"/v2", input); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &executed) != nil ||
		!executed.OK || executed.RequestID != input.RequestID || executed.PlanID != input.Plan.ID() {
		t.Fatal(w.Body.String())
	}
	local, err := s.readReleaseCenter(t.Context(), p.ID, input.Plan.ID())
	if err != nil || len(local.Entries) != 1 || local.Entries[0].State != "local" || local.Entries[0].Verified == "" {
		t.Fatal("缺少本机回执", err)
	}
	records, err := NewProjectsAdapter(s).ExportAll(t.Context(), syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	remoteWB, remote := openTestProjectsStore(t)
	if _, err = NewProjectsAdapter(remote).RestoreSnapshot(t.Context(), records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	var restored releaseCenter
	w := taskRequest(t, remote, http.MethodGet, path+"/center?plan="+input.Plan.ID(), nil)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &restored) != nil || restored.ProjectID != p.ID || restored.Selected != input.Plan.ID() || len(restored.Entries) != 1 {
		t.Fatal(w.Body.String())
	}
	row := restored.Entries[0]
	if row.Plan != input.Plan || row.State != "planned" || row.Verified != "" || row.Local || row.Remote || row.Platform != "" {
		t.Fatal("新设备未保留完整计划或继承了回执")
	}
	// 第二台设备只恢复发布意图。即使版本计划存在，时间线也不能继承来源设备的核实结果。
	if items, err := remote.localActivity(t.Context(), p.ID, activityRequest{Source: "receipt", Scope: "project"}); err != nil || len(items) != 0 {
		t.Fatal("恢复后误显示来源设备的回执", err)
	}
	if rows, err := remoteWB.ListSyncOutbox(SyncModProjects); err != nil || len(rows) != 0 {
		t.Fatal("恢复或浏览重复出站", err)
	}
}

// TestReleaseCenterScope 接收 t（测试上下文），无返回值。没有仓库时也能查计划，项目间泄漏、错误归并或丢失待核实状态时失败。
func TestReleaseCenterScope(t *testing.T) {
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "无本机目录"})
	if err != nil {
		t.Fatal(err)
	}
	q, err := s.CreateProject(Project{Name: "其他项目"})
	if err != nil {
		t.Fatal(err)
	}
	a := release.Plan{ProjectID: p.ID, Version: "v2.0.0", Target: strings.Repeat("a", 64), SHA: strings.Repeat("b", 40), Push: true, Create: true, Notes: "只属于第一个项目"}
	b := a
	b.SHA = strings.Repeat("c", 40)
	for _, item := range []release.Plan{a, b} {
		if _, err := insertReleasePlan(s.db, item, false); err != nil {
			t.Fatal(err)
		}
	}
	key := releaseDigest("projects.release.receipt.v1", a.Target, a.Version)
	r := releaseReceipt{PlanID: a.ID(), Local: true, Remote: true}
	if err := s.recordReleaseReceipt(key, releaseReceipt{}, r); err != nil {
		t.Fatal(err)
	}
	pending := r
	pending.Platform = "pending"
	if err := s.recordReleaseReceipt(key, r, pending); err != nil {
		t.Fatal(err)
	}
	result, err := s.readReleaseCenter(t.Context(), p.ID, a.ID())
	if err != nil || len(result.Entries) != 2 {
		t.Fatal(err)
	}
	for _, item := range result.Entries {
		if !item.Conflict {
			t.Fatal("漏报异提交计划")
		}
		if item.ID == a.ID() && (item.State != "pending" || item.Plan != a) || item.ID == b.ID() && (item.State != "planned" || item.Verified != "" || item.Plan.Notes != "") {
			t.Fatal("错误复用回执或正文")
		}
	}
	// 关键词只命中其中一个提交时也必须发现同版本冲突。不得先按搜索词裁掉另一个计划。
	if items, err := s.localActivity(t.Context(), p.ID, activityRequest{Source: "receipt", Scope: "project", Query: a.SHA}); err != nil || len(items) != 0 {
		t.Fatal("搜索条件掩盖了发布冲突", err)
	}
	// 即使第一项合法，重复选择、半截摘要或损坏的转义都不能取得任一计划的正文。
	path := p.ID + "/release/center"
	for _, query := range []string{a.ID() + "&plan=" + b.ID(), a.ID() + "&%70lan=" + a.ID(), a.ID() + "&plan=%zz", a.SHA, strings.Repeat("z", 64)} {
		w := taskRequest(t, s, http.MethodGet, path+"?plan="+query, nil)
		if w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), a.Notes) {
			t.Fatal("有歧义的选择返回了版本详情")
		}
	}
	// 没有选择或所选计划已移除时仍应允许查看其余摘要，不能自动选择另一份说明。
	for _, suffix := range []string{"", "?plan=", "?plan=" + strings.Repeat("f", 64)} {
		var list releaseCenter
		w := taskRequest(t, s, http.MethodGet, path+suffix, nil)
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil || list.Selected != "" ||
			len(list.Entries) != 2 || strings.Contains(w.Body.String(), a.Notes) {
			t.Fatal("未选择计划时不能返回其他正文或漏掉现有摘要")
		}
	}
	var empty releaseCenter
	if w := taskRequest(t, s, http.MethodGet, q.ID+"/release/center?plan="+a.ID(), nil); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &empty) != nil ||
		empty.ProjectID != q.ID || empty.Selected != "" || empty.Entries == nil || len(empty.Entries) != 0 || strings.Contains(w.Body.String(), a.ID()) || strings.Contains(w.Body.String(), a.Notes) {
		t.Fatal("跨项目泄漏计划")
	}
	if w := taskRequest(t, s, http.MethodGet, "missing/release/center", nil); w.Code != 404 {
		t.Fatal("不存在的项目被当作空项目")
	}
	// 在独占的临时库中模拟一条丢失所有标签标记的历史回执。单条条件更新，无并发写入，无需额外事务或锁。
	if err := s.recordReleaseReceipt(key, pending, releaseReceipt{PlanID: a.ID()}); err != nil {
		t.Fatal(err)
	}
	damaged, err := s.readReleaseCenter(t.Context(), p.ID, a.ID())
	if err != nil || damaged.Selected != a.ID() || len(damaged.Entries) != 2 {
		t.Fatal("一条异常回执影响了计划列表", err)
	}
	for _, item := range damaged.Entries {
		if item.ID == a.ID() && (item.State != "unknown" || item.Verified != "" || item.Plan != a) ||
			item.ID == b.ID() && item.State != "planned" {
			t.Fatal("异常回执与无回执没有正确区分")
		}
	}
}
