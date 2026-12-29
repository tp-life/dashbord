// 仓库身份测试覆盖旧地址、合法 SSH 形式与不应进入便携载荷的设备路径。
package repository

import "testing"

// TestPortableRemote 用 t（*testing.T）断言规范化结果及幂等性，无返回值，误保留或误删时失败。
func TestPortableRemote(t *testing.T) {
	for input, want := range map[string]string{
		"https://alice:fake@host:9999/team/a%20b.git?sig=x#y": "https://host:9999/team/a%20b.git",
		"https://fake@host/owner/repo.git?":                   "https://host/owner/repo.git",
		"ssh://git:fake@host:2222/team/repo.git":              "ssh://git@host:2222/team/repo.git",
		"git@work:org/repo.git":                               "git@work:org/repo.git",
		"alias:group/sub/repo.git?token=fake":                 "alias:group/sub/repo.git",
		"git://example.test/repo":                             "git://example.test/repo",
		"file:///home/fixture/repo":                           "", "/private/repo": "", "../repo": "", "~/repo": "",
		"C:/private/repo": "", `D:\private\repo`: "", `\\server\share\repo`: "",
		"https:fixture@host/repo": "", "user:fixture@host/repo": "", "ext::invalid": "", "https://fake%xx@host/repo": "", "https://fake@/a.git": "",
	} {
		if got := PortableRemote(input); got != want || PortableRemote(got) != got {
			t.Errorf("地址 %q 规范化异常，得到 %q", input, got)
		}
	}
}

// TestGitHubSlug 通过 t（*testing.T）验证旧地址兼容和本机路径隔离，无返回值，标识不符时失败。
func TestGitHubSlug(t *testing.T) {
	for input, want := range map[string]string{
		"git@github.com:team/repo.git":                           "team/repo",
		"https://fixture@www.github.com/team/repo?token=fixture": "team/repo",
		"team/repo": "team/repo", "/private/repo": "", "file://github.com/team/repo": "",
		"team/..": "", "https://other.test/team/repo": "",
	} {
		if got := GitHubSlug(input); got != want {
			t.Errorf("仓库标识 %q 得到 %q，期望 %q", input, got, want)
		}
	}
}
