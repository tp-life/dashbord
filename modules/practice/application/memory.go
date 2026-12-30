// 长期记忆用例编排设备许可核对、弱引用验证与写入。显式编辑和模型反馈分离，模型不能调用保存接口。
package application

import (
	"dashbord/modules/practice/domain"
	"errors"
	"time"
)

// MemoryAccess 仅适用于当前工作台身份和设备。授权版本防止旧页面把已撤销的许可重新打开。
type MemoryAccess struct {
	Revision string `json:"revision"`
	Enabled  bool   `json:"enabled"`
	Exchange bool   `json:"exchange"`
	Backup   bool   `json:"backup"`
}

// MemoryCommand 只接收用户的保存、纠正、删除和禁止意图。版本和复核时刻由应用生成。
type MemoryCommand struct {
	Action  string            `json:"action"`
	ID      string            `json:"id"`
	Version string            `json:"version"`
	Fact    domain.MemoryFact `json:"fact"`
	Days    int               `json:"days"`
	Access  MemoryAccess      `json:"access"`
	Stamp   string            `json:"stamp,omitempty"`
	Allow   []string          `json:"allow,omitempty"`
}

// MemoryRepository 由同一数据库工作单元实现，所有读取与最终保存必须共用快照。
type MemoryRepository interface {
	// MemoryAccess 接收身份，返回许可或身份、读取错误。
	MemoryAccess(string) (MemoryAccess, error)
	// SetMemoryAccess 接收身份和核对后的权限，返回写入错误。
	SetMemoryAccess(string, MemoryAccess) error
	// MemoryList 无参数，返回可携带的条目与禁止摘要，解密失败时中止。
	MemoryList() ([]domain.Memory, map[string]bool, error)
	// TutorGoal 接收目标标识，返回当前投影或缺失错误。
	TutorGoal(string) (domain.Projection, error)
	// VerifySources 接收本次新增或更换的来源，返回可见性或版本错误，不授予后续读取权限。
	VerifySources([]domain.MemorySource) error
	// AuthorizeSources 接收已复核的记忆、要授予的依据版本与是否允许。写入本机许可或返回依据失效错误，禁止跨版本复用授权。
	AuthorizeSources(domain.Memory, []string, bool) error
	// SaveMemory 接收已校验聚合，返回持久化或同步登记错误。
	SaveMemory(domain.Memory) error
}

// ManageMemory 接收当前事务仓储、身份、命令、服务端新版本和时间。返回冲突、范围或写入错误，不替用户推定任何许可。
func ManageMemory(repo MemoryRepository, owner string, c MemoryCommand, revision string, now time.Time) error {
	a, err := repo.MemoryAccess(owner)
	if err != nil {
		return err
	}
	if c.Access.Revision != a.Revision {
		return errors.New("本机许可已变化，请刷新后重新确认")
	}
	if c.Action == "access" {
		if !c.Access.Enabled && (c.Access.Exchange || c.Access.Backup) {
			return errors.New("请先开启本机长期记忆")
		}
		c.Access.Revision = revision
		return repo.SetMemoryAccess(owner, c.Access)
	}
	if !a.Enabled || c.ID == "" {
		return errors.New("请先开启本机长期记忆")
	}
	all, blocked, err := repo.MemoryList()
	if err != nil {
		return err
	}
	m := domain.Memory{ID: c.ID}
	for _, item := range all {
		if item.ID == c.ID {
			m = item
			break
		}
	}
	if m.Erased || len(m.Heads) > 0 && m.Version() != c.Version || len(m.Heads) == 0 && c.Version != "" {
		return errors.New("记忆已更改或删除，请重新核对")
	}
	switch c.Action {
	case "delete", "ban":
		if len(m.Heads) == 0 {
			return errors.New("记忆已不存在")
		}
		return repo.SaveMemory(m.Erase(c.Action == "ban"))
	case "grant", "revoke":
		if len(m.Heads) != 1 || c.Stamp == "" {
			return errors.New("请先核对记忆版本")
		}
		if c.Action == "grant" && (m.Heads[0].Expires <= now.Unix() || m.Heads[0].Reviewed > now.Unix()) {
			return errors.New("请先复核记忆有效期")
		}
		if err := repo.AuthorizeSources(m, []string{c.Stamp}, c.Action == "grant"); err != nil {
			return err
		}
		// 本机许可与原记忆分开保存。提高许可版本使旧标签页不能用撤回前的操作重新打开授权，不产生同步写入。
		a.Revision = revision
		return repo.SetMemoryAccess(owner, a)
	case "review":
		if blocked[domain.MemoryKey(c.Fact.Text)] {
			return errors.New("已禁止再次记忆这段内容")
		}
		// 仅对新增或换绑的目标检查可用性。同步来的悬空引用允许保留，召回时仍必须选中有效目标。
		if c.Fact.Goal != "" && (len(m.Heads) != 1 || m.Heads[0].Goal != c.Fact.Goal) {
			p, err := repo.TutorGoal(c.Fact.Goal)
			if err != nil || p.Goal.Status == "trashed" {
				return errors.New("目标不存在或已回收")
			}
		}
		revised, err := m.Review(c.Fact, revision, now.Unix(), c.Days)
		if err != nil {
			return err
		}
		// 只校验用户刚刚选择的新来源。保留已有悬空依据不强制重新授权，也不妨碍修改独立陈述。
		existing := map[domain.MemorySource]bool{}
		for _, h := range m.Heads {
			for _, ref := range h.Records {
				existing[ref] = true
			}
		}
		var added []domain.MemorySource
		for _, ref := range c.Fact.Records {
			if !existing[ref] {
				added = append(added, ref)
			}
		}
		if len(added) > 0 {
			if err = repo.VerifySources(added); err != nil {
				return err
			}
		}
		if err = repo.SaveMemory(revised); err != nil {
			return err
		}
		// 先写入修订以清除上一版许可。新版本只授予用户明确勾选的来源，任一失效即连同修订一起回滚。
		if len(c.Allow) > 0 {
			return repo.AuthorizeSources(revised, c.Allow, true)
		}
		return nil
	default:
		return errors.New("未知记忆操作")
	}
}
