// 发布确认只绑定本次执行的不可变输入。内存摘要不随同步、任务日志、回执或备份传播。
package deployer

import (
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
