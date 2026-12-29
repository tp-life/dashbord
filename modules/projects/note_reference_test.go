// 项目消费方仅使用本地协议消息模拟可选提供者，不读取外部笔记表或共享业务夹具。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// TestNoteReferenceProtocol 接收 t（*testing.T），无返回值。目录误投、未授权状态被误判或校验申请额外字段时失败。
func TestNoteReferenceProtocol(t *testing.T) {
	_, st := openTestProjectsStore(t)
	m := NewWithStore(st)
	ctx := t.Context()
	if !errors.Is(m.checkDraftNote(ctx, "root"), errDraftNoteUnavailable) {
		t.Fatal("能力缺席误判为笔记已删除")
	}
	// 夹具允许内置模块运行，关闭受限模式。两个判定不访问外部状态，无错误。
	m.Broker = broker.New(func(string) bool { return true }, func() bool { return false })
	// 仅按原始 JSON 和宿主身份生成响应。处理器可异步执行，所有判定均通过返回值交给主协程。
	err := m.Broker.ProvideWithLocal("notes", module.CapabilitySpec{ID: capNotesSubtreeV1, Visibility: "compiled_only", Effect: "read"}, nil,
		func(_ context.Context, caller broker.Caller, arg any) (any, error) {
			raw, ok := arg.(json.RawMessage)
			if !ok || !caller.Internal || caller.ID != "projects" {
				return nil, broker.ErrCapabilityDenied
			}
			switch string(raw) {
			case `{"id":"root","tree":false}`:
				return []byte(`{"id":"root","status":"available"}`), nil
			case `{"id":"root","tree":true}`:
				return []byte(`{"id":"root","status":"available","root":{"id":"root"},"children":[{"id":"a","parent_id":"root","depth":1}]}`), nil
			case `{"id":"invalid","tree":true}`:
				return []byte(`{"id":"invalid","status":"available","root":{"id":"invalid"},"children":[{"id":"a","parent_id":"other","depth":1}]}`), nil
			case `{"id":"denied","tree":false}`:
				return []byte(`{"id":"denied","status":"denied"}`), nil
			case `{"id":"gone","tree":false}`:
				return []byte(`{"id":"gone","status":"missing"}`), nil
			default:
				return []byte(`{"id":"other","status":"available"}`), nil
			}
		})
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]error{"root": nil, "denied": errDraftNoteDenied, "gone": errDraftNoteMissing, "mismatch": errDraftNoteUnavailable} {
		if err := m.checkDraftNote(ctx, id); !errors.Is(err, want) {
			t.Fatal("关联校验状态错误", id, err)
		}
	}
	got, err := m.lookupNote(ctx, noteLookup{ID: "root", Tree: true})
	if err != nil || got.Root == nil || len(got.Children) != 1 {
		t.Fatal("未返回已确认目录", err)
	}
	got, err = m.lookupNote(ctx, noteLookup{ID: "invalid", Tree: true})
	if !errors.Is(err, errDraftNoteUnavailable) || got.Root != nil || len(got.Children) != 0 {
		t.Fatal("无效目录泄露部分结果")
	}
}
