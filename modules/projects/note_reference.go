// 项目只持有主笔记及共享资料标识，引用校验及目录读取均通过笔记所有者授权的原生消息完成。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"
)

const capNotesSubtreeV1 = "notes.subtree.v1"

// noteBinding 只在请求内保存项目主树和项目版本。先解绑再绑回相同目录也会推进版本，不能沿用之前读取的内容。
type noteBinding struct {
	root    string
	version time.Time
}

// readNoteBinding 接收 ctx（请求上下文）与 project（项目 ID 字符串），返回同一行的主树快照或读取错误。
// 单次只读查询不持有跨模块事务。时间归一到 UTC，避免数据库驱动为同一时刻创建不同的时区指针。
func (s *Store) readNoteBinding(ctx context.Context, project string) (noteBinding, error) {
	var binding noteBinding
	err := s.db.QueryRowContext(ctx, "SELECT note_id,updated_at FROM projects_live_items WHERE id=?", project).Scan(&binding.root, &binding.version)
	if errors.Is(err, sql.ErrNoRows) {
		return noteBinding{}, ErrNotFound
	}
	binding.root = strings.TrimSpace(binding.root)
	binding.version = binding.version.UTC()
	return binding, err
}

// windowScope 接收项目和当前身份（string），返回当前主树的窗口摘要，无异常。
// 解绑后重新选择同一主树也会改变项目版本，模板创建不能仅按目录标识判断是否仍在原窗口。
func (b noteBinding) windowScope(project, owner string) string {
	return projectWindowScope("knowledge-tree/v1", project, owner, timelineHash([]any{b.root, b.version.UTC()}))
}

// noteLookup 由消费方定义，默认只核对标识，详情页才显式申请目录。
type noteLookup struct {
	ID     string `json:"id"`
	Tree   bool   `json:"tree"`
	Header bool   `json:"header,omitempty"`
	ForAI  bool   `json:"for_ai,omitempty"`
	Body   bool   `json:"body,omitempty"`
}

// noteEvidence 是项目侧的单篇授权回执。正文指针区分空白笔记和旧版本未实现该权限的情况。
type noteEvidence struct {
	Updated time.Time `json:"updated_at"`
	Title   string    `json:"title"`
	Content *string   `json:"content"`
}

// noteProjection 按用途只接受目录或单篇授权回执。失败时禁止转发部分节点。
type noteProjection struct {
	Evidence *noteEvidence     `json:"evidence,omitempty"`
	ID       string            `json:"id"`
	Status   string            `json:"status"`
	Root     *ProjectNoteNode  `json:"root"`
	Children []ProjectNoteNode `json:"children"`
}

// linkedNoteID 按 ctx（请求上下文）、projectID（string，项目标识）读取当前主笔记标识。
// 单条只读查询无需写锁，返回标识或项目不存在、读取错误。先释放连接再请求笔记，避免单连接死锁。
func (s *Store) linkedNoteID(ctx context.Context, projectID string) (string, error) {
	binding, err := s.readNoteBinding(ctx, projectID)
	return binding.root, err
}

// lookupNote 按 ctx（请求上下文）和 req（noteLookup，目标与用途）返回目录投影或可公开的引用错误。
// 未装配、停用、旧提供者、取消及协议异常均保留原引用，不回退到全库枚举或将目标误判为已删除。
func (m *Module) lookupNote(ctx context.Context, req noteLookup) (noteProjection, error) {
	if m.Broker == nil || req.ID == "" {
		return noteProjection{}, errDraftNoteUnavailable
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return noteProjection{}, errDraftNoteUnavailable
	}
	// 限制本次目录或授权查询的等待时间。上层若已有更短期限，以原期限为准，不自动重试。
	readCtx, cancel := context.WithTimeout(ctx, broker.DefaultTimeout)
	defer cancel()
	res, err := m.Broker.CallLocal(readCtx, broker.BuiltinCaller(m.ID()), capNotesSubtreeV1, json.RawMessage(raw))
	if errors.Is(err, broker.ErrCapabilityDenied) {
		return noteProjection{}, errDraftNoteDenied
	}
	data, ok := res.([]byte)
	var out noteProjection
	if err != nil || readCtx.Err() != nil || !ok || !decodeProjectMessage(data, &out) || out.ID != req.ID {
		return noteProjection{}, errDraftNoteUnavailable
	}
	switch out.Status {
	case "denied":
		return noteProjection{}, errDraftNoteDenied
	case "missing":
		return noteProjection{}, errDraftNoteMissing
	case "available":
		if req.Header {
			if !out.validTree() || len(out.Children) != 0 || out.Evidence != nil {
				return noteProjection{}, errDraftNoteUnavailable
			}
			return out, nil
		}
		if req.ForAI {
			// 仅有普通浏览权限不足以外发。旧提供方忽略用途时不会生成专用回执。
			if out.Evidence == nil || out.Evidence.Updated.IsZero() || (out.Evidence.Content != nil) != req.Body || out.Root != nil || len(out.Children) > 0 {
				return noteProjection{}, errDraftNoteUnavailable
			}
			return out, nil
		}
		if !req.Tree {
			return noteProjection{}, nil
		}
		if !out.validTree() {
			return noteProjection{}, errDraftNoteUnavailable
		}
		return out, nil
	default:
		return noteProjection{}, errDraftNoteUnavailable
	}
}

// validTree 无参数，返回目录是否完整属于所请求的根，无异常。拒绝越界节点、重复标识及断开的父子关系。
// 消费方只核对协议结构，不重新决定谁可见或尝试拼接其他根的目录。
func (p noteProjection) validTree() bool {
	if p.Root == nil || p.Root.ID != p.ID || p.Root.ParentID != "" || p.Root.Depth != 0 {
		return false
	}
	depths := map[string]int{p.ID: 0}
	for _, n := range p.Children {
		depth, found := depths[n.ParentID]
		_, duplicate := depths[n.ID]
		if !found || duplicate || n.ID == "" || n.Depth != depth+1 || n.Depth > 6 {
			return false
		}
		depths[n.ID] = n.Depth
	}
	return true
}
