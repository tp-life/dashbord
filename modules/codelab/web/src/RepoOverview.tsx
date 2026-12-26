import { useState, type MouseEvent } from 'react'
import { ArrowRight, BookOpen, Compass, FileCode2, FolderTree, GraduationCap, Loader2, Play, Sparkles, Square } from 'lucide-react'
import { Markdown, MermaidFigure, MeterBar, Notice, Pill, Tag } from './runtime'
import type { CodelabMap, CodelabRepo, CodelabRoute, ExploreStatus, ExploreTrace, RepoProfile } from './api'

function sameVersion(a?: string, b?: string) {
  return Boolean(a && b && a === b)
}

export function RepoOverview({
  repo,
  profile,
  archMap,
  routes,
  lastFile,
  mapBusy,
  routeBusy,
  exploreStatus,
  exploreTraces,
  onGenMap,
  onStopStream,
  onGenRoute,
  onOpenCode,
  onOpenRouteStep,
  onQuizRoute,
}: {
  repo: CodelabRepo
  profile: RepoProfile | null
  archMap: CodelabMap | null
  routes: CodelabRoute[]
  lastFile: string
  mapBusy: boolean
  routeBusy: boolean
  exploreStatus: ExploreStatus | null
  exploreTraces: ExploreTrace[]
  onGenMap: () => void
  onStopStream: () => void
  onGenRoute: (goal: string, extra?: { module_name?: string; focus_files?: string[] }) => void
  onOpenCode: (file: string, line?: number, endLine?: number) => void
  onOpenRouteStep: (route: CodelabRoute, idx: number) => void
  onQuizRoute: (routeId: string) => void
}) {
  const [customGoal, setCustomGoal] = useState('')
  const guide = archMap?.guide
  const staleMap = Boolean(
    archMap &&
      ((!sameVersion(archMap.commit, repo.commit) && repo.commit) ||
        (guide && (guide.subdir || '') !== (repo.subdir || ''))),
  )

  const techStack = guide?.tech_stack?.length ? guide.tech_stack : profile?.tech_stack || []
  const entries = guide?.entry_files?.length
    ? guide.entry_files.map((e) => ({ path: e.path, line: e.line || 1, role: e.role }))
    : (profile?.entry_candidates || []).map((e) => ({ path: e.path, line: e.line || 1, role: e.reason }))

  // Find first unfinished step across existing routes for "继续上次阅读".
  const nextResume = (() => {
    for (const rt of routes) {
      const doneSet = new Set((rt.progress || []).map((p) => p.step_index))
      const idx = rt.steps.findIndex((_, i) => !doneSet.has(i))
      if (idx >= 0) return { route: rt, idx, step: rt.steps[idx] }
    }
    return null
  })()

  // Click delegation on Mermaid container: matches node label against diagram_links.
  const handleDiagramClick = (e: MouseEvent<HTMLDivElement>) => {
    const links = guide?.diagram_links
    if (!links || links.length === 0) return
    const target = e.target as HTMLElement | null
    const text = target?.closest('g, text, span, foreignObject')?.textContent?.trim()
    if (!text) return
    const hit = links.find(
      (dl) =>
        text === dl.label ||
        text.includes(dl.label) ||
        dl.label.includes(text) ||
        text.includes(dl.path),
    )
    if (hit) {
      onOpenCode(hit.path, hit.line || 1)
    }
  }

  const isStreaming = mapBusy || routeBusy

  return (
    <div className="min-h-0 flex-1 overflow-y-auto bg-page">
      <div className="mx-auto max-w-5xl space-y-6 px-5 py-6">
        {/* Hero Orientation Card */}
        <div className="ui-card space-y-4 p-5">
          <div className="flex flex-wrap items-start justify-between gap-4">
            <div className="min-w-0 flex-1 space-y-2">
              <div className="flex flex-wrap items-center gap-2">
                <h1 className="text-[18px] font-semibold tracking-tight text-ink">{repo.display_name}</h1>
                {profile?.primary_language && <Pill tone="info">{profile.primary_language}</Pill>}
                {repo.subdir && <Tag>聚焦 {repo.subdir}</Tag>}
                {profile && <span className="text-[12px] text-muted">{profile.total_files} 个文件</span>}
              </div>
              <p className="text-[14px] leading-relaxed text-ink/90">
                {archMap?.one_liner ||
                  (profile
                    ? `已完成本地静态扫描（${profile.primary_language || '多语言'}），点击右侧按钮可由 AI 查阅关键源码并生成全局架构导览与推荐阅读路线。`
                    : '正在扫描仓库结构…')}
              </p>
              {techStack.length > 0 && (
                <div className="flex flex-wrap gap-1.5 pt-0.5">
                  {techStack.slice(0, 10).map((t) => (
                    <Tag key={t}>{t}</Tag>
                  ))}
                </div>
              )}
            </div>

            <div className="flex shrink-0 flex-wrap items-center gap-2">
              {nextResume ? (
                <button
                  type="button"
                  onClick={() => onOpenRouteStep(nextResume.route, nextResume.idx)}
                  className="ui-btn ui-btn-primary"
                >
                  <Play className="h-3.5 w-3.5" /> 继续路线第 {nextResume.idx + 1} 步
                </button>
              ) : lastFile ? (
                <button type="button" onClick={() => onOpenCode(lastFile)} className="ui-btn">
                  <BookOpen className="h-3.5 w-3.5" /> 继续上次阅读
                </button>
              ) : null}

              {isStreaming ? (
                <button type="button" onClick={onStopStream} className="ui-btn text-danger">
                  <Square className="h-3.5 w-3.5" /> 停止生成
                </button>
              ) : (
                <button
                  type="button"
                  onClick={onGenMap}
                  className={archMap ? 'ui-btn' : 'ui-btn ui-btn-primary'}
                >
                  <Sparkles className="h-3.5 w-3.5" /> {archMap ? '重新生成 AI 导览' : '生成 AI 全局导览'}
                </button>
              )}
            </div>
          </div>

          {/* Live Exploration Progress */}
          {isStreaming && (
            <div className="space-y-2 rounded-lg border border-accent/25 bg-accent/5 p-3 text-[12px]">
              <div className="flex items-center gap-2 font-medium text-accent">
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
                <span>{exploreStatus?.message || (mapBusy ? '正在生成全局导览…' : '正在规划讲解式导读路线…')}</span>
              </div>
              {exploreTraces.length > 0 && (
                <div className="flex flex-wrap gap-1.5">
                  {exploreTraces.map((tr, i) => (
                    <span key={`${tr.target}-${i}`} className="rounded bg-canvas px-2 py-0.5 font-mono text-[11px] text-muted">
                      {tr.action}: {tr.target}
                    </span>
                  ))}
                </div>
              )}
            </div>
          )}

          {staleMap && (
            <Notice tone="warn">
              <span className="font-medium text-ink">仓库版本或聚焦目录已变更：</span>
              当前导览生成于 {archMap?.commit?.slice(0, 7) || '旧版本'}，历史内容已为你保留，可随时点击「重新生成 AI 导览」更新。
            </Notice>
          )}
        </div>

        {/* Section 1: Entry Files */}
        {entries.length > 0 && (
          <section className="space-y-2.5">
            <div className="flex items-center justify-between">
              <h2 className="flex items-center gap-1.5 text-[13px] font-semibold text-ink">
                <FileCode2 className="h-4 w-4 text-accent" /> 关键入口直达
              </h2>
              <span className="text-[12px] text-muted">点击直接进入代码视图定位</span>
            </div>
            <div className="grid gap-2.5 sm:grid-cols-2 lg:grid-cols-3">
              {entries.slice(0, 6).map((ef) => (
                <button
                  key={`${ef.path}:${ef.line}`}
                  type="button"
                  onClick={() => onOpenCode(ef.path, ef.line)}
                  className="ui-card flex flex-col gap-1 p-3 text-left transition hover:border-accent/50"
                >
                  <div className="flex items-center justify-between gap-2">
                    <span className="truncate font-mono text-[12px] font-medium text-accent">{ef.path}</span>
                    <ArrowRight className="h-3.5 w-3.5 shrink-0 text-muted" />
                  </div>
                  <div className="line-clamp-2 text-[12px] text-muted">{ef.role}</div>
                </button>
              ))}
            </div>
          </section>
        )}

        {/* Section 2: Core Modules (AI) or Top Dirs (Static) */}
        <section className="space-y-2.5">
          <div className="flex items-center justify-between">
            <h2 className="flex items-center gap-1.5 text-[13px] font-semibold text-ink">
              <FolderTree className="h-4 w-4 text-accent" /> {guide?.modules?.length ? '核心模块划分' : '主要目录结构'}
            </h2>
            {guide?.explored_files && guide.explored_files.length > 0 && (
              <span className="text-[12px] text-muted">AI 实际查阅了 {guide.explored_files.length} 个核心文件</span>
            )}
          </div>

          {guide?.modules?.length ? (
            <div className="grid gap-3 md:grid-cols-2">
              {guide.modules.map((mod) => (
                <div key={mod.name} className="ui-card flex flex-col justify-between gap-3 p-4">
                  <div className="space-y-2">
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-[14px] font-semibold text-ink">{mod.name}</span>
                      <button
                        type="button"
                        disabled={isStreaming}
                        onClick={() =>
                          onGenRoute(mod.suggested_goal || `深入理解 ${mod.name} 模块的核心实现与数据流`, {
                            module_name: mod.name,
                            focus_files: mod.key_files,
                          })
                        }
                        className="ui-btn ui-btn-sm ui-btn-ghost text-accent"
                      >
                        <Compass className="h-3 w-3" /> 生成模块导读
                      </button>
                    </div>
                    <p className="text-[13px] leading-relaxed text-muted">{mod.role}</p>
                  </div>
                  {mod.key_files && mod.key_files.length > 0 && (
                    <div className="flex flex-wrap gap-1.5 border-t border-hairline-soft pt-2.5">
                      {mod.key_files.map((kf) => (
                        <button
                          key={kf}
                          type="button"
                          onClick={() => onOpenCode(kf, 1)}
                          className="rounded bg-surface px-2 py-0.5 font-mono text-[11px] text-ink transition hover:bg-accent/10 hover:text-accent"
                        >
                          {kf}
                        </button>
                      ))}
                    </div>
                  )}
                </div>
              ))}
            </div>
          ) : (
            <div className="grid gap-2.5 sm:grid-cols-2 lg:grid-cols-3">
              {(profile?.top_dirs || []).slice(0, 9).map((d) => (
                <div key={d.path} className="ui-card space-y-2 p-3.5">
                  <div className="flex items-center justify-between gap-2">
                    <span className="truncate font-mono text-[12px] font-medium text-ink">{d.path}</span>
                    <Tag>
                      {d.files} 文件{d.primary_lang ? ` · ${d.primary_lang}` : ''}
                    </Tag>
                  </div>
                  {d.sample_files && d.sample_files.length > 0 && (
                    <div className="flex flex-wrap gap-1">
                      {d.sample_files.slice(0, 3).map((sf) => (
                        <button
                          key={sf}
                          type="button"
                          onClick={() => onOpenCode(sf, 1)}
                          className="max-w-full truncate rounded bg-surface px-1.5 py-0.5 font-mono text-[11px] text-muted hover:text-accent"
                        >
                          {sf.split('/').pop()}
                        </button>
                      ))}
                    </div>
                  )}
                </div>
              ))}
            </div>
          )}
        </section>

        {/* Section 3: Architecture Diagram & Summary */}
        {archMap && (archMap.mermaid || archMap.summary_md) && (
          <section className="space-y-3">
            <h2 className="text-[13px] font-semibold text-ink">架构与核心流程</h2>
            {archMap.mermaid && (
              <div className="ui-card space-y-3 p-4">
                <div onClick={handleDiagramClick} className={guide?.diagram_links?.length ? 'cursor-pointer' : ''}>
                  <MermaidFigure code={archMap.mermaid} title="核心模块与数据流" />
                </div>
                {guide?.diagram_links && guide.diagram_links.length > 0 && (
                  <div className="flex flex-wrap items-center gap-1.5 border-t border-hairline-soft pt-3">
                    <span className="text-[11px] text-muted">架构节点跳转：</span>
                    {guide.diagram_links.map((dl) => (
                      <button
                        key={`${dl.label}-${dl.path}`}
                        type="button"
                        onClick={() => onOpenCode(dl.path, dl.line || 1)}
                        className="rounded-md border border-hairline-soft bg-surface px-2 py-0.5 text-[11px] text-ink transition hover:border-accent/50 hover:text-accent"
                      >
                        {dl.label} <span className="font-mono text-muted">· {dl.path.split('/').pop()}</span>
                      </button>
                    ))}
                  </div>
                )}
              </div>
            )}
            {archMap.summary_md && (
              <div className="ui-card p-4">
                <Markdown text={archMap.summary_md} />
              </div>
            )}
          </section>
        )}

        {/* Section 4: Guided Reading Routes */}
        <section className="space-y-3">
          <div className="flex items-center justify-between">
            <h2 className="flex items-center gap-1.5 text-[13px] font-semibold text-ink">
              <Compass className="h-4 w-4 text-accent" /> 讲解式导读路线
            </h2>
            <span className="text-[12px] text-muted">按真实源码调用链分步精读</span>
          </div>

          {/* Existing active routes */}
          {routes.length > 0 && (
            <div className="grid gap-3 md:grid-cols-2">
              {routes.map((rt) => {
                const doneSet = new Set((rt.progress || []).map((p) => p.step_index))
                const nextIdx = Math.max(0, rt.steps.findIndex((_, i) => !doneSet.has(i)))
                const pct = rt.steps.length ? Math.round((doneSet.size / rt.steps.length) * 100) : 0
                return (
                  <div key={rt.id} className="ui-card space-y-2.5 p-4">
                    <div className="flex items-start justify-between gap-2">
                      <div className="font-medium text-ink">{rt.goal}</div>
                      <Pill tone={pct === 100 ? 'ok' : 'info'}>
                        {doneSet.size}/{rt.steps.length}
                      </Pill>
                    </div>
                    <MeterBar value={pct} />
                    <div className="flex flex-wrap items-center gap-2 pt-1">
                      <button
                        type="button"
                        onClick={() => onOpenRouteStep(rt, nextIdx)}
                        className="ui-btn ui-btn-sm ui-btn-primary"
                      >
                        <Play className="h-3 w-3" /> {doneSet.size > 0 && pct < 100 ? `继续第 ${nextIdx + 1} 步` : '开始导读'}
                      </button>
                      <button type="button" onClick={() => onQuizRoute(rt.id)} className="ui-btn ui-btn-sm">
                        <GraduationCap className="h-3 w-3" /> 按路线检验
                      </button>
                    </div>
                  </div>
                )
              })}
            </div>
          )}

          {/* Recommended / preset routes */}
          <div className="grid gap-2.5 sm:grid-cols-2 lg:grid-cols-3">
            {(guide?.recommended_routes?.length
              ? guide.recommended_routes.map((r) => ({ title: r.title, goal: r.goal, meta: [r.difficulty, r.est_min ? `约 ${r.est_min} 分钟` : ''].filter(Boolean).join(' · ') }))
              : (profile?.preset_goals || []).map((g) => ({ title: g.title, goal: g.goal, meta: g.description || '' }))
            ).map((preset) => (
              <div key={preset.title} className="ui-card flex flex-col justify-between gap-2.5 p-3.5">
                <div className="space-y-1">
                  <div className="text-[13px] font-medium text-ink">{preset.title}</div>
                  <div className="text-[12px] leading-relaxed text-muted">{preset.goal}</div>
                </div>
                <div className="flex items-center justify-between gap-2 pt-1">
                  <span className="truncate text-[11px] text-muted">{preset.meta}</span>
                  <button
                    type="button"
                    disabled={isStreaming}
                    onClick={() => onGenRoute(preset.goal)}
                    className="ui-btn ui-btn-sm shrink-0"
                  >
                    生成路线
                  </button>
                </div>
              </div>
            ))}
          </div>

          {/* Custom route goal form */}
          <form
            onSubmit={(e) => {
              e.preventDefault()
              const g = customGoal.trim()
              if (!g || isStreaming) return
              setCustomGoal('')
              onGenRoute(g)
            }}
            className="flex gap-2"
          >
            <input
              value={customGoal}
              onChange={(e) => setCustomGoal(e.target.value)}
              placeholder="或者自定义阅读目标，例如：请求是如何经过中间件进入路由并落库的？"
              className="ui-input flex-1 text-[13px]"
            />
            <button type="submit" disabled={isStreaming || !customGoal.trim()} className="ui-btn ui-btn-primary shrink-0">
              {routeBusy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5" />}
              规划路线
            </button>
          </form>
        </section>

        {/* README preview if no AI map yet */}
        {!archMap && profile?.readme_excerpt && (
          <section className="space-y-2">
            <div className="flex items-center justify-between">
              <h2 className="text-[13px] font-semibold text-ink">README 节选</h2>
              {profile.readme_path && (
                <button
                  type="button"
                  onClick={() => onOpenCode(profile.readme_path!, 1)}
                  className="text-[12px] text-accent hover:underline"
                >
                  打开完整 {profile.readme_path}
                </button>
              )}
            </div>
            <div className="ui-card max-h-80 overflow-y-auto p-4">
              <Markdown text={profile.readme_excerpt} />
            </div>
          </section>
        )}
      </div>
    </div>
  )
}
