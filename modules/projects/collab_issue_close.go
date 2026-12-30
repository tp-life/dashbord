// 独立关闭只影响平台议题。关闭与字段写回共用固定账号、稳定来源和写后回读，任何一步都不能顺带完成本地任务。
package projects

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"dashbord/modules/projects/domain/issue"
	"github.com/go-chi/chi/v5"
)

// errIssueConnection 不携带仓库路径或凭据。调用方据此区分发送前的冲突与发送后的未知结果。
var errIssueConnection = errors.New("项目或平台账号已变化，请刷新后重新核对")

// issueConnectionCurrent 接收 ctx（context.Context）、p（*Project，请求开始时的项目）和 rr（ResolvedRemote，原连接）。
// 返回绑定是否一致。读取失败视为失效。项目和账号可独立更新，逐次重读，不在网络访问期间持有数据库事务或锁。
func (m *Module) issueConnectionCurrent(ctx context.Context, p *Project, rr ResolvedRemote) bool {
	current, err := m.st.GetProject(p.ID)
	return err == nil && current.UpdatedAt.Equal(p.UpdatedAt) && current.Archived == p.Archived &&
		m.resolveProjectRemote(ctx, current) == rr && ctx.Err() == nil
}

// issueCloseVersion 接收 p（*Project）、rr（ResolvedRemote）及 item（RemoteIssue，列表或当次回读）。
// 返回关闭专用摘要，缺少身份、权限或已关闭时返回空串，无异常。忽略标签排序和本地导入提示，保留议题可编辑内容及账号绑定。
func issueCloseVersion(p *Project, rr ResolvedRemote, item RemoteIssue) string {
	if p.Archived || !rr.Authed || rr.Token == "" || item.ImportID == "" || item.Number <= 0 || item.State != "open" {
		return ""
	}
	item.Labels = issue.Labels(item.Labels)
	version := exchangeView(p, rr, item, nil).Token
	return fmt.Sprintf("%x", sha256.Sum256([]byte("projects.issue.close.v1/"+version)))
}

// sendIssueUpdate 接收 ctx（context.Context）、p（*Project）、rr（ResolvedRemote）、item（RemoteIssue，已核验对象）、
// method、target（string，服务端生成的方法和地址）及 payload（map[string]any，已批准字段）。
// 返回同源回读结果或脱敏错误。写入只能发出一次，连接变化或回执丢失后不再使用旧凭据重试。
func (m *Module) sendIssueUpdate(ctx context.Context, p *Project, rr ResolvedRemote, item RemoteIssue, method, target string, payload map[string]any) (RemoteIssue, error) {
	if p.Archived || !m.issueConnectionCurrent(ctx, p, rr) {
		return RemoteIssue{}, errIssueConnection
	}
	_, status, err := m.platformRequest(ctx, rr, method, target, payload, true)
	if err != nil || status < 200 || status >= 300 || !m.issueConnectionCurrent(ctx, p, rr) {
		return RemoteIssue{}, errors.New("无法确认平台是否已更新，请重新比较，避免重复写入")
	}
	_, saved, err := m.exchangeOrigin(ctx, p.ID, rr, item.Number, item.ImportID)
	if err != nil || !m.issueConnectionCurrent(ctx, p, rr) {
		return RemoteIssue{}, errors.New("已发送写回请求，平台回读失败或账号已变化，请重新比较")
	}
	return saved, nil
}

// handleCollabCloseIssue 接收 w（http.ResponseWriter）、r（*http.Request，含列表中的来源键和关闭版本）。
// 无返回值。旧请求只有编号时拒绝写入。项目操作锁串行化本机确认，平台并发变化仍需按稳定身份回读。
func (m *Module) handleCollabCloseIssue(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	var in struct {
		ImportID string `json:"import_id"`
		Version  string `json:"close_version"`
	}
	if !decode(w, r, &in) {
		return
	}
	num, err := strconv.Atoi(chi.URLParam(r, "number"))
	if err != nil || num <= 0 || in.ImportID == "" || in.Version == "" {
		writeErr(w, 400, errors.New("请刷新议题列表后重新确认关闭"))
		return
	}
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	release, ok := m.acquireProjectOp(w, p, "关闭平台议题")
	if !ok {
		return
	}
	defer release()
	ctx := r.Context()
	rr := m.resolveProjectRemote(ctx, p)
	if p.Archived || !rr.Authed || rr.Token == "" {
		writeErr(w, 403, errors.New("请核对项目归档状态和平台账号权限"))
		return
	}
	endpoint, item, err := m.exchangeOrigin(ctx, p.ID, rr, num, in.ImportID)
	if err != nil || issueCloseVersion(p, rr, item) != in.Version {
		writeErr(w, 409, errors.New("议题、仓库或账号已变化，请刷新后重新确认关闭"))
		return
	}
	// 只发送状态。平台特有的关闭字段与议题交换使用相同映射，客户端不能指定外发地址或附加正文。
	plan := issue.Plan{Remote: issue.Fields{State: "closed"}, Push: []string{"state"}}
	method, target, payload, err := m.issueWriteRequest(ctx, rr, endpoint, num, plan)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	saved, err := m.sendIssueUpdate(ctx, p, rr, item, method, target, payload)
	if err != nil {
		if errors.Is(err, errIssueConnection) {
			writeErr(w, 409, err)
		} else {
			writeErr(w, 502, err)
		}
		return
	}
	if saved.State != "closed" {
		writeErr(w, 409, errors.New("平台回读未确认关闭，请刷新后核对议题状态"))
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "import_id": saved.ImportID, "number": saved.Number, "state": saved.State})
}
