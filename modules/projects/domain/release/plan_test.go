// 本文件验证版本计划的身份、版本语法和缺失标签规则，不访问 Git、网络或存储。
package release

import (
	"strings"
	"testing"
)

// TestReleasePlan 用 t（*testing.T）覆盖非法预发布标识、构建元数据及不同提交算法。
// 无返回值。非法选项可提交、内容变化仍共享计划或已核验标签可被擅自重建时失败。
func TestReleasePlan(t *testing.T) {
	p := Plan{ProjectID: "p", Target: strings.Repeat("a", 64), SHA: strings.Repeat("b", 40), Version: "v0.1.0-rc.1+build-001", Push: true, Create: true, Prerelease: true}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"v01.2.3", "v1.0.0-00", "1.0.0-rc..2", "v1.2.3+", "v1.2.0-rc.lock", "HEAD", "v1.2.3^{}"} {
		other := p
		other.Version = v
		if other.Validate() == nil {
			t.Fatal("非法版本通过", v)
		}
	}
	other := p
	other.SHA = strings.Repeat("f", 64)
	if other.Validate() != nil || other.ID() == p.ID() {
		t.Fatal("不同完整提交没有独立身份")
	}
	other.SHA = "deadbeef"
	if other.Validate() == nil {
		t.Fatal("短提交通过")
	}
	other = p
	other.Push = false
	if other.Validate() == nil {
		t.Fatal("平台发布缺少推送")
	}
	if _, err := p.CheckTag("", "远端", true); err == nil {
		t.Fatal("丢失的已发布标签被允许重建")
	}
	if reuse, err := p.CheckTag(p.SHA, "本地", false); !reuse || err != nil {
		t.Fatal("无法复用已存在的标签", err)
	}
}

// TestNextVersion 接收 t（*testing.T），无返回值。建议丢失精度、绕过格式检查或误升预发布版本时失败。
func TestNextVersion(t *testing.T) {
	for _, tc := range []struct{ tag, level, want string }{
		{"", "patch", "v0.0.1"},
		{"0.9.1", "major", "0.10.0"},
		{"v1.2.3-rc.1+build-01", "major", "v1.2.3"},
		{"1.2.3+build-01", "minor", "1.3.0"},
		{"v1.2.99999999999999999999", "patch", "v1.2.100000000000000000000"},
		{"v1.2." + strings.Repeat("9", 235), "patch", ""},
		{"v01.2.3", "patch", ""},
		{"v1.2.3-beta.01", "minor", ""},
		{"v1.2.3", "unknown", ""},
	} {
		if got := NextVersion(tc.tag, tc.level); got != tc.want {
			t.Errorf("NextVersion(%q, %q) = %q, want %q", tc.tag, tc.level, got, tc.want)
		}
	}
}
