// 部署列表对可选项目能力的依赖仅限当次查询。检查缺项与拒绝时的降级，禁止回退至配置读取。
package deploystore

import (
	"errors"
	"testing"
)

// TestListSummaryFallback 接收 t（独立测试库），无返回值。重复申请、跨请求沿用摘要、串项或访问单条配置均失败。
func TestListSummaryFallback(t *testing.T) {
	f := openFixture(t)
	calls := 0
	// forbidden 接收 id（项目标识），误用单项端口直接报错，不返回项目配置。
	forbidden := func(id string) (*Project, error) { t.Fatal("不应逐项读取", id); return nil, ErrNotFound }
	f.st.hooks.GetProject = forbidden
	f.st.hooks.ProjectSummary = forbidden
	// batch 接收 ids（去重项目），首次只允许一项，第二次模拟整批拒绝。返回投影与授权结果。
	batch := func(ids []string) (map[string]*Project, error) {
		calls++
		if len(ids) != 2 || ids[0] != "one" || ids[1] != "two" {
			t.Fatal("去重失效", ids)
		}
		if calls == 1 {
			return map[string]*Project{"one": {ID: "one", Name: "展示"}, "two": {ID: "other", Name: "错项"}}, nil
		}
		return nil, errors.New("权限已收回")
	}
	f.st.hooks.ProjectSummaries = batch
	for round := 0; round < 2; round++ {
		all := []Deployment{{ProjectID: "one"}, {ProjectID: "one"}, {ProjectID: "two"}, {}}
		cache := f.st.listProjectSummaries(all)
		for i := range all {
			got := f.st.fillProject(&all[i], cache)
			if got != (round == 0 && i < 2) {
				t.Fatal("错误复用或漏读项目", round, i)
			}
		}
	}
	if calls != 2 {
		t.Fatal("批次数量异常", calls)
	}
}
