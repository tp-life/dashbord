// 定时巡检是恢复决策的唯一入口。实例控制、发布受理和数据恢复窗口各自保留独立的否决权。
package deploy

import (
	"context"
	"time"

	"dashbord/modules/deploy/deployer"
	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/monitor"
)

// scheduledRecovery 仅保留一次定时扫描所需的不可变字段。相同实例重新授权后，旧扫描不得继续执行。
type scheduledRecovery struct {
	id      string
	entry   *recoveryEntry
	binding deployer.TargetBinding
}

// processRecovery 接收 ctx（当轮定时任务上下文）、summary（当轮巡检摘要，失败可空），无返回值。
// 先筛选内存许可，默认关闭时不增加查询和连接。读取失败或采样被覆盖时清空连续证据，绝不补做启动。
func (s *Server) processRecovery(ctx context.Context, summary *monitor.InspectSummary) {
	b := &s.recovery
	b.mu.Lock()
	var jobs []scheduledRecovery
	now := time.Now()
	for id, e := range b.entries {
		if e.permit.Active(now) && e.done == nil {
			jobs = append(jobs, scheduledRecovery{id, e, e.binding})
		} else if e.done == nil && !now.Before(e.deadline) && e.permit.State == "" {
			delete(b.entries, id)
		}
	}
	b.mu.Unlock()
	if len(jobs) == 0 {
		return
	}
	var signals map[string]delivery.RuntimeSignal
	if summary != nil && ctx.Err() == nil {
		if result, err := s.Store.RuntimeSignals(ctx, summary.Deployments, now); err == nil {
			signals = result
		}
	}
	for _, job := range jobs {
		sample := signals[job.id]
		if ctx.Err() != nil || summary == nil || sample.CheckedAt == nil || !sample.CheckedAt.Equal(summary.Sampled[job.id]) {
			sample = delivery.RuntimeSignal{StoppedAt: sample.StoppedAt}
		}
		// 归档、环境调整、目标变更和权限缺失均撤销运行意图。主机临时离线只中断取证。
		var target recoveryTarget
		var err error
		if ctx.Err() == nil {
			target, err = s.recoveryTarget(job.id)
			if err == nil && !target.online(time.Now()) {
				sample = delivery.RuntimeSignal{StoppedAt: sample.StoppedAt}
			}
		}
		b.mu.Lock()
		e := b.entries[job.id]
		if e != job.entry || e.done != nil || !e.permit.Active(time.Now()) {
			b.mu.Unlock()
			continue
		}
		if err != nil || target.dep != nil && job.binding != target.binding {
			e.permit.Revoke()
			b.mu.Unlock()
			continue
		}
		ready := e.permit.Observe(time.Now(), sample)
		if ready {
			// 从此处起人工操作会先撤权，再等待本次执行收尾。锁只保护登记，不覆盖实际连接。
			e.done = make(chan struct{})
		}
		b.mu.Unlock()
		if ready {
			s.recoverOne(ctx, job, target, sample)
		}
	}
}

// recoverOne 接收 ctx（定时上下文）、job（许可快照）、target（已核实目标）及 sample（当轮失败证据），无返回值。
// 先占用恢复窗口和发布执行权，任一冲突均丢弃本轮证据。网络执行设独立上限，超时只记录结果不明。
func (s *Server) recoverOne(ctx context.Context, job scheduledRecovery, target recoveryTarget, sample delivery.RuntimeSignal) {
	b := &s.recovery
	claimed, running := false, false
	// 无参收尾，无返回值和错误。所有退出分支都必须唤醒等待的手动停服，且不能覆盖维护或撤权。
	defer func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		e := job.entry
		if claimed {
			e.permit.Finish(running)
		} else if e.permit.State == "suspect" {
			e.permit.Observe(time.Now(), delivery.RuntimeSignal{})
		}
		close(e.done)
		e.done = nil
	}()
	if target.dep == nil || s.DeployTasks == nil || ctx.Err() != nil {
		return
	}
	finish, err := s.Store.BeginDeploymentOperation()
	if err != nil {
		return
	}
	defer finish()
	release, err := s.DeployTasks.ReserveRecovery(job.id)
	if err != nil {
		return
	}
	defer release()
	run, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	// 无参复核返回是否允许发送一次启动命令，无错误。慢连接期间发生的手动检查、停服和目标变化全部优先。
	claim := func() bool {
		current, err := s.recoveryTarget(job.id)
		if err != nil || current.binding != job.binding {
			// 连接期间发生改绑或凭据轮换时，拒绝本轮并终止旧许可，不能等配置改回后自动续用。
			b.mu.Lock()
			if b.entries[job.id] == job.entry {
				job.entry.permit.Revoke()
			}
			b.mu.Unlock()
			return false
		}
		signals, err := s.Store.RuntimeSignals(run, []deploymodel.Deployment{*current.dep}, time.Now())
		latest := signals[job.id]
		b.mu.Lock()
		defer b.mu.Unlock()
		if err != nil || b.entries[job.id] != job.entry {
			return false
		}
		// 手动采样只能否决启动。即使最新状态重新变为故障，也必须保留期间已观察到的停服。
		job.entry.permit.CheckStop(latest)
		if run.Err() != nil || b.controls[target.unit] != 0 || !current.online(time.Now()) ||
			latest.CheckedAt == nil || !latest.CheckedAt.Equal(*sample.CheckedAt) || !latest.InterruptedAt.Equal(sample.InterruptedAt) ||
			latest.Status != "failed" || !latest.Reachable || latest.Pointer != "matched" || latest.UnitState != "enabled" {
			return false
		}
		claimed = job.entry.permit.Claim(time.Now())
		return claimed
	}
	running = monitor.RecoverSystemd(run, s.Store, target.host, target.dep, claim, deployer.InspectHealth)
}
