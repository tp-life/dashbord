// 预演回归测试禁止环境值和站点秘密进入接口结果。
package deploy

import (
	"dashbord/modules/deploy/model"
	"strings"
	"testing"
)

// TestPreviewRedaction 验证新增、修改、移除和片段行范围。参数 t 为测试上下文，无返回值，泄密或分类错误即失败。
func TestPreviewRedaction(t *testing.T) {
	changes := envChanges("A=secret\nB=1\nC=unchanged\n# secret=2", []deploymodel.EnvVar{{Key: "A", Value: "other"}, {Key: "C", Value: "unchanged"}, {Key: "D"}})
	if strings.Join(changes, ",") != "+ D,~ A,− B" {
		t.Fatal(changes)
	}
	if got := snippetChanges("a\nsecret\nb\n", "a\nx\ny\nb\n"); got != "第 2 行起，替换 1 行为 2 行" {
		t.Fatal(got)
	}
}
