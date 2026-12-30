// 领域用例只使用固定工作树事实，批量决策不依赖真实 Git 环境。
package repository

import "testing"

// TestBatchActionPolicy 接收 t（测试上下文），无返回值。危险切换、空上游推送、分叉或脚本入口误判时失败。
func TestBatchActionPolicy(t *testing.T) {
	state := BatchState{Branch: "topic", Upstream: "origin/topic", Ahead: 1}
	if BatchPush.Check(state) != nil || BatchSwitch.Check(state) != nil {
		t.Fatal("可用的干净分支被误拒绝")
	}
	state.Dirty = true
	if BatchSwitch.Check(state) == nil || BatchPush.Check(state) != nil {
		t.Fatal("切换应保护本地文件，推送只发送已提交内容")
	}
	state.Behind = 1
	if BatchPush.Check(state) == nil {
		t.Fatal("分叉时不得自动推送")
	}
	state.Behind = 0
	state.Upstream = ""
	if BatchPush.Check(state) == nil {
		t.Fatal("不能猜测推送目标")
	}
	state.InProgress = true
	if BatchTest.Check(state) == nil || BatchOpen.Check(state) != nil {
		t.Fatal("中断现场仍须允许打开查看")
	}
	if !BatchTest.Script() || !BatchBuild.Script() || BatchPush.Script() || BatchAction("other").Check(BatchState{}) == nil {
		t.Fatal("批量动作入口分类错误")
	}
}
