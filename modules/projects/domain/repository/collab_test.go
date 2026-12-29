// 本文件验证议题身份在平台迁移、账号差异和大整数编号下的边界。
package repository

import "testing"

// TestIssueTaskID 由 t（*testing.T）断言来源键稳定且区分不同身份，无返回值。
// 实例别名不一致、缺少身份仍生成值或不同对象串联都会使测试失败。
func TestIssueTaskID(t *testing.T) {
	const base = "https://forge.invalid"
	const id = 1 << 54
	key := IssueTaskID("p", "github", base, 1, id)
	if key == "" || key != IssueTaskID("p", "github", "https://FORGE.invalid:443/api/v3/", 1, id) {
		t.Fatal("等价的实例产生不同主键")
	}
	for _, other := range []string{
		IssueTaskID("p", "github", base, 1, id+1),
		IssueTaskID("p", "github", base, 2, id),
		IssueTaskID("p", "github", base+":8080", 1, id),
		IssueTaskID("p", "github", base+"/other", 1, id),
		IssueTaskID("q", "github", base, 1, id),
		IssueTaskID("p", "gitea", base, 1, id),
	} {
		if other == "" || key == other {
			t.Fatal("不同来源未隔离")
		}
	}
	if IssueTaskID("p", "github", "https://dummy@forge.invalid", 1, id) != "" || IssueTaskID("p", "github", base, 0, id) != "" {
		t.Fatal("缺失或携带认证的来源应拒绝导入")
	}
}
