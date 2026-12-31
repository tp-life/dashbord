// 通过本机测试服务器验证调试面板的流式响应、WebSocket 会话和请求转换。
package devtools

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
)

func newPanel(t *testing.T) (*Module, *httptest.Server) {
	t.Helper()
	_, st := openTestDevtoolsStore(t)
	m := NewWithStore(st)
	r := chi.NewRouter()
	m.Mount(r)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return m, srv
}

func post(t *testing.T, url string, body any) *http.Response {
	t.Helper()
	raw, _ := json.Marshal(body)
	resp, err := http.Post(url, "application/json", strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestStreamSSE(t *testing.T) {
	next, gone := make(chan struct{}), make(chan struct{})
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/json" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, ": hi\n\nid: 7\nevent: delta\ndata: a\ndata: b\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-next:
			fmt.Fprint(w, "data: second\r\n\r\n")
			w.(http.Flusher).Flush()
		case <-r.Context().Done():
		}
		<-r.Context().Done()
		close(gone)
	}))
	defer target.Close()
	m, panel := newPanel(t)

	// The one-second timeout covers the headers only.
	resp := post(t, panel.URL+"/devtools/http/stream", sendBody{Request: DevtoolsRequest{Method: "GET", URL: target.URL, Options: DevtoolsRequestOptions{TimeoutSec: 1}}})
	lines := bufio.NewScanner(resp.Body)
	read := func() map[string]any {
		if !lines.Scan() {
			t.Fatalf("stream ended: %v", lines.Err())
		}
		var v map[string]any
		if err := json.Unmarshal(lines.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := read(); v["type"] != "head" || v["response"].(map[string]any)["status_code"] != 200.0 {
		t.Fatalf("head: %v", v)
	}
	if ev := read()["event"].(map[string]any); ev["data"] != "a\nb" || ev["event"] != "delta" || ev["id"] != "7" {
		t.Fatalf("event: %v", ev)
	}
	time.Sleep(1100 * time.Millisecond)
	close(next) // the first event arrived before the second one was even sent
	if ev := read()["event"].(map[string]any); ev["data"] != "second" || ev["event"] != nil {
		t.Fatalf("second event: %v", ev)
	}
	resp.Body.Close() // stopping in the browser reaches the target
	select {
	case <-gone:
	case <-time.After(5 * time.Second):
		t.Fatal("target connection kept open after cancel")
	}
	for i := 0; ; i++ {
		if h, _ := m.Store.ListDevtoolsHistory(5); len(h) == 1 && h[0].Error == "已取消" {
			break
		} else if i > 100 {
			t.Fatalf("history: %+v", h)
		}
		time.Sleep(20 * time.Millisecond)
	}

	resp = post(t, panel.URL+"/devtools/http/stream", sendBody{Request: DevtoolsRequest{Method: "GET", URL: target.URL + "/json"}})
	defer resp.Body.Close()
	lines = bufio.NewScanner(resp.Body)
	if v := read(); v["type"] != "done" || v["response"].(map[string]any)["body"] != `{"ok":true}` {
		t.Fatalf("plain response: %v", v)
	}
}

func dialSession(t *testing.T, panel *httptest.Server, req DevtoolsRequest, env string) (*websocket.Conn, func() wsEvent) {
	t.Helper()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(panel.URL, "http")+"/devtools/ws/session", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if err := c.WriteJSON(wsCommand{Type: "connect", Request: req, EnvID: env}); err != nil {
		t.Fatal(err)
	}
	return c, func() wsEvent {
		t.Helper()
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		var ev wsEvent
		if err := c.ReadJSON(&ev); err != nil {
			t.Fatal(err)
		}
		return ev
	}
}

// TestWSSession 使用 t（*testing.T）验证握手、双向帧顺序、关闭与访问限制，无返回值。
// 读写失败、回显先于发送记录、载荷不符或连接未及时关闭时终止测试。
func TestWSSession(t *testing.T) {
	up := websocket.Upgrader{Subprotocols: []string{"chat.v2"}}
	gone := make(chan int, 4)
	// 回显服务接收 w（http.ResponseWriter）和 r（*http.Request），无返回值。
	// 握手失败直接返回，连接结束时将关闭码交给主测试协程检查。
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "need token", http.StatusUnauthorized)
			return
		}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		for {
			mt, data, err := c.ReadMessage()
			if err != nil {
				code := 0
				if ce, ok := err.(*websocket.CloseError); ok {
					code = ce.Code
				}
				gone <- code
				return
			}
			_ = c.WriteMessage(mt, append([]byte(r.URL.RawQuery+":"), data...))
		}
	}))
	defer target.Close()
	m, panel := newPanel(t)
	env, _ := m.Store.SaveDevtoolsEnv(DevtoolsEnv{Name: "e"})
	_, _ = m.Store.SaveDevtoolsVar(DevtoolsVar{Scope: "env", ScopeID: env.ID, Key: "name", Value: "Bob", Enabled: true})
	req, err := m.Store.SaveDevtoolsRequest(DevtoolsRequest{
		Kind: "ws", Name: "Echo", URL: target.URL, // 验证面板可将 HTTP 地址转换为 WebSocket 地址。
		Params:  []DevtoolsKV{{Key: "q", Value: "{{name}}", Enabled: true}},
		Headers: []DevtoolsKV{{Key: "Upgrade", Value: "nope", Enabled: true}},
		Auth:    DevtoolsAuth{Type: "bearer", Secret: "tok"},
		WS:      &DevtoolsWS{Subprotocols: []string{"chat.v1", "chat.v2"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	req.Auth.Secret, req.Auth.HasSecret = "", true // 模拟浏览器只提交已保存凭据的标记。

	c, next := dialSession(t, panel, *req, env.ID)
	if ev := next(); ev.Type != "open" || ev.Subprotocol != "chat.v2" {
		t.Fatalf("open: %+v", ev)
	}
	// send 发送 format（string，编码格式）和 data（string，消息文本），无返回值，写入失败立即中止。
	send := func(format, data string) {
		t.Helper()
		if err := c.WriteJSON(wsCommand{Type: "send", Format: format, Data: data}); err != nil {
			t.Fatal(err)
		}
	}
	send("json", `{"hi":"{{name}}"}`)
	if o, i := next(), next(); o.Type != "message" || o.Dir != "out" || o.Binary || o.Data != `{"hi":"Bob"}` ||
		i.Type != "message" || i.Dir != "in" || i.Binary || i.Data != `q=Bob:{"hi":"Bob"}` {
		t.Fatalf("text: %+v %+v", o, i)
	}
	// 连续发送不同的帧，让目标回显与后续命令并发到达。只要求每次回显晚于对应的发送，
	// 不强制两者相邻，也不能依靠同一毫秒内的时间戳判断顺序。
	const frames = 16
	for n := 0; n < frames; n++ {
		send("hex", fmt.Sprintf("%02x ff", n))
	}
	sent, received := 0, 0
	for range 2 * frames {
		ev := next()
		if ev.Type != "message" || !ev.Binary {
			t.Fatalf("binary: %+v", ev)
		}
		var want []byte
		switch ev.Dir {
		case "out":
			want = []byte{byte(sent), 0xff}
			sent++
		case "in":
			if received >= sent {
				t.Fatalf("第 %d 帧的回显先于发送记录：%+v", received, ev)
			}
			want = append([]byte("q=Bob:"), byte(received), 0xff)
			received++
		default:
			t.Fatalf("未知帧方向：%+v", ev)
		}
		if ev.Size != len(want) || ev.Data != base64.StdEncoding.EncodeToString(want) {
			t.Fatalf("binary: %+v, want %x", ev, want)
		}
	}
	if sent != frames || received != frames {
		t.Fatalf("发送 %d 帧，收到 %d 帧，预期各 %d 帧", sent, received, frames)
	}
	send("json", `{bad`)
	if ev := next(); ev.Type != "error" {
		t.Fatalf("bad JSON: %+v", ev)
	}
	_ = c.WriteJSON(wsCommand{Type: "ping"})
	if a, b := next(), next(); a.Type != "ping" || a.Dir != "out" || b.Type != "pong" || b.Dir != "in" {
		t.Fatalf("ping: %+v %+v", a, b)
	}
	_ = c.WriteJSON(wsCommand{Type: "close", Code: 1006})
	if ev := next(); ev.Type != "error" {
		t.Fatalf("reserved close code: %+v", ev)
	}
	_ = c.WriteJSON(wsCommand{Type: "close", Code: 4001, Reason: "bye"})
	if ev := next(); ev.Type != "closed" || ev.Code != 4001 {
		t.Fatalf("closed: %+v", ev)
	}
	select {
	case code := <-gone:
		if code != 4001 {
			t.Fatalf("target saw close code %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("等待目标确认关闭超时")
	}

	// 浏览器主动离开时，面板必须同步释放目标连接。
	c, next = dialSession(t, panel, *req, env.ID)
	next()
	_ = c.Close()
	select {
	case <-gone:
	case <-time.After(5 * time.Second):
		t.Fatal("target connection leaked")
	}

	// 拒绝握手时需要保留响应原因和缺失的变量名。
	bad := *req
	bad.ID, bad.Auth = "", DevtoolsAuth{Type: "none"}
	_, next = dialSession(t, panel, bad, "")
	if ev := next(); ev.Type != "error" || ev.Code != 401 || !strings.Contains(ev.Data, "need token") || len(ev.MissingVars) != 1 {
		t.Fatalf("handshake failure: %+v", ev)
	}

	m.PublicOnly = func() bool { return true }
	_, next = dialSession(t, panel, *req, env.ID)
	if ev := next(); ev.Type != "error" || !strings.Contains(ev.Error, "服务器模式") {
		t.Fatalf("private target allowed: %+v", ev)
	}
	if h, _ := m.Store.ListDevtoolsHistory(10); len(h) != 4 || h[0].Kind != "ws" || strings.Contains(h[0].RequestJSON, "tok\"") {
		t.Fatalf("history: %+v", h)
	}
}

func TestResolveKeepsQueryOrderAndExports(t *testing.T) {
	req := DevtoolsRequest{
		Method: "POST", URL: "https://x.test/a?z=1&a=%2F&名=b c",
		Params:  []DevtoolsKV{{Key: "q", Value: "{{v}}&", Enabled: true}, {Key: "off", Enabled: false}},
		Headers: []DevtoolsKV{{Key: "Host", Value: "other.test", Enabled: true}},
		Body:    DevtoolsRequestBody{Mode: "multipart", Form: []DevtoolsKV{{Key: "f", Value: "@it's", Enabled: true}}},
		Auth:    DevtoolsAuth{Type: "inherit"},
		Options: DevtoolsRequestOptions{InsecureTLS: true},
	}
	res, err := resolveRequest(req, &DevtoolsAuth{Type: "apikey", KeyName: "X-Key", Secret: "s"}, nil, map[string]string{"v": "1"})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.URL.String(); got != "https://x.test/a?z=1&a=%2F&%E5%90%8D=b%20c&q=1%26" {
		t.Fatalf("url: %s", got)
	}
	curl := ExportCurl(res, req.Options)
	for _, want := range []string{"--form-string 'f=@it'\\''s'", "-H 'X-Key: s'", "-H 'Host: other.test'", "-k", "q=1%26"} {
		if !strings.Contains(curl, want) {
			t.Errorf("curl lacks %s: %s", want, curl)
		}
	}
	if strings.Contains(curl, "boundary") || strings.Contains(curl, "-X POST") {
		t.Errorf("curl: %s", curl)
	}
	code, err := ExportGoNetHTTP(res, req.Options)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n\ngo 1.22\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "main.go"), []byte(code+"\nfunc main() { _, _ = doRequest(context.Background()) }\n"), 0o644)
	cmd := exec.CommandContext(context.Background(), "go", "vet", ".")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated code: %v\n%s\n%s", err, out, code)
	}
}

func TestImport(t *testing.T) {
	m, panel := newPanel(t)
	run := func(content string) (importSummary, []DevtoolsRequest, map[string]DevtoolsVar) {
		t.Helper()
		resp := post(t, panel.URL+"/devtools/import", map[string]any{"content": content, "save": true})
		defer resp.Body.Close()
		var sum importSummary
		if err := json.NewDecoder(resp.Body).Decode(&sum); err != nil || resp.StatusCode != 200 {
			t.Fatalf("import: %d %v", resp.StatusCode, err)
		}
		reqs, _ := m.Store.ListDevtoolsRequests(sum.CollectionID)
		vars := map[string]DevtoolsVar{}
		list, _ := m.Store.ListDevtoolsVars("collection", sum.CollectionID, true)
		for _, v := range list {
			vars[v.Key] = v
		}
		return sum, reqs, vars
	}

	sum, reqs, vars := run(`{
	 "info":{"name":"Shop","schema":"https://schema.getpostman.com/json/collection/v2.1.0/collection.json"},
	 "auth":{"type":"bearer","bearer":[{"key":"token","value":"{{tok}}"}]},
	 "variable":[{"key":"tok","value":"s3","type":"secret"}],
	 "event":[{"listen":"test"}],
	 "item":[
	  {"name":"Users","item":[{"name":"Deep","auth":{"type":"basic","basic":[{"key":"username","value":"u"},{"key":"password","value":"p"}]},"item":[
	    {"name":"Get","request":{"method":"GET","url":{"raw":"{{h}}/u/:id?x=1&y=2","query":[{"key":"x","value":"1"},{"key":"y","value":"2","disabled":true}],"variable":[{"key":"id"}]}}}]}]},
	  {"name":"Gql","request":{"method":"POST","url":"https://x/g","body":{"mode":"graphql","graphql":{"query":"{a}","variables":"{\"n\":1}"}}}},
	  {"name":"Up","request":{"method":"POST","url":"https://x/u","auth":{"type":"noauth"},"body":{"mode":"formdata","formdata":[{"key":"a","value":"1"},{"key":"f","type":"file"}]}}}
	 ]}`)
	if sum.Folders != 2 || len(reqs) != 3 || len(sum.Warnings) != 2 || !vars["tok"].Secret || vars["tok"].Value != "s3" {
		t.Fatalf("postman: %+v %+v", sum, vars)
	}
	get, _ := m.Store.GetDevtoolsRequest(reqs[0].ID, true)
	if get.URL != "{{h}}/u/{{id}}" || len(get.Params) != 2 || get.Params[1].Enabled || get.Auth.Type != "basic" || get.Auth.Secret != "p" || get.FolderID == "" {
		t.Fatalf("postman request: %+v", get)
	}
	if reqs[1].Auth.Type != "inherit" || !strings.Contains(reqs[1].Body.Raw, `"variables"`) || reqs[2].Auth.Type != "none" || len(reqs[2].Body.Form) != 1 {
		t.Fatalf("postman bodies: %+v", reqs[1:])
	}

	sum, reqs, vars = run(`
openapi: 3.1.0
info: {title: Pets}
servers: [{url: "https://{env}.test/v1/", variables: {env: {default: prod}}}]
security: [{key: []}]
paths:
  /pets/{pet-id}:
    parameters: [{name: pet-id, in: path, required: true, schema: {type: integer, default: 7}}]
    get:
      tags: [pets]
      summary: Read
      security: []
      parameters: [{$ref: '#/components/parameters/Limit'}, {$ref: 'other.yaml#/x'}]
      responses: {200: {description: ok}}
    post:
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}
components:
  parameters: {Limit: {name: limit, in: query, schema: {type: integer, enum: [10, 20]}}}
  schemas:
    Pet: {type: object, properties: {id: {type: integer, readOnly: true}, name: {type: string, example: Rex}, kids: {type: array, items: {$ref: '#/components/schemas/Pet'}}}}
  securitySchemes: {key: {type: apiKey, in: header, name: X-Key}}
`)
	if vars["base_url"].Value != "https://prod.test/v1" || vars["pet-id"].Value != "7" || sum.Name != "Pets" || len(reqs) != 2 || len(sum.Warnings) != 1 {
		t.Fatalf("openapi: %+v %+v", sum, vars)
	}
	if r := reqs[0]; r.URL != "{{base_url}}/pets/{{pet-id}}" || r.Auth.Type != "none" || len(r.Params) != 1 || r.Params[0].Value != "10" || r.Params[0].Enabled {
		t.Fatalf("openapi get: %+v", r)
	}
	if r := reqs[1]; r.Auth.Type != "inherit" || !strings.Contains(r.Body.Raw, `"Rex"`) || strings.Contains(r.Body.Raw, `"id"`) {
		t.Fatalf("openapi post: %+v", r)
	}

	for _, bad := range []string{`{"swagger":"2.0"}`, `{}`, `{"a"`, "just text", `{"openapi":"3.0.0","paths":{}}`} {
		if _, err := parseImport(bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestCollectionSecretSurvivesEditAndDuplicate(t *testing.T) {
	m, panel := newPanel(t)
	col, _ := m.Store.SaveDevtoolsCollection(DevtoolsCollection{Name: "c", Auth: DevtoolsAuth{Type: "bearer", Secret: "k"}})
	body, _ := json.Marshal(DevtoolsCollection{Name: "renamed", Auth: DevtoolsAuth{Type: "bearer", HasSecret: true}})
	put, _ := http.NewRequest(http.MethodPut, panel.URL+"/devtools/http/collections/"+col.ID, strings.NewReader(string(body)))
	resp, err := http.DefaultClient.Do(put)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got, _ := m.Store.GetDevtoolsCollection(col.ID, true); got.Name != "renamed" || got.Auth.Secret != "k" {
		t.Fatalf("collection: %+v", got)
	}
	r, _ := m.Store.SaveDevtoolsRequest(DevtoolsRequest{CollectionID: col.ID, Name: "r", Auth: DevtoolsAuth{Type: "bearer", Secret: "rk"}})
	resp = post(t, panel.URL+"/devtools/http/requests/"+r.ID+"/duplicate", nil)
	defer resp.Body.Close()
	var dup DevtoolsRequest
	_ = json.NewDecoder(resp.Body).Decode(&dup)
	if dup.ID == r.ID || dup.Auth.Secret != "" || m.Store.GetDevtoolsSecret(dup.ID, "auth_secret") != "rk" {
		t.Fatalf("duplicate: %+v", dup)
	}
}
