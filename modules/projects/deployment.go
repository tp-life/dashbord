// 项目为受信任的发布执行器提供单项配置与批量展示摘要，保留仓库、账号、笔记和本机 Git 缓存在所有者内部。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// ProvideDeploymentReader 接收能力总线 b（*broker.Broker），注册只读协议并返回重复注册等错误。
// 独立存储测试和完整宿主使用相同处理器，不能绕过调用者校验读取发布凭据。
func (s *Store) ProvideDeploymentReader(b *broker.Broker) error {
	if b == nil {
		return broker.ErrCapabilityUnavailable
	}
	// 通用 HTTP 能力入口允许面板填写调用者标识，禁止为此能力注册 HTTP 处理器。
	return b.ProvideWithLocal("projects", (&Module{}).Manifest().MustCapability("projects.deployment.v1"), nil, s.readDeployment)
}

// readDeployment 按 ctx（context.Context）、总线身份 caller（broker.Caller）及 arg（any，仅接收 json.RawMessage）返回数量、展示摘要或配置。
// 拒绝非部署调用者和无效操作，查询失败原样返回。单项配置和回收状态在同一个只读事务读取，不持锁调用外部端口。
// 项目回收不终止服务。已有实例按标识解析原配置，新增实例的项目候选仍由可见列表提供。
func (s *Store) readDeployment(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	// 内核为已认证的面板请求也设置 Internal，必须同时检查调用类型和固定身份，忽略消息内自报的主体。
	if !caller.Internal || caller.ID != "deploy" || caller.Kind != module.KindBuiltin {
		return nil, broker.ErrCapabilityDenied
	}
	raw, ok := arg.(json.RawMessage)
	if !ok {
		return nil, errors.New("发布配置查询必须使用 JSON 消息")
	}
	var q struct {
		Op  string   `json:"op"`
		ID  string   `json:"id"`
		IDs []string `json:"ids"`
	}
	if err := json.Unmarshal(raw, &q); err != nil {
		return nil, err
	}
	// 批量操作没有读取配置的权限。拒绝混用两种参数，不能让一次列表查询意外进入单项解密路径。
	if q.Op == "summaries" && q.ID == "" {
		return s.deploymentSummaries(ctx, q.IDs)
	}
	if q.IDs != nil {
		return nil, errors.New("单项发布操作不接受项目列表")
	}
	switch {
	case q.Op == "count" && q.ID == "":
		var n int
		if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM projects_items WHERE kind<>?", ProjectKindCode).Scan(&n); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]int{"count": n})
	case q.Op == "summary" && strings.TrimSpace(q.ID) != "":
		// 渲染实例列表时只取标题和类型，不解密默认环境变量，也不读取仓库和本机目录。
		var name, slug, service string
		err := s.db.QueryRowContext(ctx, "SELECT name,slug,service_type FROM projects_items WHERE id=?", q.ID).Scan(&name, &slug, &service)
		if errors.Is(err, sql.ErrNoRows) {
			return json.Marshal(map[string]any{"project": nil})
		}
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"project": map[string]string{"id": q.ID, "name": name, "slug": slug, "service_type": service}})
	case q.Op == "get" && strings.TrimSpace(q.ID) != "":
		// 现存实例仍能拿到管理配置。部署所有者在创建新关联时核对同一快照内的回收标记。
		tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		p, err := s.scanProject(tx.QueryRowContext(ctx, "SELECT "+projectCols+" FROM projects_items WHERE id=?", q.ID))
		if errors.Is(err, ErrNotFound) {
			return json.Marshal(map[string]any{"project": nil})
		}
		if err != nil {
			return nil, err
		}
		// 显式白名单避免以后扩展项目元数据时把新字段自动授予部署。此投影只在进程内使用。
		var recycled bool
		if err = tx.QueryRowContext(ctx, "SELECT recycled_at IS NOT NULL FROM projects_items WHERE id=?", q.ID).Scan(&recycled); err != nil {
			return nil, err
		}
		if err = tx.Commit(); err != nil {
			return nil, err
		}
		fields := deploymentFields(p)
		// 仅返回当前项目是否允许申请自动动作。归档和回收保留既有实例的查询与人工处置能力。
		fields["automation_allowed"] = p.Kind == ProjectKindDeploy && !p.Archived && !recycled
		if recycled {
			fields["recycled"] = true
		}
		return json.Marshal(map[string]any{"project": fields})
	default:
		return nil, errors.New("发布配置查询缺少操作或项目标识")
	}
}

// deploymentFields 接收已读取的 p（*Project，非空），返回独立的配置字段映射，无错误。
// 结果只允许立即序列化，嵌套切片沿用查询快照，不能写回项目。
func deploymentFields(p *Project) map[string]any {
	return map[string]any{
		"id": p.ID, "name": p.Name, "slug": p.Slug, "service_type": p.ServiceType, "local_dir": p.LocalDir,
		"build_command": p.BuildCommand, "artifact_mappings": p.ArtifactMappings, "ignore_patterns": p.IgnorePatterns,
		"shared_paths": p.SharedPaths, "default_remote_dir": p.DefaultRemoteDir, "default_exec_start": p.DefaultExecStart,
		"post_extract_cmd": p.PostExtractCmd, "keep_releases": p.KeepReleases, "default_env_vars": p.DefaultEnvVars,
		"default_docker_config": p.DefaultDockerConfig,
	}
}
