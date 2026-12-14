import { useEffect, useState } from 'react'
import { emitSettingsChanged, moduleSettingsTab, useShell } from '../../shell/context'
import { AIStatusCard } from '../../components/settings/AIStatusCard'
import { PaneSaveBar } from '../../components/settings/PaneSaveBar'
import { Field, SettingRow, Switch } from '../../ui/forms'
import { Card } from '../../ui/kit'
import { codelabApi } from './api'

/** 设置中心 › 源码. Reading settings sync with the 源码 module; the clone root is per device. */
export function CodelabSettingsPane() {
  const { notify } = useShell()
  const [depth, setDepth] = useState(3)
  const [autoMap, setAutoMap] = useState(false)
  const [cloneRoot, setCloneRoot] = useState('')
  const [effective, setEffective] = useState('')
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    codelabApi
      .getSettings()
      .then((r) => {
        setDepth(r.settings.call_graph_depth)
        setAutoMap(r.settings.auto_gen_map)
        setCloneRoot(r.local.clone_root || '')
        setEffective(r.effective_clone_dir || '')
      })
      .catch(() => {})
  }, [])

  const save = async () => {
    setSaving(true)
    try {
      await codelabApi.saveSettings({ settings: { call_graph_depth: depth, auto_gen_map: autoMap }, local: { clone_root: cloneRoot } })
      notify('已保存源码阅读设置')
      emitSettingsChanged(moduleSettingsTab('codelab'))
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '保存失败', true)
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className="space-y-4">
      <div className="space-y-4">
        <AIStatusCard />
        <Card title="阅读设置" description="多端同步">
          <div className="space-y-4">
            <Field label="默认调用图展开深度">
              <input
                type="number"
                min={1}
                max={6}
                value={depth}
                onChange={(e) => setDepth(Number(e.target.value))}
                className="ui-input w-32"
              />
            </Field>
            <div className="border-t border-hairline-soft">
              <SettingRow title="分析完成后提示生成架构地图" description="静态分析完成后自动提示一键生成 AI 架构地图">
                <Switch label="分析完成后提示生成架构地图" checked={autoMap} onChange={setAutoMap} />
              </SettingRow>
            </div>
          </div>
        </Card>

        <Card title="本机克隆根目录" description="仅在本机生效，不参与多端同步">
          <Field label="目录路径" hint={`当前生效：${effective || '默认缓存目录'}`}>
            <input value={cloneRoot} onChange={(e) => setCloneRoot(e.target.value)} placeholder={effective} className="ui-input font-mono" />
          </Field>
        </Card>
      </div>
      <PaneSaveBar saving={saving} onSave={save} />
    </div>
  )
}
