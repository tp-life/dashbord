// 恢复请求的本机版本仅存活于一次宿主调用。比较用完整便携摘要，不复制保护副本内的凭据和业务正文。
package projects

import (
	"context"
	"database/sql"
	"errors"

	"dashbord/modules/projects/domain/recovery"
	"github.com/tp-life/workbench/syncer"
)

// restoreSession 在宿主读取来源时初始化，在同一调用链依次执行保护、项目事务和部署事务。
// nil 表示尚未保护，空映射表示已确认本机为空。两者不能混用，否则可能覆盖刚刚新建的数据。
type restoreSession struct {
	allowed    bool
	checkpoint string
	reviewed   bool
	selection  *recovery.Selection
	// 仅绑定本次局部恢复实际生成的正文摘要，不能用相同身份的另一版内容替换已核对的选择。
	selectedHashes     map[recovery.Key]string
	beforeReset        func(context.Context) error
	readGuard          func(context.Context) ([]syncer.ChangeRecord, error)
	committed          map[recovery.Key]string
	applied            bool
	previous           map[recovery.Key]bool
	priorLedgerPending bool
	source             []syncer.ChangeRecord
	owned              map[recovery.Key]string
	deployments        map[string]string
	// 一旦申请独占，释放后禁止再凭旧上下文回到直接调用兼容路径。该标志与项目写入名册共用锁。
	windowStarted bool
	// 只保留本轮部署所有者签发的交付函数，完成或中断即失效，不能序列化为后续恢复凭证。
	deliverDeployments func(context.Context, []syncer.ChangeRecord, syncer.ApplyOpts) (int, error)
}

// deploymentRestoreWindowV1 由消费方声明，部署所有者按自己的主库协调并发，不暴露仓储或私有类型。
type deploymentRestoreWindowV1 interface {
	// BeginDeploymentRestoreV1 接收本次恢复上下文和本机实例摘要，返回单次条件写入、幂等释放函数及预检错误。
	BeginDeploymentRestoreV1(context.Context, map[string]string) (func(context.Context, []syncer.ChangeRecord, syncer.ApplyOpts) (int, error), func(), error)
}

// checkedDeploymentRestoreV1 是消费方声明的条件恢复能力。仅交付部署分区的预期摘要，项目不读取部署表。
type checkedDeploymentRestoreV1 interface {
	RestoreCheckedV1(context.Context, []syncer.ChangeRecord, syncer.ApplyOpts, map[string]string) (int, error)
}

// BindRestoreGuardV1 接收 ctx（本次恢复上下文）和 local（即将保护的本机全量记录），返回绑定错误或 nil。
// 宿主在本次恢复请求中同步调用一次，完成后只读。拒绝缺失、重复或不带版本的记录，防止误用不完整基线。
func (a *ProjectsAdapter) BindRestoreGuardV1(ctx context.Context, local []syncer.ChangeRecord) error {
	session, _ := ctx.Value(projectRestorePolicy{a}).(*restoreSession)
	if session == nil || session.owned != nil {
		return errors.New("项目保护范围缺失或已被使用")
	}
	owned := make(map[recovery.Key]string, len(local))
	deployments := map[string]string{}
	identities := make(snapshotIndex, len(local))
	for _, r := range local {
		if err := ctx.Err(); err != nil {
			return err
		}
		// 保护的是本机完整导出，不能包含远端墓碑、旧账号或缺少摘要的兼容消息。
		// 只在全部原件核对成功后绑定会话，失败不占用本次授权，也不允许据此开始恢复。
		if r.Deleted || r.EntityType == "git_account" || identities.check(r, false) != nil {
			return errors.New("本机保护记录不完整、版本不符或存在重复")
		}
		key := recovery.Key{Kind: r.EntityType, ID: r.EntityID}
		if key.Kind == "deployment" || key.Kind == "deploy_environment" {
			// 外部所有者的条件写入端口按标识索引，跨两种部署类型也不能覆盖同一条基线。
			if deployments[key.ID] != "" {
				return errors.New("本机部署保护记录标识重复")
			}
			deployments[key.ID] = r.Hash
		} else {
			owned[key] = r.Hash
		}
	}
	session.owned, session.deployments = owned, deployments
	return nil
}

// checkRestoreBaseline 接收 ctx（上下文）、tx（项目写事务）及 expected（本机安全副本的项目摘要），返回读取或版本错误。
// 必须在首次写入前复用当前事务对全部可移植字段做一致读。并发提交导致 SQLite 快照无法升级时，
// 让原事务直接失败并回滚，不能脱离用户确认的版本自动重试。部署所有者独立检查自己的分区。
func (a *ProjectsAdapter) checkRestoreBaseline(ctx context.Context, tx *sql.Tx, expected map[recovery.Key]string) error {
	records, err := a.exportRecords(ctx, tx, syncer.ExportOpts{IncludeCredentials: true}, nil)
	if err != nil {
		return errors.New("无法复核本机项目保护记录")
	}
	changed := errors.New("生成安全副本后项目数据已变化，请重新核对")
	if expected == nil || len(records) != len(expected) {
		return changed
	}
	for _, r := range records {
		if expected[recovery.Key{Kind: r.EntityType, ID: r.EntityID}] != r.Hash {
			return changed
		}
	}
	return ctx.Err()
}
