// 平台操作共用宿主身份、恢复代次与启用周期。窗口只在当前请求内有效，不写入同步、备份或外部消息。
package projects

import (
	"context"
	"net/http"
	"strconv"
	"time"
)

// platformWindow 绑定本次 HTTP 请求的宿主身份、恢复代次和模块启用周期。回执归原身份所有，允许恢复后另行查询。
type platformWindow struct {
	owner string
	cycle uint64
}

// releaseSource 接收 project、source（string，项目和原始本机预览摘要），返回当前窗口可用的确认摘要。
// 来源缺失或宿主停用时返回空串。只变更浏览器使用的预览，不影响其他设备保存的仓库目标和计划标识。
func (window platformWindow) releaseSource(project, source string) string {
	if source == "" || window.owner == "" || window.cycle == 0 {
		return ""
	}
	return projectWindowScope("release/v1", project, window.owner, strconv.FormatUint(window.cycle, 10)+"/"+source)
}

// platformWindow 接收 r（*http.Request，已鉴权请求），返回只用于本次请求的窗口，不抛错。
// 先取周期再解析用户，防止身份解析期间发生的启停被归入新周期。
func (m *Module) platformWindow(r *http.Request) platformWindow {
	return platformWindow{cycle: m.reviews.cycle(), owner: m.windowReader(r)}
}

// current 接收 m（*Module，项目模块）与 r（*http.Request，原请求），返回是否仍可交付，无错误。
// 用户解析可能等待，最后复核周期，避免持有账本锁访问宿主。
func (window platformWindow) current(m *Module, r *http.Request) bool {
	return window.cycle != 0 && window.owner != "" && window.owner == m.windowReader(r) &&
		window.cycle == m.reviews.cycle() && r.Context().Err() == nil
}

// guard 接收 ctx（context.Context，读取或写入时限）、m（*Module）、r（*http.Request）、
// p（*Project，原项目）、expires（time.Time，写入截止）和 allowed（func() bool，可选宿主权限查询）。返回带派发校验的上下文，无错误。
// 每一页及写后回读都可能另建连接。只对写入检查票据时限，已发出的操作允许在剩余请求时限内核实结果。
func (window platformWindow) guard(ctx context.Context, m *Module, r *http.Request, p *Project, expires time.Time, allowed func() bool) context.Context {
	// 接收 rr（实际连接）和 method（请求方法），返回能否交给传输层。短查询完成后才核对最后的时间边界。
	check := platformDispatchCheck(func(rr ResolvedRemote, method string) bool {
		return window.cycle != 0 && window.cycle == m.reviews.cycle() &&
			m.reviewBindingCurrent(ctx, p, rr) && (allowed == nil || allowed()) && window.current(m, r) &&
			(method == http.MethodGet || !expires.IsZero() && time.Now().Before(expires))
	})
	return context.WithValue(ctx, platformDispatchKey{}, check)
}
