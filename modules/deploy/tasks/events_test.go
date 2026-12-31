// 部署初始化任务的事件测试验证生命周期、进度节流和错误通知。
package tasks_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/tp-life/workbench/events"

	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/deploy/tasks"
)

// recorder 通过互斥锁保护回调与测试协程共享的事件记录。
type recorder struct {
	mu       sync.Mutex
	evs      []events.Event
	finished chan struct{}
}

// tap 接收 ev（events.Event）并记录事件，无返回值或错误。先保存再唤醒测试，
// 结束事件可能早于 Start 返回，通知采用非阻塞投递以免卡住初始化协程。
func (r *recorder) tap(ev events.Event) {
	r.mu.Lock()
	r.evs = append(r.evs, ev)
	r.mu.Unlock()
	if ev.Type == events.TypeTaskFinished {
		select {
		case r.finished <- struct{}{}:
		default:
		}
	}
}

// types 无参数，返回按接收顺序复制的事件类型切片，不返回错误。
func (r *recorder) types() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.evs))
	for i, e := range r.evs {
		out[i] = e.Type
	}
	return out
}

// TestInitTaskPublishesLifecycle 使用 t（*testing.T）验证初始化失败时的事件内容与顺序。
// 无返回值，任务未启动、通知超时、进度过多或错误信息丢失时终止测试。
func TestInitTaskPublishesLifecycle(t *testing.T) {
	st, host := openTestStore(t)
	bus := events.New()
	rec := &recorder{finished: make(chan struct{}, 1)}
	bus.Tap(rec.tap)
	mgr := tasks.NewInitManager(st)
	mgr.Events = bus
	// 模拟执行器仅使用 emit（func(string)）密集输出日志，忽略上下文、主机、脚本及附加参数。
	// 固定返回 exit 1 错误，验证进度节流不会吞掉最终失败事件。
	mgr.SetRunner(func(ctx context.Context, h *deploymodel.Host, _ []deploymodel.InitScript, _ string, emit func(string)) error {
		for i := 0; i < 50; i++ {
			emit("line")
		}
		return errors.New("exit 1")
	})
	created, err := mgr.Start([]string{host.ID}, []string{"builtin-base-tools"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(created) != 1 {
		t.Fatalf("预期启动一个初始化任务，实际为 %d", len(created))
	}
	// 状态更新和事件发布分两步完成，只有接收到结束事件才能安全核对整段记录。
	select {
	case <-rec.finished:
	case <-time.After(3 * time.Second):
		t.Fatalf("等待任务 %s 结束事件超时，已收到 %v", created[0].ID, rec.types())
	}
	types := rec.types()
	if len(types) < 2 || types[0] != events.TypeTaskStarted || types[len(types)-1] != events.TypeTaskFinished {
		t.Fatalf("types = %v", types)
	}
	if len(types) > 5 {
		t.Fatalf("progress not throttled: %d events", len(types))
	}
	rec.mu.Lock()
	last := rec.evs[len(rec.evs)-1]
	rec.mu.Unlock()
	info, ok := last.Payload.(events.Task)
	if !ok || info.ID != created[0].ID || last.Severity != events.SeverityError || info.Kind != "init" || info.Message != "exit 1" || info.Link == nil || info.Link.Tab != "init" || info.FinishedAt == nil {
		t.Fatalf("finished = %+v / %+v", last, info)
	}
}
