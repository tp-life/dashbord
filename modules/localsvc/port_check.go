// 本机进程端口预检只读取运行态监听信息，既不落库也不参与同步。
package localsvc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// checkServicePorts 检查服务 svc（*LocalService）的显式监听配置。返回端口冲突或系统探测错误。
// 只认进程自身的 PORT 和挂接规则，不把数据库端口、上游地址或命令里的数字当作监听端口。
func (s *supervisor) checkServicePorts(svc *LocalService) error {
	port := 0
	if svc.Kind == LocalKindAttach {
		port = svc.Spec.Match.Port
	}
	for _, kv := range svc.EnvVars {
		if strings.TrimSpace(kv.Key) == "PORT" {
			port, _ = strconv.Atoi(strings.TrimSpace(kv.Value))
		}
	}
	if port <= 0 || port > 65535 {
		return nil
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	ln, err := net.Listen("tcp4", addr)
	if err == nil {
		return ln.Close()
	}
	if !errors.Is(err, syscall.EADDRINUSE) {
		return fmt.Errorf("预检端口 %d 失败: %w", port, err)
	}
	// 采集结果可能滞后，只有实时绑定失败才查占用者，防止重启时被旧快照误拦。
	if s.col != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		for pid, ports := range s.col.listeners(ctx) {
			if containsInt(ports, port) {
				return fmt.Errorf("端口冲突：%d 已被占用（最近采样 PID %d），请释放端口或调整配置", port, pid)
			}
		}
	}
	return fmt.Errorf("端口冲突：%d 已被占用，请释放端口或调整配置", port)
}
