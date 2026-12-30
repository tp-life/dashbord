// 单次讲解或出题的只读能力在来源侧核对可见性。请求与响应是本模块的协议结构，不共享其他模块的类型。
package notes

import (
	"context"
	"dashbord/modules/hostkit/safetext"
	"database/sql"
	"github.com/tp-life/workbench/broker"
)

const tutorExcerptID = "notes.tutor_excerpt.v1"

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
	// 继承权限和正文必须来自同一读快照，避免父页面被移入回收站后仍能看到旧文。无写锁。
	tx, err := m.st.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return tutorText{}, broker.ErrCapabilityDenied
	}
	defer tx.Rollback()
	prot, _, err := protectionAt(ctx, tx, q.Mark)
	if err != nil || !prot.AllowedForAI() || q.Path != "" {
		return tutorText{}, broker.ErrCapabilityDenied
	}
	n, err := scanNote(tx.QueryRowContext(ctx, `SELECT `+noteCols+` FROM notes_pages WHERE id=?`, q.Mark))
	if err != nil || n.Locked || n.AIExclude {
		return tutorText{}, broker.ErrCapabilityDenied
	}
	text, stamp := safetext.Window(n.Content, n.UpdatedAt.String(), q.Line, 500)
	if ctx.Err() != nil || stamp == "" || q.Stamp != "" && q.Stamp != stamp {
		return tutorText{}, broker.ErrCapabilityDenied
	}
	return tutorText{Text: text, Stamp: stamp}, nil
}
