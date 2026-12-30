// 周报只通过进程内消息访问笔记。目录保护、版本校验、修订和同步均由笔记模块负责。
package notes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"
)

const (
	reviewReadV1  = "notes.review_read.v1"
	reviewWriteV1 = "notes.review_write.v1"
)

// reviewQuery 指定周报目录及可选笔记。无笔记标识时只读取该目录最近一份可见周报。
type reviewQuery struct {
	ID       string `json:"id"`
	ParentID string `json:"parent_id"`
}

// reviewWrite 只接受当前周报内容和原版本，不允许调用者移动、恢复、解锁或改变现有页面权限。
type reviewWrite struct {
	reviewQuery
	Title        string     `json:"title"`
	Content      string     `json:"content"`
	Expected     *time.Time `json:"expected_updated_at"`
	CreateParent bool       `json:"create_parent"`
}

// reviewResult 在找不到目标时仅声明缺席。写入成功只返回标识和提交时间，不回传正文。
type reviewResult struct {
	Found     bool      `json:"found"`
	ID        string    `json:"id,omitempty"`
	ParentID  string    `json:"parent_id,omitempty"`
	Title     string    `json:"title,omitempty"`
	Content   string    `json:"content,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// matchesReview 接收 id 和 title（string，候选标识和标题），返回是否对应真实 ISO 周次的稳定标识，无错误。
// 只接受协议约定的周报地址。手工创建的相似标题、普通页面及不存在的第 53 周均不能作为读写目标。
func matchesReview(id, title string) bool {
	week, ok := strings.CutPrefix(title, "周报 · ")
	if !ok || len(week) != 8 {
		return false
	}
	var y, n int
	if _, err := fmt.Sscanf(week, "%04d-W%02d", &y, &n); err != nil || y < 1 || n < 1 || week != fmt.Sprintf("%04d-W%02d", y, n) {
		return false
	}
	// 12 月 28 日一定属于该 ISO 年的最后一周，可据此区分 52 周与 53 周年份。
	_, last := time.Date(y, 12, 28, 0, 0, 0, 0, time.UTC).ISOWeek()
	return n <= last && id == wbstore.SyncDeterministicUUID5("weekly-review", week)
}

// reviewMessage 接收 caller（broker.Caller，内核身份）、arg（any，原生消息）和 dst（any，本地消息指针）。
// 返回越权或格式错误。调用方不能在请求体中指定身份，脚本、插件和其他内置模块均无权读写。
func reviewMessage(caller broker.Caller, arg, dst any) error {
	if !caller.Internal || caller.Kind != module.KindBuiltin || caller.ID != "weekly" {
		return broker.ErrCapabilityDenied
	}
	raw, ok := arg.(json.RawMessage)
	if !ok || json.Unmarshal(raw, dst) != nil {
		return errors.New("周报笔记请求无效")
	}
	return nil
}

// accessibleReviewNode 接收 ctx（context.Context）、reader（protectionReader，同一事务）和 id（string，笔记标识）。
// 返回节点是否存在和授权、查询错误。仅自身确实不存在时允许新建，祖先断链、加锁、排除或回收均阻止读取和覆盖。
func accessibleReviewNode(ctx context.Context, reader protectionReader, id string) (bool, error) {
	if id == "" || id != strings.TrimSpace(id) {
		return false, broker.ErrCapabilityDenied
	}
	p, complete, err := protectionAt(ctx, reader, id)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !complete || !p.AllowedForAI() {
		return false, broker.ErrCapabilityDenied
	}
	return true, nil
}

// readReview 接收 ctx（context.Context）、caller（broker.Caller）以及 arg（any，周报查询）。
// 返回 JSON 字节或授权、数据库、编码错误。只读事务把祖先校验、候选选择及正文读取绑定到同一快照，不持有写锁。
func (m *Module) readReview(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	var req reviewQuery
	if err := reviewMessage(caller, arg, &req); err != nil {
		return nil, err
	}
	tx, err := m.st.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	present, err := accessibleReviewNode(ctx, tx, req.ParentID)
	if err != nil {
		return nil, err
	}
	if req.ID == "" {
		if !present {
			return json.Marshal(reviewResult{})
		}
		// 目录可能同时包含其他资料，只选择标题符合周报规则的直属可见子项，修改时间相同时按标识稳定选择。
		rows, err := tx.QueryContext(ctx, `SELECT id,title FROM notes_pages
            WHERE parent_id=? AND deleted_at IS NULL AND lock_iter=0 AND ai_exclude=0 AND title LIKE '周报 · %'
            ORDER BY updated_at DESC,id`, req.ParentID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		// 跳过同名普通笔记，避免其遮挡真正的周报。读取正文前关闭游标，确保同一事务连接可继续使用。
		for rows.Next() {
			var id, title string
			if err := rows.Scan(&id, &title); err != nil {
				return nil, err
			}
			if matchesReview(id, title) {
				req.ID = id
				break
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if req.ID == "" {
			return json.Marshal(reviewResult{})
		}
	}
	exists, err := accessibleReviewNode(ctx, tx, req.ID)
	if err != nil {
		return nil, err
	}
	if !exists {
		return json.Marshal(reviewResult{})
	}
	var out reviewResult
	err = tx.QueryRowContext(ctx, `SELECT id,parent_id,title,content,updated_at FROM notes_pages WHERE id=? AND parent_id=?`, req.ID, req.ParentID).
		Scan(&out.ID, &out.ParentID, &out.Title, &out.Content, &out.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, broker.ErrCapabilityDenied
	}
	if err != nil {
		return nil, err
	}
	if !present || !matchesReview(out.ID, out.Title) {
		return nil, broker.ErrCapabilityDenied
	}
	out.Found = true
	return json.Marshal(out)
}

// writeReview 接收 ctx（context.Context）、caller（broker.Caller）和 arg（any，带原版本的写入意图）。
// 返回最小成功回执，或授权、并发冲突、取消、写入及提交后同步登记错误。发生错误时调用方不得自动重发。
func (m *Module) writeReview(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	var req reviewWrite
	if err := reviewMessage(caller, arg, &req); err != nil {
		return nil, err
	}
	if req.ID == "" || req.ID == req.ParentID || !matchesReview(req.ID, req.Title) || strings.TrimSpace(req.Content) == "" ||
		req.CreateParent && req.ParentID != wbstore.SyncDeterministicUUID5("weekly-review", "root") {
		return nil, errors.New("周报内容或目标无效")
	}
	var out reviewResult
	// scoped（*Module，事务内仓储）同时持有追加锁与同一数据库事务。返回错误即整体回滚，避免遗留空目录或未关联的正文。
	// 原有事务封装在提交后按原笔记标识登记同步和刷新，锁内不得使用其他模块或再次借用宿主数据库连接。
	err := m.withCaptureTransaction(func(scoped *Module) error {
		exists, err := accessibleReviewNode(ctx, scoped.st.db, req.ParentID)
		if err != nil {
			return err
		}
		if !exists {
			if !req.CreateParent || req.Expected != nil {
				return errors.New("周报目录已失效")
			}
			if _, err = scoped.createFromMarkdown(req.ParentID, "", "周报", "", "# 每周回顾\n\n每周自动汇总学习、源码、阅读、日程与警示数据。", false, "每周回顾"); err != nil {
				return err
			}
		}
		found, err := accessibleReviewNode(ctx, scoped.st.db, req.ID)
		if err != nil {
			return err
		}
		// 新建时不能接管并发创建的页面。重写时不得通过确定性标识覆盖用户刚修改、移出目录或删除的笔记。
		if found != (req.Expected != nil) {
			return errors.New("周报已变化，请重新核对")
		}
		if found {
			current, err := scoped.st.GetNote(req.ID)
			if err != nil {
				return err
			}
			if current == nil || current.Title != req.Title || current.ParentID != req.ParentID || !current.UpdatedAt.Equal(*req.Expected) {
				return errors.New("周报已变化，请重新核对")
			}
		}
		n, err := scoped.createFromMarkdown(req.ID, req.ParentID, req.Title, "", req.Content, found, "每周回顾")
		if err != nil {
			return err
		}
		out = reviewResult{ID: n.ID, ParentID: n.ParentID, Found: true, UpdatedAt: n.UpdatedAt}
		return ctx.Err()
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}
