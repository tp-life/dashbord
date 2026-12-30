// 远端身份回归仅使用固定地址样本，不读取设备配置、不启动外部程序。
package repository

import "testing"

// TestBindingIdentity 接收 t（*testing.T，隔离测试上下文），无返回值。误收凭据、混淆实例或跨库换绑时失败。
func TestBindingIdentity(t *testing.T) {
	for _, raw := range []string{"https://me:private@example.com/a/b", "ssh://git:private@example.com/a/b",
		"https://example.com/a?token=private", "https://example.com/a#private", "file:///private/path",
		"https://example.com", "https://example.com:65536/path", "ssh://example.com/team/%2e%2e/repo",
		"git@github.com:org/repo/issues", "git@github.com:.git", "C:/private/path"} {
		if _, err := ParseBinding(raw); err == nil {
			t.Fatal("错误接收不能保存的地址")
		}
	}
	ref, err := ParseBinding("git@github.com:Org/Repo.git")
	if err != nil || ref.GitHub != "Org/Repo" || !ref.Matches("https://github.com/org/repo/", "") ||
		!ref.Matches("", "org/repo") || ref.Matches("https://example.com/Org/Repo", "") {
		t.Fatal("公共仓库身份归一化错误", err)
	}
	group, err := ParseBinding("ssh://git@code.example.com:2222/root/sub/repo.git")
	if err != nil || group.GitHub != "" || group.Matches("https://code.example.com/root/sub/repo", "") ||
		!group.Matches("ssh://code.example.com:2222/root/sub/repo", "") {
		t.Fatal("自建仓库端口或子组归属错误", err)
	}
	if CheckCheckout(ref.Remote, ref.GitHub, "git@github.com:org/other.git", "org/other") == nil ||
		CheckCheckout(ref.Remote, ref.GitHub, "https://github.com/org/repo", "") != nil {
		t.Fatal("工作区远端核对结果不正确")
	}
}
