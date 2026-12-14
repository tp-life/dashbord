import { useEffect, useState } from 'react'
import { emitSettingsChanged, moduleSettingsTab, useShell } from '../../shell/context'
import { PaneSaveBar } from '../../components/settings/PaneSaveBar'
import { Field, SettingRow, Switch } from '../../ui/forms'
import { Card } from '../../ui/kit'
import { devtoolsApi } from './api'

/** 设置中心 › 开发. GitHub watch settings sync with the 开发 module. */
export function DevtoolsSettingsPane() {
  const { notify, openPanelSettings } = useShell()
  const [watched, setWatched] = useState('')
  const [relRepos, setRelRepos] = useState('')
  const [watchStars, setWatchStars] = useState(true)
  const [limit, setLimit] = useState(15)
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    devtoolsApi
      .getGHSettings()
      .then((c) => {
        setWatched((c.watched_repos || []).join('\n'))
        setRelRepos((c.release_repos || []).join('\n'))
        setWatchStars(c.watch_star_releases)
        setLimit(c.star_release_limit || 15)
      })
      .catch(() => {})
  }, [])

  const save = async () => {
    setSaving(true)
    try {
      const parseLines = (s: string) =>
        s
          .split(/[\n,]+/)
          .map((x) => x.trim())
          .filter(Boolean)
      await devtoolsApi.saveGHSettings({
        watched_repos: parseLines(watched),
        release_repos: parseLines(relRepos),
        watch_star_releases: watchStars,
        star_release_limit: limit,
      })
      notify('已保存 GitHub 动态设置')
      emitSettingsChanged(moduleSettingsTab('devtools'))
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '保存失败', true)
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className="space-y-4">
      <div className="space-y-4">
        <Card
          title="GitHub 访问凭据（全局共享）"
          description="GitHub 动态与项目 CI、扩展中心插件安装共用同一份默认 GitHub 凭据，已在全局「面板设置 → GitHub 与 Git 账号」统一管理。"
        >
          <button type="button" onClick={() => openPanelSettings('git')} className="ui-btn">
            前往面板设置配置 GitHub 凭据 →
          </button>
        </Card>
        <Card title="GitHub 动态关注设置" description="多端同步">
          <div className="space-y-4">
            <Field label="关注 Issue 的仓库" hint="每行一个 owner/repo">
              <textarea rows={3} value={watched} onChange={(e) => setWatched(e.target.value)} placeholder="owner/repo" className="ui-textarea font-mono" />
            </Field>
            <Field label="重点关注新版本的仓库" hint="每行一个 owner/repo">
              <textarea
                rows={3}
                value={relRepos}
                onChange={(e) => setRelRepos(e.target.value)}
                placeholder={'golang/go\netcd-io/etcd'}
                className="ui-textarea font-mono"
              />
            </Field>
            <div className="divide-y divide-hairline-soft border-t border-hairline-soft">
              <SettingRow title="追踪最近活跃的 Star 仓库最新 Release" description="自动检查近期有更新的 Star 项目发版动态">
                <Switch label="追踪 Star 仓库新版本" checked={watchStars} onChange={setWatchStars} />
              </SettingRow>
              {watchStars && (
                <SettingRow title="最多检查 Star 仓库数">
                  <input
                    type="number"
                    min={1}
                    max={50}
                    value={limit}
                    onChange={(e) => setLimit(Number(e.target.value))}
                    className="ui-input ui-input-sm w-20 font-mono text-center"
                  />
                </SettingRow>
              )}
            </div>
          </div>
        </Card>
      </div>
      <PaneSaveBar saving={saving} onSave={save} />
    </div>
  )
}
