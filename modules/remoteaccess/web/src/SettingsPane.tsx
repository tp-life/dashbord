import { useCallback, useEffect, useState } from 'react'
import { useFeatures } from '@workbench/shell'
import { Loader2, Save } from 'lucide-react'
import { loadDesktopPrefs, loadTerminalPrefs, raApi, saveDesktopPrefs, saveTerminalPrefs } from './api'
import { EnvironmentSecurityPane } from './EnvironmentSecurityPane'
import { Card, Segmented, useLiveEvent, useShell } from './runtime'
import type { DesktopPreferences, TerminalPreferences } from './types'

/**
 * 面板设置中心「远程访问」设置页：
 * - 上半部分为跨设备同步的终端与桌面全局默认偏好（归属「全局偏好与集成」同步模块，单个档案可覆盖）
 * - 下半部分为仅本机生效的环境检测、RDP 网关（guacd）运维、中转与凭据策略、高级配额与可信指纹
 */
export function RemoteAccessSettingsPane() {
  const { enabled } = useFeatures()
  if (!enabled('network') || !enabled('remote_access')) {
    return <p className="p-4 text-sm text-muted">远程访问已停用。请先在功能管理中启用「组网」和「远程访问」。</p>
  }
  return <ActiveRemoteAccessSettings />
}

/** 加载已启用的远程访问偏好和安全设置，无入参。返回设置页面，加载失败时保留本机缓存。 */
function ActiveRemoteAccessSettings() {
  const { notify } = useShell()
  const [termPrefs, setTermPrefs] = useState<TerminalPreferences>(loadTerminalPrefs)
  const [deskPrefs, setDeskPrefs] = useState<DesktopPreferences>(loadDesktopPrefs)
  const [saving, setSaving] = useState(false)

  const loadPrefs = useCallback(async () => {
    try {
      const res = await raApi.getPreferences()
      if (res?.terminal) {
        setTermPrefs(res.terminal)
        saveTerminalPrefs(res.terminal, false)
      }
      if (res?.desktop) {
        setDeskPrefs(res.desktop)
        saveDesktopPrefs(res.desktop, false)
      }
    } catch {
      // 保留本地缓存值
    }
  }, [])

  useEffect(() => {
    void loadPrefs()
  }, [loadPrefs])

  useLiveEvent((ev) => {
    if (ev.type === 'preferences.changed' || ev.type === 'remote-access.changed') {
      void loadPrefs()
    }
  })

  const saveAllPrefs = async () => {
    setSaving(true)
    try {
      const saved = await raApi.savePreferences({ terminal: termPrefs, desktop: deskPrefs })
      setTermPrefs(saved.terminal)
      setDeskPrefs(saved.desktop)
      saveTerminalPrefs(saved.terminal, false)
      saveDesktopPrefs(saved.desktop, false)
      notify('已保存远程访问全局默认偏好（将随「全局偏好」同步）')
    } catch (e: any) {
      notify(e.message || '保存偏好失败', true)
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className="space-y-4">
      <Card
        title="终端与桌面全局默认偏好（随「全局偏好与集成」同步）"
        description="作为所有设备的默认显示与交互配置；单个连接档案可在档案管理中覆盖部分选项。"
        action={
          <button type="button" disabled={saving} onClick={() => void saveAllPrefs()} className="ui-btn ui-btn-primary h-7 text-xs">
            {saving ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-3.5 w-3.5" />}
            保存全局偏好
          </button>
        }
      >
        <div className="grid grid-cols-1 gap-4 text-xs md:grid-cols-2">
          {/* 终端全局偏好 */}
          <div className="space-y-2.5 rounded-lg border border-hairline-soft bg-surface p-3">
            <div className="font-medium text-ink">快速终端默认偏好</div>
            <div className="grid grid-cols-2 gap-2">
              <div>
                <label className="mb-1 block text-muted">配色主题</label>
                <select
                  value={termPrefs.theme}
                  onChange={(e) => setTermPrefs({ ...termPrefs, theme: e.target.value as TerminalPreferences['theme'] })}
                  className="ui-input-sm w-full"
                >
                  <option value="auto">跟随系统</option>
                  <option value="dark">深色 Slate</option>
                  <option value="light">浅色 Paper</option>
                  <option value="nord">Nord</option>
                  <option value="monokai">Monokai</option>
                </select>
              </div>
              <div>
                <label className="mb-1 block text-muted">光标样式</label>
                <select
                  value={termPrefs.cursorStyle}
                  onChange={(e) => setTermPrefs({ ...termPrefs, cursorStyle: e.target.value as TerminalPreferences['cursorStyle'] })}
                  className="ui-input-sm w-full"
                >
                  <option value="block">方块 (Block)</option>
                  <option value="underline">下划线 (Underline)</option>
                  <option value="bar">竖线 (Bar)</option>
                </select>
              </div>
              <div>
                <label className="mb-1 block text-muted">字号 (px)</label>
                <input
                  type="number"
                  min={10}
                  max={28}
                  value={termPrefs.fontSize}
                  onChange={(e) => setTermPrefs({ ...termPrefs, fontSize: Number(e.target.value) || 13 })}
                  className="ui-input-sm w-full"
                />
              </div>
              <div>
                <label className="mb-1 block text-muted">行高</label>
                <input
                  type="number"
                  step={0.05}
                  min={1.0}
                  max={2.0}
                  value={termPrefs.lineHeight}
                  onChange={(e) => setTermPrefs({ ...termPrefs, lineHeight: Number(e.target.value) || 1.25 })}
                  className="ui-input-sm w-full"
                />
              </div>
              <div>
                <label className="mb-1 block text-muted">滚动行数</label>
                <input
                  type="number"
                  min={500}
                  max={50000}
                  step={500}
                  value={termPrefs.scrollback}
                  onChange={(e) => setTermPrefs({ ...termPrefs, scrollback: Number(e.target.value) || 5000 })}
                  className="ui-input-sm w-full"
                />
              </div>
              <div>
                <label className="mb-1 block text-muted">保活心跳 (秒)</label>
                <input
                  type="number"
                  min={0}
                  max={300}
                  value={termPrefs.keepaliveSeconds ?? 25}
                  onChange={(e) => setTermPrefs({ ...termPrefs, keepaliveSeconds: Math.max(0, Number(e.target.value) || 0) })}
                  className="ui-input-sm w-full"
                />
              </div>
            </div>
            <div>
              <label className="mb-1 block text-muted">字体栈</label>
              <input
                value={termPrefs.fontFamily}
                onChange={(e) => setTermPrefs({ ...termPrefs, fontFamily: e.target.value })}
                className="ui-input-sm w-full font-mono"
              />
            </div>
            <div className="space-y-1">
              <label className="flex cursor-pointer items-center gap-2">
                <input
                  type="checkbox"
                  checked={termPrefs.copyOnSelect}
                  onChange={(e) => setTermPrefs({ ...termPrefs, copyOnSelect: e.target.checked })}
                />
                <span>选中即复制到剪贴板</span>
              </label>
              <label className="flex cursor-pointer items-center gap-2">
                <input
                  type="checkbox"
                  checked={termPrefs.rightClickPaste}
                  onChange={(e) => setTermPrefs({ ...termPrefs, rightClickPaste: e.target.checked })}
                />
                <span>右键直接粘贴</span>
              </label>
              <label className="flex cursor-pointer items-center gap-2">
                <input
                  type="checkbox"
                  checked={termPrefs.defaultTmux}
                  onChange={(e) => setTermPrefs({ ...termPrefs, defaultTmux: e.target.checked })}
                />
                <span>新建终端默认建议使用远端 tmux</span>
              </label>
            </div>
          </div>

          {/* 桌面全局偏好 */}
          <div className="space-y-2.5 rounded-lg border border-hairline-soft bg-surface p-3">
            <div className="font-medium text-ink">远程桌面默认偏好</div>
            <div>
              <label className="mb-1 block text-muted">默认打开方式</label>
              <Segmented<'embedded' | 'native'>
                value={deskPrefs.defaultOpenMode}
                onChange={(v) => setDeskPrefs({ ...deskPrefs, defaultOpenMode: v })}
                options={[
                  { value: 'embedded', label: '浏览器内嵌' },
                  { value: 'native', label: '系统原生客户端' },
                ]}
              />
            </div>
            <div>
              <label className="mb-1 block text-muted">默认画质档位</label>
              <Segmented<'smooth' | 'balanced' | 'hd'>
                value={deskPrefs.quality}
                onChange={(v) => setDeskPrefs({ ...deskPrefs, quality: v })}
                options={[
                  { value: 'smooth', label: '流畅' },
                  { value: 'balanced', label: '均衡' },
                  { value: 'hd', label: '高清' },
                ]}
              />
            </div>
            <div className="grid grid-cols-2 gap-2">
              <div>
                <label className="mb-1 block text-muted">首选协议</label>
                <select
                  value={deskPrefs.defaultProtocol || 'auto'}
                  onChange={(e) => setDeskPrefs({ ...deskPrefs, defaultProtocol: e.target.value as DesktopPreferences['defaultProtocol'] })}
                  className="ui-input-sm w-full"
                >
                  <option value="auto">按目标系统推荐</option>
                  <option value="rdp">优先 RDP</option>
                  <option value="vnc">优先 VNC</option>
                </select>
              </div>
              <div>
                <label className="mb-1 block text-muted">默认分辨率</label>
                <select
                  value={deskPrefs.resolution || 'auto'}
                  onChange={(e) => setDeskPrefs({ ...deskPrefs, resolution: e.target.value as DesktopPreferences['resolution'] })}
                  className="ui-input-sm w-full"
                >
                  <option value="auto">自适应窗口</option>
                  <option value="1280x800">1280 × 800</option>
                  <option value="1920x1080">1920 × 1080</option>
                  <option value="2560x1440">2560 × 1440</option>
                </select>
              </div>
              <div>
                <label className="mb-1 block text-muted">缩放模式</label>
                <select
                  value={deskPrefs.scaleMode}
                  onChange={(e) => setDeskPrefs({ ...deskPrefs, scaleMode: e.target.value as DesktopPreferences['scaleMode'] })}
                  className="ui-input-sm w-full"
                >
                  <option value="fit">自适应窗口</option>
                  <option value="original">1:1 原始像素</option>
                </select>
              </div>
              <div>
                <label className="mb-1 block text-muted">移动端触摸模式</label>
                <select
                  value={deskPrefs.touchMode}
                  onChange={(e) => setDeskPrefs({ ...deskPrefs, touchMode: e.target.value as DesktopPreferences['touchMode'] })}
                  className="ui-input-sm w-full"
                >
                  <option value="direct">直接点击</option>
                  <option value="trackpad">虚拟触控板</option>
                </select>
              </div>
            </div>
            <div className="space-y-1">
              <label className="flex cursor-pointer items-center gap-2">
                <input
                  type="checkbox"
                  checked={deskPrefs.soundEnabled}
                  onChange={(e) => setDeskPrefs({ ...deskPrefs, soundEnabled: e.target.checked })}
                />
                <span>默认开启 RDP 声音输出（仍受本机安全策略约束）</span>
              </label>
              <label className="flex cursor-pointer items-center gap-2">
                <input
                  type="checkbox"
                  checked={Boolean(deskPrefs.defaultFullscreen)}
                  onChange={(e) => setDeskPrefs({ ...deskPrefs, defaultFullscreen: e.target.checked })}
                />
                <span>打开内嵌桌面默认进入全屏</span>
              </label>
              <label className="flex cursor-pointer items-center gap-2">
                <input
                  type="checkbox"
                  checked={deskPrefs.clipboardMode === 'auto'}
                  onChange={(e) => setDeskPrefs({ ...deskPrefs, clipboardMode: e.target.checked ? 'auto' : 'manual' })}
                />
                <span>在「本机允许自动同步剪贴板」时自动收发文本剪贴板</span>
              </label>
            </div>
          </div>
        </div>
      </Card>

      <EnvironmentSecurityPane />
    </div>
  )
}
