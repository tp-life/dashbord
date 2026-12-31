// 使用部署自己的归档和只读运行端口模拟预检。全程不创建真实发布任务，不访问平台或目标机器。
package tasks

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dashbord/modules/deploy/deployer"
	"dashbord/modules/deploy/deploytest"
	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
	"dashbord/modules/hostkit/model"
	"github.com/google/uuid"
)

// runFixture 固定平台响应，只允许一份归档与项目。变化版本用于模拟同一运行的账号或仓库漂移。
type runFixture struct {
	project, digest string
	run             delivery.CheckRun
	queries         int
	// 单次回调用于精准复现读取平台期间的启停或重入，无需睡眠和后台协程。
	duringRead func()
}

// ReadCheckRun 接收 ctx（预检上下文）、project、id、commit 和 digest（范围），返回模拟运行或选包不匹配错误。
func (f *runFixture) ReadCheckRun(ctx context.Context, project string, id int64, commit, digest string) (delivery.CheckRun, error) {
	f.queries++
	if run := f.duringRead; run != nil {
		f.duringRead = nil
		run()
	}
	if ctx.Err() != nil || project != f.project || id != f.run.Run || commit != f.run.Commit || digest != f.digest {
		return delivery.CheckRun{}, delivery.ErrRunEvidence
	}
	return f.run, nil
}

// TestArchiveCIReview 接收 t（*testing.T，测试上下文），无返回值。确认必须重新采样且账号、提交、尝试与归档都不可变。
func TestArchiveCIReview(t *testing.T) {
	st := deploytest.Open(t)
	p, err := st.CreateProject(records.Project{Name: "指定运行", Slug: "run-check", ServiceType: "static"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := st.CreateDeployment(deploymodel.Deployment{ProjectID: p.ID, HostID: model.LocalHostID, ProcessMode: "static", RemoteDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	h, err := st.GetHost(d.HostID)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "demo.tar.gz")
	content := []byte("本机归档")
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
	source := deploymodel.Artifact{ProjectID: p.ID, Version: "v1", Arch: h.TargetPlatform(), GitCommit: strings.Repeat("a", 40), SHA256: fmt.Sprintf("%x", sha256.Sum256(content)), FilePath: path}
	a, err := st.CreateArtifact(source)
	if err != nil {
		t.Fatal(err)
	}
	m := NewDeployManager(st, &deployer.Engine{Store: st, ArtifactsDir: dir})
	req := DeployTaskRequest{Kind: "single", RequestID: uuid.NewString(), ProjectID: p.ID, DeploymentID: d.ID,
		ExpectedVersions: delivery.TargetVersions{d.ID: d.UpdatedAt}, Action: "deploy", ArtifactID: a.ID, ArtifactSHA256: a.SHA256, CIRun: "123"}
	if _, err = m.PrepareReview(t.Context(), req); !errors.Is(err, delivery.ErrRunEvidence) {
		t.Fatal("缺少能力时继续发布", err)
	}
	f := &runFixture{project: p.ID, digest: a.SHA256, run: delivery.CheckRun{Provider: "github", Run: 123, Workflow: 99, Attempt: 1, Branch: "main", Updated: time.Now().UTC(), Commit: a.GitCommit, Revision: strings.Repeat("b", 64)}}
	m.Checks = f
	// 列表和预览之间若发生归档替换，应在访问外部平台之前中止，不能用新包的证据替换用户原选择。
	wrong := req
	wrong.ArtifactSHA256 = strings.Repeat("f", 64)
	if _, err = m.PrepareReview(t.Context(), wrong); !errors.Is(err, delivery.ErrReviewRequired) || f.queries != 0 {
		t.Fatal("所选归档摘要变化仍进入平台核对", err)
	}
	plan, err := m.PrepareReview(t.Context(), req)
	if err != nil || plan.CI == nil || plan.CI.Matched || f.queries != 1 ||
		plan.ProjectID != p.ID || plan.ArtifactID != a.ID || plan.SHA256 != a.SHA256 || plan.InputSHA256 != "" ||
		plan.ArtifactVersion != a.Version || plan.ArtifactArch != a.Arch || plan.ArtifactCommit != a.GitCommit {
		t.Fatal("未按原包查询", err)
	}
	raw, err := json.Marshal(plan)
	if err != nil || strings.Contains(string(raw), f.run.Revision) {
		t.Fatal("公开了内部版本")
	}
	req.Confirmation = plan.Confirmation
	req.AcknowledgeWarnings = true
	req.digest, err = req.inputDigest()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.confirmReview(t.Context(), req); err != nil || f.queries != 2 {
		t.Fatal("确认未重新读取", err)
	}
	original := f.run
	f.run.Revision = strings.Repeat("c", 64)
	if _, err = m.confirmReview(t.Context(), req); !errors.Is(err, delivery.ErrReviewRequired) {
		t.Fatal("来源变化未失效", err)
	}
	f.run = original
	f.run.Attempt++
	if _, err = m.confirmReview(t.Context(), req); !errors.Is(err, delivery.ErrReviewRequired) {
		t.Fatal("重跑后仍可确认", err)
	}
	f.run = original
	// 无参、无返回值。模拟慢请求尚未取回 CI 时，另一窗口已为同一任务完成新预览，失败直接终止测试。
	var latest DeliveryReview
	f.duringRead = func() {
		var readErr error
		latest, readErr = m.PrepareReview(t.Context(), req)
		if readErr != nil {
			t.Fatal(readErr)
		}
	}
	if _, err = m.PrepareReview(t.Context(), req); !errors.Is(err, delivery.ErrReviewRequired) {
		t.Fatal("迟到的预览替换了新确认", err)
	}
	req.Confirmation = latest.Confirmation
	if _, err = m.confirmReview(t.Context(), req); err != nil {
		t.Fatal("新确认无法使用", err)
	}
	// 无参、无返回值。在旧请求读 CI 时，新窗口完成预览后断开。撤销只能清除许可，
	// 不能使旧请求再次取得同一任务号的签发资格。新预览失败直接终止用例。
	f.duringRead = func() {
		next, readErr := m.PrepareReview(t.Context(), req)
		if readErr != nil {
			t.Fatal(readErr)
		}
		m.DiscardReview(next.Confirmation)
	}
	if _, err = m.PrepareReview(t.Context(), req); !errors.Is(err, delivery.ErrReviewRequired) || len(m.reviews) != 0 {
		t.Fatal("新窗口断开后旧请求重新签发了确认", err)
	}
	// 请求体和权限检查可能等到重启后才完成。两种旧请求都应在访问平台之前被拒绝。
	early := m.BeginReview()
	m.SetDeliveryEnabled(false)
	disabled := m.BeginReview()
	m.SetDeliveryEnabled(true)
	for _, stale := range []ReviewAttempt{early, disabled} {
		queries := f.queries
		if _, err = stale.Prepare(t.Context(), req); !errors.Is(err, delivery.ErrReviewRequired) || queries != f.queries {
			t.Fatal("入口等待跨越停用后仍进入取证", err)
		}
	}
	// 无参、无返回值或错误。在同一次人工预览中关闭并重开模块，验证只检查当前开关值不足以隔离旧响应。
	f.duringRead = func() {
		m.SetDeliveryEnabled(false)
		m.SetDeliveryEnabled(true)
	}
	defer m.SetDeliveryEnabled(false)
	if _, err = m.PrepareReview(t.Context(), req); !errors.Is(err, delivery.ErrReviewRequired) || len(m.reviews) != 0 {
		t.Fatal("跨越模块重启的预览仍能签发", err)
	}
	// 再次取得有效许可，避免用已经失效的确认号误判下面的包体替换检查。
	plan, err = m.PrepareReview(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	req.Confirmation = plan.Confirmation
	if err = os.WriteFile(path, []byte("已替换"), 0600); err != nil {
		t.Fatal(err)
	}
	before := f.queries
	if _, err = m.confirmReview(t.Context(), req); err == nil || f.queries != before {
		t.Fatal("未先阻止归档替换")
	}
}
