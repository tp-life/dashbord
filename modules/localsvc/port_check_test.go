// 端口预检通过真实回环套接字验证，避免依赖固定端口或外部进程。
package localsvc

import (
	"net"
	"strconv"
	"strings"
	"testing"
)

// TestStartRejectsOccupiedPort 验证启动前拦截与释放后的重试。参数 t 为测试上下文，无返回值，断言失败终止测试。
func TestStartRejectsOccupiedPort(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	s := &supervisor{starting: map[string]bool{}}
	svc := &LocalService{Kind: LocalKindProcess, Spec: LocalServiceSpec{Command: "true"}, EnvVars: []EnvVar{{Key: "PORT", Value: strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)}}}
	if err := s.Start(svc); err == nil || !strings.Contains(err.Error(), "端口冲突") {
		t.Fatalf("应在启动前拦截，实际为 %v", err)
	}
	ln.Close()
	if err := s.checkServicePorts(svc); err != nil {
		t.Fatal(err)
	}
}
