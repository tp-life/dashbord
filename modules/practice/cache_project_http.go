// 项目实战只消费公开只读消息。未确认的项目名、需求和验收标准仅供本次对照，不入库、不同步、不给运行器或导师。
package practice

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"dashbord/modules/practice/domain"
	"github.com/tp-life/workbench/broker"
)

// cacheTarget 是学习侧定义的候选项，丢弃路径、远端地址与本地仓库信息。
type cacheTarget struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Archived bool   `json:"archived"`
}

// cacheTask 是本人临时核对的需求和验收投影。任务状态按原文展示，不由学习侧推断是否交付。
type cacheTask struct {
	Project string `json:"project_id"`
	Title   string `json:"title"`
	Status  string `json:"status"`
	Work    struct {
		Acceptance string `json:"acceptance"`
	} `json:"work"`
}

// cacheTaskQuery 将任务查询限制在本人选中的单个项目，不使用工作区全局查询。
type cacheTaskQuery struct {
	Project string `json:"project_id"`
	Status  string `json:"status"`
}

var cacheProjects = broker.Cap[struct{}, struct {
	Projects []cacheTarget `json:"projects"`
}]("projects.list.v1")
var cacheTasks = broker.Cap[cacheTaskQuery, struct {
	Tasks []cacheTask `json:"tasks"`
}]("projects.list_tasks.v1")
var errCacheTarget = errors.New("项目不可用、已归档或未获授权，可解除关联后继续独立练习")

// cacheChoices 接收本次请求上下文和可选项目号，返回可选目录或单个仍然可关联的目标。调用端提供超时，提供者失败不泄露底层环境。
func (m *Module) cacheChoices(ctx context.Context, id string) ([]cacheTarget, error) {
	if m.Broker == nil || !cacheProjects.Available(m.Broker) {
		return nil, errCacheTarget
	}
	reply, err := cacheProjects.Invoke(ctx, m.Broker, m.ID(), struct{}{})
	if err != nil || ctx.Err() != nil {
		return nil, errCacheTarget
	}
	var items []cacheTarget
	for _, p := range reply.Projects {
		if p.ID != "" && !p.Archived && (id == "" || p.ID == id) {
			items = append(items, p)
		}
	}
	if id != "" && len(items) != 1 {
		return nil, errCacheTarget
	}
	return items, nil
}

// handleCacheTargets 接收响应器与本人主动发起的读取请求，无返回值。每次先核对目录，只有指定的有效项目才读取任务；无授权不回退到其他入口。
func (m *Module) handleCacheTargets(w http.ResponseWriter, r *http.Request) {
	if m.studyPrivateAccess(w, r) == "" {
		return
	}
	var q struct {
		Target  string `json:"target"`
		Consent bool   `json:"consent"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&q) != nil || decoder.Decode(new(any)) != io.EOF || !q.Consent || len(q.Target) > 128 || q.Target != strings.TrimSpace(q.Target) {
		writeJSON(w, 400, map[string]string{"error": "请确认本次只读范围"})
		return
	}
	// 目录和任务共享五秒预算，不在学习写事务中发起跨模块调用。超时不重试或沿用旧摘要。
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	list, err := m.cacheChoices(ctx, q.Target)
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	if q.Target == "" {
		writeJSON(w, 200, map[string]any{"items": list})
		return
	}
	reply, err := cacheTasks.Invoke(ctx, m.Broker, m.ID(), cacheTaskQuery{Project: q.Target, Status: "all"})
	if err != nil || ctx.Err() != nil {
		writeJSON(w, 409, map[string]string{"error": errCacheTarget.Error()})
		return
	}
	out := []cacheTask{}
	for _, item := range reply.Tasks {
		if item.Project == q.Target {
			out = append(out, item)
		}
	}
	writeJSON(w, 200, map[string]any{"items": list, "tasks": out})
}

// checkCacheTarget 接收上下文与保存意图，返回新增关联的授权核对错误。无改绑、解除关联与原样重试均不读取外部项目。
// 仅在保存前读一次本地历史，无须写锁；真正写入时重新核对所有父版本，不能利用并发版本替换目标。
func (m *Module) checkCacheTarget(ctx context.Context, c labCommand) error {
	if c.Work == nil || c.Work.Target == "" {
		return nil
	}
	rows, err := m.Store.LabRows(c.Project, "")
	if err != nil {
		return err
	}
	// 合并时只有所有父版本都已关联同一目标才算原样保留。若有分支曾解绑，重新选择该目标需要再次核对授权。
	inherited := make(map[string]bool, len(rows))
	for _, v := range rows {
		if v.Work != nil && v.Work.Target == c.Work.Target {
			if v.ID == c.ID {
				return nil
			}
			inherited[v.ID] = true
		}
	}
	unchanged := len(c.Parents) > 0
	for _, id := range c.Parents {
		unchanged = unchanged && inherited[id]
	}
	if unchanged {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err = m.cacheChoices(ctx, c.Work.Target)
	return err
}

// handleCacheCourse 接收当前工作区请求与响应器，只返回静态教学内容，不查询实际项目，不执行代码，无返回值。
func (m *Module) handleCacheCourse(w http.ResponseWriter, r *http.Request) {
	if m.studyPrivateAccess(w, r) == "" {
		return
	}
	writeJSON(w, 200, map[string]any{"stages": domain.CacheCourse(), "driver": domain.CacheDriver, "scaffold": domain.CacheScaffold})
}
