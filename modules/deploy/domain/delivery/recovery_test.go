// 恢复决策采用固定时间序列，不依赖真实时钟等待、网络连接或后台任务。
package delivery

import (
	"testing"
	"time"
)

// failureAt 接收 at（故障采样时间），返回主机可达且版本一致的失败证据，无错误。
func failureAt(at time.Time) RuntimeSignal {
	return RuntimeSignal{CheckedAt: &at, Reachable: true, Status: "failed", Pointer: "matched", UnitState: "enabled"}
}

// TestRecoveryInhibitors 接收 t（测试上下文），无返回值。未明确授权、误用旧采样或在禁止条件下取得预算时失败。
func TestRecoveryInhibitors(t *testing.T) {
	start := time.Unix(100000, 0)
	if _, ok := AuthorizeRecovery(start, time.Minute, 2*time.Hour, false); ok {
		t.Fatal("没有明确运行意图")
	}
	var off Recovery
	if off.Observe(start, failureAt(start)) || off.Claim(start) {
		t.Fatal("零值许可产生自动动作")
	}
	first, second := start.Add(time.Minute), start.Add(2*time.Minute)
	for _, bad := range []RuntimeSignal{
		{}, {CheckedAt: &second, Reachable: true, Status: "failed", Pointer: "matched"}, {CheckedAt: &second, Status: "failed", Pointer: "matched", UnitState: "enabled"},
		{CheckedAt: &second, Status: "unknown", Reachable: true, Pointer: "matched"},
		{CheckedAt: &second, Status: "failed", Reachable: true, Pointer: "drift", UnitState: "enabled"},
		{CheckedAt: &second, Status: "running", Reachable: true, Pointer: "matched", UnitState: "enabled", Health: "failed"},
	} {
		r, _ := AuthorizeRecovery(start, time.Minute, 2*time.Hour, true)
		if r.Observe(first, failureAt(first)) || r.Observe(second, failureAt(first)) || r.Observe(second, bad) || r.Claim(second) || r.Failures != 0 {
			t.Fatal("无效证据未打断连续失败", bad, r)
		}
	}
	r, _ := AuthorizeRecovery(start, time.Minute, 2*time.Hour, true)
	r.Observe(first, failureAt(first))
	if !r.Pause(first) || r.Observe(second, failureAt(second)) || r.Claim(second) {
		t.Fatal("维护中仍可执行")
	}
	after := r.PauseUntil
	if r.Observe(after, failureAt(after)) {
		t.Fatal("维护沿用了旧失败")
	}
	stop := failureAt(after.Add(time.Minute))
	stop.Status = "stopped"
	if r.Observe(*stop.CheckedAt, stop) || r.Active(*stop.CheckedAt) {
		t.Fatal("停止没有撤权")
	}
}

// TestRecoveryAfterHostInterruption 接收 t（*testing.T），无返回值。离线前后各一次故障不得触发启动，迟到样本不能补足次数。
func TestRecoveryAfterHostInterruption(t *testing.T) {
	start := time.Unix(100000, 0)
	r, _ := AuthorizeRecovery(start, time.Minute, 2*time.Hour, true)
	first := start.Add(time.Minute)
	r.Observe(first, failureAt(first))
	cutoff := first.Add(30 * time.Second)
	second := first.Add(time.Minute)
	sample := failureAt(second)
	sample.InterruptedAt = cutoff
	if r.Observe(second, sample) || r.Claim(second) || r.Failures != 1 {
		t.Fatal("离线前的故障被累计", r)
	}
	if r.Observe(second, failureAt(first)) || r.Failures != 1 {
		t.Fatal("晚到样本改变了计数", r)
	}
	third := second.Add(time.Minute)
	sample = failureAt(third)
	sample.InterruptedAt = cutoff
	if !r.Observe(third, sample) || !r.Claim(third) || r.Attempts != 1 {
		t.Fatal("重新上线后的两次独立故障无法使用许可", r)
	}
}

// TestRecoveryBudget 接收 t（测试上下文），无返回值。重复占用、提前重试、超过次数或过期后执行时失败。
func TestRecoveryBudget(t *testing.T) {
	start := time.Unix(100000, 0)
	r, _ := AuthorizeRecovery(start, time.Minute, 2*time.Hour, true)
	if r.Active(start.Add(-time.Second)) || r.Active(r.Expires) {
		t.Fatal("允许回拨或过期")
	}
	at := start.Add(time.Minute)
	for n := 1; n <= 3; n++ {
		if r.Observe(at, failureAt(at)) {
			t.Fatal("单轮失败触发")
		}
		at = at.Add(time.Minute)
		if !r.Observe(at, failureAt(at)) || !r.Claim(at) || r.Claim(at) || r.Attempts != n {
			t.Fatal("预算占用错误", r)
		}
		r.Finish(false)
		if r.RetryAfter.Sub(at) != (2*time.Minute)<<(n-1) {
			t.Fatal("退避窗口错误")
		}
		at = at.Add(time.Minute)
		if r.Observe(at, failureAt(at)) || r.Failures != 0 {
			t.Fatal("冷却期间继续累计")
		}
		at = r.RetryAfter
	}
	if r.State != "manual" || r.Active(at) || r.Claim(at) {
		t.Fatal("耗尽预算后继续执行")
	}
}

// TestRecoveryInterveningInspection 接收 t（*testing.T，断言上下文），无返回值。
// 用连续三次采样模拟定时、手动、定时的覆盖顺序。中间证据遗失、旧停服影响新授权或维护状态被抹除时失败。
func TestRecoveryInterveningInspection(t *testing.T) {
	start := time.Unix(100000, 0)
	first, mid, last := start.Add(time.Minute), start.Add(90*time.Second), start.Add(2*time.Minute)
	for _, tc := range []struct {
		status, unit string
		revoke       bool
	}{
		{"running", "enabled", false}, {"unknown", "enabled", false}, {"failed", "", false},
		{"stopped", "enabled", true}, {"running", "disabled", true},
	} {
		r, _ := AuthorizeRecovery(start, time.Minute, 2*time.Hour, true)
		fault := Inspection{Started: first, Status: "failed", Pointer: "matched", Reachable: true, UnitState: "enabled"}
		r.Observe(first, fault.Signal(first))
		manual, _ := MergeInspection(fault, Inspection{Started: mid, Status: tc.status, UnitState: tc.unit, Reachable: true, Pointer: "matched"})
		fault.Started = last
		latest, _ := MergeInspection(manual, fault)
		if r.Observe(last, latest.Signal(last)) || r.Claim(last) || r.Active(last) == tc.revoke {
			t.Fatal("手动采样没有阻止启动或撤权错误", tc, r)
		}
		if !tc.revoke && r.Failures != 1 {
			t.Fatal("中断后没有从首次故障重新计数", tc, r)
		}
		if tc.revoke {
			// 维护开始时间晚于停服采样，旧的停服事实仍要撤销本次许可。
			paused, _ := AuthorizeRecovery(start, time.Minute, 2*time.Hour, true)
			paused.Pause(mid.Add(time.Second))
			paused.Observe(last, RuntimeSignal{})
			if paused.State != "maintenance" {
				t.Fatal("缺失采样覆盖了维护状态")
			}
			paused.Observe(last, latest.Signal(last))
			if paused.Active(last) {
				t.Fatal("维护期间旧授权仍然有效")
			}
			fresh, _ := AuthorizeRecovery(last, time.Minute, 2*time.Hour, true)
			fresh.CheckStop(latest.Signal(last))
			if !fresh.Active(last) {
				t.Fatal("授权前的旧记录撤销了新许可")
			}
		}
	}
}
