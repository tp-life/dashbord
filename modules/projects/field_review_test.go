// 通过公开冲突账本和项目路由验证配置隔离。测试数据全部使用本机隔离库和虚构凭据。
package projects

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"dashbord/modules/projects/domain/changes"
	wbstore "github.com/tp-life/workbench/store"
)

// TestFieldReviewProtectsConfiguration 接收 t（*testing.T，管理隔离仓储），无返回值。
// 暴露命令或凭据、接受伪造选择、旧决议改变本机配置或本机目录时失败。
func TestFieldReviewProtectsConfiguration(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "当前名称", BuildCommand: "private-current", LocalDir: "/private/project"})
	if err != nil {
		t.Fatal(err)
	}
	c := wbstore.SyncConflict{ID: "project-review", Module: SyncModProjects, EntityType: "project", EntityID: p.ID, Kind: "field_conflict", Winner: "merged",
		LocalPayload:  `{"name":"原名称","has_secrets":true,"scripts":[{"command":"private-script"}],"default_env_vars":[{"value":"private-local"}]}`,
		RemotePayload: `{"name":"远端名称","has_secrets":true,"scripts":[],"default_env_vars":[{"value":"private-remote"}]}`}
	if err = wb.AddSyncConflict(c); err != nil {
		t.Fatal(err)
	}
	path := "field-conflicts/" + c.ID
	w := taskRequest(t, st, http.MethodGet, path, nil)
	var preview fieldReview
	if w.Code != 200 || strings.Contains(w.Body.String(), "private") || json.Unmarshal(w.Body.Bytes(), &preview) != nil || len(preview.Rows) != 3 || preview.Token == "" {
		t.Fatal("冲突预览不完整或泄露敏感内容", w.Code)
	}
	in := fieldReviewInput{Token: preview.Token, Choices: map[string]changes.Choice{
		"name": {Source: "remote"}, "delivery": {Source: "current"}, "scripts": {Source: "remote"},
	}}
	if w = taskRequest(t, st, http.MethodPost, path, in); w.Code != 400 {
		t.Fatal("意外允许通过资料合并覆盖脚本", w.Code)
	}
	in.Choices["scripts"] = changes.Choice{Source: "current"}
	// 恢复后若冲突标识、正文及账本版本都没变，旧窗口也不能代替这次选择关闭冲突。
	st.restoreEpoch.Add(1)
	if w = taskRequest(t, st, http.MethodPost, path, in); w.Code != http.StatusConflict {
		t.Fatal("旧冲突选择在恢复后仍然生效", w.Code)
	}
	w = taskRequest(t, st, http.MethodGet, path, nil)
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &preview) != nil || preview.Token == in.Token {
		t.Fatal("无法重新核对本次冲突", w.Code)
	}
	in.Token = preview.Token
	if w = taskRequest(t, st, http.MethodPost, path, in); w.Code != 200 {
		t.Fatal("未能仅处理项目资料", w.Code)
	}
	got, err := st.GetProject(p.ID)
	if err != nil || got.Name != "远端名称" || got.LocalDir != p.LocalDir || got.BuildCommand != p.BuildCommand {
		t.Fatal("合并名称改变了其他配置", err)
	}
}

// TestMembershipReviewVersion 接收 t（*testing.T，管理隔离项目库），无返回值。验证候选版本、解散后的禁用和中断补登。
// 只通过项目公开操作改变成员关系，任一不应出现的解绑、重复建组或丢失待办都会终止测试。
func TestMembershipReviewVersion(t *testing.T) {
	ctx := t.Context()
	wb, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "保留原组"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.changeGroup(ctx, groupCommand{Action: "create", Name: "待选组"})
	if err != nil {
		t.Fatal(err)
	}
	row, err := s.GetProjectForSync(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	// 模拟项目先于原组到达。允许保留旧引用，禁止主动改到另一个未到达的组。
	row.GroupID = "original"
	if _, err = s.SyncUpsertProject(*row, false); err != nil {
		t.Fatal(err)
	}
	c := wbstore.SyncConflict{ID: "membership-review", Module: SyncModProjects, EntityType: "project", EntityID: p.ID, Kind: "field_conflict", Winner: "merged",
		LocalPayload: `{"group_id":"missing"}`, RemotePayload: `{"group_id":"` + id + `"}`}
	if err = wb.AddSyncConflict(c); err != nil {
		t.Fatal(err)
	}
	path := "field-conflicts/" + c.ID
	// read 无参数，返回预览或在接口未返回唯一归属争议时终止测试。
	read := func() fieldReview {
		t.Helper()
		w := taskRequest(t, s, http.MethodGet, path, nil)
		var view fieldReview
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil || len(view.Rows) != 1 || view.Rows[0].Key != "membership" {
			t.Fatal(w.Code, w.Body.String())
		}
		return view
	}
	v := read()
	options := v.Rows[0].Membership
	if !options["current"].Selectable || options["local"].Selectable || !options["remote"].Selectable || options["remote"].Name != "待选组" {
		t.Fatal(options)
	}
	catalog, err := s.groupCatalog(ctx)
	if err != nil || len(catalog.Groups) != 1 {
		t.Fatal(err)
	}
	if _, err = s.changeGroup(ctx, groupCommand{Action: "dissolve", ID: id, Expected: catalog.Groups[0].UpdatedAt}); err != nil {
		t.Fatal(err)
	}
	in := fieldReviewInput{Token: v.Token, Choices: map[string]changes.Choice{"membership": {Source: "remote"}}}
	if w := taskRequest(t, s, http.MethodPost, path, in); w.Code != 409 {
		t.Fatal("过期选择被接受", w.Code)
	}
	v = read()
	in.Token = v.Token
	if v.Rows[0].Membership["remote"].Selectable || taskRequest(t, s, http.MethodPost, path, in).Code != 409 {
		t.Fatal("解散组仍可重新加入")
	}
	if err = wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	// 模拟提交后内核拒绝出站。四个参数分别为模块、类型、原标识和墓碑标志，始终返回中断错误。
	wb.SetSyncHook(func(string, string, string, bool) error { return errReviewBusy })
	in.Choices["membership"] = changes.Choice{Source: "unassign"}
	if w := taskRequest(t, s, http.MethodPost, path, in); w.Code != 202 {
		t.Fatal("未提示登记中断", w.Code)
	}
	wb.SetSyncHook(wb.SyncTables.RecordSyncChange)
	if err = s.recoverRecycles(); err != nil {
		t.Fatal(err)
	}
	pending, err := wb.ListSyncOutbox(SyncModProjects)
	if err != nil || len(pending) != 1 || pending[0].EntityType != "project" || pending[0].EntityID != p.ID || pending[0].Deleted {
		t.Fatal("补登记错误", err)
	}
	if saved, err := s.GetProjectForSync(p.ID); err != nil || saved.GroupID != "" {
		t.Fatal("没有解除归属", err)
	}
	if current, err := wb.GetSyncConflict(c.ID); err != nil || current == nil || current.Resolved {
		t.Fatal("补登不应自动关闭冲突", err)
	}
}
