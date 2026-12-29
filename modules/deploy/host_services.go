// 部署为授权的主机任务提供站点和域名服务，不保存调用方配置。
package deploy

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
)

// EnsureCaddy 按 ctx（任务上下文）在 client（目标连接）探测站点服务，缺失时安装。emit 为日志回调，返回脚本读取或执行错误。
func (s *Server) EnsureCaddy(ctx context.Context, client *sshkit.Client, emit func(string)) error {
	if out, _ := client.Run("command -v caddy >/dev/null 2>&1 && echo yes || echo no"); strings.TrimSpace(out) == "yes" {
		return nil
	}
	sc, err := s.Store.GetInitScript("builtin-caddy")
	if err != nil {
		return errors.New("目标机器未安装 Caddy，且找不到内置的 Caddy 安装脚本")
	}
	emit("========================================")
	emit("目标机器未安装 Caddy，先执行: " + sc.Name)
	emit("========================================")
	if _, err := client.RunSudoStream(ctx, sc.Script, emit); err != nil {
		return fmt.Errorf("安装 Caddy 失败: %w", err)
	}
	return nil
}

// UpsertWildcardDNS 接收 ctx（任务上下文）、h（主机）、client（连接）、name、override（域名和目标）及 emit（日志回调）。
// 返回目标校验、出口探测或解析记录更新错误，不把账号交给消费方。
func (s *Server) UpsertWildcardDNS(ctx context.Context, h *model.Host, client *sshkit.Client, name, override string, emit func(string)) error {
	if override != "" && !isPublicIP(override) {
		return fmt.Errorf("解析目标需为公网 IP 地址: %s", override)
	}
	target, how, err := sshkit.PickPublicAddress(h.Host, override, func() (string, error) { return detectPublicIP(client) })
	if err != nil {
		return err
	}
	emit(fmt.Sprintf("[Cloudflare] 写入 %s -> %s（%s，仅 DNS）", name, target, how))
	return s.upsertDNSOnly(ctx, name, target, "Managed by Dashbord (frp)", emit)
}
