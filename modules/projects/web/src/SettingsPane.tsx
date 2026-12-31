import { useEffect, useState } from 'react'
import { api } from './runtime'
import { emitSettingsChanged, moduleSettingsTab, useShell } from './runtime'
import { SettingRow } from './runtime'
import { Card } from './runtime'

/** 本机服务's sampling settings (GET/PUT /api/local/settings). */
interface LocalSettings {
  sample_seconds: number
  [key: string]: unknown
}

const REPO_OPTIONS = [0, 1, 5, 10, 30, 60]
const INSPECT_OPTIONS = [0, 2, 3, 4, 5, 10, 30]

/**
 * 设置中心 › 项目: this machine's background work for the 项目 module: repository status checks,
 * deploy machine inspection (both in the local panel settings) and local service sampling. None of
 * them sync.
 */
export function ProjectsSettingsPane() {
  const { authStatus, refreshAuth, notify } = useShell()
  const [saving, setSaving] = useState(false)
  const [local, setLocal] = useState<LocalSettings | null>(null)
  const [sample, setSample] = useState(5)
  const repo = authStatus?.repo_refresh_minutes ?? 5
  const inspect = authStatus?.auto_inspect_minutes ?? 0

  useEffect(() => {
    api<LocalSettings>('/api/local/settings').then(
      (s) => {
        setLocal(s)
        setSample(s.sample_seconds)
      },
      () => {},
    )
  }, [])

  const savePanel = async (body: Record<string, number>, msg: string) => {
    setSaving(true)
    try {
      await api('/api/settings/panel', { method: 'PUT', body: JSON.stringify(body) })
      refreshAuth()
      emitSettingsChanged(moduleSettingsTab('projects'))
      notify(msg)
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setSaving(false)
    }
  }
  const saveSample = async () => {
    setSaving(true)
    try {
      const s = await api<LocalSettings>('/api/local/settings', { method: 'PUT', body: JSON.stringify({ sample_seconds: sample }) })
      setLocal(s)
      setSample(s.sample_seconds)
      emitSettingsChanged(moduleSettingsTab('projects'))
      notify('资源采样频率已保存')
    } catch (e: any) {
      notify('保存失败：' + e.message, true)
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className="space-y-4">
      <Card title="仓库与机器">
        <div className="divide-y divide-hairline-soft">
          <SettingRow title="仓库状态检查" description="后台读取本地仓库的分支、改动与领先/落后状态（不会自动 fetch）。">
            <select
              className="ui-select w-52"
              disabled={saving}
              value={repo}
              onChange={(e) => {
                const v = Number(e.target.value) || 0
                void savePanel({ repo_refresh_minutes: v }, v > 0 ? `仓库状态改为每 ${v} 分钟检查一次` : '已关闭仓库状态自动检查')
              }}
            >
              {REPO_OPTIONS.map((m) => (
                <option key={m} value={m}>
                  {m === 0 ? '关闭（只在手动刷新时检查）' : `每 ${m} 分钟`}
                </option>
              ))}
            </select>
          </SettingRow>
          <SettingRow title="部署机器后台巡检" description="通过 SSH 检测机器重启、CPU/内存/磁盘与服务存活，无需安装 Agent。">
            <select
              className="ui-select w-52"
              disabled={saving}
              value={inspect}
              onChange={(e) => {
                const v = Number(e.target.value) || 0
                void savePanel({ auto_inspect_minutes: v }, v > 0 ? `已开启后台定时巡检：每 ${v} 分钟一次` : '已关闭后台定时自动巡检')
              }}
            >
              {INSPECT_OPTIONS.map((m) => (
                <option key={m} value={m}>
                  {m === 0 ? '关闭' : m > 5 ? `每 ${m} 分钟（状态 5 分钟过期）` : `每 ${m} 分钟`}
                </option>
              ))}
            </select>
          </SettingRow>
        </div>
      </Card>
      <Card title="本机服务资源采样" description="打开本机页面时按此间隔采样已纳管服务的状态与资源占用（保留最近 1 小时曲线）；页面关闭 2 分钟后自动降为每 30 秒一次。">
        <div className="flex items-center gap-2">
          <input type="number" min={2} max={300} value={sample} onChange={(e) => setSample(Number(e.target.value))} className="ui-input w-28" />
          <span className="text-[13px] text-muted">秒</span>
          <button type="button" disabled={saving || !local || sample === local.sample_seconds} onClick={saveSample} className="ui-btn">
            保存
          </button>
        </div>
      </Card>
    </div>
  )
}
