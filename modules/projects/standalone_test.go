// 项目单模块验收使用独立工作台和临时库，验证启动、迁移和 HTTP 访问不需要部署提供者。
package projects

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/moduletest"
	"github.com/tp-life/workbench/syncer"
)

// TestProjectsStandalone 接收 t（*testing.T），无返回值。注册、读取或空库响应异常时失败。
// 宿主按正常顺序迁移后启动后台刷新，测试结束由宿主关闭模块和数据库。
func TestProjectsStandalone(t *testing.T) {
	app, h := moduletest.NewHost(t, "projects")
	m := New(h.Store())
	if err := app.Register(m); err != nil {
		t.Fatal(err)
	}
	// 在启动后台前同步投递，确定本机释放和无关同步不会引发循环。只观察唤醒，不依赖轮询时间。
	app.Bus().Publish(events.Event{Source: "schedule", Type: TypeScheduleChanged})
	app.Bus().Publish(events.Event{Source: "sync", Type: "todos.changed"})
	if len(m.scheduleWake) != 0 {
		t.Fatal("非排程同步触发了重新核对")
	}
	for _, typ := range []string{TypeProjectsChanged, TypeScheduleChanged} {
		app.Bus().Publish(events.Event{Source: "sync", Type: typ})
		app.Bus().Publish(events.Event{Source: "sync", Type: typ})
		select {
		case <-m.scheduleWake:
		default:
			t.Fatal("同步刷新未唤醒核对", typ)
		}
		if len(m.scheduleWake) != 0 {
			t.Fatal("重复刷新应合并为一次核对", typ)
		}
	}
	// 纯项目设备只声明自己的通道。没有部署表时仍可导出项目，但不能把历史实例当作已删除。
	parts := app.SyncModules()
	if len(parts) != 1 || parts[0].ModuleID != "projects" || parts[0].Adapter.Module() != SyncModProjects {
		t.Fatal("独立项目装配了额外通道")
	}
	if _, err := parts[0].Adapter.ExportAll(t.Context(), syncer.ExportOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := parts[0].Adapter.ExportEntity(t.Context(), "deployment", "missing", syncer.ExportOpts{}); !errors.Is(err, errDeploymentUnavailable) {
		t.Fatalf("部署缺席时未保留历史实例 %v", err)
	}
	handler := app.BuildHandler()
	m.Start()
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/projects-hub/deployment/v1", nil))
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("独立项目列表异常 %d %s", w.Code, w.Body.String())
	}
}
