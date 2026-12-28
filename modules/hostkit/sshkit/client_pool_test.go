// 使用内存 SSH 服务检验共享通道生命周期，不依赖网络和用户密钥。
package sshkit

import (
	"context"
	"dashbord/modules/hostkit/model"
	"net"
	"testing"
	"time"
)

// TestTransportLease 验证共享、重复归还、配置失效和关闭期间正在使用的连接。
// 参数 t 为测试上下文，无返回值，握手或断言失败时终止。
func TestTransportLease(t *testing.T) {
	cfg := newTestSSHServerConfig(t, "user", "test")
	old := dialRawTCP
	defer func() { dialRawTCP = old }()
	dialRawTCP = func(context.Context, string, time.Duration) (net.Conn, error) {
		a, b := bufferedPipe()
		go serveMockSSH(b, cfg, nil, nil)
		return a, nil
	}
	p := NewSFTPPool(time.Minute)
	defer p.CloseAll()
	host := &model.Host{ID: "a", Host: "test", Username: "user", AuthType: "password", Password: "test"}
	a, release, err := p.AcquireSSH(context.Background(), host, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if host.HostKeyFP != "" || a.Host().HostKeyFP == "" {
		t.Fatal("首次握手应只修改租约的主机快照")
	}
	b, done, err := p.AcquireSSH(context.Background(), host, time.Second)
	if err != nil || a != b {
		t.Fatalf("未复用连接 %v", err)
	}
	release()
	release()
	p.Invalidate(host.ID)
	c, end, err := p.AcquireSSH(context.Background(), host, time.Second)
	if err != nil || c == b {
		t.Fatalf("未失效 %v", err)
	}
	p.CloseAll()
	if _, err := b.Run("true"); err != nil {
		t.Fatal(err)
	}
	done()
	end()
	if _, _, err := p.AcquireSSH(context.Background(), host, time.Second); err == nil {
		t.Fatal("已关闭的池仍可借用")
	}
}
