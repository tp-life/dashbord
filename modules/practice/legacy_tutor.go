// 旧算法、面试与制卡入口的两步适配。先返回实际提示供用户核对，只有携带同一票据的第二次请求可以外发。
package practice

import (
	"context"
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/ai"
)

// legacyTutor 绑定当前请求与固定用途，不跨请求共享外发凭据。
type legacyTutor struct {
	m       *Module
	r       *http.Request
	purpose string
}

// Configured 无参数，返回原模型入口是否可用，无错误。具体目标与预算须在两步中分别核对。
func (t legacyTutor) Configured() bool { return t.m.aiReady() }

// legacyPreview 是中止旧业务写入并交给前端核对的本地消息，不以字符串传递私密提示。
type legacyPreview struct {
	Ticket application.TutorPreview `json:"ticket"`
}

// Error 无参数，返回不含用户文本的通用提示，无异常。
func (*legacyPreview) Error() string { return "请先确认导师发送范围" }

// legacyFailure 接收 HTTP 写入器与调用错误，无返回值。只有本地预览允许客户端继续操作，其余均终止本轮。
func legacyFailure(w http.ResponseWriter, err error) {
	w.Header().Set("Cache-Control", "no-store")
	var preview *legacyPreview
	if errors.As(err, &preview) {
		writeJSON(w, 200, map[string]any{"practice_tutor_preview": preview.Ticket})
		return
	}
	writeJSON(w, 409, map[string]string{"error": err.Error()})
}

// Stream 接收请求上下文、已组装的宿主请求与兼容的增量回调（不使用），返回单次响应、待确认提示或调用错误。
// 多轮内容按角色拼入同一用户消息，预览与实际发送共用这个字符串。禁止旧 SDK 重试和自动换模型。
func (t legacyTutor) Stream(ctx context.Context, req ai.Request, _ func(string)) (ai.Result, error) {
	var zero ai.Result
	m := t.m
	if m.DraftOwner == nil || m.Tutor == nil {
		return zero, errors.New("请确认当前身份与导师配置")
	}
	owner := m.DraftOwner(t.r)
	var lines []string
	for _, msg := range req.Messages {
		lines = append(lines, msg.Role+"：\n"+msg.Content)
	}
	prompt := domain.TutorPrompt{System: req.System, User: strings.Join(lines, "\n\n"), Limit: 4096}
	// 同样的问题可能属于不同作答或会话。把资源与用途一并绑定到授权摘要，路径不发送给模型。
	in := domain.TutorInput{Purpose: t.purpose, Legacy: &prompt, Text: t.r.URL.RequestURI()}
	id := t.r.Header.Get("X-Practice-Ticket")
	if id == "" {
		ticket, err := m.tutorGate.Preview(m.Store, m.Tutor, owner, uuid.NewString(), in)
		if err != nil {
			return zero, err
		}
		return zero, &legacyPreview{Ticket: ticket}
	}
	if !markID(id) || owner == "" {
		return zero, errors.New("无效的发送许可")
	}
	out, err := m.tutorGate.Run(ctx, m.Store, m.Tutor, owner, id, in, uuid.NewString)
	if err != nil {
		return zero, err
	}
	// 旧接口会直接更新原记录，结果只能消费一次，避免旧页面重复追加面试消息。
	return ai.Result{Text: out.Raw, Model: out.RawModel}, nil
}
