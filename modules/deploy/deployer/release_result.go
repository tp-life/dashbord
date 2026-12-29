// 交付用例只在本机记录执行证据，向实例投影已经确认的版本。数据库重试不能触发第二次远端动作。
package deployer

import (
	"errors"
	"fmt"
	"path"
	"strings"

	"dashbord/modules/deploy/caddy"
	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/model"
	"dashbord/modules/hostkit/sshkit"
)

// verifyPackage 用 a（*deploymodel.Artifact）、project 和 platform（string）核对选中的归档。
// 返回归属、平台、本机文件或内容校验错误。旧归档缺少可信摘要时必须重新打包。
func verifyPackage(a *deploymodel.Artifact, project, platform string) error {
	if err := delivery.ValidateArtifact(project, platform, a.ProjectID, a.Arch, a.Version); err != nil {
		return err
	}
	digest, err := fileSHA256(a.FilePath)
	if err != nil {
		return fmt.Errorf("读取本机产物失败: %w", err)
	}
	if digest == "" || !strings.EqualFold(digest, a.SHA256) {
		return errors.New("本机产物摘要不匹配，请重新打包")
	}
	return nil
}

// verifyCurrent 通过 client（sshkit.Target）核实 dir 目录下 current 指向 version（均为 string）。
// 返回目标失联、链接被替换或目录消失错误。只有仍持有本次切换结果才能尝试补偿，避免覆盖并发发布。
func verifyCurrent(client sshkit.Target, dir, version string) error {
	link := sshkit.ShellQuote(path.Join(dir, "current"))
	expected := sshkit.ShellQuote(path.Join(dir, "releases", version))
	if _, err := runDirScript(client, dir, fmt.Sprintf(`[ -d %s ] && [ "$(readlink %s)" = %s ]`, link, link, expected)); err != nil {
		return fmt.Errorf("无法确认 current 指向版本 %s: %w", version, err)
	}
	return nil
}

// applyProxy 将 dep（*deploymodel.Deployment）的代理配置交给 client（sshkit.Target），emit 转发阶段日志。
// 返回配置校验或重载错误。单实例测试可注入隔离实现，避免写入开发机的系统配置。
func (e *Engine) applyProxy(client sshkit.Target, dep *deploymodel.Deployment, emit func(string, string, ...any)) error {
	apply := e.ApplyCaddy
	if apply == nil {
		apply = caddy.Apply
	}
	// 参数 msg（string）来自代理工具，不允许作为格式字符串。无返回值，失败由 apply 返回。
	return apply(client, dep, func(msg string) { emit("caddy", "%s", msg) })
}

// finishAttempt 保存 r（deploymodel.Release）与 dep（实例初始快照），runtime 为可选实例结果，cause 为最初执行错误。
// 返回本机回执和所有错误。事务失败时只尝试写一次独立的待核实记录，不改变远端，也不发送完成通知。
func (e *Engine) finishAttempt(r deploymodel.Release, dep *deploymodel.Deployment, runtime *delivery.Runtime, cause error) (*deploymodel.Release, error) {
	saved, err := e.Store.FinishRelease(r, *dep, runtime)
	if saved != nil {
		return saved, errors.Join(cause, err)
	}
	writeErr := fmt.Errorf("发布记录写入失败，结果待核实，请勿重复执行: %w", err)
	r.Status = "unverified"
	r.LogOutput += "[verify] 发布记录写入失败，请核对目标和实例指向\n"
	// 只补记本机证据和待核实提示，绝不改写实例版本。连接中断或流水已结束时保留两次错误供核对。
	fallback, second := e.Store.FinishRelease(r, *dep, nil)
	if fallback == nil {
		fallback = &r
	}
	return fallback, errors.Join(cause, writeErr, second)
}
