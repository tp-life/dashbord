// 学习设置区分随账号保存的便携配置和本机授权。
import { PreviewQueue } from './PreviewQueue'
import { useStudyWorkspace } from './studyWorkspace'
import { PersonalExport } from './PersonalExport'
import { PermissionChanges } from './PermissionChanges'
import { MemoryPermissions } from './MemoryView'
import { AdviceSettings } from './Advice'
import { ReviewPolicyCard } from './ReviewPolicyCard'
import { useEffect, useState } from 'react'
import { emitSettingsChanged, moduleSettingsTab, useShell } from './runtime'
import { AIStatusCard } from './runtime'
import { PaneSaveBar } from './runtime'
import { Field, SettingRow, Switch } from './runtime'
import { Card } from './runtime'
import { practiceApi, type PracticeList, type PracticeLocal, type PracticeSettings } from './api'

/** PracticeSettingsPane 无参数，返回学习偏好和本机授权表单。读取失败时禁止以默认值覆盖原设置。 */
export function PracticeSettingsPane() {
  // 宿主可独立打开设置页，此时没有学习主页代收其他窗口的注销通知。
  useStudyWorkspace(true)
  const { notify } = useShell()
  const [loadError, setLoadError] = useState('')
  const [cfg, setCfg] = useState<PracticeSettings | null>(null)
  const [goPath, setGoPath] = useState('')
  const [baseline, setBaseline] = useState<PracticeLocal>()
  const [privacy, setPrivacy] = useState({ interview_sync: false, interview_backup: false })
  const [pending, setPending] = useState(0)
  const [legacy, setLegacy] = useState(false)
  const [retrying, setRetrying] = useState(false)
  const [resolvedGo, setResolvedGo] = useState('')
  const [goErr, setGoErr] = useState('')
  const [saving, setSaving] = useState(false)
  const [lists, setLists] = useState<PracticeList[]>([])

  useEffect(() => {
    practiceApi
      .listLists()
      .then((r) => setLists(r.items || []))
      .catch(() => {})
    practiceApi
      .getSettings()
      .then((r) => {
        setCfg(r.settings)
        setPending(r.pending_sync)
        setLegacy(r.legacy_peer)
        setBaseline(r.local)
        setPrivacy({ interview_sync: !!r.local?.interview_sync, interview_backup: !!r.local?.interview_backup })
        setGoPath(r.local?.go_binary_path || '')
        setResolvedGo(r.resolved_go || '')
        setGoErr(r.go_status_err || '')
      })
      .catch((e: unknown) => setLoadError(e instanceof Error ? e.message : '无法读取学习设置'))
  }, [])

  /** retrySync 无参数，异步补登已保存的修改。只更新队列计数，避免刷新时覆盖仍在编辑的偏好和授权。
   * 网络中断时保留原计数并提示，下一次查询以服务端回执为准。重复请求由服务端按序号串行处理。
   */
  async function retrySync() {
    if (retrying || saving) return
    setRetrying(true)
    try {
      const result = await practiceApi.retrySync()
      setPending(result.pending_sync)
      notify(result.pending_sync ? '仍有新的修改等待登记' : '本机修改已登记，等待下一次同步')
    } catch (error) {
      notify(error instanceof Error ? error.message : '同步登记失败，已保存的修改会自动重试')
    } finally {
      setRetrying(false)
    }
  }

  /** save 无参数，异步保存偏好和本机授权。失败时保留表单并显示错误。 */
  const save = async () => {
    if (!cfg || !baseline || saving || retrying) return
    setSaving(true)
    try {
      // 只编辑便携偏好时不提交任何本机权限。若别处已撤权，保存普通偏好不能把旧开关重新写回。
      const changed = goPath !== baseline.go_binary_path || privacy.interview_sync !== baseline.interview_sync || privacy.interview_backup !== baseline.interview_backup
      const result = await practiceApi.saveSettings({ settings: cfg, ...(changed ? { local_base: baseline, local: { go_binary_path: goPath, ...privacy } } : {}) })
      setBaseline(result.local)
      setPrivacy({ interview_sync: result.local.interview_sync, interview_backup: result.local.interview_backup })
      setGoPath(result.local.go_binary_path)
      setPending(result.pending_sync)
      setLegacy(result.legacy_peer)
      notify(result.pending_sync ? '已保存到本机，等待同步登记' : '已保存学习设置')
      emitSettingsChanged(moduleSettingsTab('practice'))
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '保存失败', true)
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className="space-y-4">
      {loadError ? <p role="alert" className="text-tone-error">{loadError}</p> : !cfg ? (
        <div className="space-y-4">
          <div className="ui-skeleton h-56 rounded-xl" />
          <div className="ui-skeleton h-32 rounded-xl" />
        </div>
      ) : (
        <div className="space-y-4">
          <AIStatusCard />
          <AdviceSettings />
          <PreviewQueue enabled><ReviewPolicyCard /></PreviewQueue>
          <Card title="学习偏好" description="以下偏好随学习模块自动多端同步">
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <Field label="今日页信息密度" hint="简洁模式可随时展开全部安排，专业模式显示每项的预计和实际用时。">
                <select className="ui-select" value={cfg.density ?? ''} onChange={e => setCfg({ ...cfg, density: e.target.value as PracticeSettings['density'] })}>
                  <option value="compact">简洁</option>
                  <option value="">标准</option>
                  <option value="pro">专业</option>
                </select>
              </Field>
              <Field label="学习激励" hint="关闭后隐藏首页、今日、统计和成长档案中的连续天数、周目标、徽章和个人纪录。保留学习历史。">
                <label className="flex items-center gap-2"><input type="checkbox" checked={!cfg.hide_streak} onChange={e => setCfg({ ...cfg, hide_streak: !e.target.checked })}/>显示连续打卡和成长激励</label>
              </Field>
              {!cfg.hide_streak && <>
                <Field label="每周学习目标" hint="每周一重新计数，同一天多次学习只计一天。">
                  <select aria-label="每周学习目标" className="ui-select" value={cfg.weekly_days || 3} onChange={e=>setCfg({...cfg,weekly_days:Number(e.target.value)})}>
                    {[1,2,3,4,5,6,7].map(day=><option key={day} value={day}>{day} 天</option>)}
                  </select>
                </Field>
                <Field label="固定休息日" hint="休息和请假保留连续记录，只有实际学习才会增加天数。修改后按新安排回算历史。">
                  <div className="flex flex-wrap gap-3">
                    {['一','二','三','四','五','六','日'].map((day,i)=>{
                      // 使用与服务端相同的周日最低位约定，周一仅在界面排序中排首位。
                      const bit=1<<((i+1)%7)
                      return <label key={day} className="flex items-center gap-1"><input type="checkbox" checked={!!((cfg.rest_days??0)&bit)} onChange={()=>setCfg({...cfg,rest_days:(cfg.rest_days??0)^bit})}/>周{day}</label>
                    })}
                  </div>
                </Field>
              </>}
              <Field label="每日推荐题数">
                <input
                  type="number"
                  min={1}
                  max={5}
                  value={cfg.daily_count}
                  onChange={(e) => setCfg({ ...cfg, daily_count: Number(e.target.value) })}
                  className="ui-input"
                />
              </Field>
              <Field label="推荐来源" hint="每天仅练一题且开启到期复习时优先复习。没有到期题时推荐每日题或题单中的下一题。">
                <select value={cfg.recommend_source || ''} onChange={(e) => setCfg({ ...cfg, recommend_source: e.target.value })} className="ui-select">
                  <option value="">薄弱题型</option>
                  {cfg.recommend_source && !lists.some((l) => l.id === cfg.recommend_source) && <option value={cfg.recommend_source}>本机没有的题单（按薄弱题型处理）</option>}
                  {lists.map((l) => (
                    <option key={l.id} value={l.id}>
                      按题单顺序：{l.name}
                    </option>
                  ))}
                </select>
              </Field>
              <Field label="难度偏好" hint={cfg.recommend_source ? '按题单推进时不看难度；题单做完后才生效。' : undefined}>
                <select value={cfg.difficulty_pref} onChange={(e) => setCfg({ ...cfg, difficulty_pref: e.target.value })} className="ui-select">
                  <option value="balanced">均衡</option>
                  <option value="easy">偏简单</option>
                  <option value="medium">偏中等</option>
                  <option value="hard">偏困难</option>
                </select>
              </Field>
              <Field label="每日新卡上限">
                <input
                  type="number"
                  min={1}
                  max={100}
                  value={cfg.daily_new_cards}
                  onChange={(e) => setCfg({ ...cfg, daily_new_cards: Number(e.target.value) })}
                  className="ui-input"
                />
              </Field>
              <Field label="每日复习卡上限">
                <input
                  type="number"
                  min={5}
                  max={500}
                  value={cfg.daily_max_reviews}
                  onChange={(e) => setCfg({ ...cfg, daily_max_reviews: Number(e.target.value) })}
                  className="ui-input"
                />
              </Field>
            </div>
            <div className="mt-4 divide-y divide-hairline-soft border-t border-hairline-soft">
              <SettingRow title="今日推荐包含到期复习题" description="优先将到期未复习的题目排进每日计划">
                <Switch
                  label="今日推荐包含到期复习题"
                  checked={cfg.include_review}
                  onChange={(v) => setCfg({ ...cfg, include_review: v })}
                />
              </SettingRow>
              <SettingRow title="在日程中显示「今日学习」全天条目" description="便于在日历与今日议程中一并追踪">
                <Switch
                  label="在日程中显示今日学习"
                  checked={cfg.show_in_calendar}
                  onChange={(v) => setCfg({ ...cfg, show_in_calendar: v })}
                />
              </SettingRow>
            </div>
          </Card>

          <MemoryPermissions />
          <Card title="隐私与数据授权" description="关闭学习同步后，普通学习记录仍会进入整机备份。面试授权只在本机生效，关闭后不会移除历史副本。录音和未采用的转写草稿不保存。">
            <p className="text-xs leading-relaxed text-muted">在同步设置中恢复前可核对覆盖范围。工作台会加密保存本机安全副本，含面试与长期记忆，仅用于本机恢复。恢复中断时请先核对副本，恢复后需重新授权记忆。</p>
            {legacy && <p role="status" className="text-sm text-tone-warn">检测到旧版学习客户端。目标、专注进度、导师记忆等新类型暂不上传。请升级旧设备，在该设备保存学习设置并完成同步。</p>}
            {pending > 0 && <div className="flex flex-wrap items-center gap-2 text-sm text-tone-warn">
              <span role="status">有 {pending} 项修改已保存在本机，正在等待同步登记。</span>
              <button type="button" className="ui-btn ui-btn-sm" disabled={saving || retrying} onClick={retrySync}>{retrying ? '登记中…' : '重试登记'}</button>
            </div>}
            <fieldset disabled={saving}>
              <SettingRow title="允许同步模拟面试" description="还需开启学习同步。包含面试对话、报告、设计推演、内容库的面试与设计条目及复述、衍生卡片和复习记录。">
                <Switch label="允许同步模拟面试" checked={privacy.interview_sync} onChange={v => setPrivacy({ ...privacy, interview_sync: v })} />
              </SettingRow>
              <SettingRow title="备份包含模拟面试" description="允许将面试对话、报告、设计推演、内容库的面试与设计条目及复述、衍生卡片和复习记录写入后续模块恢复时间点和整机备份。">
                <Switch label="备份包含模拟面试" checked={privacy.interview_backup} onChange={v => setPrivacy({ ...privacy, interview_backup: v })} />
              </SettingRow>
              {baseline && <PermissionChanges entries={[
                { label: '同步模拟面试', saved: baseline.interview_sync, selected: privacy.interview_sync },
                { label: '备份模拟面试', saved: baseline.interview_backup, selected: privacy.interview_backup },
              ]} />}
            </fieldset>
            <div className="space-y-2 py-3 text-xs leading-relaxed text-muted">
              <p>模型读取与外发须在每次请求中确认。撤回记忆许可、删除记忆或清理面试衍生卡片不会收回已经发出的内容。</p>
              {/* 宿主把学习设置放在模态窗口中，页内锚点只会改变背后的页面。新标签可保留尚未保存的授权表单。 */}
              <a className="ui-btn ui-btn-sm" href="#practice/cards" target="_blank" rel="noopener noreferrer">管理面试衍生卡片（新标签页）</a>
            </div>
            {baseline && !saving && privacy.interview_backup === baseline.interview_backup && privacy.interview_sync === baseline.interview_sync
              ? <PersonalExport />
              : <p className="text-xs text-muted">请先保存本机授权变更，再核对个人数据导出范围。</p>}
          </Card>

          <Card title="本机 Go 路径（兼容信息）" description="仅检测旧配置，不参与同步。题库和实验室使用本机隔离镜像，不会直接运行这个路径。">
            <Field
              label="go 可执行文件路径"
              hint={resolvedGo ? `检测结果：${resolvedGo}` : goErr || '未检测到 Go，留空将自动从 PATH 查找'}
            >
              <input
                disabled={saving}
                value={goPath}
                onChange={(e) => setGoPath(e.target.value)}
                placeholder="留空自动从 PATH 查找，或填绝对路径如 /usr/local/go/bin/go"
                className="ui-input font-mono"
              />
            </Field>
          </Card>
        </div>
      )}
      <PaneSaveBar saving={saving || retrying} onSave={save} />
    </div>
  )
}
