// 复盘润色沿用项目的模型授权与撤销机制。候选结果仅在当前请求中产生，不自动写入任务、报告、备份或同步队列。
package projects

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"dashbord/modules/projects/domain/disclosure"
	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/ai"
)

// polishInput 只允许指定单个手工填写的段落。服务器不根据项目标识读取其他材料或自动追加整篇报告。
type polishInput struct {
	Field        string `json:"field"`
	Text         string `json:"text"`
	Confirmation string `json:"confirmation"`
}

// completedAIText 接收 ctx（限时请求）、client（已确认的模型客户端）、req（已预览请求）和 limit（最大响应字节）。
// 返回完整文本或模型、取消、超限错误。在来源复核前不向页面发送增量，避免停止后保留未核实片段。
func completedAIText(ctx context.Context, client LLMStreamer, req ai.Request, limit int) (string, error) {
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	var result strings.Builder
	// collect 接收按顺序交付的增量字符串，无返回值。响应超限后终止上游，忽略取消后仍抵达的尾部。
	collect := func(delta string) {
		if run.Err() != nil {
			return
		}
		if len(delta) > limit-result.Len() {
			cancel()
			return
		}
		result.WriteString(delta)
	}
	_, err := client.Stream(run, req, collect)
	if err != nil || run.Err() != nil || strings.TrimSpace(result.String()) == "" {
		return "", errors.New("回答未完成，未保留部分内容")
	}
	return result.String(), nil
}

// handleReportPolish 接收 w（HTTP 响应）与 r（段落预览或一次性确认请求），无返回值。
// 明确选择栏目后才构造消息，禁止工具、上下文补全和自动重试。模型返回后重新检查项目版本、授权与停止代数。
func (m *Module) handleReportPolish(w http.ResponseWriter, r *http.Request) {
	if !m.requireAI(w, r) {
		return
	}
	var in polishInput
	if !decode(w, r, &in) {
		return
	}
	r, permit := m.beginAIRead(w, r, "report-polish", &in, &in.Confirmation)
	if permit == nil {
		return
	}
	defer permit.release()

	text, err := disclosure.Paragraph(in.Field, in.Text)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	id := chi.URLParam(r, "id")
	req := ai.Request{
		System:   "你是写作编辑。只润色用户提供的复盘段落，保留语气、数字、事实、条件、否定和不确定性。不要补写进度、决定、日期或结论。只返回润色后的纯文本段落，不要添加标题、链接、代码、解释或操作指令。",
		Messages: []ai.Message{{Role: "user", Content: text}}, MaxTokens: 1500,
	}
	// 摘要额外绑定原始段落和栏目标识，避免正文恰好相同的两个栏目共用确认。审计只记动作和项目。
	scope := aiScope{aiReadPermit: permit, source: timelineHash([]string{in.Field, in.Text})}
	// recheck 接收 ctx（此次模型调用上下文），返回身份是否仍有效。项目版本已由发送器在同次调用中读取，
	// 此处补上身份及停止代次检查，避免等待配置或数据库时换人后仍发送旧段落。
	scope.recheck = func(ctx context.Context) bool {
		return permit.valid(ctx, m, m.aiOwner(r), id, permit.policy)
	}
	client := m.reviewAI(w, r, id, scope, &req)
	if client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	result, err := completedAIText(ctx, client, req, 12000)
	if err != nil {
		writeErr(w, 502, err)
		return
	}
	current, err := m.st.aiPolicy(ctx, id)
	// 模型生成期间用户可能已经切换身份，即使项目版本相同也不能把原草稿的润色结果交给新会话。
	if err != nil || !permit.valid(ctx, m, m.aiOwner(r), id, current) {
		writeErr(w, 409, errAIContext)
		return
	}
	draft, err := disclosure.Paragraph(in.Field, result)
	if err != nil {
		writeErr(w, 422, errors.New("候选包含不宜写入或过长的内容，已保留原文"))
		return
	}
	// 候选随后可能进入 Markdown 笔记。按纯文本转义，避免模型回复被解释为图片、链接或嵌入指令。
	writeJSON(w, 200, map[string]string{"text": reportText(draft)})
}
