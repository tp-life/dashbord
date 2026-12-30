// 笔记提供者独立验证继承保护、最小投影及调用方授权，不装配项目仓储。
package notes

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"dashbord/modules/notes/contract"
	"github.com/tp-life/workbench/broker"
)

// TestSubtreeProjection 接收 t（*testing.T），无返回值。错误授权、越界目录、继承锁泄漏或选项不一致均失败。
func TestSubtreeProjection(t *testing.T) {
	wb, st := openTestNotesStore(t)
	m := New(wb, filepath.Join(t.TempDir(), "assets"))
	// 单条插入构造树，临时库无并发写入。直接设置锁定标记，验证过滤时不需要解密正文。
	_, err := wb.DB().Exec(`INSERT INTO notes_pages
		(id,parent_id,title,content,lock_iter,pinned,deleted_at,created_at,updated_at) VALUES
		('parent',NULL,'外层','',0,0,NULL,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP),
		('r','parent','目录','正文不可见',0,0,NULL,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP),
		('a','r','目录甲','',0,0,NULL,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP),
		('b','r','目录乙','',0,1,NULL,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP),
		('c','b','目录丙','',0,0,NULL,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP),
		('hidden','r','目录秘密','',1,0,NULL,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP),
		('nested','hidden','目录秘密子项','',0,0,NULL,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP),
		('trash','r','目录已删除','',0,0,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP),
		('gone','trash','目录回收子项','',0,0,NULL,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	req := json.RawMessage(`{"id":"r","tree":true}`)
	if _, err := m.readSubtree(ctx, broker.BuiltinCaller("other"), req); !errors.Is(err, broker.ErrCapabilityDenied) {
		t.Fatal("未拒绝无权调用者")
	}
	got, err := m.readSubtree(ctx, broker.BuiltinCaller("projects"), req)
	raw, ok := got.([]byte)
	var tree subtreeReply
	if err != nil || !ok || json.Unmarshal(raw, &tree) != nil || tree.Status != "available" || tree.Root == nil ||
		tree.Root.ParentID != "" || len(tree.Children) != 3 || tree.Children[0].ID != "b" ||
		tree.Children[1].ID != "c" || tree.Children[1].Depth != 2 || tree.Children[2].ID != "a" {
		t.Fatal("目录范围、层级或排序错误", err)
	}
	for _, forbidden := range []string{"正文不可见", "秘密", "外层", "content", "excerpt", "tags"} {
		if bytes.Contains(raw, []byte(forbidden)) {
			t.Fatal("目录消息包含未授权信息")
		}
	}
	for id, want := range map[string]string{"r": "available", "hidden": "denied", "nested": "denied", "gone": "missing", "unknown": "missing"} {
		out, err := st.visibleSubtree(ctx, subtreeRequest{ID: id})
		if err != nil || out.Status != want || out.Root != nil || len(out.Children) != 0 {
			t.Fatal("单项授权状态错误或携带目录", id, err)
		}
	}
	result, err := st.linkableNotes(ctx, contract.SearchReq{Query: "目录", LinkableOnly: true})
	if err != nil || !result.LinkableOnly || len(result.Notes) != 4 {
		t.Fatal("选择器未按相同保护策略过滤", err)
	}
	// 两次独立访问之间修改上级权限，下一次目录请求必须重新授权，不使用上次的目录缓存。
	if _, err := wb.DB().Exec("UPDATE notes_pages SET lock_iter=1 WHERE id='parent'"); err != nil {
		t.Fatal(err)
	}
	out, err := st.visibleSubtree(ctx, subtreeRequest{ID: "r", Tree: true})
	if err != nil || out.Status != "denied" || out.Root != nil || len(out.Children) != 0 {
		t.Fatal("锁定祖先后仍返回目录", err)
	}
}

// TestAssistantSubtreeEvidence 接收 t（*testing.T），无返回值。授权前读取正文、继承保护失效或目录越界时失败。
func TestAssistantSubtreeEvidence(t *testing.T) {
	wb, st := openTestNotesStore(t)
	ctx := t.Context()
	// 单条语句构造父子关系，测试库独占，无需写锁。模拟随后父级权限改变，不能缓存首次授权。
	if _, err := wb.DB().Exec(`INSERT INTO notes_pages(id,parent_id,title,content,created_at,updated_at) VALUES
      ('root',NULL,'上级','',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP),
      ('doc','root','本次标题','授权正文',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	q := subtreeRequest{ID: "doc", ForAI: true}
	if got, err := st.visibleSubtree(ctx, q); err != nil || got.Evidence == nil || got.Evidence.Content != nil || got.Evidence.Title != "" {
		t.Fatal("候选读取越界", err)
	}
	q.Body = true
	if got, err := st.visibleSubtree(ctx, q); err != nil || got.Evidence == nil || got.Evidence.Content == nil || *got.Evidence.Content != "授权正文" {
		t.Fatal("已选资料缺失", err)
	}
	for _, sql := range []string{"UPDATE notes_pages SET ai_exclude=1 WHERE id='root'", "UPDATE notes_pages SET ai_exclude=0,lock_iter=1 WHERE id='root'"} {
		if _, err := wb.DB().Exec(sql); err != nil {
			t.Fatal(err)
		}
		if got, err := st.visibleSubtree(ctx, q); err != nil || got.Status != "denied" || got.Evidence != nil || got.Root != nil {
			t.Fatal("继承保护失效", err)
		}
	}
}
