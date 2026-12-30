// 代理变更使用目标上的独立现场。原配置、待应用文件和主配置快照都不回传，不进入同步与本机备份。
package caddy

import (
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"strings"
	"sync"

	"dashbord/modules/deploy/model"
	"dashbord/modules/hostkit/sshkit"
	"dashbord/modules/hostkit/svcmgr"
	"github.com/google/uuid"
)

// 同一主机的多个站点共用主配置，不能并发校验、重载不同的中间状态。
// 固定数量的互斥锁避免按历史主机永久积累。不同主机偶然落在同一组只会排队，不会共享文件。
var proxyLocks [64]sync.Mutex

// restoredSite 保留原始错误链，同时区分只恢复文件和重新加载成功。没有完成恢复时不产生该标记。
type restoredSite struct {
	error
	state string
}

// Unwrap 无参数，返回原始发布错误，无额外异常。调用方仍可识别取消、超时或健康检查错误。
func (s *restoredSite) Unwrap() error { return s.error }

// RecoveryState 接收 err（代理应用或检查错误），返回已完成的恢复范围，无额外错误。
// 旧适配器和恢复中断都没有可靠的完成标记，禁止从日志文字推断已恢复。
func RecoveryState(err error) string {
	var site *restoredSite
	if !errors.As(err, &site) {
		return "unverified"
	}
	return site.state
}

// ApplyChecked 接收 ctx（任务上下文）、client（目标）、d（实例）、onLog（脱敏日志）与 check（重载后探活），返回应用或恢复错误。
// 校验成功后才清理现场。探活失败时先补偿代理，调用方随后恢复代码和服务并再次探活。
func ApplyChecked(ctx context.Context, client sshkit.Target, d *deploymodel.Deployment, onLog func(string), check func() error) error {
	return applySite(ctx, client, d.CaddyKey(), RenderSnippet(d), onLog, check)
}

// installSite 接收 ctx（任务上下文）、client（目标）、env（已识别的服务）、main、site（配置路径）、snippet（候选内容）、logf（进度回调）及 check（可选探活）。
// 返回初始错误与补偿错误。备份无法确认时保留现场，不重试写入或声称已恢复。
func installSite(ctx context.Context, client sshkit.Target, env svcmgr.CaddyEnv, main, site, snippet string, logf func(string, ...any), check func() error) error {
	owner := env.User
	if owner == "" {
		owner = "caddy:caddy"
	}
	// 以不可复用的目录保存现场，避免可预测的临时路径覆盖其他任务。临时文件不匹配站点通配符。
	dir := "/etc/caddy/.dashbord-" + uuid.NewString()
	vars := "set -e\nwork=" + sshkit.ShellQuote(dir) + "\nmain=" + sshkit.ShellQuote(main) + "\nsite=" + sshkit.ShellQuote(site) + "\n"
	prepare := vars + `
mkdir -p /etc/caddy/conf.d /var/log/caddy "$(dirname "$main")"
mkdir -m 700 "$work"
[ ! -L "$main" ] && [ ! -L "$site" ] || exit 1
if [ -e "$main" ]; then
  [ -f "$main" ] || exit 1
  cp -p "$main" "$work/main.old"
  cp -p "$main" "$work/main.new"
else
  touch "$work/main.new"
  chmod 644 "$work/main.new"
fi
if ! grep -qE '^[[:space:]]*import[[:space:]]+/etc/caddy/conf\.d/\*\.caddy([[:space:]]|$)' "$work/main.new"; then
  printf '\n# Managed by Dashbord\nimport /etc/caddy/conf.d/*.caddy\n' >> "$work/main.new"
  touch "$work/edit"
fi
if [ -e "$site" ]; then
  [ -f "$site" ] || exit 1
  cp -p "$site" "$work/site.old"
fi
` + "chown " + sshkit.ShellQuote(owner) + " /var/log/caddy 2>/dev/null || true\n"
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := client.RunSudo(prepare); err != nil {
		logf("[Caddy] 备份未完成，若存在临时现场请检查 %s", dir)
		return errors.New("代理备份未完成，未替换站点，请核对配置路径和权限")
	}
	clean := true
	// 无参数的清理函数只操作本次私有目录中的已知文件，无返回值。无法确定现场时留给人工核实。
	defer func() {
		if !clean {
			logf("[Caddy] 恢复未核实，请保留目标现场 %s", dir)
			return
		}
		if _, err := client.RunSudo(vars + `
cd "$work"
rm -f main.old main.new site.old site.new main.next site.next edit
cd /
rmdir "$work"
`); err != nil {
			logf("[Caddy] 现场未清理，请检查 %s", dir)
		}
	}()
	if err := client.WriteRemoteFileSudo(dir+"/site.new", snippet, "0644"); err != nil {
		return errors.New("候选站点写入失败，未替换原配置")
	}
	// 比较备份与当前文件，拒绝覆盖预览后出现的外部修改。复制到同目录后改名，避免暴露半写文件。
	swap := vars + `
for part in main site; do
  dest="$main"
  if [ "$part" = site ]; then dest="$site"; fi
  [ ! -L "$dest" ] || exit 1
  if [ -f "$work/$part.old" ]; then cmp -s "$work/$part.old" "$dest"; else [ ! -e "$dest" ] || exit 1; fi
done
cp -p "$work/site.new" "$work/site.next"
mv -f "$work/site.next" "$site"
if [ -f "$work/edit" ]; then
  cp -p "$work/main.new" "$work/main.next"
  mv -f "$work/main.next" "$main"
fi
`
	// 暂存后仍可安全退出。替换开始之后要完成现场恢复，即使原请求已经取消也不能跳过补偿。
	if err := ctx.Err(); err != nil {
		return err
	}
	clean = false
	validate := "caddy validate --config " + sshkit.ShellQuote(main) + " --adapter caddyfile"
	reload := svcmgr.CaddyReloadWithEnvScript(client.Host(), env)
	// restore 接收 cause（原错误）和 reloaded（是否可能已重载），返回原错误和必要的恢复失败信息。
	// 仅覆盖本次候选或仍为原值的文件，其他内容视为并发修改。缺少原服务时不擅自启停其他进程。
	restore := func(cause error, reloaded bool) error {
		logf("[Caddy] 交付未通过，正在核对并恢复站点与主配置")
		if _, err := client.RunSudo(vars + `
for part in main site; do
  dest="$main"
  if [ "$part" = site ]; then dest="$site"; fi
  [ ! -L "$dest" ] || exit 1
  if [ -f "$dest" ]; then
    cmp -s "$work/$part.new" "$dest" || cmp -s "$work/$part.old" "$dest" || exit 1
  else
    [ ! -e "$dest" ] && [ ! -f "$work/$part.old" ] || exit 1
  fi
done
for part in site main; do
  dest="$site"
  if [ "$part" = main ]; then
    if [ ! -f "$work/edit" ]; then continue; fi
    dest="$main"
  fi
  if [ -f "$work/$part.old" ]; then
    cp -p "$work/$part.old" "$work/$part.next"
    mv -f "$work/$part.next" "$dest"
    cmp -s "$work/$part.old" "$dest"
  else
    rm -f "$dest"
  fi
done
# 还原后再次逐项核实，只有原内容或原本不存在的状态可作为恢复证据。
for part in main site; do
  dest="$main"
  if [ "$part" = site ]; then dest="$site"; fi
  [ ! -L "$dest" ] || exit 1
  if [ -f "$work/$part.old" ]; then
    [ -f "$dest" ] && cmp -s "$work/$part.old" "$dest" || exit 1
  else
    [ ! -e "$dest" ] || exit 1
  fi
done
`); err != nil {
			return errors.Join(cause, errors.New("代理配置已变化或无法恢复，需人工核实"))
		}
		if reloaded {
			// 文件已逐项读回，但服务可能还在使用候选配置。校验或重载失败时保留现场，
			// 不得把已恢复文件误报为旧配置已生效。接收固定说明，返回带原始失败原因的部分恢复结果。
			filesOnly := func(message string) error {
				return &restoredSite{error: errors.Join(cause, errors.New(message)), state: "files_only"}
			}
			if env.Mode == "stopped" || env.Mode == "" {
				return filesOnly("文件已恢复，原代理未运行，请人工核实启动状态")
			}
			if _, err := client.RunSudo(validate); err != nil {
				return filesOnly("原代理配置校验失败，未再次重载")
			}
			if _, err := client.RunSudo(reload); err != nil {
				return filesOnly("原代理重载失败，需人工核实")
			}
		}
		clean = true
		if reloaded {
			logf("[Caddy] 原代理文件已恢复并通过校验，已重新加载")
			return &restoredSite{error: cause, state: "reloaded"}
		}
		logf("[Caddy] 原代理文件已恢复，未重载新配置")
		return &restoredSite{error: cause, state: "restored"}
	}
	if _, err := client.RunSudo(swap); err != nil {
		return restore(errors.New("代理文件替换失败"), false)
	}
	if err := ctx.Err(); err != nil {
		return restore(err, false)
	}
	if _, err := client.RunSudo(validate); err != nil {
		return restore(errors.New("Caddy 语法校验失败"), false)
	}
	// 校验命令可能慢于撤销请求。尚未重载时只还原文件，避免已取消的候选配置短暂上线。
	if err := ctx.Err(); err != nil {
		return restore(err, false)
	}
	if out, err := client.RunSudo(reload); err != nil {
		// 只输出预定义的诊断建议，不把原始配置、服务日志或敏感请求写入发布流水。
		diag, _ := client.RunSudo(svcmgr.CaddyDiagWithEnvScript(client.Host(), env))
		return restore(fmt.Errorf("重载 Caddy 失败%s", DiagnoseReloadError(out, diag)), true)
	}
	// 重载后再撤销时，旧文件和旧进程配置都需要恢复。没有额外探活回调时也不能跳过此检查。
	if err := ctx.Err(); err != nil {
		return restore(err, true)
	}
	if check != nil {
		if err := check(); err != nil {
			return restore(err, true)
		}
	}
	clean = true
	logf("[Caddy] 站点重载和本次配置的检查均已完成")
	return nil
}

// lockProxy 接收 client（目标连接），返回释放函数，无错误。以目标地址分组，避免并行任务替换同一主机的主配置。
func lockProxy(client sshkit.Target) func() {
	host := client.Host()
	key := "local"
	if host != nil && !client.IsLocal() {
		key = strings.ToLower(host.Host)
	}
	slot := &proxyLocks[crc32.ChecksumIEEE([]byte(key))%uint32(len(proxyLocks))]
	slot.Lock()
	return slot.Unlock
}
