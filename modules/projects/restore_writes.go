// 项目正文写入、冲突决议、永久清理与宿主恢复按主库协调。重启后的同步暂停仍以恢复记录为准。
package projects

import (
	"context"
	"database/sql"
	"errors"
	"sync"

	"dashbord/modules/hostkit/dbguard"
)

// projectWriteState 的 owner 仅允许本次受保护的恢复进入，writers 统计尚未返回的写入调用。exclusive 标记清理或决议独占的账本复核与登记窗口。
type projectWriteState struct {
	owner     *restoreSession
	writers   int
	exclusive error
	// 关闭后不再接收旧上下文。尚未退出的业务事务持有保护直到最后一次归还。
	closing   bool
	delivered bool
	release   func()
}

// 同一个连接池可通过多个仓储实例访问，独立库之间不能互相阻塞。
// 仅在登记和释放时持有互斥锁，数据库事务、外部所有者回调及出站登记均在锁外执行。
var projectWrites = struct {
	sync.Mutex
	active map[*sql.DB]projectWriteState
}{active: make(map[*sql.DB]projectWriteState)}

var errProjectRestoring = errors.New("项目正在恢复，请保留编辑内容，恢复结束后刷新再提交")

// beginProjectWrite 无参数，返回是否因恢复或清理占用而拒绝写入的错误。成功后必须配对调用 endProjectWrite。
// 普通编辑之间仍按原事务和版本规则并发。不能等待恢复完成再自动执行旧草稿，否则会覆盖刚恢复的版本。
func (s *Store) beginProjectWrite() error {
	return s.enterProjectWrite(context.Background(), nil, false)
}

// claimProjectFile 接收 ctx（本次请求）、exclusive（是否排除全部写入）和 busy（占用提示）。
// 返回文件保护的幂等释放函数或错误。项目与部署分别持有自己的资源，局部恢复不占用部署。
func (s *Store) claimProjectFile(ctx context.Context, exclusive bool, busy error) (func(), error) {
	file, err := s.writeLocation.Resolve(ctx, s.db, "projects")
	if err != nil {
		return nil, err
	}
	release, err := file.Try(exclusive)
	if errors.Is(err, dbguard.ErrBusy) {
		return nil, busy
	}
	return release, err
}

// joinProjectWrite 接收 db（主库连接池）和 session（可空的恢复身份），返回是否已有登记及加入错误。
// 调用方持有名册锁。同池嵌套调用复用同一文件描述符，避免从已占用的单连接库再次申请连接。
func joinProjectWrite(db *sql.DB, session *restoreSession) (bool, error) {
	state, ok := projectWrites.active[db]
	if state.exclusive != nil {
		return true, state.exclusive
	}
	if session != nil && session.windowStarted && (state.owner != session || state.closing || state.delivered) {
		return true, errRestorePending
	}
	if state.owner != nil && state.owner != session {
		return true, errProjectRestoring
	}
	if !ok {
		return false, nil
	}
	// 同一保护副本只允许交付一次。即使正文已提交而账本仍在处理中，也不能重新使用本次身份。
	if state.owner != nil {
		state.delivered = true
	}
	state.writers++
	projectWrites.active[db] = state
	return true, nil
}

// enterProjectWrite 接收 ctx（请求上下文）、session（可空的恢复身份）和 restore（是否交付快照），返回占用或文件错误。
// 普通操作共用共享锁。只有已签发的恢复身份能加入本轮独占，旧接口直接交付时也必须独占整个业务调用。
func (s *Store) enterProjectWrite(ctx context.Context, session *restoreSession, restore bool) error {
	projectWrites.Lock()
	if restore && (session == nil || !session.windowStarted) {
		projectWrites.Unlock()
		return s.reserveProjectWrite(ctx, projectWriteState{writers: 1, exclusive: errProjectRestoring}, errProjectRestoring)
	}
	joined, err := joinProjectWrite(s.db, session)
	projectWrites.Unlock()
	if joined {
		return err
	}
	// 首个操作在名册锁外解析文件。若此时另一写入先完成登记，则复用它的共享锁并释放多余的描述符。
	release, err := s.claimProjectFile(ctx, false, errProjectRestoring)
	if err != nil {
		return err
	}
	projectWrites.Lock()
	joined, err = joinProjectWrite(s.db, session)
	if !joined {
		projectWrites.active[s.db] = projectWriteState{writers: 1, release: release}
	}
	projectWrites.Unlock()
	if joined {
		release()
	}
	return err
}

var errProjectCleaning = errors.New("正在核对项目永久清理，请保留编辑内容并稍后重试")

// beginCleanupWrite 无参数，返回清理窗口占用错误或 nil，成功后由 endProjectWrite 释放。
// 同一连接池可能有多个仓储和互不共享的删除锁。先排除已入库但还在登记的编辑，
// 再读取冲突和出站，避免在读取后到事务提交前新增本机修改。互斥锁只保护计数，不跨越数据库或能力调用。
func (s *Store) beginCleanupWrite() error {
	return s.beginExclusiveProjectWrite(errProjectCleaning)
}

// reserveProjectWrite 接收 ctx（请求上下文）、state（拟登记的独占状态）及 busy（已有编辑时的错误）。
// 返回占用、身份失效或文件错误。先排除同池活动，再在名册锁外申请文件锁，登记前复查内存库的竞争。
func (s *Store) reserveProjectWrite(ctx context.Context, state projectWriteState, busy error) error {
	projectWrites.Lock()
	current, occupied := projectWrites.active[s.db]
	projectWrites.Unlock()
	if occupied {
		if current.owner != nil {
			return errProjectRestoring
		}
		if current.exclusive != nil {
			return current.exclusive
		}
		return busy
	}
	release, err := s.claimProjectFile(ctx, true, busy)
	if err != nil {
		return err
	}
	projectWrites.Lock()
	_, occupied = projectWrites.active[s.db]
	switch {
	case ctx.Err() != nil:
		err = ctx.Err()
	case occupied:
		err = busy
	case state.owner != nil && state.owner.windowStarted:
		err = errRestorePending
	default:
		if state.owner != nil {
			state.owner.windowStarted = true
		}
		state.release = release
		projectWrites.active[s.db] = state
	}
	projectWrites.Unlock()
	if err != nil {
		release()
	}
	return err
}

// beginExclusiveProjectWrite 接收 reason（独占操作的占用提示），返回占用或文件错误。
// 决议与清理在账本复核前排除其他连接池的写入，直到出站确认后通过 endProjectWrite 归还。
func (s *Store) beginExclusiveProjectWrite(reason error) error {
	return s.reserveProjectWrite(context.Background(), projectWriteState{writers: 1, exclusive: reason}, reason)
}

// endProjectWrite 无参数和返回值。最后一次写入在名册锁外归还文件与外部资源。
// 正常恢复的正文提交完成后仍须保护同步账本，只有收到关闭请求后才允许最后一个写入释放。
func (s *Store) endProjectWrite() {
	projectWrites.Lock()
	state := projectWrites.active[s.db]
	state.writers--
	if state.writers == 0 && (state.owner == nil || state.closing) {
		delete(projectWrites.active, s.db)
		projectWrites.Unlock()
		state.release()
		return
	}
	projectWrites.active[s.db] = state
	projectWrites.Unlock()
}

// BeginRestoreWriteV1 接收 ctx（绑定保护副本的恢复请求），返回幂等释放函数或取消、缺失保护、写入冲突错误。
// 从复核队列前一直保留到宿主核对账本或确认失败。已有编辑可能还在提交出站，必须先退出、刷新再预览。
func (a *ProjectsAdapter) BeginRestoreWriteV1(ctx context.Context) (func(), error) {
	session, _ := ctx.Value(projectRestorePolicy{a}).(*restoreSession)
	if session == nil || session.checkpoint == "" || session.owned == nil {
		return nil, errRestorePending
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	db := a.st.db
	initial := projectWriteState{owner: session, exclusive: errProjectRestoring}
	if err := a.st.reserveProjectWrite(ctx, initial, errors.New("项目有写入尚未结束，请稍后重新核对")); err != nil {
		return nil, err
	}

	// 先登记项目再联系部署所有者，跨端口调用期间不持有项目互斥锁或数据库事务。
	var releaseDeployments func()
	// 无参幂等释放函数无返回值。异常提前关闭时由最后一个已进入的写入负责归还两个所有者的保护。
	release := sync.OnceFunc(func() {
		projectWrites.Lock()
		state := projectWrites.active[db]
		releaseFile := state.release
		// 无参数与返回值。部署先归还，项目最后放行，外部回调不在名册锁内执行。
		finish := func() {
			defer releaseFile()
			if releaseDeployments != nil {
				releaseDeployments()
			}
		}
		if state.writers != 0 {
			state.closing = true
			state.release = finish
			projectWrites.active[db] = state
			projectWrites.Unlock()
			return
		}
		delete(projectWrites.active, db)
		projectWrites.Unlock()
		finish()
	})
	// 局部选取不会写入部署或重置模块账本。整模块恢复即使来源为空也可能清空共享通道的出站，
	// 必须先排除正在执行的部署发布和登记。未装配该分区时由原有来源及本机基线检查识别缺失能力。
	if bridge := a.st.hooks.DeploymentSync; bridge != nil && session.selection == nil {
		owner, ok := bridge.(deploymentRestoreWindowV1)
		if !ok {
			release()
			return nil, errors.New("部署模块不支持恢复期间的写入保护，请升级后再试")
		}
		deliver, done, err := owner.BeginDeploymentRestoreV1(ctx, session.deployments)
		releaseDeployments = done
		if err != nil || deliver == nil || done == nil {
			release()
			return nil, errors.New("部署实例正在变化或保护版本已过期，请重新核对")
		}
		session.deliverDeployments = deliver
	}
	// 取得全部所有者的保护后才允许持有本次上下文的交付进入。预检期间连本次请求都不能提前写入。
	if err := ctx.Err(); err != nil {
		release()
		return nil, err
	}
	projectWrites.Lock()
	state := projectWrites.active[db]
	state.exclusive = nil
	projectWrites.active[db] = state
	projectWrites.Unlock()
	return release, nil
}
