// 阅读定位仅依赖本模块的消息与临时目录，不导入任何项目业务代码或测试工具。
package codelab

import "testing"

// TestBoundReader 输入 t（测试上下文），无返回值。目录漂移、项目错位、范围越界或重复绑定仍能打开时失败。
func TestBoundReader(t *testing.T) {
	ref := ProjectRef{ID: "p", LocalDir: t.TempDir()}
	repo := CodelabRepo{ID: "r", Source: "project", ProjectID: ref.ID, LocalDir: ref.LocalDir, Subdir: "src"}
	target := readerTarget{ProjectID: ref.ID, File: "src/example.txt", Line: 1}
	if boundReader(ref, []CodelabRepo{repo}, target) != repo.ID {
		t.Fatal("有效绑定未识别")
	}
	if boundReader(ref, []CodelabRepo{repo, repo}, target) != "" {
		t.Fatal("绑定不唯一")
	}
	other := ref
	other.LocalDir = t.TempDir()
	if boundReader(other, []CodelabRepo{repo}, target) != "" {
		t.Fatal("绑定目录已变化")
	}
	target.File = "src-copy/example.txt"
	if boundReader(ref, []CodelabRepo{repo}, target) != "" {
		t.Fatal("跨出阅读范围")
	}
	target.ProjectID = "another"
	target.File = "src/example.txt"
	if boundReader(ref, []CodelabRepo{repo}, target) != "" {
		t.Fatal("选择了错误的项目")
	}
}
