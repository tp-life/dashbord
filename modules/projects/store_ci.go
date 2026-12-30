// 项目持续集成观察器的本机只读查询。仅投影仓库绑定，不加载密钥、部署配置或工作树缓存。
package projects

import (
	"context"

	"dashbord/modules/projects/domain/repository"
)

// ciTarget 保存单轮通知和远端解析需要的最小字段。账号标识只是本机引用，实际权限由请求时解析。
type ciTarget struct {
	id, name, repo, remote, account string
}

// ciTargetsSQL 的条件与 v39 部分索引一致。相同创建时间按标识固定次序，避免轮询顺序受查询计划影响。
const ciTargetsSQL = `SELECT id,name,github_repo,repo_remote,git_account_id
 FROM projects_live_items WHERE archived=0 AND github_repo<>'' ORDER BY created_at DESC,id`

// ciTargets 接收 ctx（模块运行期上下文），返回当前可轮询的绑定列表或查询、扫描、取消错误。
// 单条只读查询已有一致快照，无需额外事务或写锁。先关闭游标再解析账号和请求平台，避免网络等待占用连接。
func (s *Store) ciTargets(ctx context.Context) ([]ciTarget, error) {
	rows, err := s.db.QueryContext(ctx, ciTargetsSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var targets []ciTarget
	for rows.Next() {
		var target ciTarget
		if err := rows.Scan(&target.id, &target.name, &target.repo, &target.remote, &target.account); err != nil {
			return nil, err
		}
		// 老版本可能保存带认证信息的完整地址。与详情读取保持相同的清洗规则，非法仓库不触发账号解析。
		target.repo = repository.GitHubSlug(target.repo)
		if target.repo == "" {
			continue
		}
		target.remote = repository.PortableRemote(target.remote)
		targets = append(targets, target)
	}
	return targets, rows.Err()
}
