// 本文件管理一台设备上的语音进程。代号隔离用户停止、版本切换与意外崩溃，所有共享状态均由管理锁保护。
package localmodels

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"syscall"
	"time"
)

// modelSettings 是宿主配置端口。本机版本指针与音色一起提交，只有音色参与偏好同步。
type modelSettings interface {
	GetAppSettingJSON(string, any) (bool, error)
	GetLocalVoice() (string, error)
	SaveLocalModelSettings(any, string) error
}

// workerProcess 封装一次独立启动的进程和仅本次有效的回环凭据，done 关闭表示系统已回收进程。
type workerProcess struct {
	cmd                  *exec.Cmd
	addr, token, compute string
	done                 <-chan struct{}
}

// startup 代表同一代的单次启动。完成通道关闭后，所有等待者读取相同的最终错误。
type startup struct {
	cancel context.CancelFunc
	done   chan struct{}
	err    error
}

var errBusy = errors.New("本地模型正在变更或关闭，请稍后重试")

// authorize 核对平台和宿主权限。无参数，返回拒绝原因或空错误；直接调用管理器也必须检查。
func (m *Manager) authorize() error {
	if !m.platform.Supported {
		return errors.New(m.platform.Reason)
	}
	if ok, reason := m.canInstall(); !ok {
		return fmt.Errorf("当前设备禁止托管本地模型：%s", reason)
	}
	return nil
}

// stop 终止已从管理器摘下的进程，无参数和返回值。最多等三秒优雅退出，超时强制回收后才能清理目录。
func (w *workerProcess) stop() {
	if w == nil {
		return
	}
	_ = w.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-w.done:
	case <-time.After(3 * time.Second):
		_ = w.cmd.Process.Kill()
		<-w.done
	}
}

// detachLocked 在管理锁内使已有请求失效，无参数，返回待回收进程，无错误。
func (m *Manager) detachLocked() *workerProcess {
	old := m.worker
	m.worker = nil
	m.generation++
	m.state = "stopped"
	return old
}

// stopLocked 在管理锁内取消在途启动，无参数，返回需要在锁外等待的进程与启动操作，无错误。
func (m *Manager) stopLocked() (*workerProcess, *startup) {
	if m.starting != nil {
		m.starting.cancel()
	}
	return m.detachLocked(), m.starting
}

// StopWorker 停止运行中或启动中的进程。无参数，完成后返回空错误；未启动时可重复调用。
func (m *Manager) StopWorker() error {
	m.mu.Lock()
	old, pending := m.stopLocked()
	done := m.cancelLocked()
	m.mu.Unlock()
	old.stop()
	if pending != nil {
		<-pending.done
	}
	if done != nil {
		<-done
	}
	m.publishChanged()
	return nil
}

// crashLocked 记录意外退出。err 为启动或运行错误，无返回值。十秒内连续失败累计，避免每次拉起都清零。
func (m *Manager) crashLocked(err error) {
	if time.Since(m.lastCrashAt) >= 10*time.Second {
		m.consecutiveErr = 0
	}
	m.consecutiveErr++
	m.lastCrashAt = time.Now()
	m.state = "error"
	m.lastError = err.Error()
}

// onWorkerExit 处理子进程退出。cmd 为退出进程，waitErr 为系统等待错误，无返回值。
// 只处理仍处于活动位置的进程，忽略候选进程和手动停止的旧进程。
func (m *Manager) onWorkerExit(cmd *exec.Cmd, waitErr error) {
	m.mu.Lock()
	if m.worker == nil || m.worker.cmd != cmd {
		m.mu.Unlock()
		return
	}
	m.worker = nil
	if waitErr == nil {
		waitErr = errors.New("进程提前结束")
	}
	m.crashLocked(fmt.Errorf("推理进程意外退出：%w", waitErr))
	m.mu.Unlock()
	m.publishChanged()
}

// EnsureRunning 手动启动本机进程。ctx 控制等待与启动，返回权限、配置、取消或启动错误。
func (m *Manager) EnsureRunning(ctx context.Context) error {
	m.mu.Lock()
	gen := m.generation
	m.mu.Unlock()
	_, err := m.ensureWorker(ctx, gen, true)
	return err
}

// ensureWorker 复用或启动当前代的进程。ctx 为请求上下文，gen 是请求取得的代号，allowStart 表示允许冷启动。
// 返回就绪进程，或权限、禁用、取消、连续失败保护和进程启动错误。
func (m *Manager) ensureWorker(ctx context.Context, gen uint64, allowStart bool) (*workerProcess, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := m.authorize(); err != nil {
			return nil, err
		}
		m.mu.Lock()
		if m.closed || m.removing || gen != m.generation {
			m.mu.Unlock()
			return nil, context.Canceled
		}
		if !m.cfg.Enabled {
			m.mu.Unlock()
			return nil, errors.New("本地模型已禁用")
		}
		if w := m.worker; w != nil {
			m.mu.Unlock()
			return w, nil
		}
		if !allowStart {
			m.mu.Unlock()
			return nil, errors.New("本地语音引擎已停止，请先手动启动")
		}
		if m.taskDone != nil {
			m.mu.Unlock()
			return nil, errBusy
		}
		if p := m.starting; p != nil {
			m.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-p.done:
				if p.err != nil {
					return nil, p.err
				}
			}
			continue
		}
		rt, wt, dir, _, _ := m.installedLocked()
		if !rt || !wt {
			m.mu.Unlock()
			return nil, errors.New("请先安装本地模型")
		}
		if m.consecutiveErr >= 3 && time.Since(m.lastCrashAt) < 10*time.Second {
			m.mu.Unlock()
			return nil, errors.New("本地语音进程连续异常退出，请稍后重试")
		}
		startCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		p := &startup{cancel: cancel, done: make(chan struct{})}
		m.starting = p
		m.state = "starting"
		modelDir := m.modelDir()
		m.mu.Unlock()
		m.publishChanged()
		w, err := m.launchWorker(startCtx, dir, modelDir)
		m.mu.Lock()
		// 停止请求会先递增代号。即使探活恰好成功，旧进程也不能重新挂回管理器。
		if gen != m.generation || m.closed || m.removing || !m.cfg.Enabled {
			err = context.Canceled
		}
		if err == nil {
			err = startCtx.Err()
		}
		if err == nil {
			err = m.authorize()
		}
		if err == nil {
			err = w.alive()
		}
		cancel()
		if err == nil {
			m.worker = w
			m.lastUsedAt = time.Now()
			m.state = "running"
			m.lastError = ""
		} else {
			if gen == m.generation {
				if errors.Is(err, context.Canceled) {
					m.state = "stopped"
				} else {
					m.crashLocked(err)
				}
			}
			m.mu.Unlock()
			w.stop()
			m.mu.Lock()
		}
		p.err = err
		m.starting = nil
		close(p.done)
		m.mu.Unlock()
		m.publishChanged()
		return w, err
	}
}

// alive 检查候选进程在探活之后是否已经退出。无参数，进程已退出时返回错误。
func (w *workerProcess) alive() error {
	select {
	case <-w.done:
		return errors.New("推理进程在激活前退出")
	default:
		return nil
	}
}

// Speak 在已授权并启用的设备合成语音。ctx 控制取消，text 为正文，voice 为空时读取同步音色，priority 区分试听和预取。
// 返回 WAV，或权限、启用状态、启动、推理错误。禁用与权限检查必须先于缓存命中。
func (m *Manager) Speak(ctx context.Context, text, voice, priority string) ([]byte, error) {
	if err := m.authorize(); err != nil {
		return nil, err
	}
	text = normalizeSpeakText(text)
	if text == "" {
		return nil, errors.New("没有可朗读的文字")
	}
	m.mu.Lock()
	if m.closed || m.removing {
		m.mu.Unlock()
		return nil, errBusy
	}
	if !m.cfg.Enabled {
		m.mu.Unlock()
		return nil, errors.New("本地模型已禁用")
	}
	gen := m.generation
	if voice == "" {
		voice = m.voiceLocked()
	}
	cfg := m.cfg
	key := speechCacheKey(cfg.ActiveRuntime, cfg.ModelRevision, voice, text)
	if cached, ok := m.cache.get(key); ok {
		m.lastUsedAt = time.Now()
		m.mu.Unlock()
		return cached, nil
	}
	m.speaking++
	m.mu.Unlock()
	defer m.finishSpeech()
	w, err := m.ensureWorker(ctx, gen, cfg.AutoStart || priority == "preview")
	if err != nil {
		return nil, err
	}
	wav, err := w.speak(ctx, text, voice, priority)
	// 只有进程意外退出才重试一次。手动停止、禁用、切换版本均会使代号失效。
	if err != nil && ctx.Err() == nil && cfg.AutoStart {
		// 回环连接可能先于系统的进程退出通知断开。仅传输错误短暂等待退出确认，不能重试模型返回的业务错误。
		var transport *url.Error
		if errors.As(err, &transport) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-w.done:
				// 退出通知和本次请求可能同时到达，按进程身份去重，只记一次崩溃。
				m.onWorkerExit(w.cmd, err)
			case <-time.After(200 * time.Millisecond):
			}
		}
		m.mu.Lock()
		dead := m.generation == gen && m.worker != w
		m.mu.Unlock()
		if dead {
			if next, e := m.ensureWorker(ctx, gen, true); e == nil {
				wav, err = next.speak(ctx, text, voice, priority)
			}
		}
	}
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if gen != m.generation {
		return nil, context.Canceled
	}
	m.cache.put(key, wav)
	return wav, nil
}

// finishSpeech 在朗读退出时归还活动计数，防止空闲回收打断排队和长句合成。无参数、返回值或错误。
func (m *Manager) finishSpeech() {
	m.mu.Lock()
	m.speaking--
	m.lastUsedAt = time.Now()
	m.mu.Unlock()
}
