// 交接文件仅在请求内生成。用例用本地能力消息模拟资料拥有者，不依赖笔记实现、外网或模型配置。
package projects

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// TestHandoffExportSelection 接收 t（*testing.T），无返回值。未授权取材、预览不一致、撤销后导出及重复消费时失败。
func TestHandoffExportSelection(t *testing.T) {
	dir := newFixtureRepo(t)
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "简报", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	root := "main"
	p, err = st.UpdateProjectMeta(p.ID, ProjectMeta{NoteID: &root})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "核对交接"})
	if err != nil {
		t.Fatal(err)
	}
	ws, err := readTaskWorkspace(t.Context(), p, task)
	if err != nil || len(ws.Trees) != 1 {
		t.Fatal("临时工作树不可用", err)
	}
	m := NewWithStore(st)
	// 本机能力开关分别允许内置提供者并关闭受限模式。没有配置模型，手工交接仍可取材。
	m.Broker = broker.New(func(string) bool { return true }, func() bool { return false })
	at := time.Now().UTC()
	allow := true
	moveHead := false
	reads := 0
	// 接收调用上下文、主体和单篇请求，返回模拟正文或拒绝错误。用例按顺序切换授权，计数只用于核对调用次数。
	err = m.Broker.ProvideWithLocal("notes", module.CapabilitySpec{ID: capKnowledgeSelection, Visibility: "compiled_only", Effect: "read"}, nil,
		func(_ context.Context, caller broker.Caller, arg any) (any, error) {
			reads++
			raw, ok := arg.(json.RawMessage)
			var input []struct {
				ID, Root string
				At       time.Time
			}
			if !allow || !ok || caller.ID != "projects" || json.Unmarshal(raw, &input) != nil || len(input) != 1 ||
				input[0].Root != root || input[0].ID != "guide" || !input[0].At.Equal(at) {
				return nil, broker.ErrCapabilityDenied
			}
			// 资料能力返回前移动本机工作树。任务和项目版本均未变化，只有最终 Git 核对才能拒绝原交接基线。
			if moveHead {
				fixtureGit(t, dir, "commit", "--allow-empty", "-m", "取材时更新工作树")
			}
			return json.Marshal([]map[string]any{{"id": "guide", "at": at, "title": "人工指南", "content": "请核对交付\nTOKEN=hidden-value"}})
		})
	if err != nil {
		t.Fatal(err)
	}
	route := p.ID + "/tasks/" + task.ID + "/handoff/"
	in := handoffInput{Tree: ws.Trees[0], Template: "fix", Version: task.UpdatedAt, ProjectVersion: p.UpdatedAt, Body: "简报草稿"}
	// preview 无参数，保存当前确认并返回预览。普通简报不得隐式读取关联笔记，勾选后只展示已脱敏的内容。
	preview := func() string {
		t.Helper()
		in.Confirmation = ""
		got := aiPost(t, m, route+"preview", in)
		var reply struct{ Body, Confirmation string }
		if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &reply) != nil || reply.Confirmation == "" ||
			strings.Contains(reply.Body, "hidden-value") || strings.Contains(reply.Body, "请核对交付") != (len(in.Pages) > 0) {
			t.Fatalf("简报内容错误 %s", got.Body)
		}
		in.Confirmation = reply.Confirmation
		return reply.Body
	}
	preview()
	if reads != 0 {
		t.Fatal("未勾选也取了资料")
	}
	unknown := in
	unknown.Template = "unknown"
	if got := aiPost(t, m, route+"preview", unknown); got.Code != 400 {
		t.Fatal("未知模板仍可预览", got.Code)
	}
	if got := aiPost(t, m, route+"export", unknown); got.Code != 409 {
		t.Fatal("替换模板后仍可导出", got.Code)
	}
	if got := aiPost(t, m, route+"export", in); got.Code != 409 {
		t.Fatal("恢复原选项后重用了失效确认", got.Code)
	}
	preview()
	st.aiRuns.cancel(p.ID)
	if got := aiPost(t, m, route+"export", in); got.Code != 409 {
		t.Fatal("停止后旧预览仍有效")
	}
	in.Pages = []assistantChoice{{ID: "guide", At: at}}
	// 有授权的页面也不得凭旧确认重读。先记录能力调用次数，防止只检查最终响应而漏掉中间的取材。
	preview()
	beforeStop := reads
	st.aiRuns.cancel(p.ID)
	if got := aiPost(t, m, route+"export", in); got.Code != 409 || reads != beforeStop {
		t.Fatal("停止后仍重读简报摘录")
	}
	preview()
	// 设备未配置模型时也要响应模块停用。只切换本机读取权限，不启动与本用例无关的日程轮询。
	beforeDisable := reads
	st.aiRuns.setEnabled(false)
	if got := aiPost(t, m, route+"preview", in); got.Code != 409 || reads != beforeDisable {
		t.Fatal("停用期间仍能取得笔记摘录")
	}
	st.aiRuns.setEnabled(true)
	if got := aiPost(t, m, route+"export", in); got.Code != 409 || reads != beforeDisable {
		t.Fatal("重启后旧确认仍能导出或读取笔记")
	}
	preview()
	beforeEdit := reads
	in.Body += "补充"
	if got := aiPost(t, m, route+"export", in); got.Code != 409 || reads != beforeEdit {
		t.Fatal("修改正文后仍使用上次确认重读笔记")
	}
	preview()
	allow = false
	if got := aiPost(t, m, route+"export", in); got.Code != 409 || strings.Contains(got.Body.String(), "请核对交付") {
		t.Fatal("撤权后仍返回正文")
	}
	allow = true
	body := preview()
	got := aiPost(t, m, route+"export", in)
	var reply struct{ Body string }
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &reply) != nil || reply.Body != body {
		t.Fatal("导出与预览不一致")
	}
	before := reads
	if replay := aiPost(t, m, route+"export", in); replay.Code != 409 || reads != before {
		t.Fatal("重复确认仍然读取资料")
	}
	if !strings.Contains(preview(), "L2 ·") {
		t.Fatal("开发交接缺少人工确认范围")
	}
	moveHead = true
	if got := aiPost(t, m, route+"export", in); got.Code != 409 || strings.Contains(got.Body.String(), "请核对交付") {
		t.Fatal("取材期间工作树已变化，仍下载了旧简报", got.Code)
	}
}
