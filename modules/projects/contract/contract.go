// Package contract 记录项目拥有的能力名称和消息结构。消费方自行声明投影，通过总线按版本交换消息。
package contract

import "github.com/tp-life/workbench/broker"

// ModuleID is the projects module's ID.
const ModuleID = "projects"

// LocalRefsV1 仅保留协议标识和消息结构。仅内置源码阅读可用 CallLocal 发送 JSON 原文，
// 不注册普通 Invoke 或 HTTP 处理器，防止面板通过自报调用方读取本机路径。
var LocalRefsV1 = broker.Cap[LocalRefsReq, LocalRefs]("projects.local_refs.v1")

// Events emitted by projects.
const (
	// EventDeleted is published after a project is deleted, locally or from a remote tombstone
	// (payload DeletedEvent): modules referencing it drop or unlink their own records.
	EventDeleted = "projects.deleted"
)

// DeletedEvent is EventDeleted's payload. FromSync is set when a remote tombstone deleted the
// project: subscribers must then not record sync changes of their own (the other device cleans
// up its copy), so sync stays loop-free.
type DeletedEvent struct {
	ProjectID string `json:"project_id"`
	FromSync  bool   `json:"from_sync,omitempty"`
}

// LocalRefsReq 的空标识沿用原有全量查询语义。ChoicesOnly 只用于生成可导入清单，不向列表传递本机路径。
type LocalRefsReq struct {
	ID          string `json:"id,omitempty"`
	ChoicesOnly bool   `json:"choices_only,omitempty"`
}

// LocalRefs 未命中时返回空列表。消费方按所选 ID 再次查询，避免使用过期路径。
type LocalRefs struct {
	Projects []LocalRef `json:"projects"`
}

// LocalRef 只包含本机项目引用，未检出或仅请求选项时目录为空。
type LocalRef struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	LocalDir string `json:"local_dir"`
}
