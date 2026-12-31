// 交付用例只在本机记录执行证据，向实例投影已经确认的版本。数据库重试不能触发第二次远端动作。
package deployer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"dashbord/modules/deploy/caddy"
	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/model"
	"dashbord/modules/hostkit/sshkit"
)

// copyReviewedFile 接收 ctx（context.Context，取消信号）、path（string，源路径）、before（os.FileInfo，初始身份）
// 和 dst（io.Writer，预检时丢弃，执行时为私有副本）。返回写入字节的摘要或读取、写入、来源漂移及取消错误。
// 只打开原文件一次，保证计算摘要和准备传输使用同一批字节，检查结束后不再通过原路径重新取包。
func copyReviewedFile(ctx context.Context, path string, before os.FileInfo, dst io.Writer) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	first, err := f.Stat()
	if err != nil || !first.Mode().IsRegular() || !os.SameFile(before, first) {
		return "", delivery.ErrReviewRequired
	}
	hash := sha256.New()
	output := io.MultiWriter(dst, hash)
	buf := make([]byte, 128*1024)
	var copied int64
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, readErr := f.Read(buf)
		copied += int64(n)
		// 读取过程中源文件可能持续增长。超过初始长度便终止，避免临时副本耗尽磁盘。
		if copied > before.Size() {
			return "", delivery.ErrReviewRequired
		}
		if n > 0 {
			if _, err := output.Write(buf[:n]); err != nil {
				return "", err
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return "", readErr
		}
	}
	after, err := os.Lstat(path)
	if err != nil || copied != before.Size() || !os.SameFile(before, after) || after.Mode() != before.Mode() ||
		after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return "", delivery.ErrReviewRequired
	}
	return hex.EncodeToString(hash.Sum(nil)), ctx.Err()
}

// CheckHealthTarget 接收 d（部署实例），返回静态检查结果。原始 URL 可能携带凭据，错误只能给出修正方向。
func CheckHealthTarget(d *deploymodel.Deployment) error {
	target := strings.TrimSpace(d.HealthCheckTarget)
	switch d.HealthCheckType {
	case "", "none":
		return nil
	case "tcp":
		if _, _, err := parseTCPTarget(target); err != nil {
			return errors.New("请核对 TCP 健康检查地址和端口")
		}
	case "http":
		u, err := url.Parse(target)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return errors.New("请核对 HTTP 健康检查地址")
		}
		if port := u.Port(); port != "" {
			if _, _, err := parseTCPTarget("127.0.0.1:" + port); err != nil {
				return errors.New("HTTP 健康检查端口超出范围")
			}
		}
	default:
		return errors.New("不支持的健康检查方式")
	}
	return nil
}

// verifyPackage 在 ctx（任务期限）内用 a（归档记录）、project 和 platform（项目及平台）核对选中的归档。
// 返回归属、平台、本机文件或内容校验错误。旧归档缺少可信摘要时必须重新打包。
func verifyPackage(ctx context.Context, a *deploymodel.Artifact, project, platform string) error {
	return copyVerifiedPackage(ctx, a, project, platform, io.Discard)
}

// copyVerifiedPackage 接收 ctx（context.Context，任务期限）、a（*deploymodel.Artifact，已选记录）、
// project、platform（string，归属和平台）及 dst（io.Writer，临时输出）。返回来源、写入或校验错误。
// 校验完成前输出不可信，调用方必须丢弃失败路径的全部临时数据。
func copyVerifiedPackage(ctx context.Context, a *deploymodel.Artifact, project, platform string, dst io.Writer) error {
	if a == nil || a.ID == "" || a.SizeBytes < 0 || a.Manifest == nil {
		return errors.New("本机归档记录不完整，请重新打包")
	}
	if err := delivery.ValidateArtifact(project, platform, a.ProjectID, a.Arch, a.Version); err != nil {
		return err
	}
	// 旧记录可能没有大小，仍需核对内容摘要。新记录如长度漂移，必须在连接主机前停止。
	info, err := os.Lstat(a.FilePath)
	if err != nil || !info.Mode().IsRegular() || a.SizeBytes > 0 && info.Size() != a.SizeBytes {
		return errors.New("本机产物缺失、文件类型或大小不匹配，请重新打包")
	}
	digest, err := copyReviewedFile(ctx, a.FilePath, info, dst)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("读取或暂存本机产物失败，请核对归档和可用空间")
	}
	if digest == "" || !strings.EqualFold(digest, a.SHA256) {
		return errors.New("本机产物摘要不匹配，请重新打包")
	}
	return nil
}

// preparePackageTransfer 接收 ctx（context.Context，部署期限）、a（*deploymodel.Artifact，已核对的归档）、
// project 和 platform（string，目标项目与平台）。返回只供当前传输使用的副本或准备错误，成功后由调用者移除。
// 本机临时文件只允许当前用户读写，不登记到产物库，也不进入同步或备份。连接失败或取消均不能复用半成品。
func preparePackageTransfer(ctx context.Context, a *deploymodel.Artifact, project, platform string) (*deploymodel.Artifact, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp("", "dashbord-transfer-*.tar.gz")
	if err != nil {
		return nil, errors.New("无法创建传输副本，请检查本机临时目录")
	}
	err = copyVerifiedPackage(ctx, a, project, platform, tmp)
	// 部分文件系统直到关闭时才报告空间不足。必须先关闭成功，再把文件交给解压或上传路径。
	closeErr := tmp.Close()
	if err == nil {
		err = ctx.Err()
	}
	if err != nil || closeErr != nil {
		_ = os.Remove(tmp.Name())
		if err != nil {
			return nil, err
		}
		return nil, errors.New("传输副本未完整写入，请检查本机临时目录")
	}
	frozen := *a
	// 增量比较可能晚于连接和授权复核，不能再共享调用方的可变清单。
	frozen.Manifest = maps.Clone(a.Manifest)
	frozen.FilePath = tmp.Name()
	return &frozen, nil
}

// verifyCurrent 通过 client（sshkit.Target）核实 dir 目录下 current 指向 version（均为 string）。
// 返回目标失联、链接被替换或目录消失错误。只有仍持有本次切换结果才能尝试补偿，避免覆盖并发发布。
func verifyCurrent(client sshkit.Target, dir, version string) error {
	return verifyCurrentContext(context.Background(), client, dir, version)
}

// verifyCurrentContext 在 ctx 约束下核实 dir/current 指向 version，施加 20 秒上限以免半开连接挂起。
func verifyCurrentContext(ctx context.Context, client sshkit.Target, dir, version string) error {
	// 版本可来自旧设备同步，不能令目录拼接跳出 releases，也不能把控制字符带入日志。
	if !delivery.ValidReleaseVersion(version) {
		return delivery.ErrTargetChanged
	}
	link := sshkit.ShellQuote(path.Join(dir, "current"))
	root := sshkit.ShellQuote(path.Join(dir, "releases"))
	expected := sshkit.ShellQuote(path.Join(dir, "releases", version))
	if _, err := runDirScriptTimeout(ctx, 20*time.Second, client, dir, fmt.Sprintf(`[ ! -L %s ] && [ -d %s ] && [ ! -L %s ] && [ "$(readlink %s)" = %s ]`, root, expected, expected, link, expected)); err != nil {
		return errors.New("无法确认 current 指向所选版本，请检查目标目录和连接")
	}
	return nil
}

// applyProxy 接收 ctx（任务上下文）、client（目标）、dep（部署配置）、emit（阶段日志）与 check（代理重载后的检查），返回代理或检查错误。
// 自定义适配器不提供现场恢复能力，失败后不推断旧站点已生效。默认适配器持有现场直至检查完成。
func (e *Engine) applyProxy(ctx context.Context, client sshkit.Target, dep *deploymodel.Deployment, emit func(string, string, ...any), check func() error) error {
	// 接收代理进度 msg（string），无返回值。保持原文，不作为格式字符串解释。
	log := func(msg string) { emit("caddy", "%s", msg) }
	if e.ApplyCaddy == nil {
		return caddy.ApplyChecked(ctx, client, dep, log, check)
	}
	if err := e.ApplyCaddy(client, dep, log); err != nil {
		return err
	}
	return check()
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
	// 若本来已经执行失败，保留首次失败阶段，落库异常另见流水。成功路径发生写入错误时补记登记阶段。
	if r.Recovery == nil {
		r.Recovery = &delivery.RecoveryReport{}
	}
	if r.Recovery.Failure == "" {
		r.Recovery.Failure = "record"
	}
	r.LogOutput += "[verify] 发布记录写入失败，请核对目标和实例指向\n"
	// 只补记本机证据和待核实提示，绝不改写实例版本。连接中断或流水已结束时保留两次错误供核对。
	fallback, second := e.Store.FinishRelease(r, *dep, nil)
	if fallback == nil {
		fallback = &r
	}
	return fallback, errors.Join(cause, writeErr, second)
}

// checkRollbackPointer 接收 client（目标连接）、dir 和 version（部署目录及版本名）、report（本次恢复记录）。
// 返回指向漂移或无法读取错误。每次复核先撤销之前的结论，防止激活期间被替换的版本仍显示已确认。
func checkRollbackPointer(client sshkit.Target, dir, version string, report *delivery.RecoveryReport) error {
	report.Pointer = "unverified"
	if err := verifyCurrent(client, dir, version); err != nil {
		return err
	}
	report.Pointer = "verified"
	return nil
}

// verifyRollbackHealth 接收 ctx（取消上下文）、client（目标连接）、dep（实例）、emit（日志回调）和 report（恢复记录）。
// 返回探活、取消或缺少可信观测的错误。人工和自动回滚采用同一规则，不会因启动命令退出成功就标记服务健康。
func (e *Engine) verifyRollbackHealth(ctx context.Context, client sshkit.Target, dep *deploymodel.Deployment, emit func(string, string, ...any), report *delivery.RecoveryReport) error {
	report.Health = "unverified"
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := e.runHealthCheck(ctx, client, dep, emit); err != nil {
		if ctx.Err() == nil && CanObserve(dep) {
			report.Health = "failed"
		}
		return fmt.Errorf("回滚后健康检查未通过: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if CanObserve(dep) {
		report.Health = "passed"
		return nil
	}
	// 静态站点没有常驻进程，允许仅验证目录指向。本机进程必须由控制器独立确认，其他服务需显式配置探活。
	report.Health = "disabled"
	switch dep.ProcessMode {
	case "static":
		return nil
	case "process":
		if e.ProcessCtrl == nil {
			return errors.New("缺少回滚后的进程状态")
		}
		status, _ := e.ProcessCtrl.ProcessStatus(ctx, dep)
		report.Health = "unverified"
		if err := ctx.Err(); err != nil {
			return err
		}
		if status == "running" {
			report.Health = "process_running"
			return nil
		}
		if status == "stopped" {
			report.Health = "process_stopped"
		}
		return errors.New("回滚后的进程未确认运行")
	default:
		return nil
	}
}
