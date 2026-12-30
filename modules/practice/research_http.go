// 源码研究接口只接受当前工作区的手动提交。按次核对仓库标识和函数名，用户的复述、理解与实测说明不会提交给源码能力。
package practice

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/tp-life/workbench/broker"
)

// tracePosition 是消费方自有的查询消息，严禁携带原始源码、调用参数和学习者笔记。
type tracePosition struct {
	File   string `json:"file"`
	Symbol string `json:"symbol"`
}

// sourceRequest 根据已授权仓库和相对定位发起核对。Head 为空仅用于用户主动刷新本机版本。
type sourceRequest struct {
	Repo  string          `json:"repo"`
	Head  string          `json:"head"`
	Base  string          `json:"base"`
	Steps []tracePosition `json:"steps"`
}

// sourcePoint 是即时静态信息，只有定位结果与选中关系可以进入学习任务。
type sourcePoint struct {
	tracePosition
	Line      int      `json:"line"`
	Readable  bool     `json:"readable"`
	Calls     []string `json:"calls"`
	Unknown   []string `json:"unknown"`
	Truncated bool     `json:"truncated"`
	Change    string   `json:"change,omitempty"`
	Before    int      `json:"before,omitempty"`
	Prior     []string `json:"prior,omitempty"`
}

// sourceReply 仅用于本次展示，不能写入同步记录。来源拒权、停用和旧协议不允许回退到私有路由。
type sourceReply struct {
	Reason   string        `json:"reason,omitempty"`
	Head     string        `json:"head"`
	Versions []string      `json:"versions"`
	Steps    []sourcePoint `json:"steps"`
}

var sourceTrace = broker.Cap[sourceRequest, sourceReply]("codelab.trace.v1")

// researchProbe 接收请求上下文和消费方定位，返回按原序核对的路径或明确降级原因。至多等待七秒，取消后不得继续保存。
func (m *Module) researchProbe(ctx context.Context, q sourceRequest) (sourceReply, error) {
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	if q.Repo == "" || len(q.Steps) > 12 {
		return sourceReply{}, errors.New("请选择仓库，保留至多十二个位置")
	}
	v, err := sourceTrace.Invoke(ctx, m.Broker, m.ID(), q)
	if err != nil || ctx.Err() != nil {
		return sourceReply{}, errors.New("源码追踪不可用、未授权或超时，请检查源码模块及本机克隆。仍可使用手填任务")
	}
	if v.Reason != "" {
		return sourceReply{}, errors.New(v.Reason)
	}
	if v.Head == "" || q.Head != "" && v.Head != q.Head || len(v.Steps) != len(q.Steps) {
		return sourceReply{}, errors.New("版本或协议已变化，请重新核对")
	}
	for i, p := range v.Steps {
		if p.tracePosition != q.Steps[i] || p.Line < 1 {
			return sourceReply{}, errors.New("未能核对选中的源码位置")
		}
	}
	return v, nil
}

// readResearch 接收响应、请求与目标对象，返回是否通过身份、大小和字段核对。错误已经写入响应，无副作用或重试。
func (m *Module) readResearch(w http.ResponseWriter, r *http.Request, dst any) bool {
	if m.studyPrivateAccess(w, r) == "" {
		return false
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
	d.DisallowUnknownFields()
	if d.Decode(dst) != nil || d.Decode(new(any)) != io.EOF {
		writeJSON(w, 400, map[string]string{"error": "研究请求字段或长度无效"})
		return false
	}
	return true
}

// handleResearchTrace 接收响应与查询请求，无返回值。不存储定位结果、预览或仓库状态，失败时禁止把旧定位当成当前版本。
func (m *Module) handleResearchTrace(w http.ResponseWriter, r *http.Request) {
	var q sourceRequest
	if !m.readResearch(w, r, &q) {
		return
	}
	out, err := m.researchProbe(r.Context(), q)
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, out)
}

// handleResearch 接收响应与请求，无返回值。用单次只读查询取得同一时点的研究事件，不持有外部仓库锁或发起资料请求。
func (m *Module) handleResearch(w http.ResponseWriter, r *http.Request) {
	scope := m.studyPrivateAccess(w, r)
	if scope == "" {
		return
	}
	rows, err := m.Store.ResearchRows("", "")
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "无法读取研究记录"})
		return
	}
	items, missing, err := domain.ReplayResearch(rows)
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"scope": scope, "items": items, "missing": missing, "available": sourceTrace.Available(m.Broker)})
}

// handleResearchSave 接收响应和用户操作，无返回值。仅新建来源引用时在写事务外核对提交与调用边，复述、归档和笔记不要求本机保留克隆。
func (m *Module) handleResearchSave(w http.ResponseWriter, r *http.Request) {
	var cmd struct {
		domain.ResearchInput
		Visibility string `json:"visibility,omitempty"`
	}
	if !m.readResearch(w, r, &cmd) {
		return
	}
	if t := cmd.Task; t != nil && t.Repo != "" {
		if cmd.Kind != "task" || t.Head == "" {
			writeJSON(w, 409, map[string]string{"error": "请先核对研究路径"})
			return
		}
		q := sourceRequest{Repo: t.Repo, Head: t.Head, Base: t.Base}
		for _, s := range t.Steps {
			q.Steps = append(q.Steps, tracePosition{s.File, s.Symbol})
		}
		data, err := m.researchProbe(r.Context(), q)
		if err != nil {
			writeJSON(w, 409, map[string]string{"error": err.Error()})
			return
		}
		for i, p := range data.Steps {
			if t.Steps[i].Line != p.Line {
				writeJSON(w, 409, map[string]string{"error": "函数行号已改变，请重新预览"})
				return
			}
			t.Steps[i].Link = ""
			if i > 0 {
				prev := data.Steps[i-1]
				t.Steps[i].Link = domain.TraceLink(prev.Calls, prev.Unknown, p.Symbol)
			}
		}
	}
	if r.Context().Err() != nil {
		return
	}
	now := m.now().Unix()
	// 事务回调只使用本次绑定的工作单元，返回落库记录或错误，操作号与同步出站保持一致。
	saved, err := localWrite(m.Store, func(unit *Store) (domain.ResearchEvent, error) {
		return application.SaveResearch(unit, cmd.ResearchInput, cmd.Visibility, now)
	})
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, 200, saved)
}
