// 预览与受理使用本模块自己的本机夹具。所有失败路径都应在创建后台任务或触及远端之前停止。
package tasks

import (
	"errors"
	"testing"
	"time"

	"dashbord/modules/deploy/deploytest"
	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
	"dashbord/modules/hostkit/model"
	"github.com/google/uuid"
)

// TestDeliveryReviewScope 接收 t（*testing.T），无返回值。逐项核对无令牌、过期、重启、切换参数和环境更名的失效边界。
func TestDeliveryReviewScope(t *testing.T) {
	st := deploytest.Open(t)
	p, err := st.CreateProject(records.Project{Name: "发布核对", Slug: "review", ServiceType: "static"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := st.CreateDeployment(deploymodel.Deployment{ProjectID: p.ID, HostID: model.LocalHostID, ProcessMode: "static", RemoteDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	envs, err := st.ListEnvironments(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	d, err = st.AssignEnvironment(t.Context(), *d, envs[3])
	if err != nil {
		t.Fatal(err)
	}
	m := NewDeployManager(st, nil)
	req := DeployTaskRequest{RequestID: uuid.NewString(), Kind: "single", DeploymentID: d.ID, ExpectedVersions: delivery.TargetVersions{d.ID: d.UpdatedAt}, Action: "config_sync"}
	if _, err = m.Start(req); !errors.Is(err, delivery.ErrReviewRequired) {
		t.Fatalf("缺少确认仍被受理 %v", err)
	}
	view, err := m.PrepareReview(t.Context(), req)
	if err != nil || view.Level != delivery.Assisted || len(view.Targets) != 1 || view.Targets[0].Risk != "production" || view.Targets[0].HostID != d.HostID {
		t.Fatalf("预览错误 %v %v", view, err)
	}
	req.Confirmation = view.Confirmation
	req.digest, err = req.inputDigest()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.confirmReview(t.Context(), req); !errors.Is(err, delivery.ErrReviewRequired) {
		t.Fatal("未明确确认警告时仍允许执行")
	}
	req.AcknowledgeWarnings = true
	if _, err = m.confirmReview(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	changed := req
	changed.Action = "deploy"
	if _, err = m.Start(changed); !errors.Is(err, delivery.ErrReviewRequired) {
		t.Fatalf("替换动作后仍有效 %v", err)
	}
	if _, ok := m.reviews[req.Confirmation]; ok {
		t.Fatal("拒绝提交后仍能使用原确认号")
	}
	// 为重启和过期情形重新申请有效许可，防止误用上一步已撤销的确认，导致两个失败场景无条件通过。
	view, err = m.PrepareReview(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	req.Confirmation = view.Confirmation
	if _, err = NewDeployManager(st, nil).Start(req); !errors.Is(err, delivery.ErrReviewRequired) {
		t.Fatal("本机重启未清除许可")
	}
	// 独占的测试管理器尚无工作协程，直接推进许可到期时间，不通过定时等待制造竞态。
	permit := m.reviews[req.Confirmation]
	permit.expires = time.Now().Add(-time.Minute)
	m.reviews[req.Confirmation] = permit
	if _, err = m.Start(req); !errors.Is(err, delivery.ErrReviewRequired) {
		t.Fatal("过期许可仍有效")
	}
	view, err = m.PrepareReview(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	req.Confirmation = view.Confirmation
	renamed := envs[3]
	renamed.Name = "正式环境"
	if _, err = st.SaveEnvironment(t.Context(), renamed, envs[3].Name); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Start(req); !errors.Is(err, delivery.ErrReviewRequired) {
		t.Fatalf("改名后仍认可旧计划 %v", err)
	}
	if _, err = st.SaveEnvironment(t.Context(), envs[3], renamed.Name); err != nil {
		t.Fatal(err)
	}
	if _, err = m.confirmReview(t.Context(), req); !errors.Is(err, delivery.ErrReviewRequired) {
		t.Fatal("恢复环境原名后旧确认重新生效")
	}
	// 同一任务号若改为逐步手工确认，旧窗口必须失效。尝试提交旧号不能误删新窗口的确认。
	first, err := m.PrepareReview(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	req.Confirmation = first.Confirmation
	manual := req
	manual.Level = delivery.Manual
	next, err := m.PrepareReview(t.Context(), manual)
	if err != nil || next.Confirmation == first.Confirmation {
		t.Fatal("未独立签发手工预览", err)
	}
	if _, err = m.Start(req); !errors.Is(err, delivery.ErrReviewRequired) {
		t.Fatal("同号新计划签发后旧确认仍可执行", err)
	}
	manual.Confirmation = next.Confirmation
	manual.digest, err = manual.inputDigest()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.confirmReview(t.Context(), manual); err != nil {
		t.Fatal("拒绝旧确认误伤新许可", err)
	}
	// 不同任务号可同时待确认。停用整个模块必须一起撤销 L1 和 L2，之后只允许重新预览。
	req.RequestID = uuid.NewString()
	other, err := m.PrepareReview(t.Context(), req)
	if err != nil || len(m.reviews) != 2 {
		t.Fatal("独立任务许可被互相替代", err)
	}
	req.Confirmation = other.Confirmation
	m.SetDeliveryEnabled(false)
	if _, err = m.PrepareReview(t.Context(), req); !errors.Is(err, delivery.ErrReviewRequired) || len(m.reviews) != 0 {
		t.Fatal("停用后仍持有或签发许可", err)
	}
	m.SetDeliveryEnabled(true)
	defer m.SetDeliveryEnabled(false)
	for _, old := range []DeployTaskRequest{manual, req} {
		if _, err = m.Start(old); !errors.Is(err, delivery.ErrReviewRequired) {
			t.Fatal("重新启用后旧许可复活", old.Level, err)
		}
		if receipt, err := st.DeliveryReceipt(old.RequestID); err != nil || receipt != nil {
			t.Fatal("旧许可产生执行回执", err)
		}
	}
	if _, err = m.PrepareReview(t.Context(), req); err != nil {
		t.Fatal("重新启用后无法重新预览", err)
	}
	if receipt, err := st.DeliveryReceipt(req.RequestID); err != nil || receipt != nil || len(m.List(false)) != 0 {
		t.Fatal("预览或拒绝不应留下执行记录")
	}
}
