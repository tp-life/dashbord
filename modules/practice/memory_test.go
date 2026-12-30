// 验证导师引用的权限、时效与在途撤权。服务替身在明确收到取消前持续等待，避免用固定睡眠猜测并发顺序。
package practice

import (
	"bytes"
	"context"
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"encoding/json"
	"github.com/google/uuid"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestTutorMemoryRevoke 接收测试上下文 t，无返回值。用途越界、到期继续读、关闭未停止或迟到回执泄漏时失败。
func TestTutorMemoryRevoke(t *testing.T) {
	_, st := openTestPracticeStore(t)
	d := &tutorDouble{started: make(chan struct{}), finish: make(chan struct{})}
	// 测试身份固定，不信任 HTTP 正文中指定的用户。
	m := Module{Store: st, Tutor: d, DraftOwner: func(*http.Request) string { return "owner" }}
	defer m.tutorGate.Close()
	// write 接收用户命令，无返回值。真实事务写入失败会终止当前测试。
	write := func(cmd application.MemoryCommand) {
		t.Helper()
		raw, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		m.handleMemories(w, httptest.NewRequest("POST", "/practice/tutor/memories", bytes.NewReader(raw)))
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
	}
	write(application.MemoryCommand{Action: "access", Access: application.MemoryAccess{Enabled: true}})
	a, err := st.MemoryAccess("owner")
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	f := domain.MemoryFact{Category: "preference", Purpose: "coach", Text: "希望多举反例", Source: "不允许外发的来源", Inferred: true}
	write(application.MemoryCommand{Action: "review", ID: id, Access: a, Fact: f, Days: 1})
	all, _, err := st.MemoryList()
	if err != nil || len(all) != 1 {
		t.Fatal(all, err)
	}
	ref := domain.MemoryRef{ID: id, Version: all[0].Version()}
	in := domain.TutorInput{Access: a.Revision, Memories: []domain.MemoryRef{ref}, Purpose: "coach", Mode: "quick", Text: "示例"}
	if _, err = all[0].Recall(ref, "coach", "", nil, all[0].Heads[0].Expires); err == nil {
		t.Fatal("过期记忆可召回")
	}
	if _, err = all[0].Recall(ref, "exercise", "", nil, time.Now().Unix()); err == nil {
		t.Fatal("跨用途召回")
	}
	if _, err = m.tutorGate.Preview(st, d, "other", uuid.NewString(), in); err == nil {
		t.Fatal("跨身份召回")
	}
	pre, err := m.tutorGate.Preview(st, d, "owner", uuid.NewString(), in)
	if err != nil || strings.Contains(pre.Prompt.User, f.Source) || !strings.Contains(pre.Prompt.User, "推断（不确定）："+f.Text) {
		t.Fatal("未限制引用范围", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	done := make(chan error, 1)
	// 独立协程模拟用户等待回答，返回最终错误给主协程。超时用于识别失效的取消操作。
	go func() { _, err := m.tutorGate.Run(ctx, st, d, "owner", pre.ID, in, uuid.NewString); done <- err }()
	select {
	case <-d.started:
	case <-ctx.Done():
		t.Fatal("未进入调用")
	}
	a.Enabled = false
	write(application.MemoryCommand{Action: "access", Access: a})
	if err = <-done; err == nil || ctx.Err() != nil {
		t.Fatal("关闭许可未及时取消")
	}
	if _, err = m.tutorGate.Preview(st, d, "owner", uuid.NewString(), in); err == nil {
		t.Fatal("关闭后仍可读取")
	}
	if calls, err := st.tutorCalls("owner", false); err != nil || len(calls) != 1 || calls[0].State != "discarded" {
		t.Fatal("旧结果未丢弃", calls, err)
	}
}
