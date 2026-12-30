// 项目 AI 的一次性取材许可。预览只签发摘要，发送先领取许可、再重建资料、最后比对内容。
// 所有中间状态只在当前请求或本机短期确认表内，禁止随项目同步、备份或记录在日志中。
package projects

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"dashbord/modules/projects/domain/disclosure"
	"github.com/go-chi/chi/v5"
)

// readAssistantRequest 接收 w（响应）、r（助手请求）及 input（请求体目标指针）。
// 返回无参授权复核函数。身份、模型配置或格式无效时写入错误并返回 nil，不允许进入取材步骤。
func (m *Module) readAssistantRequest(w http.ResponseWriter, r *http.Request, input any) func() bool {
	id := chi.URLParam(r, "id")
	generation := m.st.aiRuns.generation(id)
	owner := m.aiOwner(r)
	if !m.requireAI(w, r) || !decode(w, r, input) {
		return nil
	}
	// 请求体可能分段到达，实际的 Git 或模型读取会在解码后才登记。请求入口和交付时必须属于同一身份及停止代次。
	// 无参数，返回当前请求是否仍有效，身份解析失败视为撤销。回调只用于当前请求，不保存会话正文。
	current := func() bool {
		return r.Context().Err() == nil && owner != "" && owner == m.aiOwner(r) && generation == m.st.aiRuns.generation(id)
	}
	if !current() {
		writeErr(w, http.StatusConflict, errAIContext)
		return nil
	}
	return current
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

// beginAIRead 接收 w（响应）、r（已鉴权请求）、action（固定动作）、input（解码后的输入结构指针）和 token（其中的确认字段指针）。
// 返回已登记停止能力的请求及许可。失败写入错误并返回空许可，成功调用者须延迟释放。领取时清除输入中的确认字段，防止带入下游请求。
func (m *Module) beginAIRead(w http.ResponseWriter, r *http.Request, action string, input any, token *string) (*http.Request, *aiReadPermit) {
	id := chi.URLParam(r, "id")
	permit := &aiReadPermit{project: id, owner: m.aiOwner(r), action: action, preview: strings.HasSuffix(r.URL.Path, "/preview"), generation: m.st.aiRuns.generation(id)}
	ctx, release := m.st.aiRuns.register(r.Context(), id)
	permit.release = release
	policy, err := m.st.aiPolicy(ctx, id)
	if err != nil || !disclosure.Reviewable(policy.Policy) || permit.owner == "" {
		release()
		writeErr(w, 403, errAIContext)
		return r, nil
	}
	permit.policy = policy
	confirmation := *token
	*token = ""
	permit.binding, err = aiReadBinding("model-read/v1", permit.owner, id, permit.generation, policy, action, input)
	valid := err == nil && ctx.Err() == nil && permit.owner == m.aiOwner(r) && permit.generation == m.st.aiRuns.generation(id)
	if valid && !permit.preview {
		// 此时还没有加载 Git、CI 日志、笔记或任务。两个并发确认只有领取成功的请求可以继续取材。
		permit.approval, valid = m.aiReviews.claim(confirmation, permit.binding, time.Now())
	}
	if !valid {
		release()
		writeErr(w, http.StatusConflict, errors.New("确认已失效或范围已变化，请重新预览"))
		return r, nil
	}
	return r.WithContext(ctx), permit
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
