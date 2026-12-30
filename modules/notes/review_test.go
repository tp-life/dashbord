// 提供方只装配自己的独立数据库与内核消息总线，按协议样本验证目录、权限和版本规则。
package notes

import (
	"encoding/json"
	"testing"

	"github.com/tp-life/workbench/broker"
	wbstore "github.com/tp-life/workbench/store"
)

// TestReviewOwnership 接收 t（*testing.T），无返回值。越权读写、目录错误、陈旧覆盖或回收后复活均失败。
func TestReviewOwnership(t *testing.T) {
	_, st := openTestNotesStore(t)
	m := NewWithStore(st, t.TempDir())
	// 本例仅注册笔记，启用状态由内核返回，不需要其他业务模块。
	b := broker.New(func(string) bool { return true }, nil)
	m.RegisterCapabilities(b)
	root := wbstore.SyncDeterministicUUID5("weekly-review", "root")
	id := wbstore.SyncDeterministicUUID5("weekly-review", "2026-W49")
	q := reviewQuery{ParentID: root, ID: id}
	write := reviewWrite{reviewQuery: q, Title: "周报 · 2026-W49", Content: "首版", CreateParent: true}
	// call 接收 cap（string，能力名）及 req（any，协议样本），返回已解析的结果或总线错误，序列化异常终止测试。
	call := func(cap string, req any) (reviewResult, error) {
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		v, err := b.CallLocal(t.Context(), broker.BuiltinCaller("weekly"), cap, json.RawMessage(raw))
		var res reviewResult
		if err != nil {
			return res, err
		}
		data, ok := v.([]byte)
		if !ok || json.Unmarshal(data, &res) != nil {
			t.Fatal("无效回执")
		}
		return res, nil
	}
	if _, err := b.CallLocal(t.Context(), broker.BuiltinCaller("other"), reviewReadV1, json.RawMessage("{}")); err == nil {
		t.Fatal("越权读取")
	}
	saved, err := call(reviewWriteV1, write)
	if err != nil || !saved.Found || saved.ID != id || saved.Content != "" || saved.UpdatedAt.IsZero() {
		t.Fatal("首次保存失败", err)
	}
	latest, err := call(reviewReadV1, reviewQuery{ParentID: root})
	if err != nil || latest.ID != id || latest.Content != "首版\n" || !latest.UpdatedAt.Equal(saved.UpdatedAt) {
		t.Fatal("目录查找失败", err)
	}
	if _, err := call(reviewWriteV1, write); err == nil {
		t.Fatal("新建错误地覆盖了已有内容")
	}
	write.Expected = &latest.UpdatedAt
	write.Content = "第二版"
	if _, err := call(reviewWriteV1, write); err != nil {
		t.Fatal(err)
	}
	if _, err := call(reviewWriteV1, write); err == nil {
		t.Fatal("接受了过时版本")
	}
	if _, _, err := st.SetNoteAIExclude(root, true); err != nil {
		t.Fatal(err)
	}
	if _, err := call(reviewReadV1, q); err == nil {
		t.Fatal("祖先保护未生效")
	}
	if _, _, err := st.SetNoteAIExclude(root, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.TrashNote(id, "测试设备"); err != nil {
		t.Fatal(err)
	}
	write.Expected = nil
	if _, err := call(reviewWriteV1, write); err == nil {
		t.Fatal("不允许恢复已回收的笔记")
	}
}
