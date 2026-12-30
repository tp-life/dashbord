// 在共享临时目录模拟两设备的逐步回执。脚本不连接真实机器，不运行部署、配置和代理操作。
package targetguard

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/google/uuid"
)

// TestReadDeliverySteps 接收 t（*testing.T，测试上下文），无返回值。每条成功路径必须按序确认，不能提前报告当前步骤完成。
func TestReadDeliverySteps(t *testing.T) {
	for _, steps := range [][]Step{
		{Prepare, Configure, Hook, Switch, Activate, Proxy, Record},
		{Prepare, Configure, Activate, Verify, Record},
		{Configure, Switch, Activate, Verify, Record},
	} {
		first := &simulatedHost{root: t.TempDir()}
		second := &simulatedHost{root: first.root}
		id := uuid.NewString()
		ctx := WithRequest(t.Context(), id)
		owner, err := Acquire(ctx, first, "instance", true)
		if err != nil {
			t.Fatal(err)
		}
		for i, step := range steps {
			if err := owner.Enter(ctx, step); err != nil {
				t.Fatal(step, err)
			}
			// 只有原持有者可在尚未开始业务写入时确认首步，借用其他任务号或推进后再次申请均应失败。
			if step == Prepare {
				if owner.ConfirmPrepared(ctx, "instance", uuid.NewString()) == nil || owner.ConfirmPrepared(ctx, "instance", id) != nil {
					t.Fatal("首步占用与任务号不一致")
				}
			} else if owner.ConfirmPrepared(ctx, "instance", id) == nil {
				t.Fatal("重复使用首步许可")
			}
			current, err := ReadReceipt(ctx, second, "instance", id)
			if err != nil || current.Status != "accepted" || len(current.Steps) != i+1 || current.Steps[i].Completed {
				t.Fatal("当前步骤被提前确认", current, err)
			}
		}
		if err := owner.Finish("success"); err != nil {
			t.Fatal(err)
		}
		final, err := ReadReceipt(ctx, second, "instance", id)
		if err != nil || final.Status != "success" || len(final.Steps) != len(steps) {
			t.Fatal(final, err)
		}
		for i, item := range final.Steps {
			if item.Step != steps[i] || !item.Completed {
				t.Fatal(final)
			}
		}
		if _, err := ReadReceipt(ctx, second, "other", id); err == nil {
			t.Fatal("其他实例读取到同号任务")
		}
	}
}

// TestLostStepReply 接收 t（*testing.T，测试上下文），无返回值。模拟登记落盘后丢失应答，禁止重发和补偿。
func TestLostStepReply(t *testing.T) {
	client := &simulatedHost{root: t.TempDir()}
	id := uuid.NewString()
	ctx := WithRequest(t.Context(), id)
	claim, err := Acquire(ctx, client, "instance", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := claim.Enter(ctx, Prepare); err != nil {
		t.Fatal(err)
	}
	client.drop = true
	if !errors.Is(claim.Enter(ctx, Configure), ErrStepUnknown) {
		t.Fatal("丢失应答后继续执行")
	}
	client.drop = false
	if claim.Enter(ctx, Configure) == nil || claim.BeginRestore(ctx, RestoreConfig) == nil || claim.Finish("success") == nil {
		t.Fatal("失联后允许重复登记、恢复或声称成功")
	}
	result, err := ReadReceipt(ctx, client, "instance", id)
	if err != nil || result.Status != "unverified" || !slices.Equal(result.Steps, []StepReceipt{{Prepare, true}, {Configure, false}}) {
		t.Fatal(result, err)
	}
	if _, err := Acquire(ctx, client, "instance", true); err == nil {
		t.Fatal("收尾后重新受理同一任务")
	}
}

// TestRecoveryEvidence 接收 t（*testing.T，测试上下文），无返回值。配置与代码恢复有独立证据，不能确认失败的激活。
func TestRecoveryEvidence(t *testing.T) {
	client := &simulatedHost{root: t.TempDir()}
	id := uuid.NewString()
	ctx := WithRequest(t.Context(), id)
	owner, err := Acquire(ctx, client, "instance", true)
	if err != nil {
		t.Fatal(err)
	}
	if owner.Enter(ctx, Step("../other")) == nil || owner.Enter(ctx, Record) == nil {
		t.Fatal("接受了未知步骤或跳过检查")
	}
	for _, step := range []Step{Prepare, Configure, Switch, Activate} {
		if err := owner.Enter(ctx, step); err != nil {
			t.Fatal(err)
		}
	}
	if owner.Enter(ctx, Activate) == nil || owner.BeginRestore(ctx, RestoreVersion) == nil {
		t.Fatal("重复执行或越过配置还原")
	}
	if err := owner.BeginRestore(ctx, RestoreConfig); err != nil {
		t.Fatal(err)
	}
	if err := owner.BeginRestore(ctx, RestoreVersion); err != nil {
		t.Fatal(err)
	}
	if err := owner.CompleteRestore(ctx); err != nil {
		t.Fatal(err)
	}
	if owner.Enter(ctx, Prepare) == nil {
		t.Fatal("恢复后重新发布")
	}
	if err := owner.Finish("failed"); err != nil {
		t.Fatal(err)
	}
	got, err := ReadReceipt(ctx, client, "instance", id)
	want := []StepReceipt{{Prepare, true}, {Configure, true}, {Switch, true}, {Activate, false}, {RestoreConfig, true}, {RestoreVersion, true}}
	if err != nil || got.Status != "failed" || !slices.Equal(got.Steps, want) {
		t.Fatal(got, err)
	}
}

// TestInvalidStepEvidence 接收 t（*testing.T，测试上下文），无返回值。要求旧回执兼容，冲突、截断和非固定输出一律拒绝。
func TestInvalidStepEvidence(t *testing.T) {
	legacy, err := parseReceipt("success\nend\n")
	if err != nil || legacy.Status != "success" || len(legacy.Steps) != 0 {
		t.Fatal(legacy, err)
	}
	for _, raw := range []string{
		"accepted\nprepare done", "failed\nsecret done\nend", "success\nfailed\nend",
		"accepted\nhook pending\nhook done\nend", "failed\nactivate done\nswitch done\nend",
		"success\nrecord done\nend", "success\nprepare pending\nend",
		"accepted\nprepare pending\nconfigure pending\nend",
		"failed\nconfigure done\nrestore-config done\nend",
		"unverified\nconfigure done\nactivate pending\nrestore-version pending\nend",
		"failed\nconfigure done\nactivate pending\nrestore-config pending\nrestore-version done\nend",
	} {
		if _, err := parseReceipt(raw); !errors.Is(err, ErrStepUnknown) {
			t.Fatal("接受不完整或异常的证据", raw)
		}
	}
}

// TestReplacedRequestDirectory 接收 t（*testing.T，临时目录），无返回值。模拟占用仍存在而任务目录被其他记录替换。
// 当前连接不得推进新目录、写入终态或错误地释放旧占用，第二台设备也不能接管。
func TestReplacedRequestDirectory(t *testing.T) {
	client := &simulatedHost{root: t.TempDir()}
	request := uuid.NewString()
	ctx := WithRequest(t.Context(), request)
	claim, err := Acquire(ctx, client, "instance", true)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(client.root, "state", filepath.Base(claim.base), claim.receipt)
	if err := os.Rename(dir, dir+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "steps-v1", uuid.NewString()), 0700); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(claim.Enter(ctx, Prepare), ErrStepUnknown) || claim.Finish("failed") == nil {
		t.Fatal("旧连接继续修改了替换后的请求")
	}
	if _, err := Acquire(WithRequest(t.Context(), uuid.NewString()), client, "instance", true); err == nil {
		t.Fatal("任务归属不明时释放了占用")
	}
	if state, err := ReadReceipt(ctx, client, "instance", request); err != nil || state.Status != "accepted" || len(state.Steps) != 0 {
		t.Fatal("替换后的记录被改写", state, err)
	}
}

// TestDamagedStepRegistry 接收 t（*testing.T，模拟目标），无返回值。新格式缺少步骤或目录被普通文件替换时必须报错。
// 目标由用例独占，直接构造损坏现场。旧格式无步骤成功仍应可查，不能为了兼容而信任新格式的不完整证据。
func TestDamagedStepRegistry(t *testing.T) {
	client := &simulatedHost{root: t.TempDir()}
	request := uuid.NewString()
	ctx := t.Context()
	dir := filepath.Join(client.root, "state", filepath.Base(location(client, "instance")), "request-"+request)
	if err := os.MkdirAll(filepath.Join(dir, "success"), 0700); err != nil {
		t.Fatal(err)
	}
	if status, err := Lookup(ctx, client, "instance", request); err != nil || status != "success" {
		t.Fatal("旧回执无法读取", err)
	}
	if err := os.Mkdir(filepath.Join(dir, "steps-v1"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadReceipt(ctx, client, "instance", request); !errors.Is(err, ErrStepUnknown) {
		t.Fatal("新版成功记录丢失步骤后仍被接受")
	}
	if err := os.Remove(filepath.Join(dir, "success")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "failed"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadReceipt(ctx, client, "instance", request); !errors.Is(err, ErrStepUnknown) {
		t.Fatal("损坏的终态目录被当成仍在受理")
	}
}
