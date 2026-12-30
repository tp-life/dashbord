// 调度样本只注入内存执行结果，无需连接主机或等待实际观察时间。
package tasks

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"dashbord/modules/deploy/domain/delivery"
)

// TestWaveStopsAfterFirstFault 接收 t（*testing.T），无返回值。任一首批异常都必须等同批结束并阻止下一批。
func TestWaveStopsAfterFirstFault(t *testing.T) {
	plan, err := delivery.PlanWaves([]string{"a", "b", "c"}, "rolling", delivery.Rollout{MaxUnavailable: 2})
	if err != nil {
		t.Fatal(err)
	}
	for _, fault := range []string{"failed", "unverified"} {
		states := map[string]string{}
		var mu sync.Mutex
		// 记录 id、状态和提示（string），无返回值。回调可由同批多个协程同时调用，必须保护共享映射。
		report := func(id, state, _ string) { mu.Lock(); defer mu.Unlock(); states[id] = state }
		// 接收实例标识，返回首台异常和同批正常结果。后续实例一旦被调度即失败。
		run := func(id string) waveResult {
			if id == "a" {
				return waveResult{status: fault}
			}
			if id == "c" {
				t.Error("异常后继续发布")
			}
			return waveResult{status: "success"}
		}
		status, _ := runWaves(t.Context(), plan, run, report, nil)
		if status != "error" || states["a"] != fault || states["b"] != "success" || states["c"] != "skipped" {
			t.Fatalf("批次状态错误 %s %v", status, states)
		}
	}
}

// TestCanaryCancellation 接收 t（*testing.T），无返回值。观察中取消后只标首发实例待核实。
func TestCanaryCancellation(t *testing.T) {
	plan, err := delivery.PlanWaves([]string{"a", "b"}, "canary", delivery.Rollout{CanaryID: "b", ObserveSeconds: 5})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	states := map[string]string{}
	// 首批固定一个成员，回调按先后顺序写入状态，批次间等待保证无需额外加锁。
	report := func(id, state, _ string) { states[id] = state }
	// 接收首发标识并模拟观察中断，返回待核实状态，不执行真实交付。
	run := func(id string) waveResult {
		if id != "b" {
			t.Error("首发目标错误")
		}
		cancel()
		return waveResult{status: "unverified"}
	}
	status, _ := runWaves(ctx, plan, run, report, nil)
	if status != "cancelled" || states["b"] != "unverified" || states["a"] != "skipped" {
		t.Fatalf("取消结果错误 %s %v", status, states)
	}
}

// TestStopOnChangedRun 接收 t（*testing.T，测试上下文），无返回值。首次复核失败后保留首批结果，禁止后续执行与重复核对。
func TestStopOnChangedRun(t *testing.T) {
	plan, err := delivery.PlanWaves([]string{"a", "b", "c"}, "serial", delivery.Rollout{MaxUnavailable: 1})
	if err != nil {
		t.Fatal(err)
	}
	checks := 0
	states := map[string]string{}
	// 接收批次下标和实例列表，首批沿用刚确认的运行，第二批模拟平台证据失效并返回错误。
	recheck := func(index int, _ []string) error {
		if index == 0 {
			return nil
		}
		checks++
		return delivery.ErrRunEvidence
	}
	// id 为被调度实例，返回模拟成功。若第二或第三批被执行，最终状态断言失败。
	run := func(id string) waveResult { return waveResult{"success", id} }
	// 接收实例、状态与说明字符串，无返回值。每批一台，上一批的报告全部结束后才能启动下一批。
	report := func(id, state, _ string) { states[id] = state }
	status, _ := runWaves(t.Context(), plan, run, report, recheck)
	if status != "error" || checks != 1 || states["a"] != "success" || states["b"] != "skipped" || states["c"] != "skipped" {
		t.Fatal(status, checks, states)
	}
}

// TestWaveChecksWholeGroupBeforeStarting 接收 t（*testing.T），无返回值。首批任一目标失效时全批和后续成员只允许各登记一次未开始。
func TestWaveChecksWholeGroupBeforeStarting(t *testing.T) {
	plan, err := delivery.PlanWaves([]string{"a", "b", "c"}, "rolling", delivery.Rollout{MaxUnavailable: 2})
	if err != nil {
		t.Fatal(err)
	}
	// 接收批次下标与成员列表，检查完整首批后返回模拟的含私有内容错误。
	recheck := func(index int, ids []string) error {
		if index != 0 || !slices.Equal(ids, []string{"a", "b"}) {
			t.Fatalf("错误批次 %d %v", index, ids)
		}
		return errors.New("private")
	}
	// 接收目标标识，返回失败结果。进入此回调即表示错误地启动了发布。
	run := func(id string) waveResult {
		t.Error("意外调用执行器", id)
		return waveResult{status: "failed"}
	}
	var mu sync.Mutex
	var skipped []string
	// 接收目标、状态和消息字符串，无返回值。即便回归导致并行启动，也要安全记录所有错误状态。
	report := func(id, state, message string) {
		mu.Lock()
		defer mu.Unlock()
		if state != "skipped" || strings.Contains(message, "private") {
			t.Error(id, state, message)
		}
		skipped = append(skipped, id)
	}
	status, summary := runWaves(t.Context(), plan, run, report, recheck)
	if status != "error" || strings.Contains(summary, "private") || !slices.Equal(skipped, []string{"a", "b", "c"}) {
		t.Fatal(status, summary, skipped)
	}
}

// TestWaveFinalReports 接收 t（*testing.T），无返回值。未启动和异常返回只能发出一条可信终态，后续实例不得运行。
func TestWaveFinalReports(t *testing.T) {
	plan, err := delivery.PlanWaves([]string{"a", "b"}, "serial", delivery.Rollout{})
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []struct{ result, want string }{{"skipped", "skipped"}, {"invalid", "unverified"}} {
		var events []string
		// 接收 id（string，首发实例），返回模拟的取消或未知结果。调度第二台即为失败。
		run := func(id string) waveResult {
			if id != "a" {
				t.Error("未核实首批结果就继续发布")
			}
			return waveResult{status: scenario.result}
		}
		// 接收 id、status 和说明（string），无返回值或错误。串行执行按顺序记录每次通知。
		report := func(id, status, _ string) { events = append(events, id+"/"+status) }
		status, _ := runWaves(t.Context(), plan, run, report, nil)
		if status != "error" || !slices.Equal(events, []string{"a/running", "a/" + scenario.want, "b/skipped"}) {
			t.Fatal("终态重复或未按预期停止", status, events)
		}
	}
}
