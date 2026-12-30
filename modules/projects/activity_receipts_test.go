// 活动读取回归只构造项目自身的发布计划和本机回执，不调用 Git、远端平台或外部模块。
package projects

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"dashbord/modules/projects/domain/release"
)

// TestReceiptTimeline 接收 t（测试环境），无返回值。范围越界、无回执时推断时间、遗漏同刻记录或返回说明正文均会失败。
func TestReceiptTimeline(t *testing.T) {
	ctx := t.Context()
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "时间线"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateProject(Project{Name: "其他时间线"})
	if err != nil {
		t.Fatal(err)
	}
	const count = activityPageSize + 3
	for i := 0; i <= count; i++ {
		plan := release.Plan{ProjectID: p.ID, Target: strings.Repeat("a", 64), SHA: strings.Repeat("b", 40), Version: fmt.Sprintf("v1.0.%d", i), Notes: "内部说明"}
		if _, err := insertReleasePlan(s.db, plan, false); err != nil {
			t.Fatal(err)
		}
		// 最后一份只有计划。缺失回执不得以插入顺序或任务更新时间填充。
		if i == count {
			continue
		}
		key := releaseDigest("projects.release.receipt.v1", plan.Target, plan.Version)
		if err := s.recordReleaseReceipt(key, releaseReceipt{}, releaseReceipt{PlanID: plan.ID(), Local: true}); err != nil {
			t.Fatal(err)
		}
	}
	// 隔离库内以一次原子更新模拟同刻核实，无其他写者。日期区间采用左闭右开，边界由原始纳秒确定。
	at := time.Date(2026, 12, 30, 12, 0, 0, 123456789, time.UTC)
	if _, err = s.db.Exec("UPDATE projects_release_receipts SET verified_at=?", at.Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	req := activityRequest{Source: "receipt", Scope: "project", Merged: true, From: &at}
	if hits, err := s.localActivity(ctx, other.ID, req); err != nil || len(hits) != 0 {
		t.Fatal("回执越界", err)
	}
	req.Scope = "all"
	hits, err := s.localActivity(ctx, other.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	page, err := req.page(other.ID, hits)
	if err != nil || len(page.After) != activityPageSize || page.Next != page.After[activityPageSize-1] {
		t.Fatal("缺少按行定位", err)
	}
	for _, item := range page.Items {
		if item.Project != p.ID || !item.At.Equal(at) || strings.Contains(item.Title, "内部说明") {
			t.Fatal("错误摘要", item)
		}
	}
	// 首屏只有七条回执入选，其余由其他来源占用。下一页必须从第八条开始而非第二十一条。
	req.Cursor = page.After[6]
	rest, err := s.localActivity(ctx, other.ID, req)
	if err != nil || len(rest) != count-7 || rest[0].ID != page.Items[7].ID {
		t.Fatal("跨页跳过回执", err)
	}
	req.Cursor, req.From, req.To = "", nil, &at
	if hits, err := s.localActivity(ctx, other.ID, req); err != nil || len(hits) != 0 {
		t.Fatal("日期右界被包含", err)
	}
}

// TestReceiptEvidence 接收 t（测试环境），无返回值。待确认平台请求不能被标为发布成功，冲突与无日期记录不得展示。
func TestReceiptEvidence(t *testing.T) {
	entry := releaseEntry{Local: true, Remote: true, State: "pending", Verified: "2026-12-30T08:00:00Z"}
	if _, label, ok := verifiedReceipt(entry); !ok || !strings.Contains(label, "平台待确认") || strings.Contains(label, "已发布") {
		t.Fatal(label)
	}
	entry.Conflict = true
	if _, _, ok := verifiedReceipt(entry); ok {
		t.Fatal("冲突仍可见")
	}
	entry.Conflict, entry.Verified = false, ""
	if _, _, ok := verifiedReceipt(entry); ok {
		t.Fatal("推算了缺失的时间")
	}
}
