import { useEffect, useState } from 'react'
import { Bell, Copy, Download, ExternalLink, FileText, Keyboard, KeyRound, Loader2, Monitor, RefreshCw } from 'lucide-react'
import { SettingRow, Switch } from '../../ui/forms'
import { PathPickButton } from '../../ui/PathPickButton'
import {
  getDesktopInfo,
  getDesktopSettings,
  keychainMigrate,
  keychainRevert,
  keychainStatus,
  openDesktopLog,
  openExternal,
  saveDesktopSettings,
  WM_BINDINGS,
  type DesktopInfo,
  type DesktopSettings,
  type KeychainStatus,
} from '../../shell/desktop'

/**
 * 「设置 › 桌面端」 (docs/plans/desktop-app.md §5.3, §6, §7). Everything here lives in
 * ~/.dashbord/desktop.json on this machine and is never synced (see desktop/src-tauri/src/config.rs).
 */
export function DesktopSettingsPanel({ open, onNotify }: { open: boolean; onNotify: (msg: string, isError?: boolean) => void }) {
  const [info, setInfo] = useState<DesktopInfo | null>(null)
  const [s, setS] = useState<DesktopSettings | null>(null)
  const [kc, setKc] = useState<KeychainStatus | null>(null)
  const [busy, setBusy] = useState<string | null>(null)
  const [shortcutDraft, setShortcutDraft] = useState('')

  const reload = async () => {
    const [i, st] = await Promise.all([getDesktopInfo(), getDesktopSettings()])
    setInfo(i)
    setS(st)
    setShortcutDraft(st.shortcut)
    keychainStatus().then(setKc, (e) => setKc({ storage: 'file', can_migrate: false, reason: String(e?.message || e) }))
  }

  useEffect(() => {
    if (!open) return
    reload().catch((e) => onNotify(e.message, true))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])

  const save = async (next: DesktopSettings, autostart?: boolean, label = 'save') => {
    setBusy(label)
    try {
      setS(await saveDesktopSettings(next, autostart))
      setInfo(await getDesktopInfo())
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setBusy(null)
    }
  }

  const runKeychain = async (fn: () => Promise<void>, done: string) => {
    setBusy('keychain')
    try {
      await fn()
      onNotify(done)
    } catch (e: any) {
      if (e.message !== '已取消') onNotify(e.message, true)
    } finally {
      setBusy(null)
      reload().catch(() => {})
    }
  }

  if (!info || !s) {
    return (
      <div className="flex items-center gap-1.5 text-muted">
        <Loader2 className="h-3 w-3 animate-spin" /> 读取桌面端设置…
      </div>
    )
  }
  const n = s.notifications
  const setN = (patch: Partial<DesktopSettings['notifications']>) => save({ ...s, notifications: { ...n, ...patch } })
  const sc = info.shortcut

  return (
    <div className="space-y-5">
      <section className="space-y-2 rounded-xl border border-hairline-soft bg-surface p-3.5 text-[12px]">
        <div className="flex items-center gap-1.5 text-[13px] font-medium text-ink">
          <Monitor className="h-3.5 w-3.5 text-tone-info" />
          {info.mode === 'attached' ? '已附着本机常驻服务' : '桌面端内置托管后端'}
        </div>
        <div className="text-muted">
          桌面端 v{info.version} · 后端 {info.backend_version || '未知版本'} · <span className="font-mono">{info.addr}</span> · 数据目录{' '}
          <span className="font-mono">{info.data_dir}</span>
        </div>
        <div className="text-muted">
          {info.mode === 'attached'
            ? '后端由 systemd / launchd 或终端常驻运行，桌面端退出时不会停止它；开机自启由「常规与本机 › 开机自动启动」管理。'
            : '后端由桌面端启动，退出桌面端时一并停止。若同时开启了后端开机自启，下次启动桌面端会自动附着到它。'}
        </div>
        <div className="flex flex-wrap gap-2 pt-1">
          <button type="button" className="ui-btn" onClick={() => openDesktopLog().catch((e) => onNotify(e.message, true))}>
            <FileText className="h-3.5 w-3.5" /> 打开后端日志
          </button>
          {info.update && (
            <button type="button" className="ui-btn ui-btn-primary" onClick={() => openExternal(info.update!.url)}>
              <ExternalLink className="h-3.5 w-3.5" /> 新版本 v{info.update.version}
            </button>
          )}
        </div>
      </section>

      <section>
        <h3 className="flex items-center gap-1.5 text-[13px] font-semibold text-ink">
          <Monitor className="h-3.5 w-3.5" /> 窗口与启动
        </h3>
        <div className="divide-y divide-hairline-soft">
          <SettingRow title="关闭窗口时隐藏到托盘" description="终端、编辑器与插件继续运行；从托盘或快捷键重新打开。关闭后，关窗即退出桌面端。">
            <Switch label="关闭窗口时隐藏到托盘" checked={s.close_to_tray} busy={busy === 'save'} onChange={(v) => save({ ...s, close_to_tray: v })} />
          </SettingRow>
          <SettingRow title="登录系统时启动桌面端" description="静默启动到托盘。只控制桌面端本身；后端常驻服务另在「常规与本机」中设置，两者可以共存。">
            <Switch label="登录系统时启动桌面端" checked={info.autostart} busy={busy === 'autostart'} onChange={(v) => save(s, v, 'autostart')} />
          </SettingRow>
          {info.platform === 'linux' && (
            <SettingRow title="关闭 WebKitGTK DMA-BUF 渲染" description="窗口白屏或闪烁时开启（WEBKIT_DISABLE_DMABUF_RENDERER=1），重启桌面端后生效。">
              <Switch label="关闭 DMA-BUF 渲染" checked={s.webkit_disable_dmabuf} busy={busy === 'save'} onChange={(v) => save({ ...s, webkit_disable_dmabuf: v })} />
            </SettingRow>
          )}
          <SettingRow title="检查新版本" description="每天比对一次 GitHub 最新发布，有新版时在托盘与此处提示，不会自动下载。">
            <Switch label="检查新版本" checked={s.check_updates} busy={busy === 'save'} onChange={(v) => save({ ...s, check_updates: v })} />
          </SettingRow>
        </div>
      </section>

      <section>
        <h3 className="flex items-center gap-1.5 text-[13px] font-semibold text-ink">
          <Bell className="h-3.5 w-3.5" /> 系统通知
        </h3>
        <div className="divide-y divide-hairline-soft">
          <SettingRow
            title="显示系统通知"
            description={
              info.events.needs_auth
                ? '面板开启了访问口令，登录后桌面端才能接收提醒。'
                : info.events.connected
                  ? '窗口隐藏时也会推送；点击通知打开对应页面。'
                  : '正在连接后端事件流…'
            }
          >
            <Switch label="显示系统通知" checked={n.enabled} busy={busy === 'save'} onChange={(v) => setN({ enabled: v })} />
          </SettingRow>
          {n.enabled && (
            <>
              <SettingRow title="日程 / 待办提醒与行情预警">
                <Switch label="日程与行情提醒" checked={n.reminders} onChange={(v) => setN({ reminders: v })} />
              </SettingRow>
              <SettingRow title="任务失败与错误告警">
                <Switch label="错误告警" checked={n.errors} onChange={(v) => setN({ errors: v })} />
              </SettingRow>
              <SettingRow title="插件通知">
                <Switch label="插件通知" checked={n.plugins} onChange={(v) => setN({ plugins: v })} />
              </SettingRow>
              <SettingRow title="窗口在前台时不弹系统通知" description="页面内已有提示条，避免重复打扰。">
                <Switch label="前台时静默" checked={n.skip_when_focused} onChange={(v) => setN({ skip_when_focused: v })} />
              </SettingRow>
            </>
          )}
        </div>
      </section>

      <section>
        <h3 className="flex items-center gap-1.5 text-[13px] font-semibold text-ink">
          <Keyboard className="h-3.5 w-3.5" /> 全局快捷键
        </h3>
        <div className="divide-y divide-hairline-soft">
          <SettingRow
            title="呼出 Dashbord"
            description={
              sc.backend === 'portal'
                ? '已通过 xdg-desktop-portal 注册，实际按键以桌面环境中的设置为准。'
                : sc.backend === 'global-shortcut'
                  ? '按下后显示窗口并打开命令面板；窗口在前台时按下则隐藏。'
                  : sc.error || '未启用'
            }
          >
            <Switch label="启用全局快捷键" checked={s.shortcut_enabled} busy={busy === 'save'} onChange={(v) => save({ ...s, shortcut_enabled: v })} />
          </SettingRow>
          {s.shortcut_enabled && (
            <div className="flex flex-wrap items-center gap-2 py-3">
              <input
                className="ui-input w-64 font-mono"
                value={shortcutDraft}
                onChange={(e) => setShortcutDraft(e.target.value)}
                placeholder="CmdOrCtrl+Shift+Space"
              />
              <button type="button" className="ui-btn" disabled={shortcutDraft.trim() === s.shortcut} onClick={() => save({ ...s, shortcut: shortcutDraft.trim() })}>
                保存
              </button>
              <span className="text-[12px] text-muted">格式如 CmdOrCtrl+Shift+Space、Alt+D</span>
            </div>
          )}
          {info.wayland && (
            <div className="space-y-1.5 py-3 text-[12px] text-muted">
              <div>
                Wayland 不允许普通程序直接截获按键。没有 GlobalShortcuts 门户时，可在窗口管理器中绑定命令（<span className="font-mono">--command</span>{' '}
                直接打开命令面板，也可用 <span className="font-mono">xdg-open dashbord://open/notes</span> 跳转模块）：
              </div>
              {WM_BINDINGS.map((b) => (
                <div key={b.wm} className="flex items-center gap-2">
                  <span className="w-20 shrink-0">{b.wm}</span>
                  <code className="min-w-0 flex-1 truncate rounded bg-canvas px-1.5 py-0.5 font-mono text-[11px] text-ink">{b.snippet}</code>
                  <button
                    type="button"
                    className="ui-icon-btn h-7 w-7"
                    title="复制"
                    onClick={() => navigator.clipboard.writeText(b.snippet).then(() => onNotify('已复制'))}
                  >
                    <Copy className="h-3.5 w-3.5" />
                  </button>
                </div>
              ))}
            </div>
          )}
        </div>
      </section>

      <section>
        <h3 className="flex items-center gap-1.5 text-[13px] font-semibold text-ink">
          <Download className="h-3.5 w-3.5" /> 下载
        </h3>
        <div className="flex gap-2 py-3">
          <input
            className="ui-input font-mono"
            value={s.download_dir}
            placeholder="系统「下载」文件夹"
            onChange={(e) => setS({ ...s, download_dir: e.target.value })}
            onBlur={() => save(s)}
          />
          <PathPickButton directory title="选择下载目录" current={s.download_dir} onPick={(p) => save({ ...s, download_dir: p })} />
        </div>
      </section>

      <section className="space-y-2 rounded-xl border border-hairline-soft bg-surface p-3.5 text-[12px]">
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-1.5 text-[13px] font-medium text-ink">
            <KeyRound className="h-3.5 w-3.5 text-tone-info" />
            主密钥存储：{kc?.storage === 'keychain' ? '系统钥匙串' : 'master.key 文件'}
          </div>
          {kc?.storage === 'keychain' ? (
            <button type="button" className="ui-btn" disabled={busy === 'keychain'} onClick={() => runKeychain(keychainRevert, '主密钥已导出回 master.key')}>
              {busy === 'keychain' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
              导出回文件
            </button>
          ) : (
            <button
              type="button"
              className="ui-btn"
              disabled={!kc?.can_migrate || busy === 'keychain'}
              onClick={() => runKeychain(keychainMigrate, '主密钥已迁移到系统钥匙串')}
            >
              {busy === 'keychain' && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              迁移到系统钥匙串
            </button>
          )}
        </div>
        <div className="text-muted">
          主密钥用于加密本机保存的密码、私钥与 Token（AES-256-GCM），永不同步。
          {kc?.storage === 'keychain'
            ? '当前保存在系统钥匙串中：命令行与无头服务无法启动，直到导出回文件；备份数据目录前也请先导出。'
            : '默认保存在 ~/.dashbord/master.key（权限 0600）。可选迁移到 macOS 钥匙串 / Linux Secret Service，迁移前会弹出系统确认。'}
          {info.platform === 'macos' && ' 未签名的版本更新后，macOS 可能会再次询问是否允许访问钥匙串。'}
        </div>
        {kc && kc.storage === 'file' && !kc.can_migrate && kc.reason && <div className="text-tone-warn">{kc.reason}</div>}
      </section>
    </div>
  )
}
