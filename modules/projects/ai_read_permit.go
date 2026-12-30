// 项目 AI 的一次性取材许可。预览只签发摘要，发送先领取许可、再重建资料、最后比对内容。
// 所有中间状态只在当前请求或本机短期确认表内，禁止随项目同步、备份或记录在日志中。
package projects

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"dashbord/modules/projects/domain/disclosure"
	"github.com/go-chi/chi/v5"
)

// decodeAIRequest 接收 w（HTTP 响应）、r（请求）及 input（目标结构指针），返回是否读到唯一、无歧义的对象。
// 完整读取后再核对授权，防止只解析首个对象就开始取材。沿用 1 MiB 上限，外层可为文件选择另设更小限制。
// 失败只写通用错误，不在解析诊断中带出用户输入的文件名、问题或凭据。
func decodeAIRequest(w http.ResponseWriter, r *http.Request, input any) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	raw = bytes.TrimSpace(raw)
	if err != nil || len(raw) == 0 || raw[0] != '{' || !utf8.Valid(raw) || json.Unmarshal(raw, input) != nil ||
		!uniqueAIFields(json.NewDecoder(bytes.NewReader(raw)), 0) {
		writeErr(w, http.StatusBadRequest, errors.New("请提交单个格式正确且字段不重复的项目请求"))
		return false
	}
	return true
}

// uniqueAIFields 接收 decoder（已通过 JSON 格式检查的令牌流）和 depth（当前嵌套层数），返回该值各层字段是否唯一。
// 结构解码会合并同名字段且忽略大小写，行号、确认及嵌套选材不能因键顺序获得不同含义。各对象独立计数，数组元素可重复使用同名键。
// 现有选择只需数层。限制递归以免未知扩展字段耗尽调用栈，读取失败拒绝整个请求。
func uniqueAIFields(decoder *json.Decoder, depth int) bool {
	if depth > 16 {
		return false
	}
	token, err := decoder.Token()
	if err != nil {
		return false
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return true
	}
	seen := make(map[string]bool)
	for decoder.More() {
		if delim == '{' {
			key, err := decoder.Token()
			name, ok := key.(string)
			name = strings.ToUpper(name)
			if err != nil || !ok || seen[name] {
				return false
			}
			seen[name] = true
		}
		if !uniqueAIFields(decoder, depth+1) {
			return false
		}
	}
	_, err = decoder.Token()
	return err == nil
}

// readAssistantRequest 接收 w（响应）、r（助手请求）、input（解码目标指针）和 manualTask（手工交接路由的任务标识，其他入口为空）。
// 返回带停止信号的请求及固定许可。失败写入错误并返回空许可，成功者须延迟调用 release。候选与模型动作共用此入口。
func (m *Module) readAssistantRequest(w http.ResponseWriter, r *http.Request, input any, manualTask string) (*http.Request, *aiReadPermit) {
	w.Header().Set("Cache-Control", "private, no-store")
	id := chi.URLParam(r, "id")
	// 先固定停止代次，再解析身份和读取规则。只读查询无需写锁，慢请求上传期间不持有事务、数据库连接或运行表锁。
	generation := m.st.aiRuns.generation(id)
	owner := m.aiOwner(r)
	policy, err := m.st.aiPolicy(r.Context(), id)
	if owner == "" || err != nil || !disclosure.Reviewable(policy.Policy) {
		writeErr(w, http.StatusForbidden, errors.New("项目不可用或已禁止 AI 使用"))
		return r, nil
	}
	if manualTask != "" {
		// 交接资料检索允许没有配置模型的设备使用，仅任务路由可以进入这一分支。
		if manualTask != chi.URLParam(r, "tid") || !m.st.canReadHandoffNotes(r.Context(), id, manualTask) {
			writeErr(w, http.StatusForbidden, errAIContext)
			return r, nil
		}
	} else if m.AI == nil || !m.AI.Configured() {
		writeErr(w, http.StatusPreconditionFailed, errors.New("尚未配置 AI 模型，请先前往面板设置 › AI 进行配置"))
		return r, nil
	}
	if !decodeAIRequest(w, r, input) {
		return r, nil
	}
	// 停止只能取消已登记的上下文。对上传中错过取消信号的请求，比对最初的代次、身份和项目版本，禁止重新取用当前权限。
	ctx, release := m.st.aiRuns.register(r.Context(), id)
	permit := &aiReadPermit{project: id, owner: owner, generation: generation, policy: policy, release: release}
	reading := r.WithContext(ctx)
	if !permit.current(reading, m) || manualTask != "" && !m.st.canReadHandoffNotes(ctx, id, manualTask) {
		release()
		writeErr(w, http.StatusConflict, errAIContext)
		return r, nil
	}
	return reading, permit
}

// aiReadPermit 固定从开始取材到响应结束的项目、使用者和撤销代次，禁止在读取后换用较新的授权。
type aiReadPermit struct {
	project, owner, action string
	generation             uint64
	policy                 aiPolicySnapshot
	preview                bool
	binding                [32]byte
	approval               actionApproval
	release                func()
}

// aiReadBinding 接收 sequence（固定的授权与选择参数序列），返回范围摘要或编码错误。
// 只对服务端已解析的字段计算，不把 JSON 键顺序、未知字段或一次性确认本身当作用户选择。
func aiReadBinding(sequence ...any) ([32]byte, error) {
	raw, err := json.Marshal(sequence)
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(raw), nil
}

// beginAIRead 接收 w（响应）、r（已鉴权请求）、action（固定动作）、input（待解码的输入结构指针）和 token（其中的确认字段指针）。
// 返回已登记停止能力的请求及许可。失败写入错误并返回空许可，成功调用者须延迟释放。领取时清除输入中的确认字段，防止带入下游请求。
func (m *Module) beginAIRead(w http.ResponseWriter, r *http.Request, action string, input any, token *string) (*http.Request, *aiReadPermit) {
	r, permit := m.readAssistantRequest(w, r, input, "")
	if permit == nil {
		return r, nil
	}
	permit.action = action
	permit.preview = strings.HasSuffix(r.URL.Path, "/preview")
	confirmation := *token
	*token = ""
	var err error
	permit.binding, err = aiReadBinding("model-read/v1", permit.owner, permit.project, permit.generation, permit.policy, action, input)
	valid := err == nil && permit.valid(r.Context(), m, m.aiOwner(r), permit.project, permit.policy)
	if valid && !permit.preview {
		// 此时还没有加载 Git、CI 日志、笔记或任务。两个并发确认只有领取成功的请求可以继续取材。
		permit.approval, valid = m.aiReviews.claim(confirmation, permit.binding, time.Now())
	}
	if !valid {
		permit.release()
		writeErr(w, http.StatusConflict, errors.New("确认已失效或范围已变化，请重新预览"))
		return r, nil
	}
	return r, permit
}

// valid 接收 ctx（可撤销上下文）、m（项目实例）、owner（当前身份）、id（路由项目）与 policy（最新项目版本）。
// 返回取材前后的身份和授权是否一致，无异常。即使恢复成相同策略，停止或版本变化也不能恢复原预览。
func (p *aiReadPermit) valid(ctx context.Context, m *Module, owner, id string, policy aiPolicySnapshot) bool {
	return p != nil && ctx.Err() == nil && p.owner == owner && p.project == id && p.generation == m.st.aiRuns.generation(id) &&
		p.policy.Policy == policy.Policy && p.policy.Updated.Equal(policy.Updated)
}

// current 接收 r（*http.Request，原始取材请求）和 m（*Module，项目模块），返回交付时授权是否仍有效。
// 先拦截已取消的上下文，再以单次只读查询核对项目可见性和版本，不持有模型锁。身份或数据库不可用时拒绝交付。
func (p *aiReadPermit) current(r *http.Request, m *Module) bool {
	if p == nil || r.Context().Err() != nil {
		return false
	}
	policy, err := m.st.aiPolicy(r.Context(), p.project)
	return err == nil && p.valid(r.Context(), m, m.aiOwner(r), chi.URLParam(r, "id"), policy)
}

// accepts 接收 digest（重建的完整内容摘要）与 now（复核时间），返回是否仍在本次许可时限内且内容相同，无异常。
// 读取外部资料可能跨过有效期，不能只根据开始读取的时间放行。
func (a actionApproval) accepts(digest [32]byte, now time.Time) bool {
	return now.Before(a.expires) && a.fingerprint == digest
}
