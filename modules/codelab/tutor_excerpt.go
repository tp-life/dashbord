// 单次讲解或出题的只读能力在来源侧核对可见性。请求与响应是本模块的协议结构，不共享其他模块的类型。
package codelab

import (
	"context"
	"dashbord/modules/hostkit/safetext"
	"github.com/tp-life/workbench/broker"
	"path"
	"strings"
	"time"
)

const tutorExcerptID = "codelab.tutor_excerpt.v1"

// tutorQuery 仅含本人指定的记录、起始行、可选仓库路径和待复核的版本，不接受搜索或批量范围。
type tutorQuery struct {
	Mark    string `json:"mark"`
	Stamp   string `json:"stamp"`
	Purpose string `json:"purpose"`
	Line    int    `json:"line"`
	Path    string `json:"path"`
}

// tutorText 只返回一次核对所需的最小文本与指纹。
type tutorText struct {
	Text  string `json:"text"`
	Stamp string `json:"stamp"`
}

// tutorExcerpt 接收 ctx（context.Context）、caller（broker.Caller）与 q（tutorQuery）。
// 返回本人所选的至多五百字。来源失效、授权不符或读取失败统一拒绝，避免泄露记录是否存在。
func (m *Module) tutorExcerpt(ctx context.Context, caller broker.Caller, q tutorQuery) (tutorText, error) {
	// 选段只开放单次讲解和独立出题。两种用途均须经原有调用身份、内容权限和版本校验，不允许整库提取或持久授权。
	if !caller.Internal || caller.Kind != "builtin" || caller.ID != "practice" || (q.Purpose != "coach" && q.Purpose != "variation") || len(q.Mark) != 36 || q.Line < 1 {
		return tutorText{}, broker.ErrCapabilityDenied
	}
	// 限制为本人克隆的仓库，项目目录绑定只授予阅读，不足以证明项目允许外发。只读本机提交，不触发拉取。
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	r, err := m.Store.GetCodelabRepo(q.Mark)
	file := q.Path
	if err != nil || r == nil || r.Source != "clone" || !m.traceDirectory(ctx, r) || len(file) > 384 || path.IsAbs(file) || path.Clean(file) != file || strings.Contains("/"+file, "/.") || strings.ContainsAny(file, "\\:\x00\r\n") || r.Subdir != "" && !strings.HasPrefix(file, strings.TrimSuffix(r.Subdir, "/")+"/") {
		return tutorText{}, broker.ErrCapabilityDenied
	}
	switch path.Ext(file) {
	case ".go", ".c", ".cpp", ".h", ".rs", ".java", ".ts", ".tsx", ".js", ".py", ".swift", ".kt", ".md":
	default:
		return tutorText{}, broker.ErrCapabilityDenied
	}
	head, err := traceGit(ctx, r.LocalDir, 128, "rev-parse", "HEAD")
	sha := strings.TrimSpace(string(head))
	if err != nil || !traceSHA.MatchString(sha) || r.Commit != "" && !sameCommit(r.Commit, sha) {
		return tutorText{}, broker.ErrCapabilityDenied
	}
	raw, err := traceFile(ctx, r.LocalDir, sha, file)
	if err != nil || !traceReadable(r.LocalDir, file, raw) {
		return tutorText{}, broker.ErrCapabilityDenied
	}
	// 查询之间不持有数据库锁，交付前再次检查绑定和当前提交，防止并发更新导致错读。
	latest, err := m.Store.GetCodelabRepo(q.Mark)
	if err != nil || latest == nil || latest.Source != "clone" || latest.LocalDir != r.LocalDir || latest.Subdir != r.Subdir || latest.Commit != r.Commit || !m.traceDirectory(ctx, latest) {
		return tutorText{}, broker.ErrCapabilityDenied
	}
	current, err := traceGit(ctx, r.LocalDir, 128, "rev-parse", "HEAD")
	if err != nil || strings.TrimSpace(string(current)) != sha {
		return tutorText{}, broker.ErrCapabilityDenied
	}
	text, stamp := safetext.Window(string(raw), sha, q.Line, 500)
	if ctx.Err() != nil || stamp == "" || q.Stamp != "" && q.Stamp != stamp {
		return tutorText{}, broker.ErrCapabilityDenied
	}
	return tutorText{Text: text, Stamp: stamp}, nil
}
