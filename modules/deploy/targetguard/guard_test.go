// 两个逻辑设备共享同一临时目录，直接覆盖目标脚本对重复请求、断线和并发占用的处理。
// 替身只允许在测试专属目录中执行固定脚本，不使用真实 SSH、sudo 或系统状态目录。
package targetguard

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/google/uuid"

	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
)

// simulatedHost 模拟同一实例上的设备连接。丢弃应答时仍保留远端实际写入。
type simulatedHost struct {
	sshkit.Target
	root string
	drop bool
}

// Host 无参数，返回模拟 Linux 连接参数，无错误。
func (*simulatedHost) Host() *model.Host { return &model.Host{ID: "remote"} }

// IsLocal 无参数，返回远端标志，无错误。
func (*simulatedHost) IsLocal() bool { return false }

// RunSudoStream 接收 ctx（命令上下文）、script（固定脚本）及未使用的日志回调，返回本地临时目录执行结果或模拟丢包错误。
// 只替换受控根路径，使用相对目录避免临时路径中的特殊字符进入脚本。
func (s *simulatedHost) RunSudoStream(ctx context.Context, script string, _ func(string)) (string, error) {
	const prefix = "/var/lib/dashbord-delivery-v1"
	if !strings.Contains(script, prefix) {
		return "", errors.New("目标目录不符合预期")
	}
	cmd := exec.CommandContext(ctx, "sh", "-c", strings.ReplaceAll(script, prefix, "./state"))
	cmd.Dir = s.root
	out, err := cmd.CombinedOutput()
	if err == nil && s.drop {
		return "", errors.New("目标应答丢失")
	}
	return string(out), err
}

// TestConcurrentSameRequest 接收 t（*testing.T），无返回值。两个设备同时提交同号请求时，只允许一个进入执行阶段。
func TestConcurrentSameRequest(t *testing.T) {
	root := t.TempDir()
	request := uuid.NewString()
	ctx := WithRequest(t.Context(), request)
	start := make(chan struct{})
	results := make(chan *Claim, 2)
	for range 2 {
		// 无参数、无返回值。两个逻辑设备各用独立连接，通过屏障同时争用目标目录，拒绝方返回空占用。
		go func() {
			<-start
			owner, _ := Acquire(ctx, &simulatedHost{root: root}, "instance", true)
			results <- owner
		}()
	}
	close(start)
	a, b := <-results, <-results
	if (a == nil) == (b == nil) {
		t.Fatal("同号并发请求未得到唯一受理")
	}
	if a == nil {
		a = b
	}
	if err := a.Finish("failed"); err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(ctx, &simulatedHost{root: root}, "instance", true); err == nil {
		t.Fatal("失败终态释放后同号重入")
	}
}

// TestCrossDeviceClaim 接收 t（测试上下文），无返回值。跨设备重入、重复受理或其他所有者误释放都使测试失败。
func TestCrossDeviceClaim(t *testing.T) {
	root := t.TempDir()
	first, second := &simulatedHost{root: root}, &simulatedHost{root: root}
	id, request := "instance", uuid.NewString()
	ctx := WithRequest(t.Context(), request)
	owner, err := Acquire(ctx, first, id, true)
	if err != nil {
		t.Fatal(err)
	}
	other := WithRequest(t.Context(), uuid.NewString())
	if _, err = Acquire(other, second, id, true); err == nil {
		t.Fatal("不同请求越过在途发布")
	}
	if _, err = Acquire(ctx, second, id, false); err == nil {
		t.Fatal("恢复越过在途发布")
	}
	// 模拟配置同步的最短正常路径。新交付即使已取得占用也不能绕过检查和本机记录。
	for _, step := range []Step{Prepare, Configure, Activate, Verify, Record} {
		if err = owner.Enter(ctx, step); err != nil {
			t.Fatal(err)
		}
	}
	if err = owner.Finish("success"); err != nil {
		t.Fatal(err)
	}
	if _, err = Acquire(ctx, second, id, true); err == nil {
		t.Fatal("终态请求再次执行")
	}
	if state, err := Lookup(ctx, second, id, request); err != nil || state != "success" {
		t.Fatal(state, err)
	}
	next, err := Acquire(other, second, id, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = owner.Finish("failed"); err == nil {
		t.Fatal("旧所有者覆盖新操作")
	}
	if err = next.Finish("failed"); err != nil {
		t.Fatal(err)
	}
	// 同一批次按实例分别受理，不能让第一个实例阻止第二个实例。
	sibling, err := Acquire(ctx, second, "sibling", true)
	if err != nil {
		t.Fatal(err)
	}
	if err = sibling.Finish("unverified"); err != nil {
		t.Fatal(err)
	}
}

// TestLostTargetReply 接收 t（测试上下文），无返回值。受理成功后断线必须能查到原号，禁止按超时自动抢占。
func TestLostTargetReply(t *testing.T) {
	client := &simulatedHost{root: t.TempDir(), drop: true}
	id := uuid.NewString()
	ctx := WithRequest(t.Context(), id)
	if _, err := Acquire(ctx, client, "instance", true); err == nil {
		t.Fatal("把丢失应答当成成功")
	}
	client.drop = false
	if state, err := Lookup(ctx, client, "instance", id); err != nil || state != "accepted" {
		t.Fatal(state, err)
	}
	if _, err := Acquire(ctx, client, "instance", true); err == nil {
		t.Fatal("失联后重复执行")
	}
	if _, err := Lookup(ctx, client, "instance", "../other"); err == nil {
		t.Fatal("接受了非法任务号")
	}
}
