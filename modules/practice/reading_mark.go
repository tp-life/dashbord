// 学习端的阅读定位适配器。来源模块仅接收当前用户选择的检索词或单条标记，不会接触资料、卡片或学习进度。
package practice

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/broker"
)

// markQuery 对应只读协议，不包含保存授权。工作区和选定格式仅由学习端使用。
type markQuery struct {
	Action  string `json:"action"`
	Query   string `json:"query,omitempty"`
	Mark    string `json:"mark,omitempty"`
	Excerpt bool   `json:"excerpt,omitempty"`
}

// markOption 只在本次请求中使用。即便候选包含导航目标，也不直接信任可跳转地址。
type markOption struct {
	Mark    string `json:"mark"`
	Title   string `json:"title"`
	Label   string `json:"label"`
	Kind    string `json:"kind"`
	Target  string `json:"target,omitempty"`
	Stamp   string `json:"stamp,omitempty"`
	Excerpt string `json:"excerpt,omitempty"`
}

// markResult 允许列表为空，禁止把不可用的标记占位当作有效来源。
type markResult struct {
	Items []markOption `json:"items"`
}

var (
	bookMarks    = broker.Cap[markQuery, markResult]("books.reading_mark.v1")
	collectMarks = broker.Cap[markQuery, markResult]("collect.reading_mark.v1")
	articleMarks = broker.Cap[markQuery, markResult]("rss.reading_mark.v1")
)

// markID 接收原始文本，返回能否直接作为导航中的标准 UUID，不抛出异常。
func markID(s string) bool {
	id, err := uuid.Parse(s)
	return err == nil && id != uuid.Nil && id.String() == s
}

// requestMarks 接收上下文、资料格式和最小查询，返回已检查的临时结果或统一失败说明。
// 只接受已知来源。超时或撤权时不重试，不回显所有者错误中的标题、路径和私人内容。
func (m *Module) requestMarks(ctx context.Context, format string, q markQuery) (markResult, error) {
	var empty markResult
	cap := bookMarks
	switch format {
	case "book":
	case "rss":
		cap = articleMarks
	case "bookmark":
		cap = collectMarks
	default:
		return empty, errors.New("请选择阅读、书架或收藏")
	}
	invalid := errors.New("无法核对阅读标记，请重新选择")
	if !(q.Action == "find" && len(q.Query) <= 400 && q.Mark == "" && !q.Excerpt || q.Action == "inspect" && q.Query == "" && markID(q.Mark)) {
		return empty, invalid
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	unavailable := errors.New("来源已停用、未授权或暂时不可用。可保留资料，稍后重试或重新关联")
	if m.Broker == nil || !cap.Available(m.Broker) {
		return empty, unavailable
	}
	result, err := cap.Invoke(ctx, m.Broker, m.ID(), q)
	if err != nil || ctx.Err() != nil {
		return empty, unavailable
	}
	if len(result.Items) > 20 {
		return empty, invalid
	}
	if q.Action == "inspect" && len(result.Items) != 1 {
		return empty, errors.New("标记已失效或本机缺少原件，请先在来源中恢复原件或重新关联")
	}
	for _, o := range result.Items {
		// 来源格式由学习端决定，避免把未知类型作为可预览的正文，或将书签导航到错误的阅读器。
		validKind := o.Kind == "highlight" || format == "book" && o.Kind == "bookmark" || format == "bookmark" && o.Kind == "snapshot"
		if !markID(o.Mark) || !validKind || len(o.Title) > 720 || len(o.Label) > 480 || len([]rune(o.Excerpt)) > 500 || o.Excerpt != "" && (!q.Excerpt || o.Kind != "highlight") {
			return empty, invalid
		}
		if q.Action == "find" {
			if o.Target != "" || o.Stamp != "" {
				return empty, invalid
			}
		} else if o.Mark != q.Mark || !markID(o.Target) || (domain.MaterialSource{Format: format, Mark: o.Mark, Stamp: o.Stamp}).ValidateMark() != nil {
			return empty, invalid
		}
	}
	return result, nil
}

// handleReadingMark 接收响应和私有请求，无返回值。展示、预览与导航分开，打开原件必须提供已保存的指纹。
// 临时自测仅允许在用户主动预览后于本人浏览器内使用，不授予模型、题库或离线存储读取权限。
// 指纹失配时只返回冲突说明，不回传新版私有标题或本机跳转目标。
func (m *Module) handleReadingMark(w http.ResponseWriter, r *http.Request) {
	if m.studyPrivateAccess(w, r) == "" {
		return
	}
	var req struct {
		markQuery
		Format string `json:"format"`
		Stamp  string `json:"stamp,omitempty"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	d.DisallowUnknownFields()
	if d.Decode(&req) != nil || d.Decode(new(any)) != io.EOF || (req.Action == "open" || req.Action == "recall") != (req.Stamp != "") || req.Stamp != "" && req.Excerpt {
		writeJSON(w, 400, map[string]string{"error": "请核对标记和操作"})
		return
	}
	recall := req.Action == "recall"
	opening := req.Action == "open"
	if opening || recall {
		req.Excerpt = recall
		req.Action = "inspect"
	}
	result, err := m.requestMarks(r.Context(), req.Format, req.markQuery)
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	if opening || recall {
		o := result.Items[0]
		if o.Stamp != req.Stamp {
			writeJSON(w, 409, map[string]string{"error": "原件版本已变化，请编辑资料并重新核对标记。旧引用保持原样"})
			return
		}
		if recall {
			// 复用单条划线预览的只读能力。不能用书签、网页快照、批注或标题替代缺失的选文。
			if o.Kind != "highlight" || strings.TrimSpace(o.Excerpt) == "" {
				writeJSON(w, 409, map[string]string{"error": "这条标记没有可自测的划线文字，请选择一条有效划线"})
				return
			}
			w.Header().Set("Cache-Control", "private, no-store")
			writeJSON(w, 200, map[string]string{"excerpt": o.Excerpt})
			return
		}
		writeJSON(w, 200, map[string]string{"target": o.Target})
		return
	}
	// 候选和确认阶段不向页面发送本机导航目标。
	for i := range result.Items {
		result.Items[i].Target = ""
	}
	writeJSON(w, 200, result)
}

// allowReadingMark 接收响应、请求和资料命令，返回是否允许进入本地事务。拒绝时已写入失败状态。
// 父项为不可变修订，先只读判断是否需要核验，写入时 NextMaterial 再校验精确父集，禁止离线改绑和版本覆盖。
func (m *Module) allowReadingMark(w http.ResponseWriter, r *http.Request, c domain.MaterialCommand) bool {
	s := c.Value.Source
	if s.ValidateMark() != nil {
		writeJSON(w, 400, map[string]string{"error": "阅读标记无效"})
		return false
	}
	rows, err := m.Store.MaterialRevisions(c.Material)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "读取资料版本失败"})
		return false
	}
	if !c.NeedsMarkCheck(rows) {
		return true
	}
	if m.studyPrivateAccess(w, r) == "" {
		return false
	}
	if r.URL.Query().Get("confirm") != "1" {
		writeJSON(w, 403, map[string]string{"error": "请确认本次关联阅读原件"})
		return false
	}
	result, err := m.requestMarks(r.Context(), s.Format, markQuery{Action: "inspect", Mark: s.Mark})
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return false
	}
	if result.Items[0].Stamp != s.Stamp {
		writeJSON(w, 409, map[string]string{"error": "原件版本已变化，请重新选择并核对"})
		return false
	}
	return true
}
