// 源码回跳仅允许可验证的固定提交，公开包不能携带设备间同步的私有引用。
package domain

import (
	"strings"
	"testing"
)

// TestPinnedMaterial 接收测试上下文 t，无返回值。位置校验、改绑保护或公开裁剪不符合预期时失败。
func TestPinnedMaterial(t *testing.T) {
	s := MaterialSource{Format: "repository", Repo: "11111111-1111-4111-8111-111111111111", Path: "src/path.c", Symbol: "start", Line: 2, Edition: strings.Repeat("a", 40)}
	if err := s.validate(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../path.c", "/path.c", "C:/path.c", "path.txt", "src/../path.c"} {
		bad := s
		bad.Path = name
		if bad.validate() == nil {
			t.Fatal("未拒绝非仓库位置", name)
		}
	}
	c := MaterialCommand{Material: "m", Parents: []string{"p"}, ID: "next", Value: MaterialValue{Title: "入口", Source: s}}
	rows := []MaterialRevision{{MaterialCommand: MaterialCommand{ID: "p", Material: c.Material, Value: c.Value}}}
	if !c.NeedsCodeCheck(nil) || c.NeedsCodeCheck(rows) {
		t.Fatal("新绑定或保留引用判断有误")
	}
	c.Value.Source.Line++
	if !c.NeedsCodeCheck(rows) {
		t.Fatal("行号变化后沿用了旧确认")
	}
	state := MaterialState{Material: c.Material, Value: c.Value}
	for _, include := range []bool{false, true} {
		entry := state.PublicEntry(include)
		if entry.Source != (MaterialSource{Format: s.Format}) {
			t.Fatal("泄漏私有定位")
		}
		entry.Source = s
		if NewMaterialPack([]PublicMaterial{entry}).CheckManifest() == nil {
			t.Fatal("允许导入私有仓库引用")
		}
	}
}
