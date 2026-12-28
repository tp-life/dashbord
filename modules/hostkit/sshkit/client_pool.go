// 宿主共享的 SSH 传输层。连接、凭据摘要及租约仅驻留本机内存，不同步。
package sshkit

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"time"

	"dashbord/modules/hostkit/model"
)

// ClientPool 管理命令与文件通道共用的连接，互斥锁不覆盖拨号或网络读写。
type ClientPool struct {
	mu         sync.Mutex
	entries    map[string]*pooledSSH
	idleTTL    time.Duration
	closed     bool
	generation uint64
}

// pooledSSH 在主机配置变化后停止接受新租约，最后一个使用者归还时才断开。
type pooledSSH struct {
	id, sig string
	client  *Client
	refs    int
	timer   *time.Timer
}

// NewClientPool 以 idleTTL（time.Duration）设置空闲期，非正值使用默认值。返回连接池，无错误。
func NewClientPool(idleTTL time.Duration) *ClientPool {
	if idleTTL <= 0 {
		idleTTL = defaultSFTPPoolIdleTTL
	}
	return &ClientPool{entries: map[string]*pooledSSH{}, idleTTL: idleTTL}
}

// transportSignature 计算主机 h（含跳板机）的配置摘要。返回内存比较键，无错误且不输出凭据。
func transportSignature(h *model.Host) string {
	sum := sha256.New()
	for _, hop := range append([]*model.Host{h}, h.JumpChain...) {
		if hop != nil {
			fmt.Fprintf(sum, "%q %q %q %q %q %q %t\n", hostSignature(hop), hop.HostKeyFP, hop.Password, hop.KeyContent, hop.ManagedKeyPassphrase, hop.SudoPassword, hop.UseSSHPassForSudo)
		}
	}
	return string(sum.Sum(nil))
}

// Acquire 为请求上下文 ctx、目标主机 host 和拨号时限 timeout 获取连接。
// 返回客户端、幂等归还函数及校验、取消或拨号错误。严禁调用方直接关闭共享客户端。
func (p *ClientPool) Acquire(ctx context.Context, host *model.Host, timeout time.Duration) (*Client, func(), error) {
	if host == nil || host.ID == "" {
		return nil, nil, errors.New("未指定目标机器")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	sig := transportSignature(host)
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, nil, errors.New("SSH 连接池已关闭")
	}
	if old := p.entries[host.ID]; old != nil {
		if old.sig == sig {
			if old.timer != nil {
				old.timer.Stop()
				old.timer = nil
			}
			old.refs++
			p.mu.Unlock()
			return old.client, p.release(old), nil
		}
		p.retireLocked(old)
	}
	generation := p.generation
	p.mu.Unlock()
	// 首次握手会把公钥指纹写回目标和跳板对象。使用私有副本，避免多个并发租约修改同一配置。
	// 持久化仍由原 SaveHostKeyFP 回调负责；后续读取到的新指纹会触发配置复核。
	snapshot := *host
	snapshot.JumpChain = make([]*model.Host, len(host.JumpChain))
	for i, hop := range host.JumpChain {
		if hop != nil {
			copyHop := *hop
			snapshot.JumpChain[i] = &copyHop
		}
	}
	cl, err := DialContext(ctx, &snapshot, timeout)
	if err != nil {
		return nil, nil, err
	}
	entry := &pooledSSH{id: host.ID, sig: sig, client: cl, refs: 1}
	p.mu.Lock()
	if p.closed || ctx.Err() != nil {
		p.mu.Unlock()
		_ = cl.Close()
		return nil, nil, errors.New("SSH 请求或连接池已关闭")
	}
	// 并发首次拨号或拨号期间失效时，仅本次使用新连接，避免替换另一个任务持有的连接。
	if generation == p.generation && p.entries[host.ID] == nil {
		p.entries[host.ID] = entry
	}
	p.mu.Unlock()
	go p.watch(entry)
	return cl, p.release(entry), nil
}

// watch 等待连接 entry（*pooledSSH）断开，仅摘除对应实例。无返回值，断线后由下一请求重新拨号。
func (p *ClientPool) watch(entry *pooledSSH) {
	_ = entry.client.client.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.entries[entry.id] == entry {
		p.retireLocked(entry)
	}
}

// release 为租约 entry 创建一次性归还函数，无错误。过期定时器须核对身份，防止误关已重新借出的连接。
func (p *ClientPool) release(entry *pooledSSH) func() {
	return sync.OnceFunc(func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		entry.refs--
		if entry.refs != 0 {
			return
		}
		if p.entries[entry.id] != entry {
			go entry.client.Close()
			return
		}
		var timer *time.Timer
		timer = time.AfterFunc(p.idleTTL, func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			if entry.timer == timer && entry.refs == 0 && p.entries[entry.id] == entry {
				p.retireLocked(entry)
			}
		})
		entry.timer = timer
	})
}

// retireLocked 摘除当前连接 entry，调用者须持锁。无返回值，关闭错误无需重试。
func (p *ClientPool) retireLocked(entry *pooledSSH) {
	delete(p.entries, entry.id)
	if entry.timer != nil {
		entry.timer.Stop()
		entry.timer = nil
	}
	if entry.refs == 0 {
		go entry.client.Close()
	}
}

// Invalidate 使指定主机 hostID（string）的旧配置失效。无返回值，未命中无需处理。
func (p *ClientPool) Invalidate(hostID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.generation++
	if entry := p.entries[hostID]; entry != nil {
		p.retireLocked(entry)
	}
}

// CloseAll 停止新租约并延迟回收活跃连接。无参数、无返回值，可重复关闭。
func (p *ClientPool) CloseAll() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for _, entry := range p.entries {
		p.retireLocked(entry)
	}
}
