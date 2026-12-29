// 远程访问按需解析主机弱引用。宿主仅注入其自身管理的 SSH 密钥查询端口。
package remoteaccess

import (
	"context"
	"errors"
	"time"

	"github.com/tp-life/workbench/broker"

	"dashbord/modules/hostkit/model"
)

const sshTargetV1 = "deploy.ssh_target.v1"

// hostCredentials 不缓存连接参数，每次使用都由能力总线检查提供者及授权状态。
type hostCredentials struct {
	SSHKeyResolver
	bus *broker.Broker
}

// resolve 接收 id（主机标识）和 checkOnly（是否仅检测存在性），返回原生结果或能力错误。
// 旧凭据接口没有上下文，给单次本地查询设置独立上限，不重试，避免拖住临时会话。
func (r hostCredentials) resolve(id string, checkOnly bool) (any, error) {
	if r.bus == nil {
		return nil, broker.ErrCapabilityUnavailable
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return r.bus.CallLocal(ctx, broker.BuiltinCaller(SyncModRemoteAccess), sshTargetV1, struct {
		HostID    string
		CheckOnly bool
	}{id, checkOnly})
}

// GetHost 接收 id（主机标识），返回本次拨号参数。拒绝缺失、错误类型和不匹配的回执，防止错用其他主机凭据。
func (r hostCredentials) GetHost(id string) (*model.Host, error) {
	raw, err := r.resolve(id, false)
	if err != nil {
		return nil, err
	}
	h, ok := raw.(*model.Host)
	if !ok || h == nil || h.ID != id {
		return nil, errors.New("主机连接参数无效")
	}
	return h, nil
}

// HostExists 接收 id（新选择的主机标识），仅返回是否能解析。能力缺席时拒绝新引用，保留已同步的旧引用。
func (r hostCredentials) HostExists(id string) bool {
	raw, err := r.resolve(id, true)
	ok, _ := raw.(bool)
	return err == nil && ok
}
