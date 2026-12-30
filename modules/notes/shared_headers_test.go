// 批量标题只测试笔记所有者的授权行为。构造独立临时库，协议请求不依赖消费方的实现。
package notes

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/tp-life/workbench/broker"
)

// TestSharedHeadersScope 接收 t（独立测试环境），无返回值。越权、单页扩展为子树或误将人工浏览当作模型取材均失败。
func TestSharedHeadersScope(t *testing.T) {
	wb, _ := openTestNotesStore(t)
	m := New(wb, filepath.Join(t.TempDir(), "assets"))
	// 单条语句原子构造主树及受保护分支。无并发编辑，不使用生产数据库或读取真实内容。
	_, err := wb.DB().Exec(`INSERT INTO notes_pages(id,parent_id,title,content,lock_iter,ai_exclude,deleted_at,created_at,updated_at) VALUES
 ('root',NULL,'父级','',0,0,NULL,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP),
 ('page','root','授权标题','私有正文',0,1,NULL,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP),
 ('child','page','未申请','',0,0,NULL,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP),
 ('locked','root','锁定','',1,0,NULL,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP),
 ('inside','locked','继承锁定','',0,0,NULL,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP),
 ('gone','root','已回收','',0,0,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP),
 ('nested','gone','回收下级','',0,0,NULL,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`)
	if err != nil {
		t.Fatal(err)
	}
	req := json.RawMessage(`{"headers":["inside","page","nested","missing"]}`)
	if _, err := m.readSubtree(t.Context(), broker.BuiltinCaller("other"), req); err == nil {
		t.Fatal("未经允许读取标题")
	}
	for _, input := range []string{`{"headers":[]}`, `{"headers":["page","page"]}`, `{"headers":["page"],"id":"page"}`, `{"headers":["page"],"tree":true}`, `{"headers":["page"],"for_ai":true,"body":true}`} {
		if _, err := m.readSubtree(t.Context(), broker.BuiltinCaller("projects"), json.RawMessage(input)); err == nil {
			t.Fatal("混用用途或无效批次", input)
		}
	}
	// read 无参数，返回本次可见的独立标题。检查原始消息，避免结构体解码忽略额外的敏感字段。
	read := func() []subtreeNode {
		t.Helper()
		result, err := m.readSubtree(t.Context(), broker.BuiltinCaller("projects"), req)
		raw, ok := result.([]byte)
		var reply struct {
			Headers []subtreeNode `json:"headers"`
		}
		if err != nil || !ok || json.Unmarshal(raw, &reply) != nil || reply.Headers == nil {
			t.Fatal("标题消息无效", err)
		}
		for _, key := range []string{"父级", "parent_id", "content", "私有正文", "未申请", "锁定", "回收", "missing"} {
			if bytes.Contains(raw, []byte(key)) {
				t.Fatal("标题消息越界", key)
			}
		}
		return reply.Headers
	}
	if got := read(); len(got) != 1 || got[0].ID != "page" || got[0].Title != "授权标题" || got[0].UpdatedAt.IsZero() {
		t.Fatal("标题范围错误")
	}
	// 上一次读取已经释放唯一连接。模拟两个请求间的锁定，不能使用首次结果补齐新回执。
	if _, err := wb.DB().Exec("UPDATE notes_pages SET lock_iter=1 WHERE id='root'"); err != nil {
		t.Fatal(err)
	}
	if len(read()) != 0 {
		t.Fatal("锁定父目录后仍泄露标题")
	}
}
