// 发布授权样本只构造领域证据，不启动进程、读写配置或请求真实主机。
package delivery

import (
	"strings"
	"testing"
	"time"
)

// TestReviewLevels 接收 t（*testing.T），无返回值。默认等级、人工范围和不完整的自动授权判断错误时报告失败。
func TestReviewLevels(t *testing.T) {
	a := Authorization{Targets: 1, Action: "deploy"}
	if level, err := a.HumanReview(); err != nil || level != Assisted {
		t.Fatal("默认使用 L2")
	}
	a.Level = Manual
	a.Build = true
	if _, err := a.HumanReview(); err == nil {
		t.Fatal("L1 不应合并构建与发布")
	}
	a.Build = false
	if _, err := a.HumanReview(); err != nil {
		t.Fatal(err)
	}
	a.Level = Conditional
	if _, err := a.HumanReview(); err == nil {
		t.Fatal("客户端不能自行声明自动发布")
	}
	now := time.Now().UTC()
	run := CheckRun{Provider: "github", Run: 123, Workflow: 1, Attempt: 1, Branch: "main", Commit: strings.Repeat("a", 40), Updated: now, Matched: true, BranchHead: true, Revision: strings.Repeat("b", 64)}
	plan := ConditionalPlan{Device: "device", Host: "host", Instance: "instance", Artifact: "archive", Digest: strings.Repeat("c", 64), Run: run, From: now}
	var g AutomaticGrant
	var e AutomaticEvidence
	for _, risk := range []string{"", "staging", "production", "unknown", "development", "test"} {
		plan.Environment = Environment{ID: "env", ProjectID: "project", Name: "自定义", Risk: risk}
		g = plan.Grant()
		key, _ := plan.ExecutionKey()
		e = AutomaticEvidence{Device: g.Device, Instance: g.Instance, Branch: g.Branch, Check: g.Check, Commit: run.Commit, CheckedCommit: run.Commit, ExecutionKey: key, LeaseUntil: g.Until, Passed: true, Exclusive: true, Recoverable: true,
			Host: plan.Host, Artifact: plan.Artifact, Digest: plan.Digest, Run: run, Environment: plan.Environment}
		err := a.AllowAutomatic(g, e, now)
		if (err == nil) != (risk == "development" || risk == "test") {
			t.Fatalf("错误的风险判定 %s", risk)
		}
	}
	// 换设备、导入同包或推迟时间都不能绕过目标侧的单次登记；新内容必须另行确认。
	other := plan
	other.Device, other.Artifact, other.From = "another", "imported", now.Add(24*time.Hour)
	key, err := other.ExecutionKey()
	if err != nil || key != e.ExecutionKey || other.CheckScheduled(now) != nil || plan.CheckScheduled(now) == nil {
		t.Fatal("跨设备任务号或授权时段不一致")
	}
	other.From = other.From.Add(time.Second)
	other.Digest = strings.Repeat("d", 64)
	if key, err = other.ExecutionKey(); err != nil || key == e.ExecutionKey || other.CheckScheduled(now) == nil {
		t.Fatal("不同内容或超长时段未识别")
	}
	other.Run.BranchHead = false
	if _, err = other.ExecutionKey(); err == nil {
		t.Fatal("分支已变化仍然允许定时")
	}
	if a.AllowAutomatic(g, e, g.Until) == nil {
		t.Fatal("过期时仍然自动发布")
	}
	for i := 0; i < 11; i++ {
		bad := e
		switch i {
		case 0:
			bad.Device = "elsewhere"
		case 1:
			bad.Exclusive = false
		case 2:
			bad.Recoverable = false
		case 3:
			bad.CheckedCommit = "old"
		case 4:
			bad.Branch = "other"
		case 5:
			bad.Instance = "other"
		case 6:
			bad.Run.BranchHead = false
		case 7:
			bad.Run.Workflow++
		case 8:
			bad.Host = "other"
		case 9:
			bad.Artifact = "other"
		case 10:
			bad.Digest = strings.Repeat("f", 64)
		}
		if a.AllowAutomatic(g, bad, now) == nil {
			t.Fatalf("未拒绝不匹配的证据 %d", i)
		}
	}
}
