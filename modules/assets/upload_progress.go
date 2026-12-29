// 素材上传的实时进度。只统计工作台交给对象存储传输层的字节，桶确认前不能判定上传成功。
package assets

import (
	"context"
	"io"
	"net/http"
	"net/http/httptrace"
	"sync"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/httpx"
)

// uploadProgress 的写入来自网络协程，查询来自独立的 HTTP 请求。锁只保护内存快照，不跨网络操作。
type uploadProgress struct {
	mu      sync.Mutex
	stage   string
	sent    int64
	attempt int
}

// trackUpload 按请求头中的随机 UUID 注册传输。参数 r 是上传请求，返回进度和必须延迟调用的释放函数。
// 旧客户端不提供 ID 也可以上传；重复 ID 不覆盖其他任务，不产生数据库写入。
func (m *Module) trackUpload(r *http.Request) (*uploadProgress, func()) {
	p := &uploadProgress{stage: "preparing"}
	id := r.Header.Get("X-Upload-ID")
	if uuid.Validate(id) == nil {
		if _, exists := m.uploads.LoadOrStore(id, p); !exists {
			return p, func() { m.uploads.Delete(id) }
		}
	}
	return p, func() {}
}

// handleUploadProgress 将一次传输的快照写入 w，r 包含随机 ID。无返回值，未开始或已结束返回空状态。
// 响应不包含文件名、对象路径或凭据，避免轮询泄漏用户数据。
func (m *Module) handleUploadProgress(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	v, ok := m.uploads.Load(chi.URLParam(r, "id"))
	if !ok {
		httpx.WriteJSON(w, http.StatusOK, struct{}{})
		return
	}
	p := v.(*uploadProgress)
	p.mu.Lock()
	stage, sent, attempt := p.stage, p.sent, p.attempt
	p.mu.Unlock()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"stage": stage, "sent": sent, "attempt": attempt})
}

// setStage 切换到给定字符串阶段，无返回值或错误。重连会重发同一批字节，不能累计前一次的读数。
func (p *uploadProgress) setStage(stage string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if stage == "sending" {
		p.attempt++
		p.sent = 0
	}
	p.stage = stage
}

// trace 为 ctx 附加 HTTP 写入事件，返回继承原有取消信号的上下文，不抛出错误。
// PutStream 在建连前还要完整读取文件计算签名，这一遍绝不能计入上传；发送后仍须等桶返回结果。
func (p *uploadProgress) trace(ctx context.Context) context.Context {
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { p.setStage("sending") },
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				p.setStage("waiting")
			}
		},
	})
}

// uploadReader 保留底层文件的随机读和定位能力，兼容对象存储客户端切换代理后按偏移重传。
type uploadReader struct {
	*io.SectionReader
	progress *uploadProgress
}

// add 仅在 HTTP 发送期间累加本次读取的 n 个字节。无返回值或错误，签名预读不会改变进度。
func (r *uploadReader) add(n int) {
	p := r.progress
	p.mu.Lock()
	if p.stage == "sending" {
		p.sent += int64(n)
	}
	p.mu.Unlock()
}

// Read 读取到字节切片 b，返回有效字节数和原始读取错误（包括 EOF）。
func (r *uploadReader) Read(b []byte) (int, error) {
	n, err := r.SectionReader.Read(b)
	r.add(n)
	return n, err
}

// ReadAt 从 off 字节偏移读取到切片 b，返回有效字节数和原始错误，覆盖代理失败后的重放路径。
func (r *uploadReader) ReadAt(b []byte, off int64) (int, error) {
	n, err := r.SectionReader.ReadAt(b, off)
	r.add(n)
	return n, err
}
