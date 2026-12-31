// 源码页和比较页共享本机工作树的只读基线。目录标识不离开进程，派生摘要不写入项目、同步或备份。
package projects

import (
	"context"
	"errors"
	"net/http"
	"strings"
)

// sourceAllowed 接收 locate（bool，是否将文件位置交给外部程序），返回当前宿主是否允许该操作，不抛异常。
// 无注册表的独立装配沿用路由权限。定位同时涉及读取工作树和启动编辑器，两项权限缺一不可。
func (m *Module) sourceAllowed(locate bool) bool {
	return m.hostAllows == nil || m.hostAllows("deploy.fs") && (!locate || m.hostAllows("projects.scripts"))
}

// requireSource 接收 w（http.ResponseWriter，尚未写入的响应）和 locate（bool，是否定位），返回是否允许继续。
// 失效时直接写入 403，避免客户端将撤权当作文件移动后自动重读，错误不包含本机路径或文件内容。
func (m *Module) requireSource(w http.ResponseWriter, locate bool) bool {
	if !m.sourceAllowed(locate) {
		writeErr(w, http.StatusForbidden, errors.New("项目或本机源码访问权限已失效，请刷新后重试"))
		return false
	}
	return true
}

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
	// Git 进程查询期间可能发生改绑或回收。最后按项目主键再读一次可见记录，不在外部进程
	// 执行期间持有数据库事务或写锁。项目版本和本机路径分别比对，覆盖只改本机绑定的情况。
	if ctx.Err() != nil {
		return false
	}
	current, err := m.st.GetProject(id)
	return err == nil && current.LocalDir == p.LocalDir && current.UpdatedAt.Equal(p.UpdatedAt) && ctx.Err() == nil
}
