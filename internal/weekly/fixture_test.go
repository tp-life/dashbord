// 周报测试只构造本地端口和消息样本，不装配任何其他业务模块或旗舰数据库。
package weekly_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	"dashbord/internal/weekly"
	"dashbord/internal/weekly/preferences"
)

// memoryRepo 在单个测试内保存设置和本机状态，仅供串行用例使用。
type memoryRepo struct {
	cfg preferences.WeeklyReviewSettings
	loc preferences.WeeklyReviewLocal
}

// GetWeeklyReviewSettings 无参数，返回当前选择，无错误。
func (s *memoryRepo) GetWeeklyReviewSettings() (preferences.WeeklyReviewSettings, error) {
	return s.cfg, nil
}

// SaveWeeklyReviewSettings 接收 cfg（preferences.WeeklyReviewSettings），替换当前选择，返回空错误。
func (s *memoryRepo) SaveWeeklyReviewSettings(cfg preferences.WeeklyReviewSettings) error {
	s.cfg = cfg
	return nil
}

// GetWeeklyReviewLocal 无参数，返回测试调度状态，无错误。
func (s *memoryRepo) GetWeeklyReviewLocal() (preferences.WeeklyReviewLocal, error) { return s.loc, nil }

// SaveWeeklyReviewLocal 接收 loc（preferences.WeeklyReviewLocal），替换本机状态，返回空错误。
func (s *memoryRepo) SaveWeeklyReviewLocal(loc preferences.WeeklyReviewLocal) error {
	s.loc = loc
	return nil
}

// ActivityCounts 接收上下文与三个时间边界，本场景未安排活动，返回两个零，无错误。
func (*memoryRepo) ActivityCounts(context.Context, time.Time, time.Time, time.Time) (int, int, error) {
	return 0, 0, nil
}

// reporter 用独立消息验证过滤、去重与失败隔离。
type reporter struct {
	module.Module
	id  string
	err error
}

// ID 无参数，返回样本来源名，无错误。
func (r reporter) ID() string { return r.id }

// WeeklyStats 接收上下文和时间范围，返回样本统计或预置错误。
func (r reporter) WeeklyStats(context.Context, time.Time, time.Time) (module.WeeklySection, error) {
	return module.WeeklySection{Module: r.id, Title: r.id, Metrics: []module.WeeklyMetric{{Label: "记录", Current: 1}}}, r.err
}

// reportFixture 仅模拟一份文档的版本交换，真实目录校验由提供方独立覆盖。
type reportFixture struct {
	ID      string    `json:"id"`
	Parent  string    `json:"parent_id"`
	Title   string    `json:"title"`
	Content string    `json:"content"`
	Version time.Time `json:"updated_at"`
	Found   bool      `json:"found"`
}

// exchange 接收 ctx（context.Context）、内核身份和原生参数，返回消息字节或契约不匹配错误。
func (f *reportFixture) exchange(ctx context.Context, c broker.Caller, arg any) (any, error) {
	var req struct {
		reportFixture
		Expected     *time.Time `json:"expected_updated_at"`
		CreateParent bool       `json:"create_parent"`
	}
	data, ok := arg.(json.RawMessage)
	if !ok || c.ID != "weekly" || json.Unmarshal(data, &req) != nil || req.Parent != preferences.WeeklyReviewRootID() {
		return nil, errors.New("消息越界")
	}
	if req.Content != "" {
		if !req.CreateParent || f.Found != (req.Expected != nil) || f.Found && (req.ID != f.ID || !f.Version.Equal(*req.Expected)) {
			return nil, errors.New("原版本有误")
		}
		req.Version = f.Version.Add(time.Hour)
		req.Found = true
		*f = req.reportFixture
	}
	return json.Marshal(f)
}

// newWeeklyTestEnv 接收 t（*testing.T），返回独立内存仓储、单周消息样本和服务。能力注册失败时终止用例。
func newWeeklyTestEnv(t *testing.T) (*memoryRepo, *reportFixture, *weekly.Module) {
	t.Helper()
	st := &memoryRepo{cfg: preferences.DefaultWeeklyReviewSettings()}
	f := &reportFixture{}
	w := weekly.New(st, reporter{id: "notes"})
	// 测试总线默认启用已登记的来源，停用路径由消费方的开关控制。
	w.Broker = broker.New(func(string) bool { return true }, nil)
	for _, effect := range []string{"read", "write"} {
		spec := module.CapabilitySpec{ID: "notes.review_" + effect + ".v1", Title: "周报样本", Effect: effect, Visibility: "compiled_only"}
		if err := w.Broker.ProvideWithLocal("notes", spec, nil, f.exchange); err != nil {
			t.Fatal(err)
		}
	}
	return st, f, w
}
