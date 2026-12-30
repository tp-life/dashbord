// 发布确认只绑定本次执行的不可变输入。内存摘要不随同步、任务日志、回执或备份传播。
package deployer

import (
	"context"
	"crypto/sha256"
	"encoding/json"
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
	if d == nil || p == nil || h == nil || p.ID != d.ProjectID || h.ID != d.HostID || d.HostMissing || h.JumpUnavailable || p.Recycled {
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
	}
	route := make([]endpoint, 0, len(h.JumpChain)+1)
	for _, node := range append([]*deploymodel.Host{h}, h.JumpChain...) {
		if node == nil || node.JumpUnavailable {
			return TargetBinding{}, delivery.ErrTargetChanged
		}
		route = append(route, endpoint{node.ID, node.Name, node.Username, node.Host, node.TargetPlatform(), node.JumpHostID, node.SSHKeyID, node.AuthType, node.HostKeyFP, node.KeyPath, node.LocalKeyPath, node.Port, node.ViaProxy, node.UseSSHPassForSudo, node.UpdatedAt})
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
	expected, found := targets[d.ID]
	actual, err := BindTarget(d, p, h)
	if !found || err != nil || expected != actual {
		return delivery.ErrTargetChanged
	}
	return nil
}
