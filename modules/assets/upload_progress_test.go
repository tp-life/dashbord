// 上传进度回归。使用本地读写器模拟对象存储的签名、网络发送和代理重试，不连接外部桶。
package assets

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"testing"

	"github.com/go-chi/chi/v5"
)

// TestUploadProgress 检查生命周期和实际计数。参数 t 是测试上下文，无返回值，阶段或字节不符时使测试失败。
func TestUploadProgress(t *testing.T) {
	m := &Module{}
	router := chi.NewRouter()
	m.Mount(router)
	const id = "1234567890abcdef1234567890abcdef"
	r := httptest.NewRequest(http.MethodPost, "/assets/items/upload", nil)
	r.Header.Set("X-Upload-ID", id)
	p, release := m.trackUpload(r)
	defer release()

	// check 通过真实路由验证阶段 stage、已发字节 sent、上传次数 attempt，均为预期值。无返回值，失败立即终止。
	check := func(stage string, sent, attempt int) {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/assets/uploads/progress/"+id, nil))
		var snap struct {
			Stage         string
			Sent, Attempt int
		}
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &snap) != nil ||
			snap.Stage != stage || snap.Sent != sent || snap.Attempt != attempt {
			t.Fatalf("预期 %s %d/%d，实际响应 %d %s", stage, sent, attempt, w.Code, w.Body.String())
		}
	}
	reader := &uploadReader{SectionReader: io.NewSectionReader(bytes.NewReader([]byte("data")), 0, 4), progress: p}
	if _, err := io.Copy(io.Discard, reader); err != nil {
		t.Fatal(err)
	}
	check("preparing", 0, 0)
	if _, err := reader.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	trace := httptrace.ContextClientTrace(p.trace(context.Background()))
	trace.GotConn(httptrace.GotConnInfo{})
	if _, err := reader.Read(make([]byte, 3)); err != nil {
		t.Fatal(err)
	}
	check("sending", 3, 1)
	// 即便另一个请求误用相同标识，其结束也不能删除首个请求的状态。
	_, releaseDuplicate := m.trackUpload(r)
	releaseDuplicate()
	check("sending", 3, 1)
	trace.GotConn(httptrace.GotConnInfo{})
	check("sending", 0, 2)
	if _, err := reader.ReadAt(make([]byte, 4), 0); err != nil {
		t.Fatal(err)
	}
	trace.WroteRequest(httptrace.WroteRequestInfo{})
	check("waiting", 4, 2)
	p.setStage("processing")
	check("processing", 4, 2)
	release()
	check("", 0, 0)
}
