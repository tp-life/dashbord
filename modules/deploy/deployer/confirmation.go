// 发布确认只绑定本次执行的不可变输入。内存摘要不随同步、任务日志、回执或备份传播。
package deployer

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
)

// TargetBinding 在本机任务内保留确认摘要，不保留可重放的项目配置或明文凭据。
type TargetBinding [sha256.Size]byte

// BindTarget 接收 d（部署实例）、p（项目投影）、h（主机投影），返回执行目标摘要或关联失效错误。
// 只对参与执行的配置做摘要，探活、主机状态和界面临时字段不应使长时间等待的确认抖动。
func BindTarget(d *deploymodel.Deployment, p *records.Project, h *deploymodel.Host) (TargetBinding, error) {
	return bindTarget(d, p, h, false)
}

// bindTarget 接收 d（实例）、p（项目）、h（主机）与 release（是否用于交付），返回内存摘要或关联错误。
// 主机巡检会刷新更新时间。交付跨越多轮巡检，改用实际连接凭据的摘要识别替换，其他调用者保留原有版本规则。
func bindTarget(d *deploymodel.Deployment, p *records.Project, h *deploymodel.Host, release bool) (TargetBinding, error) {
	if d == nil || p == nil || h == nil || d.ID == "" || p.ID == "" || h.ID == "" ||
		p.ID != d.ProjectID || h.ID != d.HostID || d.HostMissing || h.JumpUnavailable || p.Recycled {
		return TargetBinding{}, delivery.ErrTargetChanged
	}
	// 直接绑定实例执行字段，防止同步或恢复将相同更新时间的另一份配置带入排队任务。
	// 探活和同步队列属于本机运行现场，状态跳动不应改变用户已经核对的实例配置。
	config := *d
	config.RuntimeStatus, config.LastStatusMsg, config.HostStatus = "", "", ""
	config.SyncPending, config.HostRebooted = false, false
	config.LastDeployedAt = nil
	// 跳板账号、地址或密钥引用变化也会改变实际连接目标。只在内存中哈希，绝不保存凭据正文。
	type endpoint struct {
		ID, Name, Account, Address, Platform, Jump, Key, Auth, Fingerprint, KeyPath, LocalKeyPath string
		Port                                                                                      int
		Proxy, Sudo                                                                               bool
		Updated                                                                                   time.Time
		Credentials                                                                               [4][sha256.Size]byte
	}
	route := make([]endpoint, 0, len(h.JumpChain)+1)
	for _, node := range append([]*deploymodel.Host{h}, h.JumpChain...) {
		if node == nil || node.ID == "" || node.JumpUnavailable {
			return TargetBinding{}, delivery.ErrTargetChanged
		}
		entry := endpoint{
			ID: node.ID, Name: node.Name, Account: node.Username, Address: node.Host, Platform: node.TargetPlatform(),
			Jump: node.JumpHostID, Key: node.SSHKeyID, Auth: node.AuthType, Fingerprint: node.HostKeyFP,
			KeyPath: node.KeyPath, LocalKeyPath: node.LocalKeyPath, Port: node.Port, Proxy: node.ViaProxy, Sudo: node.UseSSHPassForSudo,
		}
		if release {
			// 仅使用连接投影已提供的材料，不读取磁盘私钥。分项计算防止不同字段边界导致相同结果。
			entry.Credentials = [4][sha256.Size]byte{
				sha256.Sum256([]byte(node.Password)), sha256.Sum256([]byte(node.KeyContent)),
				sha256.Sum256([]byte(node.ManagedKeyPassphrase)), sha256.Sum256([]byte(node.SudoPassword)),
			}
		} else {
			entry.Updated = node.UpdatedAt
		}
		route = append(route, entry)
	}
	raw, err := json.Marshal(struct {
		Project   *records.Project
		Instance  deploymodel.Deployment
		Route     []endpoint
		Directory string
	}{p, config, route, d.EffectiveRemoteDir()})
	if err != nil {
		return TargetBinding{}, delivery.ErrTargetChanged
	}
	return sha256.Sum256(raw), nil
}

// BindReleaseTarget 接收 d（实例）、p（项目投影）和 h（目标主机），返回交付授权摘要、页面分级结论或预检阻断错误。
// 只将巡检结论纳入交付授权，避免 CPU、磁盘的小幅波动或采样时间变化干扰排队任务。手动控制和自动恢复仍独立判定。
func BindReleaseTarget(d *deploymodel.Deployment, p *records.Project, h *deploymodel.Host) (TargetBinding, []delivery.Finding, error) {
	config, err := bindTarget(d, p, h, true)
	if err != nil {
		return TargetBinding{}, nil, err
	}
	if err = CheckHealthTarget(d); err != nil {
		return TargetBinding{}, nil, err
	}
	if h.KeyFileMissing {
		return TargetBinding{}, nil, errors.New("本机缺少所选主机的密钥文件，请修复后再预览")
	}
	for _, jump := range h.JumpChain {
		if jump.KeyFileMissing {
			return TargetBinding{}, nil, errors.New("本机缺少跳板主机的密钥文件，请修复后再预览")
		}
	}
	// 排队和构建可能超过巡检有效期，重新评估时不能继续使用旧的在线或容量结论。
	evidence := delivery.Evidence{
		Risk: d.EnvironmentRisk, HasVersion: d.CurrentRelease != "", HealthConfigured: CanObserve(d),
		Online: h.Status == "online", DiskPercent: h.DiskUsage, NeedsDocker: d.ProcessMode == "docker",
		NeedsCaddy: d.CaddyEnabled, Docker: h.InstalledTools.Docker, Caddy: h.InstalledTools.Caddy,
	}
	if h.LastCheckedAt != nil {
		age := time.Since(*h.LastCheckedAt)
		evidence.Fresh = age >= 0 && age <= 5*time.Minute
	}
	findings, err := evidence.Findings()
	if err != nil {
		return TargetBinding{}, nil, err
	}
	raw, err := json.Marshal(findings)
	if err != nil {
		return TargetBinding{}, nil, delivery.ErrReviewRequired
	}
	return sha256.Sum256(append(config[:], raw...)), findings, nil
}

// confirmedScope 是当前执行上下文专用的键，外部请求无法提供此类型。
type confirmedScope struct{}

// WithConfirmation 接收 ctx（任务生命周期）与 targets（受理后只读的目标集合），返回携带确认范围的上下文，无错误。
// 各批次共享只读快照，排队后的实例必须独立复核，避免另一实例完成后改变后续目标授权。
func WithConfirmation(ctx context.Context, targets map[string]TargetBinding) context.Context {
	return context.WithValue(ctx, confirmedScope{}, targets)
}

// checkConfirmation 接收 ctx（任务上下文）、d、p、h（锁内重新读取的实例、项目和主机），返回目标漂移错误。
// 只约束经过任务管理器的请求。直接调用引擎的内部操作仍由调用者负责授权，网络入口全部走任务管理器。
func checkConfirmation(ctx context.Context, d *deploymodel.Deployment, p *records.Project, h *deploymodel.Host) error {
	targets, ok := ctx.Value(confirmedScope{}).(map[string]TargetBinding)
	if !ok {
		return nil
	}
	if d == nil {
		return delivery.ErrTargetChanged
	}
	expected, found := targets[d.ID]
	actual, _, err := BindReleaseTarget(d, p, h)
	if !found || err != nil || expected != actual {
		return delivery.ErrTargetChanged
	}
	return nil
}

// RecheckTarget 接收 ctx（已确认的任务上下文）与 id（本批待执行实例），返回取消、权限或目标变化错误。
// 每次独立读取当前配置，不持有跨能力调用的数据库事务。此处只验证，不能把读到的新目标替换进原计划。
func (e *Engine) RecheckTarget(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	targets, _ := ctx.Value(confirmedScope{}).(map[string]TargetBinding)
	if _, ok := targets[id]; !ok {
		return delivery.ErrReviewRequired
	}
	d, err := e.Store.GetDeployment(id)
	if err != nil || d == nil || d.ID != id {
		return delivery.ErrTargetChanged
	}
	p, err := e.Store.GetProject(d.ProjectID)
	if err != nil || p == nil {
		return delivery.ErrTargetChanged
	}
	h, err := e.Store.GetHost(d.HostID)
	if err != nil || checkConfirmation(ctx, d, p, h) != nil {
		return delivery.ErrTargetChanged
	}
	if err = e.checkActivation(ctx, d); err != nil {
		return err
	}
	return ctx.Err()
}
