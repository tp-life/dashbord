// 部署模块在没有项目提供者的工作台上仍需展示已有主机，拒绝依赖项目配置的操作。
package deploy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/moduletest"

	"dashbord/modules/deploy/deploytest"
	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
	deploystore "dashbord/modules/deploy/store"
)

// standaloneRecords 使用工作台自身的部署库和项目查询端口，其余宿主服务只用测试替身。
type standaloneRecords struct {
	*deploytest.Records
	reader records.ProjectReader
}

// GetProject 接收 id（string），返回总线查询结果或能力缺席错误，禁止回退到测试内存里的项目。
func (s standaloneRecords) GetProject(id string) (*records.Project, error) {
	return s.reader.GetProject(id)
}

// CountDeployProjects 无参数，返回提供方确认的数量和错误，未装配时按协议返回零。
func (s standaloneRecords) CountDeployProjects() (int, error) { return s.reader.CountDeployProjects() }

// TestDeployStandalone 接收 t（*testing.T），无返回值。独立库迁移、主机写入或降级行为不符合预期时失败。
// 只写临时库，不进行主机探测。注册迁移结束才写入，单次创建由仓储事务保护。
func TestDeployStandalone(t *testing.T) {
	app, h := moduletest.NewHost(t, "deploy")
	reader := records.NewProjectReader(h.Broker())
	ds := deploystore.NewStore(h.Store(), deploystore.Hooks{GetProject: reader.GetProject, ProjectSummary: reader.Summary})
	st := standaloneRecords{Records: &deploytest.Records{Deploy: ds, Kernel: h.Store(), Cipher: h.Store().Cipher()}, reader: reader}
	m := NewServer(st, nil)
	if err := app.Register(m); err != nil {
		t.Fatal(err)
	}
	handler := app.BuildHandler()
	m.Start()
	host, err := ds.CreateHost(deploymodel.HostInput{Name: "edge", Host: "192.0.2.1", Port: 22, Username: "admin", AuthType: "password", Password: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	// 穿透提供者缺席时不能尝试打开 SSH 连接，面板也不能显示可执行操作。
	for _, item := range m.buildComponentItems(t.Context(), host, host.Components) {
		if (item.Name == "frpc" || item.Name == "frps") && (item.Supported || item.ConfigPath != "") {
			t.Fatalf("缺席时组件仍可用 %s", item.Name)
		}
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/hosts/"+host.ID+"/components/frps/control", strings.NewReader(`{"action":"restart"}`)))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("缺少穿透提供者 %d %s", rec.Code, rec.Body)
	}
	if _, err := st.GetProject("missing"); !broker.IsUnavailable(err) {
		t.Fatalf("缺少项目能力时应停止读取 %v", err)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/overview", nil))
	var got struct {
		Hosts    int  `json:"hosts_count"`
		Projects *int `json:"projects_count"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Hosts != 1 || got.Projects == nil || *got.Projects != 0 {
		t.Fatalf("独立部署概览异常 %d %s", w.Code, w.Body.String())
	}
}
