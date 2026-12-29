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

// projectReply 是部署自行声明的本地消息，按操作只读取一个字段。
type projectReply struct {
	Project *Project `json:"project"`
	Count   int      `json:"count"`
}

// query 以 op 和 id（string）发起只读查询，返回本地消息或总线、授权、编解码错误。
// CallLocal 不自动附加截止时间，显式沿用内核超时，供项目的 SQLite 上下文中止排队和执行。无重试。
func (r ProjectReader) query(op, id string) (projectReply, error) {
	var out projectReply
	if r.bus == nil {
		return out, broker.ErrCapabilityUnavailable
	}
	raw, err := json.Marshal(map[string]string{"op": op, "id": id})
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), broker.DefaultTimeout)
	defer cancel()
	v, err := r.bus.CallLocal(ctx, broker.BuiltinCaller("deploy"), "projects.deployment.v1", json.RawMessage(raw))
	if err != nil {
		return out, err
	}
	data, ok := v.([]byte)
	if !ok {
		return out, errors.New("项目响应格式异常")
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return projectReply{}, err
	}
	return out, nil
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
