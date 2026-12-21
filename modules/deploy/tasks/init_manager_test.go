package tasks_test

import (
	"context"
	"github.com/tp-life/dashbord/modules/hostkit/model"
	"path/filepath"
	"testing"
	"time"

	"github.com/tp-life/dashbord/modules/deploy/deploytest"
	"github.com/tp-life/dashbord/modules/deploy/tasks"
	"github.com/tp-life/dashbord/pkg/workbench/crypto"
)

func openTestStore(t *testing.T) (*deploytest.Records, *model.Host) {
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

	h, err := st.CreateHost(model.HostInput{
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
	mgr.SetRunner(func(ctx context.Context, h *model.Host, scripts []model.InitScript, custom string, emit func(string)) error {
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

	mgr.SetRunner(func(ctx context.Context, h *model.Host, scripts []model.InitScript, custom string, emit func(string)) error {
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
	snap, err := mgr.StartJob(host.ID, "Headscale 安装", func(ctx context.Context, h *model.Host, emit func(string)) error {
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
	if _, err := mgr.StartJob(host.ID, "again", func(context.Context, *model.Host, func(string)) error { return nil }); err == nil {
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
