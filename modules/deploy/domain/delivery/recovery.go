// 有限恢复只消费当前执行设备的明确授权和定时巡检证据。零值关闭，进程重启不继承权限。
package delivery

import "time"

// Recovery 描述单次限时运行意图。预算覆盖整次授权，短暂恢复运行不能刷新预算。
// 授权、维护窗和采样序列仅存在于进程中，不进入配置、同步载荷或备份。
type Recovery struct {
	Expires    time.Time `json:"expires"`
	PauseUntil time.Time `json:"pause_until"`
	RetryAfter time.Time `json:"retry_after"`
	Attempts   int       `json:"attempts"`
	Failures   int       `json:"failures"`
	State      string    `json:"state"`
	granted    time.Time
	last       time.Time
	interval   time.Duration
}

// AuthorizeRecovery 接收 now（本机时间）、interval（定时周期）、duration（许可时长）和 desired（明确期望运行）。
// 返回新许可和是否成功，无错误。未确认、未巡检或任意扩长授权都按关闭处理。
func AuthorizeRecovery(now time.Time, interval, duration time.Duration, desired bool) (Recovery, bool) {
	if !desired || now.IsZero() || interval < time.Minute || duration != 30*time.Minute && duration != 2*time.Hour && duration != 8*time.Hour {
		return Recovery{}, false
	}
	return Recovery{State: "watching", Expires: now.Add(duration), granted: now, last: now, interval: interval}, true
}

// Active 接收 now（当前时间），返回是否仍有运行意图，无错误。到期、回拨与人工接管均不能自动续期。
func (r Recovery) Active(now time.Time) bool {
	return !now.Before(r.last) && now.Before(r.Expires) && r.State != "" && r.State != "manual"
}

// Pause 接收 now（本机时间），返回是否进入半小时维护，无错误。维护不延长授权，结束后重新取证。
func (r *Recovery) Pause(now time.Time) bool {
	if !r.Active(now) {
		return false
	}
	if r.Attempts >= 3 {
		r.State = "manual"
		return true
	}
	r.PauseUntil = now.Add(30 * time.Minute)
	r.last, r.Failures, r.State = now, 0, "maintenance"
	return true
}

// Revoke 无参数、返回值或错误。保留本次许可已用预算便于人工核对，不让迟到的启动结果恢复旧许可。
func (r *Recovery) Revoke() {
	if r.State != "" {
		r.State, r.Failures = "manual", 0
	}
}

// CheckStop 接收 sample（RuntimeSignal，当前设备最近的运行证据），无返回值和错误。
// 对比授权时刻，避免维护或缺失一轮采样推进计数时间后掩盖停服。授权前的旧记录不影响新许可。
func (r *Recovery) CheckStop(sample RuntimeSignal) {
	if sample.StoppedAt.After(r.granted) || sample.CheckedAt != nil && sample.CheckedAt.After(r.granted) &&
		sample.Reachable && (sample.Status == "stopped" || sample.UnitState == "disabled") {
		r.Revoke()
	}
}

// Observe 接收 now（time.Time，本机时间）和 sample（RuntimeSignal，本轮定时证据），返回是否需要连接复核，无错误。
// 只计两个独立周期的明确故障。错过整轮、离线、版本指向未知和冷却期间的失败都不能拼接使用。
func (r *Recovery) Observe(now time.Time, sample RuntimeSignal) bool {
	r.CheckStop(sample)
	if !r.Active(now) || r.State == "starting" {
		return false
	}
	// 维护期间离线或缺少样本也保留维护提示。窗口结束前的采样不能累计，明确停服仍优先撤权。
	if now.Before(r.PauseUntil) {
		r.State, r.Failures = "maintenance", 0
		return false
	}
	// 两次定时巡检之间也可能有单独的主机巡检。即使主机现在已经在线，断线或重启之前的失败也不能凑数。
	if sample.InterruptedAt.After(r.last) {
		r.Failures, r.State = 0, "unknown"
		if sample.InterruptedAt.After(now) {
			return false
		}
		r.last = sample.InterruptedAt
		// 故障后首次恢复运行的采样本身也是中断边界，可以结束故障提示，但不能贡献新的故障次数。
		if sample.CheckedAt != nil && sample.CheckedAt.Equal(r.last) && sample.Reachable && sample.Status == "running" &&
			sample.UnitState == "enabled" && sample.Pointer == "matched" && RecentInspection(now, r.last) {
			r.State = "watching"
		}
	}
	if sample.CheckedAt != nil && !sample.CheckedAt.After(r.last) {
		return false
	}
	if sample.CheckedAt == nil || !RecentInspection(now, *sample.CheckedAt) || !sample.Reachable || sample.UnitState != "enabled" {
		// 已明确中断的轮次同时推进时间边界，避免迟到的旧失败样本在恢复在线后被重新计数。
		r.last = now
		r.Failures, r.State = 0, "unknown"
		return false
	}
	at := *sample.CheckedAt
	gap := at.Sub(r.last)
	// 过密的重复失败不能把上一次有效采样的时间向后推，更不能延长可发送命令的窗口。
	if sample.Status == "failed" && sample.Pointer == "matched" && r.Failures > 0 && gap < r.interval/2 {
		return false
	}
	r.last = at
	if sample.Pointer != "matched" {
		r.State, r.Failures = "unknown", 0
		return false
	}
	if at.Before(r.PauseUntil) {
		r.State, r.Failures = "maintenance", 0
		return false
	}
	if sample.Status == "running" {
		r.State, r.Failures = "watching", 0
		return false
	}
	if sample.Status != "failed" {
		r.State, r.Failures = "unknown", 0
		return false
	}
	if at.Before(r.RetryAfter) {
		r.State, r.Failures = "cooldown", 0
		return false
	}
	// 允许同一批主机先后完成带来的调度偏差，间隔过短的重复事件不能凑齐条件。
	if gap > r.interval+50*time.Second {
		r.Failures = 0
	}
	r.Failures++
	r.State = "suspect"
	return r.Failures >= 2
}

// Claim 接收 now（命令发送前时间），返回是否成功占用一次预算，无错误。
// 调用方在复核目标与失败状态后串行调用。发出命令即消耗预算，即使连接中断也不能立即重放。
func (r *Recovery) Claim(now time.Time) bool {
	if !r.Active(now) || r.State != "suspect" || r.Failures < 2 || !RecentInspection(now, r.last) || r.Attempts >= 3 || now.Before(r.PauseUntil) || now.Before(r.RetryAfter) {
		return false
	}
	r.State, r.Failures = "starting", 0
	r.Attempts++
	r.RetryAfter = now.Add((2 * time.Minute) << (r.Attempts - 1))
	return true
}

// Finish 接收 running（bool，是否复核到运行），无返回值和错误。第三次无论结果如何均交回人工。
// 在途撤权或维护优先，迟到的执行结果无权恢复旧许可。
func (r *Recovery) Finish(running bool) {
	if r.State != "starting" {
		return
	}
	switch {
	case r.Attempts >= 3:
		r.State = "manual"
	case running:
		r.State = "watching"
	default:
		r.State = "cooldown"
	}
}
