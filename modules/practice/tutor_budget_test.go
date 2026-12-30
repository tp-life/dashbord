// 在一次性学习数据库中核对同一预算账户的并发预留、用量结算、故障核对和授权收窄，不访问公网。
package practice

import (
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	"strings"
	"testing"
	"time"
)

// TestSharedTutorBudget 接收测试上下文 t，无返回值。模拟两个独立入口在同一工作台上争用最后的额度，发生超额或重复计费即失败。
func TestSharedTutorBudget(t *testing.T) {
	_, st := openTestPracticeStore(t)
	ctx := t.Context()
	d := &tutorDouble{}
	target, _ := d.Destination()
	a, b := &application.TutorGate{}, &application.TutorGate{}
	defer a.Close()
	defer b.Close()
	in := domain.TutorInput{Purpose: "coach", Mode: "socratic", Text: "核对共享额度"}
	id := uuid.NewString()
	rule := domain.TutorLimits{Mode: "limited", DayCalls: 1, InputRate: 1000, OutputRate: 2000}
	if err := st.saveBudget(id, nil, rule, target.PriceKey()); err != nil {
		t.Fatal(err)
	}
	va, err := a.Preview(st, d, "a", uuid.NewString(), in)
	if err != nil || va.Quote.Micros <= 0 || va.Quote.Reserved <= int64(va.Prompt.Limit) {
		t.Fatal(va, err)
	}
	vb, err := b.Preview(st, d, "b", uuid.NewString(), in)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	// run 接收独立入口 gate、身份 owner 和预览号 ticket。等待统一发令后同时竞争数据库写锁，错误通过通道回传。
	run := func(gate *application.TutorGate, owner, ticket string) {
		<-start
		_, err := gate.Run(ctx, st, d, owner, ticket, in, uuid.NewString)
		results <- err
	}
	go run(a, "a", va.ID)
	go run(b, "b", vb.ID)
	close(start)
	first, second := <-results, <-results
	if (first == nil) == (second == nil) || d.count.Load() != 1 {
		t.Fatal("并发未正确限额", first, second)
	}
	day, month, err := st.budgetMeters(time.Now())
	if err != nil || day != month || day.Tokens != 15 || day.Held != 0 || day.Micros != 23 || day.Calls != 1 {
		t.Fatal(day, month, err)
	}
	if _, err = a.Preview(st, d, "a", uuid.NewString(), in); err == nil || !strings.Contains(err.Error(), "今日") {
		t.Fatal("预览未拦截已满日额度", err)
	}
	// 更换计价模型不会沿用旧单价，也不能清零已经发生的用量。
	monthID := uuid.NewString()
	rule.DayCalls, rule.MonthTokens = 0, 15+va.Quote.Reserved-1
	if err = st.saveBudget(monthID, []string{id}, rule, target.PriceKey()); err != nil {
		t.Fatal(err)
	}
	if _, err = b.Preview(st, d, "b", uuid.NewString(), in); err == nil || !strings.Contains(err.Error(), "本月") {
		t.Fatal(err)
	}
	if _, err = st.PreviewBudget(va.Prompt, "another"); err == nil {
		t.Fatal("变更模型绕开月额度")
	}
	rule.MonthTokens++
	last := uuid.NewString()
	if err = st.saveBudget(last, []string{monthID}, rule, target.PriceKey()); err != nil {
		t.Fatal(err)
	}
	if q, err := st.PreviewBudget(va.Prompt, "another"); err != nil || q.Micros != 0 {
		t.Fatal(q, err)
	}
	v, err := a.Preview(st, d, "a", uuid.NewString(), in)
	if err != nil {
		t.Fatal(err)
	}
	if err = st.saveBudget(uuid.NewString(), []string{last}, domain.TutorLimits{Mode: "off"}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err = a.Run(ctx, st, d, "a", v.ID, in, uuid.NewString); err == nil || d.count.Load() != 1 {
		t.Fatal("旧预览绕过总开关")
	}
}

// TestTutorReservationRecovery 接收测试上下文 t，无返回值。网络中断、重启和重复核对不能自动重放或提前释放额度。
func TestTutorReservationRecovery(t *testing.T) {
	_, st := openTestPracticeStore(t)
	model := &tutorDouble{fail: true}
	gate := &application.TutorGate{}
	in := domain.TutorInput{Purpose: "coach", Mode: "quick", Text: "中断保留额度"}
	if err := st.saveBudget(uuid.NewString(), nil, domain.TutorLimits{Mode: "limited", MonthCalls: 1}, ""); err != nil {
		t.Fatal(err)
	}
	v, err := gate.Preview(st, model, "a", uuid.NewString(), in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = gate.Run(t.Context(), st, model, "a", v.ID, in, uuid.NewString); err == nil {
		t.Fatal("中断返回正常结果")
	}
	gate.Close()
	next := &application.TutorGate{}
	defer next.Close()
	day, _, err := st.budgetMeters(time.Now())
	if err != nil || day.Held != v.Quote.Reserved || day.Calls != 1 || day.Unpriced != 1 {
		t.Fatal(day, err)
	}
	if _, err = next.Preview(st, model, "b", uuid.NewString(), in); err == nil {
		t.Fatal("重启重新获得额度")
	}
	if next.Reconcile(st, "b", v.ID, false) == nil {
		t.Fatal("跨身份释放")
	}
	if err = next.Reconcile(st, "a", v.ID, false); err != nil {
		t.Fatal(err)
	}
	if next.Reconcile(st, "a", v.ID, true) == nil {
		t.Fatal("重复结算")
	}
	if _, err = next.Preview(st, model, "a", uuid.NewString(), in); err != nil || model.count.Load() != 1 {
		t.Fatal(err)
	}
}

// TestPartialTutorReceipt 接收测试上下文 t，无返回值。缺少输出用量时保留实际输入与预留差额，核对后不再展示待处理提示。
func TestPartialTutorReceipt(t *testing.T) {
	_, st := openTestPracticeStore(t)
	for _, amount := range []int{73, 117} {
		call := application.TutorCall{ID: uuid.NewString(), Started: time.Now().Unix(), State: "unknown", Quote: domain.TutorQuote{Reserved: 100}}
		if err := st.BeginTutor("a", call); err != nil {
			t.Fatal(err)
		}
		call.State, call.Input = "done", amount
		if err := st.EndTutor("a", call); err != nil {
			t.Fatal(err)
		}
		day, _, err := st.budgetMeters(time.Now())
		if err != nil || day.Tokens != int64(max(amount, 100)) || day.Held != int64(max(100-amount, 0)) || day.Micros != 0 {
			t.Fatal(day, err)
		}
		if calls, err := st.tutorCalls("a", true); err != nil || len(calls) != 1 || calls[0].Input != amount {
			t.Fatal(calls, err)
		}
		if err := st.ResolveTutor("a", call.ID, false); err != nil {
			t.Fatal(err)
		}
		if calls, err := st.tutorCalls("a", true); err != nil || len(calls) != 0 {
			t.Fatal(calls, err)
		}
	}
}

// TestPauseBudgetBranches 接收测试上下文 t，无返回值。已有记账分支与未绑定分支并发时，暂停必须保留原记账权。
func TestPauseBudgetBranches(t *testing.T) {
	service := uuid.NewString()
	policy, err := domain.ReplayBudgets([]domain.BudgetRule{
		{ID: uuid.NewString(), Seq: 1, TutorLimits: domain.TutorLimits{Mode: "manual"}},
		{ID: uuid.NewString(), Seq: 1, Service: service, TutorLimits: domain.TutorLimits{Mode: "limited", DayCalls: 5}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rule, err := policy.Revise(uuid.NewString(), policy.Heads, domain.TutorLimits{Mode: "off"}, service, "")
	if err != nil || rule.Service != service {
		t.Fatal(rule, err)
	}
}
