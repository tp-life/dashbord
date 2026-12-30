// 通过已迁移临时库验证本机通知的授权、限频与内容隔离，不接触工作台真实通道。
package practice

import (
	"context"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	"testing"
	"time"
)

// TestAdviceDelivery 接收测试上下文，无返回值。缺少许可、撤权、频率、消息内容或暂停保护不符合预期时终止。
func TestAdviceDelivery(t *testing.T) {
	_, s := openTestPracticeStore(t)
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	day := domain.Day{Zone: "UTC", Date: "2026-12-22"}
	item := domain.Task{Ref: "local", Kind: "manual", Minutes: 25, Title: "绝对不要转发的题目"}
	item.ID = item.TaskID(day)
	e := domain.StudyEvent{ID: uuid.NewString(), Day: day, Seq: 1, Focus: &domain.Focus{Task: item, Started: now.Add(-time.Hour).Unix(), Mode: "deep", Work: 25, Rest: 5}}
	if err := e.Validate(); err != nil {
		t.Fatal(err)
	}
	// 在临时事务仓储中写入唯一的中断学习事实，返回持久化错误。
	if err := s.write(func(u *Store) error { return u.AppendStudy(e) }); err != nil {
		t.Fatal(err)
	}
	rule := domain.AdviceRule{ID: uuid.NewString(), Personalized: true, Level: "active", Limit: 2, From: "22:00", Until: "08:00"}
	if err := s.saveAdvice(rule); err != nil {
		t.Fatal(err)
	}
	var got []AdviceNoticeV1
	m := Module{Store: s,
		// 无参数，返回测试时刻，允许推进时钟检查跨日条件，无错误。
		Now: func() time.Time { return now },
		// 无参数，模拟始终可用的已安装通道，无错误。
		AdviceAvailable: func() bool { return true },
		// 接收发送上下文与通用提示，保存在本地列表，返回成功，不访问外部服务。
		NotifyAdviceV1: func(_ context.Context, msg AdviceNoticeV1) error { got = append(got, msg); return nil }}
	ctx := t.Context()
	// check 接收预期累计消息数，执行一次后台检查，无返回值。任何意外消息或存储错误均失败。
	check := func(want int) {
		t.Helper()
		if err := m.deliverAdvice(ctx); err != nil || len(got) != want {
			t.Fatal(err, got)
		}
	}
	check(0)
	if err := s.grantAdvice(ctx, rule.ID); err != nil {
		t.Fatal(err)
	}
	check(1)
	if got[0].Body != "有一条学习建议，可在今日计划中查看。" || got[0].URL != "/#practice/today" {
		t.Fatal(got)
	}
	check(1)
	now = now.Add(3 * time.Hour)
	check(1)
	now = now.Add(10 * time.Hour)
	if out, err := m.advice(ctx, "home", ""); err != nil || out.Hold != "免打扰时段" || len(out.Tips) > 0 {
		t.Fatal(out, err)
	}
	if out, err := m.advice(ctx, "manual", ""); err != nil || len(out.Tips) != 1 {
		t.Fatal(out, err)
	}
	now = now.Add(12 * time.Hour)
	if err := s.grantAdvice(ctx, ""); err != nil {
		t.Fatal(err)
	}
	check(1)
	if err := s.grantAdvice(ctx, rule.ID); err != nil {
		t.Fatal(err)
	}
	check(2)
}
