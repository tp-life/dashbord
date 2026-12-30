// 首次手动运行和重试一样需要独立确认。只在当前宿主进程保留短期摘要，不同步或备份凭据、输入和确认票据。
package projects

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/go-chi/chi/v5"
)

// ciDispatch 固定页面所见来源和用户选择。平台地址、账号和数字仓库身份只能由服务端解析。
type ciDispatch struct {
	Source   string            `json:"source"`
	Workflow string            `json:"workflow"`
	Ref      string            `json:"ref"`
	Inputs   map[string]string `json:"inputs"`
	Approval string            `json:"approval,omitempty"`
}

// target 接收 provider（平台标识）和 base（服务端核对的仓库 API 根地址）。
// 返回手动运行目标和平台请求体，或不支持的参数错误。平台间不互相降级，也不静默丢弃输入。
func (in ciDispatch) target(provider, base string) (string, map[string]any, error) {
	body := map[string]any{"ref": in.Ref}
	switch provider {
	case GitProviderGitLab:
		if in.Workflow != ".gitlab-ci.yml" || len(in.Inputs) != 0 {
			return "", nil, errors.New("当前只支持按引用触发 GitLab 流水线")
		}
		return base + "/pipeline", body, nil
	case GitProviderGitHub:
		if validWorkflowFile(in.Workflow) != nil {
			return "", nil, errors.New("请选择有效的 GitHub 工作流文件")
		}
		if len(in.Inputs) != 0 {
			body["inputs"] = in.Inputs
		}
		return base + "/actions/workflows/" + url.PathEscape(in.Workflow) + "/dispatches", body, nil
	default:
		return "", nil, errors.New("请前往平台手动运行")
	}
}

// handleDispatch 接收 w（响应写入器）和 r（带阶段、来源、引用与输入的请求），无返回值。
// 缺少来源或阶段参数返回 400，仓库或确认变化返回 409。远端结果不明时不重试，也不返回上游正文。
func (m *Module) handleDispatch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	var in ciDispatch
	if !decode(w, r, &in) {
		return
	}
	step := chi.URLParam(r, "step")
	if in.Source == "" || validRef(in.Ref) != nil || (step != "preview" && step != "confirm") || (step == "confirm") != (in.Approval != "") {
		writeErr(w, 400, errors.New("需要明确的 CI 来源、引用和确认步骤"))
		return
	}

	approval, ok := m.ciApprovals.claimCI(in.Approval, time.Now())
	if !ok {
		writeErr(w, 409, errors.New("运行确认已失效，请重新预览"))
		return
	}
	// 项目和账号都可能在平台请求期间变化。只读快照不跨网络持有数据库事务，写入阶段另用项目互斥防止并发启动。
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	if p.Archived {
		writeErr(w, 409, errors.New("归档项目不能触发远端 CI"))
		return
	}
	if step == "confirm" {
		unlock, ok := m.acquireProjectOp(w, p, "手动触发 CI")
		if !ok {
			return
		}
		defer unlock()
	}
	// 核对和受理共用时限。固定凭据、代理和目标，任何重定向或授权失败都不得切换账号补发。
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	rr, err := m.ciTarget(ctx, p, in.Source)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	base, repoID, err := m.issueRepoIdentity(ctx, rr, true)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	endpoint, body, err := in.target(rr.Provider, base)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	// 请求体只有字符串及字符串映射，JSON 会按输入名排序。票据绑定实际外发内容，预览不回显变量值或令牌。
	payload, err := json.Marshal(body)
	if err != nil {
		writeErr(w, 400, errors.New("无法核对工作流输入"))
		return
	}
	digest := sha256.Sum256([]byte(releaseDigest("projects.ci.dispatch.v1", in.Source, fmt.Sprint(repoID), rr.Token, fmt.Sprint(rr.ViaProxy), endpoint, string(payload))))
	if step == "preview" {
		token := m.ciApprovals.check("", digest, time.Now())
		if token == "" {
			writeErr(w, 429, errors.New("未完成的 CI 确认较多，请稍后再试"))
			return
		}
		writeJSON(w, 200, map[string]any{
			"approval": token, "repository": rr.RepoPath, "account": rr.AccountName,
			"workflow": in.Workflow, "ref": in.Ref, "provider": rr.Provider,
		})
		return
	}

	// 票据已在平台读取之前取走。发送前再读绑定并复核时限，防止在等待期间切换账号或项目。
	latest, err := m.st.GetProject(p.ID)
	if err != nil {
		storeErr(w, err)
		return
	}
	current, err := m.ciTarget(ctx, latest, in.Source)
	if err != nil || latest.Archived || current.Token != rr.Token || current.ViaProxy != rr.ViaProxy ||
		ctx.Err() != nil || !approval.accepts(digest, time.Now()) {
		writeErr(w, 409, errors.New("仓库、账号、引用、输入或确认已变化，请重新预览"))
		return
	}
	_, code, err := m.platformRequest(ctx, rr, http.MethodPost, endpoint, body, true)
	if err != nil || code < 200 || code >= 300 {
		writeErr(w, 502, errors.New("未确认平台是否受理，请先到平台核对，未自动重试"))
		return
	}
	if rr.Provider == GitProviderGitHub {
		m.forceCIPoll(p.ID)
	}
	writeJSON(w, 200, map[string]bool{"accepted": true})
}
