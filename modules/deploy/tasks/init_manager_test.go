package tasks_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/tp-life/workbench/crypto"

	"dashbord/modules/deploy/deploytest"
	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/deploy/tasks"
)

func openTestStore(t *testing.T) (*deploytest.Records, *deploymodel.Host) {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := deploytest.OpenE(t, filepath.Join(dir, "test.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	h, err := st.CreateHost(deploymodel.HostInput{
		Name:     "HK-test",
		Host:     "1.2.3.4",
		Port:     22,
		Username: "ubuntu",
		AuthType: "password",
		Password: "secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	return st, h
}

func TestInitManagerContinuesAfterUnsubscribe(t *testing.T) {
	st, host := openTestStore(t)
	mgr := tasks.NewInitManager(st)

	proceed := make(chan struct{})
	mgr.SetRunner(func(ctx context.Context, h *deploymodel.Host, scripts []deploymodel.InitScript, custom string, emit func(string)) error {
		emit("step-1")
		select {
		case <-proceed:
		case <-ctx.Done():
			return ctx.Err()
		}
		emit("step-2")
		return nil
	})

	created, err := mgr.Start([]string{host.ID}, []string{"builtin-base-tools"}, "")
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if len(created) != 1 || created[0].Status != "running" {
		t.Fatalf("unexpected created tasks: %+v", created)
	}
	taskID := created[0].ID

	// Simulate frontend subscribing then navigating away (unsubscribing)
	_, _, unsub, err := mgr.Subscribe(taskID)
	if err != nil {
		t.Fatal(err)
	}
	unsub()

	// Task must still complete even after all subscribers disconnected
	close(proceed)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snap, err := mgr.Get(taskID, true)
		if err != nil {
			t.Fatal(err)
		}
		if snap.Status == "success" {
			foundStep2 := false
			for _, l := range snap.Logs {
				if l.Message == "step-2" {
					foundStep2 = true
				}
			}
			if !foundStep2 {
				t.Fatalf("expected step-2 in preserved logs, got %+v", snap.Logs)
			}
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("background init task did not finish after subscriber disconnected")
}

func TestInitManagerExplicitCancel(t *testing.T) {
	st, host := openTestStore(t)
	mgr := tasks.NewInitManager(st)

	mgr.SetRunner(func(ctx context.Context, h *deploymodel.Host, scripts []deploymodel.InitScript, custom string, emit func(string)) error {
		<-ctx.Done()
		return ctx.Err()
	})

	created, err := mgr.Start([]string{host.ID}, []string{"builtin-base-tools"}, "")
	if err != nil {
		t.Fatal(err)
	}
	taskID := created[0].ID

	if _, err := mgr.Cancel(taskID); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snap, err := mgr.Get(taskID, false)
		if err != nil {
			t.Fatal(err)
		}
		if snap.Status == "cancelled" {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("expected task status to become cancelled")
}

func TestInitManagerStartJobRejectsBusyHostAndFinishes(t *testing.T) {
	st, host := openTestStore(t)
	mgr := tasks.NewInitManager(st)

	release := make(chan struct{})
	snap, err := mgr.StartJob(host.ID, "Headscale 安装", func(ctx context.Context, h *deploymodel.Host, emit func(string)) error {
		emit("installing " + h.Name)
		<-release
		return nil
	})
	if err != nil {
		t.Fatalf("StartJob failed: %v", err)
	}
	if len(snap.ScriptNames) != 1 || snap.ScriptNames[0] != "Headscale 安装" {
		t.Fatalf("unexpected names: %v", snap.ScriptNames)
	}
	if _, err := mgr.StartJob(host.ID, "again", func(context.Context, *deploymodel.Host, func(string)) error { return nil }); err == nil {
		t.Fatal("expected busy-host error for a second concurrent job")
	}
	close(release)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := mgr.Get(snap.ID, true)
		if got != nil && got.Status == "success" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("job did not finish with success")
}

// TestInitManagerConcurrentHostSubmission 用 t（测试上下文）检查单项和批量入口共享同一主机互斥，无返回值。
// 通过通道让已接收的任务保持运行，避免依赖调度时间。重复接收、遗漏或批量部分启动都会使测试失败。
func TestInitManagerConcurrentHostSubmission(t *testing.T) {
	st, h := openTestStore(t)
	mgr := tasks.NewInitManager(st)
	release := make(chan struct{})
	defer close(release)
	// 回调接收任务上下文、主机和日志出口，测试期间只等待释放，不执行远端操作，返回成功。
	job := func(context.Context, *deploymodel.Host, func(string)) error { <-release; return nil }
	// 批量回调忽略脚本列表和自定义文本，同样等待释放，返回成功。
	mgr.SetRunner(func(context.Context, *deploymodel.Host, []deploymodel.InitScript, string, func(string)) error {
		<-release
		return nil
	})
	const workers = 24
	start := make(chan struct{})
	results := make(chan error, workers)
	for i := 0; i < workers; i++ {
		// 接收 batch（布尔值）选择入口，无返回值。每个协程向有界通道报告一次提交错误或成功。
		go func(batch bool) {
			<-start
			var err error
			if batch {
				_, err = mgr.Start([]string{h.ID}, nil, "true")
			} else {
				_, err = mgr.StartJob(h.ID, "安装", job)
			}
			results <- err
		}(i%2 == 0)
	}
	close(start)
	accepted := 0
	for i := 0; i < workers; i++ {
		if <-results == nil {
			accepted++
		}
	}
	if accepted != 1 {
		t.Fatalf("同一主机接收了 %d 个任务", accepted)
	}
	other, err := st.CreateHost(deploymodel.HostInput{Name: "other", Host: "192.0.2.1", Port: 22, Username: "tester", AuthType: "password", Password: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = mgr.Start([]string{other.ID, h.ID}, nil, "true"); err == nil || len(mgr.List(false)) != 1 {
		t.Fatal("包含忙碌主机的批次不应启动部分任务")
	}
	if _, err = mgr.StartJob(other.ID, "独立任务", job); err != nil {
		t.Fatal(err)
	}
}
