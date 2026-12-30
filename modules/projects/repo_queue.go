// 仓库排队状态只存活在当前模块进程，不进同步、备份或访问历史。
package projects

import (
	"context"
	"sort"
	"sync"
	"time"
)

// refreshClass 规定可使用的并发槽数。全量最多三个，后台最多两个，为单项目和前台各留余量。
type refreshClass int

const (
	backgroundCheck refreshClass = refreshPar - 2
	manualCheck     refreshClass = refreshPar - 1
	singleCheck     refreshClass = refreshPar
)

// checkPriority 由请求级别、可见范围和缓存时刻组成，同级最久未检查的仓库先执行。
type checkPriority struct {
	class   refreshClass
	rank    int
	checked time.Time
}

// before 接收 b（checkPriority，另一订阅的优先级），返回当前订阅是否应先执行，无错误。
func (a checkPriority) before(b checkPriority) bool {
	if a.class != b.class {
		return a.class > b.class
	}
	if a.rank != b.rank {
		return a.rank < b.rank
	}
	return a.checked.Before(b.checked)
}

// checkResult 只携带展示所需的终态。禁止经进度流暴露命令输出、本机路径或仓库凭据。
type checkResult struct {
	// 文件列表只交给单仓调用方，既不导出到进度事件，也不让长批次的缓冲通道持有所有仓库的文件。
	// 起始时间仅用于写后重读。路径失败标记只用于恢复单项 HTTP 错误码，不暴露路径给进度流。
	started    time.Time
	pathFailed bool
	status     *Status
	ID         string     `json:"id"`
	State      string     `json:"state"`
	CheckedAt  *time.Time `json:"checked_at,omitempty"`
}

// checkJob 只允许同一项目、同一绑定及基线的检查共享。最后一名订阅者离开才终止 Git。
type checkJob struct {
	target   checkTarget
	priority checkPriority
	watchers map[chan checkResult]checkPriority
	cancel   context.CancelFunc
	finished chan struct{}
}

// checkQueue 按模块共享并发额度。等待中的项目只有记录，不为每个仓库创建阻塞协程。
type checkQueue struct {
	mu      sync.Mutex
	jobs    map[checkKey]*checkJob
	waiting []*checkJob
	running int
}

// checkRunner 接收带单仓超时的上下文和目标快照，返回独立终态，错误不能阻断其他仓库。
type checkRunner func(context.Context, checkTarget) checkResult

// submit 接收 targets（候选快照）、class（请求类别）、priority（有序可见标识）和 run（模块执行器）。
// 返回每仓一个结果的缓冲通道与幂等退订函数。空集合不启动任务，调用方按目标数量读取，不关闭共享写端。
func (q *checkQueue) submit(targets []checkTarget, class refreshClass, priority []string, run checkRunner) (<-chan checkResult, func()) {
	out := make(chan checkResult, len(targets))
	order := make(map[string]int, len(priority))
	for i, id := range priority {
		if _, ok := order[id]; !ok {
			order[id] = i
		}
	}
	q.mu.Lock()
	if q.jobs == nil {
		q.jobs = make(map[checkKey]*checkJob)
	}
	for _, target := range targets {
		rank, ok := order[target.id]
		if !ok {
			rank = len(priority) + target.periods
		}
		p := checkPriority{class, rank, target.activity.Checked}
		job := q.jobs[target.checkKey]
		if job == nil {
			job = &checkJob{target: target, priority: p, watchers: make(map[chan checkResult]checkPriority)}
			q.jobs[target.checkKey] = job
			q.waiting = append(q.waiting, job)
		}
		job.watchers[out] = p
		if p.before(job.priority) {
			job.priority = p
		}
	}
	q.schedule(run)
	q.mu.Unlock()
	// 无参退订不返回值或错误。只移除本次请求的订阅，避免取消旧批次时误删后来重试的同一仓库。
	return out, func() {
		var draining []chan struct{}
		q.mu.Lock()
		for _, target := range targets {
			job := q.jobs[target.checkKey]
			if job == nil {
				continue
			}
			if _, ok := job.watchers[out]; !ok {
				continue
			}
			delete(job.watchers, out)
			if len(job.watchers) == 0 {
				delete(q.jobs, target.checkKey)
				if job.cancel != nil {
					job.cancel()
					draining = append(draining, job.finished)
				}
				continue
			}
			// 手动检查被撤销后，仍在等待的后台订阅必须归还前台额度。
			job.priority = checkPriority{}
			for _, p := range job.watchers {
				if p.before(job.priority) {
					job.priority = p
				}
			}
		}
		q.schedule(run)
		q.mu.Unlock()
		// 最后一个订阅者在锁外等候子进程和已提交的写入收尾。其他页面持有的共享检查不用等。
		for _, finished := range draining {
			<-finished
		}
	}
}

// schedule 接收 run（checkRunner），在持锁增删订阅后清理空项并排序，无返回或错误。
// 完成单仓时只需弹出队首，避免长批次每完成一个项目就重排整个队列。
func (q *checkQueue) schedule(run checkRunner) {
	live := q.waiting[:0]
	for _, j := range q.waiting {
		if len(j.watchers) > 0 {
			live = append(live, j)
		}
	}
	clear(q.waiting[len(live):])
	q.waiting = live
	// 接收两个队列下标，返回严格优先关系。相同等级沿用原有排队次序，无错误。
	sort.SliceStable(live, func(i, j int) bool { return live[i].priority.before(live[j].priority) })
	q.dispatch(run)
}

// dispatch 接收 run（模块固定执行器），在持锁时扣减空闲容量，无返回值。超时从实际执行开始计算。
func (q *checkQueue) dispatch(run checkRunner) {
	for len(q.waiting) > 0 && q.running < int(q.waiting[0].priority.class) {
		job := q.waiting[0]
		q.waiting[0] = nil
		q.waiting = q.waiting[1:]
		q.running++
		// 使用同一进程内的单调时钟区分请求先后。检查完成时间无法说明扫描是否早于一次写入。
		started := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		job.cancel = cancel
		job.finished = make(chan struct{})
		// 无参工作协程在锁外读仓库，无返回值。结果通道按项目数预留，慢连接不会阻塞其他请求或占住执行槽。
		go func() {
			result := run(ctx, job.target)
			result.started = started
			cancel()
			q.mu.Lock()
			defer q.mu.Unlock()
			defer close(job.finished)
			q.running--
			if q.jobs[job.target.checkKey] == job {
				delete(q.jobs, job.target.checkKey)
			}
			for ch, priority := range job.watchers {
				reply := result
				if priority.class != singleCheck {
					reply.status = nil
				}
				ch <- reply
			}
			q.dispatch(run)
		}()
	}
}
