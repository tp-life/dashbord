// 验证离线启动的身份边界。临时密钥只服务于浏览器的本机加密，不通过身份探测接口或学习同步通道下发。
package practice

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
)

// TestOfflineAccess 接收测试上下文 t，无返回值。旧授权可跨身份使用、探测泄漏密钥、停用后仍能访问时立即失败。
func TestOfflineAccess(t *testing.T) {
	_, st := openTestPracticeStore(t)
	// 测试中仅在上次请求已返回时切换用户。两个身份共用单个临时库，验证设备密钥的工作区隔离。
	owner := "学习者甲"
	m := Module{Store: st, DraftOwner: func(*http.Request) string { return owner }}
	router := chi.NewRouter()
	m.Mount(router)
	// request 接收相对地址、范围和期望状态码，返回 JSON 响应。私有响应必须不允许缓存，错误时中止。
	request := func(path, scope string, expected int) []byte {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/practice/"+path, nil)
		r.Header.Set("X-Practice-Scope", scope)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != expected || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("意外状态 %d，预期 %d", w.Code, expected)
		}
		return w.Body.Bytes()
	}
	var initial struct {
		Access draftAccess `json:"access"`
	}
	if json.Unmarshal(request("study-day?protect=1", "", 200), &initial) != nil || initial.Access.Scope == "" || initial.Access.Key == "" {
		t.Fatal("无法初始化设备身份")
	}
	scope := initial.Access.Scope
	request("offline-access?prepare=1", "", 403)
	var probe map[string]any
	if json.Unmarshal(request("offline-access", scope, 200), &probe) != nil || len(probe) != 1 || probe["scope"] != scope {
		t.Fatal("核对工作区时返回了无关信息")
	}
	var prepared draftAccess
	if json.Unmarshal(request("offline-access?prepare=1", scope, 200), &prepared) != nil || prepared != initial.Access {
		t.Fatal("无法用同一设备授权解锁原副本")
	}
	for _, who := range []string{"学习者乙", ""} {
		owner = who
		request("offline-access", scope, 403)
		request("offline-access?prepare=1", scope, 403)
	}
	owner = "学习者甲"
	request("offline-access", scope, 200)
}
