// 部署只消费发布所需的只读投影。项目模块停用时保留实例与历史记录，不尝试直接访问项目表。
package records

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"dashbord/modules/deploy/model"
	"dashbord/modules/hostkit/model"
	"github.com/tp-life/workbench/broker"
)

// Project 是 projects.deployment.v1 的单项响应，仅供本次构建或发布使用，禁止写入日志与同步载荷。
type Project struct {
	// 旧版能力未返回此字段时禁止后台动作，人工发布仍走原有的独立确认流程。
	AutomationAllowed bool `json:"automation_allowed,omitempty"`
	// 回收后仅允许原实例读取配置。状态来自项目所有者的即时投影，不复制到部署表、同步记录或备份。
	Recycled            bool                          `json:"recycled,omitempty"`
	ID                  string                        `json:"id"`
	Name                string                        `json:"name"`
	Slug                string                        `json:"slug"`
	ServiceType         string                        `json:"service_type"`
	LocalDir            string                        `json:"local_dir"`
	BuildCommand        string                        `json:"build_command"`
	ArtifactMappings    []deploymodel.ArtifactMapping `json:"artifact_mappings"`
	IgnorePatterns      []string                      `json:"ignore_patterns"`
	SharedPaths         []deploymodel.SharedPathRule  `json:"shared_paths"`
	DefaultRemoteDir    string                        `json:"default_remote_dir"`
	DefaultExecStart    string                        `json:"default_exec_start"`
	PostExtractCmd      string                        `json:"post_extract_cmd"`
	KeepReleases        int                           `json:"keep_releases"`
	DefaultEnvVars      []deploymodel.EnvVar          `json:"default_env_vars"`
	DefaultDockerConfig deploymodel.DockerConfig      `json:"default_docker_config"`
}

// ProjectReader 绑定当前宿主的能力总线，不缓存授权状态或项目密钥。
type ProjectReader struct{ bus *broker.Broker }

// NewProjectReader 以 b（*broker.Broker）构造只读客户端，返回值无错误，未装配时在调用阶段报告不可用。
func NewProjectReader(b *broker.Broker) ProjectReader { return ProjectReader{bus: b} }

// projectReply 是部署自行声明的本地消息，按操作只读取一个字段。批量展示另用独立类型，避免把回执当成可执行配置。
type projectReply struct {
	Project *Project `json:"project"`
	Count   int      `json:"count"`
}

// query 接收 op、id（操作与项目标识），返回单项或计数消息。总线、授权及编解码失败原样返回。
func (r ProjectReader) query(op, id string) (projectReply, error) {
	var out projectReply
	ctx, cancel := context.WithTimeout(context.Background(), broker.DefaultTimeout)
	defer cancel()
	err := r.call(ctx, map[string]string{"op": op, "id": id}, &out)
	return out, err
}

// call 接收 ctx（限定整个操作的截止时间）、request（本地协议消息）、reply（响应目标指针），返回协议或授权错误。
// CallLocal 不自动添加超时，由调用方设定统一预算，避免每个分片都重新等待完整超时。
func (r ProjectReader) call(ctx context.Context, request, reply any) error {
	if r.bus == nil {
		return broker.ErrCapabilityUnavailable
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return err
	}
	v, err := r.bus.CallLocal(ctx, broker.BuiltinCaller("deploy"), "projects.deployment.v1", json.RawMessage(raw))
	if err != nil {
		return err
	}
	data, ok := v.([]byte)
	if !ok {
		return errors.New("项目响应格式异常")
	}
	return json.Unmarshal(data, reply)
}

// GetProject 接收稳定标识 id（string），返回发布配置。总线拒绝、目标失效或响应不匹配时中止操作。
func (r ProjectReader) GetProject(id string) (*Project, error) { return r.project("get", id) }

// Summary 按 id（string）查询展示名称、短名和服务类型。返回最小投影或不可用、引用失效错误。
func (r ProjectReader) Summary(id string) (*Project, error) { return r.project("summary", id) }

// project 接收 op 和 id（string，操作和项目标识），返回匹配的项目，拒绝空标识、错误或串项回执。
func (r ProjectReader) project(op, id string) (*Project, error) {
	if strings.TrimSpace(id) == "" {
		return nil, model.ErrNotFound
	}
	res, err := r.query(op, id)
	if err != nil {
		return nil, err
	}
	if res.Project == nil {
		return nil, model.ErrNotFound
	}
	if res.Project.ID != id {
		return nil, errors.New("项目响应标识不匹配")
	}
	return res.Project, nil
}

// CountDeployProjects 无参数，返回服务数量。缺少项目提供方时概览仍显示主机和实例，其他错误交给调用者。
func (r ProjectReader) CountDeployProjects() (int, error) {
	res, err := r.query("count", "")
	if broker.IsUnavailable(err) {
		return 0, nil
	}
	return res.Count, err
}
