// 项目端只公开协议版本、按项目聚合的内容摘要和关联资源核对结果。宿主负责设备识别与加密传输，设备回执不属于可恢复业务数据。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"dashbord/modules/projects/domain/lifecycle"
	"github.com/tp-life/workbench/syncer"
)

// projectPeerPort 保存注册时绑定的本地协议端口，不能用于指定对象键、读取凭据或访问其他模块。
type projectPeerPort struct {
	publish func(context.Context, string, func() ([]byte, error))
	inspect func(context.Context) ([][]byte, int, int, error)
	ready   func() error
	idle    func(context.Context) bool
}

// 第四版回执要求完整核对未解决冲突。旧设备可能只读取最近 200 条，无法证明较早的冲突已处理。
const projectPeerLifecycle = 4

// projectPeerBody 声明可识别的回收版本。只为含回收项的项目保存一份摘要，避免暴露标题、目录、脚本或成员清单。
type projectPeerBody struct {
	// 与原有按项目核对的 Groups 分开演进，旧端不能用同名项目的回执批准组清理。
	GroupProtocol int               `json:"group_protocol,omitempty"`
	Dissolved     map[string]string `json:"dissolved,omitempty"`
	Version       int               `json:"version"`
	Lifecycle     int               `json:"lifecycle"`
	Groups        map[string]string `json:"groups"`
	Clear         map[string]bool   `json:"clear,omitempty"`
}

// BindDatasetPeersV2 接收 publish（本机声明发布函数）、inspect（已知设备回执查询函数）及 idle（本机状态查询函数），无返回值或错误。
// 端口只在内核注册时替换。请求复制端口后释放锁，网络访问时不占用注册或数据库锁。
func (a *registeredProjectsAdapter) BindDatasetPeersV2(publish func(context.Context, string, func() ([]byte, error)), inspect func(context.Context) ([][]byte, int, int, error), idle func(context.Context) bool) {
	a.st.peerMu.Lock()
	defer a.st.peerMu.Unlock()
	a.st.peers = projectPeerPort{publish, inspect, a.ready, idle}
}

// peerPort 无参数，返回当前端口快照。独立版没有装配宿主时返回零值，不抛出异常。
func (s *Store) peerPort() projectPeerPort {
	s.peerMu.RLock()
	defer s.peerMu.RUnlock()
	return s.peers
}

// checkProjectPurge 接收 ctx（context.Context，同步请求）和 id（string，已回收项目标识）。
// 返回 nil 表示允许清理。关联或作业仍存在时返回领域冲突，未装配、无权或超时只表示无法核实。
// 先请求外部摘要，再短暂锁定运行器检查本机操作，避免等待能力响应期间阻塞项目任务结束。
func (m *Module) checkProjectPurge(ctx context.Context, id string) error {
	if m == nil {
		return errors.New("项目模块未装配，无法核对清理条件")
	}
	impact := m.deploymentSummary(ctx, id)
	if impact == nil {
		return errors.New("无法核对项目关联的部署实例和作业")
	}
	if impact.Instances != 0 || impact.Jobs != 0 {
		return lifecycle.ErrDeletionConflict
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()
	if m.activeProjectOps(id) != 0 {
		return lifecycle.ErrDeletionConflict
	}
	return nil
}

// receiptBody 接收 ctx（同步上下文）和 records（当前按同步权限规范化的记录），返回协议声明或格式、摘要错误。
// 仅比较本项目拥有的四类对象，部署按自己的能力单独核对。不同设备查询次序不同，使用类型和标识组成稳定映射。
func (a *registeredProjectsAdapter) receiptBody(ctx context.Context, records []syncer.ChangeRecord) ([]byte, error) {
	s := a.st
	projects := map[string]bool{}
	type ref struct {
		Group   string `json:"group_id"`
		Project string `json:"project_id"`
		Batch   *struct {
			At *time.Time `json:"recycled_at"`
		} `json:"recycle"`
		Life *struct {
			At *time.Time `json:"recycled_at"`
		} `json:"lifecycle"`
	}
	// 组和项目可能以任意顺序导出。按原引用聚合，包含不可见的已归档、已回收项目，避免清理范围漏项。
	groupItems := map[string]map[string]string{}
	groupOwners := map[[2]string]string{}
	dissolved := map[string]bool{}
	items := map[string]map[string]string{}
	recycled := map[string]bool{}
	owners := map[[2]string]string{}
	for _, r := range records {
		switch r.EntityType {
		case "group", "project", "task", "iteration", "requirement", "milestone", "release_plan", "run_profile", "workflow":
		default:
			continue
		}
		var item ref
		if err := json.Unmarshal(r.Payload, &item); err != nil {
			return nil, err
		}
		if r.EntityID == "" || r.Hash == "" {
			return nil, lifecycle.ErrInvalid
		}
		gid := item.Group
		if r.EntityType == "group" {
			gid = r.EntityID
			dissolved[gid] = item.Life != nil && item.Life.At != nil
		}
		if gid != "" && (r.EntityType == "group" || r.EntityType == "project") {
			if groupItems[gid] == nil {
				groupItems[gid] = map[string]string{}
			}
			groupItems[gid][r.EntityType+"/"+r.EntityID] = r.Hash
			groupOwners[[2]string{r.EntityType, r.EntityID}] = gid
		}
		if r.EntityType == "group" {
			continue
		}
		id := item.Project
		if r.EntityType == "project" {
			id = r.EntityID
			projects[id] = item.Batch != nil && item.Batch.At != nil
		}
		if id == "" {
			return nil, lifecycle.ErrInvalid
		}
		if (item.Batch != nil && item.Batch.At != nil) || (item.Life != nil && item.Life.At != nil) {
			recycled[id] = true
		}
		owners[[2]string{r.EntityType, r.EntityID}] = id
		if items[id] == nil {
			items[id] = map[string]string{}
		}
		items[id][r.EntityType+"/"+r.EntityID] = r.Hash
	}
	// 一端保留了未解决的编辑副本，即使当前展示内容一致，也不能为这个项目确认清理。
	conflicts, complete, err := s.conflictIndex(ctx, false)
	if err != nil {
		return nil, err
	}
	// 独立宿主只拿到截断列表时也发布空声明，撤回过去已确认的项目，不能沿用失效的清理许可。
	if !complete {
		clear(recycled)
		clear(dissolved)
	}
	for _, c := range conflicts {
		delete(dissolved, groupOwners[[2]string{c.EntityType, c.EntityID}])
		delete(dissolved, groupOwners[[2]string{c.EntityType, c.CopyID}])
		delete(recycled, owners[[2]string{c.EntityType, c.EntityID}])
		delete(recycled, owners[[2]string{c.EntityType, c.CopyID}])
	}
	body := projectPeerBody{Version: 1, Lifecycle: projectPeerLifecycle, Clear: map[string]bool{}, Groups: map[string]string{}}
	body.GroupProtocol = 1
	body.Dissolved = map[string]string{}
	for id, ok := range dissolved {
		if !ok {
			continue
		}
		hash, err := syncer.CanonicalHash(groupItems[id])
		if err != nil {
			return nil, err
		}
		body.Dissolved[id] = hash
	}
	for id := range recycled {
		hash, err := syncer.CanonicalHash(items[id])
		if err != nil {
			return nil, err
		}
		body.Groups[id] = hash
		// 只为整批项目核对实例和运行状态，单项计划无需部署能力。回执中不携带部署身份与配置。
		if projects[id] {
			body.Clear[id] = a.owner.checkProjectPurge(ctx, id) == nil
		}
	}
	return json.Marshal(body)
}

// peerEvidence 接收 ctx（预检上下文）、id（项目标识）、digest（本机已确认基线）及 kind（清理类型），返回设备统计。
// 访问失败或五秒超时都报告未核实，禁止复用上次结果。未知协议只计入升级提示，不能解释其中的摘要。
func (p projectPeerPort) peerEvidence(ctx context.Context, id, digest string, kind string) lifecycle.Peers {
	var result lifecycle.Peers
	if p.inspect == nil {
		return result
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rows, missing, behind, err := p.inspect(ctx)
	if err != nil {
		return result
	}
	result = lifecycle.Peers{Verified: true, Known: len(rows) + missing, Missing: missing, Behind: behind}
	for _, row := range rows {
		var body projectPeerBody
		if json.Unmarshal(row, &body) != nil || body.Version != 1 || body.Lifecycle != projectPeerLifecycle || body.Groups == nil || (kind == "group" && body.GroupProtocol != 1) {
			result.Incompatible++
		}
		// 解散组只比较自己的回执，组标识与项目标识可能相同。缺少摘要说明该端未核对或仍有冲突。
		if kind == "group" {
			if body.GroupProtocol == 1 && (digest == "" || body.Dissolved[id] != digest) {
				result.Different++
			}
			continue
		}
		// 旧版声明不能批准清理。仍对已知第一版分组列出差异，便于用户同时识别待升级和待同步设备。
		if body.Version == 1 && (body.Lifecycle >= 1 && body.Lifecycle <= projectPeerLifecycle) && (digest == "" || body.Groups[id] != digest) {
			result.Different++
		} else if kind == "project" && body.Lifecycle == projectPeerLifecycle && !body.Clear[id] {
			result.Unsafe++
		}
	}
	return result
}
