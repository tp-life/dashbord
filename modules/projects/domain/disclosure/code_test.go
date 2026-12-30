// 单文件授权的领域用例只构造内存文本，验证不同来源不能共享隐式范围。
package disclosure

import (
	"strings"
	"testing"
)

// TestSingleCodeSelection 接收 t（*testing.T），无返回值。身份缺失、正文越界、密钥中段或敏感路径获准时失败。
func TestSingleCodeSelection(t *testing.T) {
	s := CodeSelection{Commit: strings.Repeat("a", 40), File: strings.Repeat("b", 64), Mode: "code", From: 2, To: 80}
	content, err := SourceText([]byte("excluded\r\nshown\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	text, err := s.Extract(content)
	if err != nil || text != "源码（第 2 至 2 行）\nshown" {
		t.Fatal(text, err)
	}
	for _, name := range []string{".ssh/key.go", "../plain.go", "settings.ts", "test/.env.go", "data.pem", "bundle.min.js", "db.json"} {
		if AllowedSource(name) {
			t.Fatal("未阻止敏感或未知路径", name)
		}
	}
	for _, raw := range []string{"-----BEGIN PRIVATE KEY-----\nfragment\n-----END PRIVATE KEY-----", "a\x00b", strings.Repeat("a", 256<<10) + "x"} {
		if _, err = SourceText([]byte(raw)); err == nil {
			t.Fatal("不允许的文件类型进入选段")
		}
	}
	s.To = 82
	if s.Validate() == nil {
		t.Fatal("行数超限")
	}
	s.Mode = "diff"
	if s.Validate() == nil {
		t.Fatal("差异仍接受源码行号")
	}
	s.From, s.To = 0, 0
	if s.Validate() != nil {
		t.Fatal("差异选择无效")
	}
}

// TestShortDiffPrivacy 接收 t（*testing.T），无返回值。泄露文件头或函数上下文、丢弃敏感行后继续发送、超限仍截断时失败。
func TestShortDiffPrivacy(t *testing.T) {
	patch := "diff --git a/local.go b/local.go\n--- a/local.go\n+++ b/local.go\n@@ -4 +4 @@ privateSignature()\n-old()\n+next()\n"
	shown, err := ShortDiff([]byte(patch))
	if err != nil || shown != "单文件差异（仅增删行）\n@@ -4 +4 @@\n-old()\n+next()" {
		t.Fatal(shown, err)
	}
	for _, bad := range []string{"-TOKEN=private\n", "+/home/example/file\n", " unexpected context\n", strings.Repeat("+change\n", 79)} {
		if _, err = ShortDiff([]byte(patch + bad)); err == nil {
			t.Fatal("未拒绝超限或未授权差异")
		}
	}
	if removed, e := WholeFileDiff("old()\n", false); e != nil || !strings.Contains(removed, "\n-old()") {
		t.Fatal(removed, e)
	}
	if _, e := WholeFileDiff("line\nTOKEN=fixture-private\n", true); e == nil {
		t.Fatal("敏感内容随新增文件外发")
	}
}
