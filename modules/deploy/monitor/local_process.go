// 部署通过当前宿主的原生能力管理本机进程。部署只持有服务标识，运行规格由本机服务维护。
package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"

	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
	"dashbord/modules/hostkit/model"
)

// DeploymentProcessV1 是部署声明的可选能力，缺失时远端部署仍可用。
const DeploymentProcessV1 = "local.deployment_process.v1"

// processController 的总线和仓储始终来自同一宿主，不允许进程级默认实例。
type processController struct {
	bus *broker.Broker
	st  records.Records
}

// NewProcessController 接收 bus（宿主总线）和 st（部署仓储），返回本机控制端口。
// 不在注册时探测可选模块，避免注册次序影响可用性。能力缺席在实际调用时报告。
func NewProcessController(bus *broker.Broker, st records.Records) LocalProcessController {
	return &processController{bus: bus, st: st}
}

// processRequest 是部署侧定义的出站消息。仅登记操作发送命令和环境，巡检不传凭据。
type processRequest struct {
	Op          string               `json:"op"`
	ProjectID   string               `json:"project_id"`
	ServiceID   string               `json:"service_id,omitempty"`
	Name        string               `json:"name,omitempty"`
	Command     string               `json:"command,omitempty"`
	Cwd         string               `json:"cwd,omitempty"`
	AutoStart   bool                 `json:"auto_start,omitempty"`
	EnvVars     []deploymodel.EnvVar `json:"env_vars,omitempty"`
	ConfigPaths []string             `json:"config_paths,omitempty"`
	LogPath     string               `json:"log_path,omitempty"`
	Notes       string               `json:"notes,omitempty"`
	Follow      bool                 `json:"follow,omitempty"`
	Lines       int                  `json:"lines,omitempty"`
}

// processReply 只保留本机弱引用和当前状态，日志流不经过序列化。
type processReply struct {
	ID      string `json:"service_id"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

// processTarget 校验 dep（部署实例指针）并返回调用所需的弱引用。远端或非进程实例不能交给本机执行。
func processTarget(dep *deploymodel.Deployment) (processRequest, error) {
	if dep == nil || !model.IsLocalHostID(dep.HostID) || dep.ProcessMode != "process" || dep.ID == "" || dep.ProjectID == "" {
		return processRequest{}, errors.New("本机托管仅支持有效的本机进程实例")
	}
	return processRequest{ProjectID: dep.ProjectID, ServiceID: dep.LocalServiceID}, nil
}

// invoke 在 ctx（调用上下文）内发送 q（进程请求），返回原生响应或编码、停用、权限和执行错误。
func (c *processController) invoke(ctx context.Context, q processRequest) (any, error) {
	if c.bus == nil {
		return nil, errors.New("本机服务管理组件未启用")
	}
	raw, err := json.Marshal(q)
	if err != nil {
		return nil, err
	}
	return c.bus.CallLocal(ctx, broker.BuiltinCaller("deploy"), DeploymentProcessV1, json.RawMessage(raw))
}

// call 以 ctx（调用上下文）执行 op（操作名）与 q（进程参数），返回校验后的回执或错误。
// 给优雅停机留出时间。变更可能已生效，超时不自动重放，避免重复创建或重启进程。
func (c *processController) call(ctx context.Context, op string, q processRequest) (processReply, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	q.Op = op
	value, err := c.invoke(ctx, q)
	if err != nil {
		return processReply{}, fmt.Errorf("本机托管操作 %s 失败: %w", op, err)
	}
	raw, ok := value.([]byte)
	var reply processReply
	if !ok || json.Unmarshal(raw, &reply) != nil || reply.ID == "" || (q.ServiceID != "" && reply.ID != q.ServiceID) {
		return processReply{}, errors.New("本机托管回执标识无效")
	}
	return reply, nil
}

// CheckProcess 使用 ctx（发布上下文）预检 dep（部署实例），返回本机能力缺失、拒绝或关联错误。
// 已有服务需要由提供方核对项目与类型。实际变更仍会重新授权，预检不能替代执行时校验。
func (c *processController) CheckProcess(ctx context.Context, dep *deploymodel.Deployment) error {
	q, err := processTarget(dep)
	if err != nil {
		return err
	}
	if !broker.Available(c.bus, DeploymentProcessV1) {
		return errors.New("本机托管能力不可用，请检查本机服务和执行权限")
	}
	if q.ServiceID == "" {
		return ctx.Err()
	}
	_, err = c.call(ctx, "check", q)
	return err
}

// DeployProcess 在 ctx（发布上下文）中合并 proj（可空项目摘要）和 dep（部署实例），返回服务标识及错误。
// 分开登记和激活，确保进程启动失败后仍能按已保存的服务标识查询日志或重试。
func (c *processController) DeployProcess(ctx context.Context, proj *deploymodel.ProjectRef, dep *deploymodel.Deployment) (string, error) {
	target, err := processTarget(dep)
	if err != nil {
		return "", err
	}
	q := target
	q.Command = strings.TrimSpace(dep.ExecStart)
	if q.Command == "" {
		return "", errors.New("本机托管进程模式必须填写启动命令 (exec_start)")
	}
	q.Name = dep.ProjectName
	var defaults []deploymodel.EnvVar
	if proj != nil {
		if proj.ID != dep.ProjectID {
			return "", errors.New("部署项目与进程配置不匹配")
		}
		defaults = proj.DefaultEnvVars
		if proj.Name != "" {
			q.Name = proj.Name
		}
	}
	if strings.TrimSpace(q.Name) == "" {
		q.Name = dep.ServiceName
	}
	if instance := strings.TrimSpace(dep.InstanceName); instance != "" {
		q.Name += " (" + instance + ")"
	}
	q.EnvVars = deploymodel.MergeEnvVars(defaults, dep.EnvVars)
	q.Notes = "由项目本地部署托管 (" + dep.ServiceName + ")"
	q.LogPath = dep.LegacyLogPath
	root := dep.EffectiveRemoteDir()
	q.Cwd = filepath.Join(root, "current")
	// 服务的配置入口必须指向稳定的共享目录，不让发布版本切换改变文件位置。
	if filepath.IsAbs(root) {
		q.ConfigPaths = []string{filepath.Join(root, "shared", ".env")}
		for _, cf := range dep.ConfigFiles {
			rel := strings.TrimPrefix(path.Clean("/"+strings.TrimSpace(cf.Path)), "/")
			if rel != "" {
				q.ConfigPaths = append(q.ConfigPaths, filepath.Join(root, "shared", filepath.FromSlash(rel)))
			}
		}
	}
	reply, err := c.call(ctx, "prepare", q)
	if err != nil {
		return "", err
	}
	if target.ServiceID == "" {
		target.ServiceID = reply.ID
		if err := c.st.BindLocalService(dep.ID, "", reply.ID); err != nil {
			// 并发发布只有一个绑定能成功。补偿仅删除本次新建的未启动服务，独立限时以免原请求取消造成泄漏。
			_, cleanupErr := c.call(context.WithoutCancel(ctx), "remove", target)
			return "", errors.Join(err, cleanupErr)
		}
		dep.LocalServiceID = reply.ID
	}
	target.AutoStart = dep.AutoStart
	_, err = c.call(ctx, "activate", target)
	return reply.ID, err
}

// ControlProcess 用 ctx（请求上下文）对 dep（部署实例）执行 action（操作名），返回授权、配置或控制错误。
// 首次启动需读取项目默认值，禁止在项目不可用时猜测环境。未发布的实例允许先设置自启意图。
func (c *processController) ControlProcess(ctx context.Context, dep *deploymodel.Deployment, action string) error {
	q, err := processTarget(dep)
	if err != nil {
		return err
	}
	switch action {
	case "start", "restart":
		if q.ServiceID == "" {
			p, err := c.st.GetProject(dep.ProjectID)
			if err != nil {
				return err
			}
			_, err = c.DeployProcess(ctx, &deploymodel.ProjectRef{ID: p.ID, Name: p.Name, DefaultEnvVars: p.DefaultEnvVars}, dep)
			return err
		}
	case "stop":
		if q.ServiceID == "" {
			return nil
		}
	case "enable", "disable":
		if q.ServiceID != "" {
			if _, err = c.call(ctx, action, q); err != nil {
				return err
			}
		}
		return c.st.SetDeploymentAutoStart(dep.ID, action == "enable")
	default:
		return fmt.Errorf("本机托管进程不支持操作: %s", action)
	}
	_, err = c.call(ctx, action, q)
	return err
}

// ProcessStatus 按 ctx（采样上下文）读取 dep（实例）的状态和说明。能力不可用或关联失效返回未知，避免误报停止。
func (c *processController) ProcessStatus(ctx context.Context, dep *deploymodel.Deployment) (string, string) {
	q, err := processTarget(dep)
	if err != nil {
		return "unknown", err.Error()
	}
	if q.ServiceID == "" {
		return "stopped", "尚未部署本机托管进程"
	}
	reply, err := c.call(ctx, "status", q)
	if err != nil {
		return "unknown", err.Error()
	}
	if reply.Status == "" {
		return "unknown", "本机服务未返回运行状态"
	}
	return reply.Status, reply.Message
}

// RemoveProcess 在 ctx（清理上下文）中先移除 dep（实例）的进程，再按旧标识解绑。
// 重复清理空引用直接成功。能力或存储失败时返回错误，调用方不能继续删除运行目录。
func (c *processController) RemoveProcess(ctx context.Context, dep *deploymodel.Deployment) error {
	q, err := processTarget(dep)
	if err != nil || q.ServiceID == "" {
		return err
	}
	if _, err = c.call(ctx, "remove", q); err != nil {
		return err
	}
	if err = c.st.BindLocalService(dep.ID, q.ServiceID, ""); err != nil {
		return err
	}
	dep.LocalServiceID = ""
	return nil
}

// ProcessLogs 通过 ctx（流上下文）为 dep（部署实例）读取最后 n（整数）行，follow 表示持续追踪。
// 成功返回调用方负责关闭的读取端。关联缺失、能力拒绝或响应类型错误时返回错误。
func (c *processController) ProcessLogs(ctx context.Context, dep *deploymodel.Deployment, follow bool, n int) (io.ReadCloser, error) {
	q, err := processTarget(dep)
	if err != nil {
		return nil, err
	}
	if q.ServiceID == "" {
		return nil, errors.New("尚未生成本机托管进程日志")
	}
	q.Op, q.Follow, q.Lines = "logs", follow, n
	value, err := c.invoke(ctx, q)
	if err != nil {
		return nil, err
	}
	stream, ok := value.(io.ReadCloser)
	if !ok || stream == nil {
		return nil, errors.New("本机服务未返回日志流")
	}
	return stream, nil
}
