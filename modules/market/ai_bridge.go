package market

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/tp-life/dashbord/pkg/workbench/httpx"
)

var errAINotConfigured = errors.New("未配置 AI 服务")

type LLMMessage struct {
	Role    string
	Content string
}

type LLMRequest struct {
	System   string
	Messages []LLMMessage
}

type LLMResult struct {
	Text  string
	Model string
}

type LLMStreamer interface {
	Configured() bool
	Stream(ctx context.Context, req LLMRequest, onDelta func(string)) (LLMResult, error)
}

type aiSSE struct {
	w http.ResponseWriter
	f http.Flusher
}

func startAISSE(w http.ResponseWriter) *aiSSE {
	f, ok := w.(http.Flusher)
	if !ok {
		httpx.WriteErr(w, http.StatusInternalServerError, errors.New("streaming unsupported"))
		return nil
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	f.Flush()
	return &aiSSE{w: w, f: f}
}

func (e *aiSSE) Send(v any) {
	b, _ := json.Marshal(v)
	_, _ = fmt.Fprintf(e.w, "data: %s\n\n", b)
	e.f.Flush()
}

func (e *aiSSE) Delta(s string) { e.Send(map[string]string{"delta": s}) }

func (e *aiSSE) Finish(res LLMResult, err error) {
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		e.Send(map[string]string{"error": err.Error()})
		return
	}
	e.Send(map[string]any{"done": true, "model": res.Model})
}
