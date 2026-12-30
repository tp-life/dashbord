// 通过宿主组合根和学习公开接口核对用途配置的同步及归档。模型替身不建立任何网络连接。
package adapters_test

import (
	"bytes"
	"dashbord/internal/store"
	"dashbord/modules/practice"
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"encoding/json"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
	"net/http"
	"net/http/httptest"
	"testing"
)

// budgetHost 仅供预算回显使用。嵌入的模型不提供生成能力，意外调用会使测试失败。
type budgetHost struct{ application.TutorModel }

// Destination 无参数，返回测试私有站点和默认模型，不访问宿主设置，无错误。
func (budgetHost) Destination() (application.TutorRoute, error) {
	return application.TutorRoute{Provider: "openai", Site: "http://127.0.0.1:12123", Model: "local-base"}, nil
}

// TestPracticeTutorModels 接收测试上下文 t，无返回值。修改未出站、回环、归档包含站点或恢复越权时失败。
func TestPracticeTutorModels(t *testing.T) {
	ctx := t.Context()
	backend := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "roles-a", backend), newPracticeDevice(t, "roles-b", backend)
	host := budgetHost{}
	route, _ := host.Destination()
	router := chi.NewRouter()
	m := practice.Module{Store: a.st.PracticeStore(), Tutor: host,
		// 接收请求并返回固定测试身份，不访问认证服务，无错误。
		DraftOwner: func(*http.Request) string { return "owner" }}
	m.Mount(router)
	id := uuid.NewString()
	limits := domain.TutorLimits{Mode: "limited", DayCalls: 5, LocalOnly: true, LightModel: "quick", CodeModel: "dev:v1", ReasonModel: "deep"}
	raw, err := json.Marshal(map[string]any{"id": id, "limits": limits, "route": route.PriceKey(), "confirm": true})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("POST", "/practice/tutor?budget=1", bytes.NewReader(raw)))
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	for i, d := range []*testDevice{a, b, a, b} {
		result, err := d.eng.RunSync(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		r := result.Modules[store.SyncModPractice]
		if r.Error != "" || i >= 2 && r.Pushed+r.Pulled != 0 {
			t.Fatal(r)
		}
	}
	// 另一端可以查看规则，但无权把原服务的余额当作自己的预算。
	remote := newPracticeAdapter(t, b.st)
	item, err := remote.ExportEntity(ctx, "tutor_budget", id, syncer.ExportOpts{})
	if err != nil || item == nil || bytes.Contains(item.Payload, []byte(route.Site)) {
		t.Fatal(item, err)
	}
	if _, err = b.st.PracticeStore().CurrentBudget(); err == nil {
		t.Fatal("异机获得记账权")
	}
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		scope, err := remote.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := remote.ExportAll(scope, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = newPracticeAdapter(t, a.st).RestoreSnapshot(ctx, rows, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		restored, err := a.st.PracticeStore().CurrentBudget()
		if err != nil || restored.TutorLimits != limits || restored.PriceRoute != route.PriceKey() {
			t.Fatal(purpose, restored, err)
		}
	}
}
