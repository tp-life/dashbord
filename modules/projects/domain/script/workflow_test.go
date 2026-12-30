// 工作流领域用例不启动进程，只核对依赖关系、资源互斥、派发与失败决策。
package script

import (
	"reflect"
	"slices"
	"testing"
)

// workflowFixture 无参数，返回互不共享切片的构建流程，供各用例独立修改，无错误。
func workflowFixture() Workflow {
	const profile = "90a4b99a-f348-4178-a587-ea91b28fa48f"
	return Workflow{Name: "构建", Parallel: 2, Failure: "continue", Steps: []Step{
		{Key: "检查", Profile: profile},
		{Key: "前端", Profile: profile, Needs: []string{"检查"}},
		{Key: "后端", Profile: profile, Needs: []string{"检查"}},
		{Key: "联调", Profile: profile, Needs: []string{"前端", "后端"}},
	}}
}

// TestWorkflowLayers 接收 t（测试上下文），无返回值。覆盖传递依赖、同层争用、跨层潜在并发、环路和无效引用。
func TestWorkflowLayers(t *testing.T) {
	w := workflowFixture()
	resources := map[string]Resource{"检查": {Profile: "a", Port: 3000}, "前端": {Profile: "b", Port: 3000}, "后端": {Profile: "c", Outputs: []string{"文件"}}, "联调": {Profile: "a", Port: 3000}}
	layers, err := w.Layers(resources)
	if err != nil || !reflect.DeepEqual(layers, [][]string{{"检查"}, {"前端", "后端"}, {"联调"}}) {
		t.Fatal(layers, err)
	}
	for _, conflict := range []Resource{{Profile: "b"}, {Profile: "c", Port: 3000}, {}} {
		resources["后端"] = conflict
		if _, err := w.Layers(resources); err == nil {
			t.Fatal("放行同层冲突或未解析配置")
		}
	}
	resources["后端"] = Resource{Profile: "c", Outputs: []string{"文件"}}
	resources["联调"] = Resource{Profile: "a", Outputs: []string{"文件"}}
	w.Steps[3].Needs = []string{"前端"}
	if _, err := w.Layers(resources); err == nil {
		t.Fatal("跨层无先后关系的输出冲突")
	}
	for _, needs := range [][]string{{"联调"}, {"检查"}, {"不存在"}, {"后端", "后端"}} {
		w.Steps[0].Needs = needs
		if _, err := w.Layers(nil); err == nil {
			t.Fatal("放行无效依赖", needs)
		}
	}
	w = workflowFixture()
	w.Steps[1].Key = w.Steps[2].Key
	if _, err := w.Layers(nil); err == nil {
		t.Fatal("放行重复名称")
	}
}

// TestWorkflowNext 接收 t（测试上下文），无返回值。未满足依赖不得运行，继续策略只释放独立分支，停止不回滚已完成步骤。
func TestWorkflowNext(t *testing.T) {
	w := workflowFixture()
	states := map[string]string{"检查": "reused", "前端": "pending", "后端": "pending", "联调": "pending"}
	ready, skip := w.Next(states, false)
	if !slices.Equal(ready, []string{"前端", "后端"}) || len(skip) > 0 {
		t.Fatal(ready, skip)
	}
	w.Parallel = 1
	states["前端"] = "running"
	if ready, skip := w.Next(states, false); len(ready)+len(skip) > 0 {
		t.Fatal("未遵守并发上限")
	}
	states["前端"] = "error"
	ready, skip = w.Next(states, false)
	if !slices.Equal(ready, []string{"后端"}) || !slices.Equal(skip, []string{"联调"}) {
		t.Fatal(ready, skip)
	}
	for _, mode := range []string{"停止", "取消", "关键步骤"} {
		w.Failure = "continue"
		if mode == "停止" {
			w.Failure = "stop"
		}
		w.Steps[1].Stop = mode == "关键步骤"
		ready, skip = w.Next(states, mode == "取消")
		if len(ready) > 0 || !slices.Equal(skip, []string{"后端", "联调"}) {
			t.Fatal(mode, ready, skip)
		}
	}
}

// TestWorkflowRetry 接收 t（测试上下文），无返回值。信号、超时、未知状态和非幂等命令均不可自动重试。
func TestWorkflowRetry(t *testing.T) {
	step := Step{Retries: 2}
	if step.Retry(1, 75, "error", false) {
		t.Fatal("未声明幂等")
	}
	step.Idempotent = true
	if !step.Retry(2, 75, "error", false) || step.Retry(3, 75, "error", false) || step.Retry(1, 75, "error", true) || step.Retry(1, 75, "unknown", false) || step.Retry(1, -1, "error", false) {
		t.Fatal("重试决策错误")
	}
}

// TestWorkflowServiceLifetime 接收 t（测试上下文），无返回值。服务就绪后继续持有端口，依赖关系不能提前释放端口。
func TestWorkflowServiceLifetime(t *testing.T) {
	w := workflowFixture()
	w.Steps = w.Steps[:2]
	w.Steps[0].ReadySeconds = 30
	resources := map[string]Resource{"检查": {Profile: "a", Port: 34001, Service: true}, "前端": {Profile: "b", Port: 34001}}
	if _, err := w.Layers(resources); err == nil {
		t.Fatal("服务仍运行时后继不能重用端口")
	}
	resources["前端"] = Resource{Profile: "b", Port: 34002}
	if _, err := w.Layers(resources); err != nil {
		t.Fatal(err)
	}
	w.Steps[0].Idempotent = true
	if _, err := w.Layers(resources); err == nil {
		t.Fatal("常驻服务不可由工作流重试")
	}
}
