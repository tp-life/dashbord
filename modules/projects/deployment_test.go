// 项目模块独立运行时验证部署配置的版本约束和写入归属，不装配部署模块。
package projects

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// TestProjectDeploymentVersion 接收测试上下文 t（*testing.T），无返回值。
// 通过真实项目路由创建或修改配置，写入串项、覆盖新版本、额外出站或泄露关联字段时失败。
func TestProjectDeploymentVersion(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "开发", Kind: ProjectKindCode, GitAccountID: "private-account"})
	if err != nil {
		t.Fatal(err)
	}
	if err := wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	path := "deployment/v1/" + p.ID
	// 编辑器必须携带打开时的项目标识和版本，禁止将前一个页面的表单写入新目标。
	for _, tc := range []struct {
		body any
		want int
	}{
		{map[string]any{"name": "无版本"}, http.StatusPreconditionRequired},
		{map[string]any{"name": "错误标识", "updated_at": p.UpdatedAt, "id": "other"}, http.StatusBadRequest},
	} {
		if got := taskRequest(t, st, "PUT", path, tc.body); got.Code != tc.want {
			t.Fatalf("状态 %d，期望 %d", got.Code, tc.want)
		}
	}
	if n, err := wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatalf("无效写入产生出站 %d %v", n, err)
	}
	edit := *p
	edit.Name = "启用部署"
	edit.DefaultEnvVars = []EnvVar{{Key: "MODE", Value: "fixture"}}
	edit.GitAccountID = "other"
	w := taskRequest(t, st, "PUT", path, edit)
	if w.Code != 200 {
		t.Fatalf("保存失败 %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "git_account_id") {
		t.Fatal("表单携带账号")
	}
	got, err := st.GetProject(p.ID)
	if err != nil || got.Kind != ProjectKindDeploy || got.GitAccountID != p.GitAccountID || got.Name != edit.Name || got.UpdatedAt.Equal(p.UpdatedAt) || len(got.DefaultEnvVars) != 1 {
		t.Fatalf("配置、版本和项目类型未一起提交 %v", err)
	}
	// 第二个窗口仍持有旧版本，必须拒绝其修改，已提交的环境变量和名称均应保持。
	if w = taskRequest(t, st, "PUT", path, p); w.Code != 409 {
		t.Fatalf("过期编辑未拒绝 %d", w.Code)
	}
	if n, err := wb.PendingOutboxCount(SyncModProjects); err != nil || n != 1 {
		t.Fatalf("一次提交应有一个出站 %d %v", n, err)
	}
	w = taskRequest(t, st, "GET", "deployment/v1", nil)
	var items []Project
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &items) != nil || len(items) != 1 || items[0].Name != edit.Name || !items[0].UpdatedAt.Equal(got.UpdatedAt) || len(items[0].DefaultEnvVars) != 1 || strings.Contains(w.Body.String(), "git_account_id") {
		t.Fatal("列表返回字段或版本异常")
	}
	w = taskRequest(t, st, "POST", "deployment/v1", Project{Name: "新服务", Slug: "new-app", Kind: ProjectKindCode, GitAccountID: "spoof"})
	var created Project
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &created) != nil || created.ID == "" {
		t.Fatalf("创建服务失败 %d", w.Code)
	}
	got, err = st.GetProject(created.ID)
	if err != nil || got.Kind != ProjectKindDeploy || got.GitAccountID != "" {
		t.Fatal("创建服务越权设置账号或类型")
	}
}
