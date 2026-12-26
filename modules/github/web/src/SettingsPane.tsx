import { useEffect, useState } from 'react'
import { emitSettingsChanged, moduleSettingsTab, useShell } from './runtime'
import { PaneSaveBar } from './runtime'
import { Field, SettingRow, Switch } from './runtime'
import { Card, Notice } from './runtime'
import { errText, githubApi } from './api'

const lines = (s: string) =>
  s
    .split(/[\n,]+/)
    .map((x) => x.trim())
    .filter(Boolean)

/** 设置中心 › GitHub. These settings sync with the GitHub module. */
export function GitHubSettingsPane() {
  const { notify, openPanelSettings } = useShell()
  const [watched, setWatched] = useState('')
  const [relRepos, setRelRepos] = useState('')
  const [watchStars, setWatchStars] = useState(true)
  const [loaded, setLoaded] = useState(false)
  const [error, setError] = useState('')
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    githubApi.settings().then(
      (c) => {
        setWatched((c.watched_repos || []).join('\n'))
        setRelRepos((c.release_repos || []).join('\n'))
        setWatchStars(c.watch_star_releases)
        setLoaded(true)
      },
      (e) => setError(errText(e, '加载失败')),
    )
  }, [])

  const save = async () => {
    if (!loaded) return
    setSaving(true)
    try {
      await githubApi.saveSettings({ watched_repos: lines(watched), release_repos: lines(relRepos), watch_star_releases: watchStars })
      notify('已保存 GitHub 设置，下次刷新动态时生效')
      emitSettingsChanged(moduleSettingsTab('github'))
    } catch (e) {
      notify(errText(e, '保存失败'), true)
    } finally {
      setSaving(false)
    }
  }

  if (error) return <Notice tone="error">{error}</Notice>
  return (
    <div className="space-y-4">
      <Card title="GitHub 凭据" description="与项目 CI、插件安装共用。使用细粒度令牌（Fine-grained PAT）时，读写 Star 需 Starring 权限；通知（Notifications）需使用经典令牌（notifications）或 gh auth login。">
        <button type="button" onClick={() => openPanelSettings('git')} className="ui-btn">
          打开 GitHub 与 Git 账号设置
        </button>
      </Card>
      <Card title="新版本">
        <div className="space-y-4">
          <SettingRow title="跟踪所有 Star 仓库" description="关闭后，只跟踪在 Star 详情中开启了「关注新版本」的仓库，以及下面列出的仓库。">
            <Switch label="跟踪所有 Star 仓库的新版本" checked={watchStars} onChange={setWatchStars} disabled={!loaded} />
          </SettingRow>
          <Field label="另外跟踪这些仓库" hint="每行一个 owner/repo，不需要 Star。">
            <textarea rows={3} value={relRepos} onChange={(e) => setRelRepos(e.target.value)} placeholder={'golang/go\netcd-io/etcd'} className="ui-textarea font-mono" />
          </Field>
        </div>
      </Card>
      <Card title="Issue">
        <Field label="关注这些仓库的 Issue" hint="每行一个 owner/repo。">
          <textarea rows={3} value={watched} onChange={(e) => setWatched(e.target.value)} placeholder="owner/repo" className="ui-textarea font-mono" />
        </Field>
      </Card>
      <PaneSaveBar saving={saving} onSave={save} />
    </div>
  )
}
