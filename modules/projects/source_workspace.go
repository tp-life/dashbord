// 源码页和比较页共享本机工作树的只读基线。目录标识不离开进程，派生摘要不写入项目、同步或备份。
package projects

import (
	"context"
	"strings"
)

// sourceWorkspace 接收 ctx（context.Context，读取期限）与 p（*Project，当前项目），返回规范根目录、版本摘要或现场变更错误。
// 绑定路径和提交号可能在同路径换仓后保持不变。分别核对根目录、公共目录和工作树私有目录，覆盖附属工作树。
func sourceWorkspace(ctx context.Context, p *Project) (string, string, error) {
	if !standardGitWorkspace() || p.LocalDir == "" {
		return "", "", errSourceChanged
	}
	root, common, err := gitWriteScope(ctx, expandHome(p.LocalDir))
	if err != nil {
		return "", "", err
	}
	meta, err := workspacePath(ctx, root, "--absolute-git-dir")
	if err != nil {
		return "", "", errSourceChanged
	}
	ids, err := gitDirectoryIDs(root, common, meta)
	if err != nil {
		return "", "", errSourceChanged
	}
	key, err := partialDigest(p.ID, p.UpdatedAt, p.LocalDir, root, common, meta, ids)
	return root, key, err
}

// sourceCurrent 接收 ctx（context.Context，原请求期限）、id、key 和 head（string，项目、工作树摘要和可选提交）。
// 返回结果是否仍属于原项目与工作树。Git 查询期间不持有数据库锁，结束后重新读取绑定。比较可使用非 HEAD 来源，
// 此时由清单核对具体版本。查询失败、取消或超时均丢弃结果，旧页面不能沿用过期的编辑器定位。
func (m *Module) sourceCurrent(ctx context.Context, id, key, head string) bool {
	if key == "" || ctx.Err() != nil {
		return false
	}
	p, err := m.st.GetProject(id)
	if err != nil {
		return false
	}
	root, actual, err := sourceWorkspace(ctx, p)
	if err != nil || actual != key {
		return false
	}
	if head != "" {
		raw, err := sourceGit(ctx, root, "rev-parse", "--verify", "HEAD^{commit}")
		if err != nil || strings.TrimSpace(string(raw)) != head {
			return false
		}
	}
	return ctx.Err() == nil
}
