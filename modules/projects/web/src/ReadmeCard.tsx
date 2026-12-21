import { useCallback, useEffect, useMemo, useRef, useState, type MouseEvent } from 'react'
import { BookOpen, ChevronDown, ChevronUp, Code2, ExternalLink, Eye, RefreshCw } from 'lucide-react'
import { useShell } from './runtime'
import { Card, Tag } from './runtime'
import { renderMarkdown } from '@workbench-modules/notes/markdown'
import { useCodeTheme } from '@workbench-modules/notes/theme'
import { projectsApi, remoteWebUrl, type HubProject, type ProjectReadme } from './api'

const ABS_URL_RE = /^(?:[a-z][a-z0-9+.-]*:|\/\/)/i

function resolveRepoPath(baseFilePath: string | undefined, target: string): string | null {
  const cleanTarget = target.split(/[?#]/)[0].trim()
  if (!cleanTarget) return null
  const baseDir = baseFilePath && baseFilePath.includes('/') ? baseFilePath.slice(0, baseFilePath.lastIndexOf('/')) : ''
  const parts = (cleanTarget.startsWith('/') ? cleanTarget.slice(1) : baseDir ? `${baseDir}/${cleanTarget}` : cleanTarget).split('/')
  const stack: string[] = []
  for (const part of parts) {
    if (!part || part === '.') continue
    if (part === '..') {
      if (stack.length === 0) return null
      stack.pop()
    } else {
      stack.push(part)
    }
  }
  return stack.length ? stack.join('/') : null
}

function slugifyHeading(text: string): string {
  return text
    .trim()
    .toLowerCase()
    .replace(/[^\p{L}\p{N}\s-]/gu, '')
    .replace(/\s+/g, '-')
    .replace(/-+/g, '-')
    .replace(/^-|-$/g, '')
}

function rewriteAssetSrc(src: string, projectId: string, readme: ProjectReadme): string | null {
  const trimmed = src.trim()
  if (!trimmed || ABS_URL_RE.test(trimmed) || trimmed.startsWith('/api/')) return null
  const rel = resolveRepoPath(readme.path, trimmed)
  if (!rel) return null
  if (readme.source === 'local') {
    return projectsApi.readmeAssetUrl(projectId, rel)
  }
  if (readme.source === 'remote' && readme.raw_base_url) {
    const encoded = rel.split('/').map(encodeURIComponent).join('/')
    return `${readme.raw_base_url}/${encoded}`
  }
  return null
}

export function buildReadmeHtml(
  project: Pick<HubProject, 'id' | 'github_repo' | 'repo_remote' | 'default_branch'>,
  readme: ProjectReadme,
): string {
  const sanitized = renderMarkdown(readme.content || '')
  if (typeof DOMParser === 'undefined') return sanitized

  const doc = new DOMParser().parseFromString(sanitized, 'text/html')
  const webUrl = remoteWebUrl(project).replace(/\/+$/, '')
  const branch = project.default_branch || 'main'

  // Assign deterministic heading slugs so in-page TOC anchors can scroll without touching location.hash.
  const seenSlugs = new Map<string, number>()
  doc.body.querySelectorAll('h1, h2, h3, h4, h5, h6').forEach((h) => {
    const base = slugifyHeading(h.textContent || '')
    if (!base) return
    const count = seenSlugs.get(base) || 0
    seenSlugs.set(base, count + 1)
    h.setAttribute('data-readme-slug', count === 0 ? base : `${base}-${count}`)
  })

  // Rewrite relative image paths to local asset endpoint or remote raw URL.
  // Keep local assets eager: lazy loading on localhost offers no bandwidth benefit and can cause
  // deferred/flickering paints in WebKit-based desktop WebViews.
  doc.body.querySelectorAll('img').forEach((img) => {
    const src = img.getAttribute('src')
    let isLocalAsset = false
    if (src) {
      const next = rewriteAssetSrc(src, project.id, readme)
      if (next) {
        img.setAttribute('src', next)
        isLocalAsset = readme.source === 'local'
      } else if (src.trim().startsWith('/api/')) {
        isLocalAsset = true
      }
    }
    if (!isLocalAsset) {
      img.setAttribute('loading', 'lazy')
    }
  })

  doc.body.querySelectorAll('source[srcset]').forEach((source) => {
    const srcset = source.getAttribute('srcset')
    if (!srcset) return
    const rewritten = srcset
      .split(',')
      .map((item) => {
        const parts = item.trim().split(/\s+/)
        if (!parts[0]) return item
        const next = rewriteAssetSrc(parts[0], project.id, readme)
        if (!next) return item
        parts[0] = next
        return parts.join(' ')
      })
      .join(', ')
    source.setAttribute('srcset', rewritten)
  })

  // Make external links open in a new tab; map relative file links to remote web URL when known.
  doc.body.querySelectorAll('a[href]').forEach((a) => {
    const href = (a.getAttribute('href') || '').trim()
    if (!href) return
    if (href.startsWith('#')) {
      return
    }
    if (ABS_URL_RE.test(href)) {
      a.setAttribute('target', '_blank')
      a.setAttribute('rel', 'noopener noreferrer')
      return
    }
    const [pathPart, hashPart] = href.split('#')
    const rel = resolveRepoPath(readme.path, pathPart)
    if (rel && webUrl) {
      const encoded = rel.split('/').map(encodeURIComponent).join('/')
      a.setAttribute('href', `${webUrl}/blob/${encodeURIComponent(branch)}/${encoded}${hashPart ? '#' + hashPart : ''}`)
      a.setAttribute('target', '_blank')
      a.setAttribute('rel', 'noopener noreferrer')
    } else {
      a.setAttribute('data-readme-unresolved', '1')
    }
  })

  return doc.body.innerHTML
}

export function ReadmeCard({ project, refreshKey = 0 }: { project: HubProject; refreshKey?: number }) {
  const { resolvedTheme } = useShell()
  useCodeTheme(resolvedTheme === 'dark' ? 'github-dark' : 'github')

  const [readme, setReadme] = useState<ProjectReadme | null>(null)
  const [refreshing, setRefreshing] = useState(false)
  const [showRaw, setShowRaw] = useState(false)
  const [collapsed, setCollapsed] = useState(false)
  const bodyRef = useRef<HTMLDivElement | null>(null)
  const lastProjectIdRef = useRef(project.id)

  const load = useCallback(
    async (forceRefresh = false) => {
      if (forceRefresh) setRefreshing(true)
      try {
        const res = await projectsApi.readme(project.id, forceRefresh)
        setReadme(res)
      } catch {
        if (!forceRefresh) setReadme({ exists: false })
      } finally {
        if (forceRefresh) setRefreshing(false)
      }
    },
    [project.id],
  )

  useEffect(() => {
    if (lastProjectIdRef.current !== project.id) {
      lastProjectIdRef.current = project.id
      setReadme(null)
      setShowRaw(false)
      setCollapsed(false)
    }
    let cancelled = false
    projectsApi.readme(project.id).then(
      (res) => {
        if (!cancelled) setReadme(res)
      },
      () => {
        if (!cancelled) setReadme({ exists: false })
      },
    )
    return () => {
      cancelled = true
    }
  }, [project.id, project.local_dir, project.github_repo, project.repo_remote, refreshKey])

  const renderedHtml = useMemo(() => {
    if (!readme?.exists || readme.format !== 'markdown' || showRaw) return ''
    return buildReadmeHtml(
      {
        id: project.id,
        github_repo: project.github_repo,
        repo_remote: project.repo_remote,
        default_branch: project.default_branch,
      },
      readme,
    )
  }, [project.id, project.github_repo, project.repo_remote, project.default_branch, readme, showRaw])

  // Keep a stable object reference for React 19: an inline `{ __html: renderedHtml }` object
  // changes identity on every parent re-render (e.g. 5s local-service polling) and causes React 19
  // to unconditionally reassign `domElement.innerHTML`, tearing down and reloading all README images.
  const renderedMarkup = useMemo(() => ({ __html: renderedHtml }), [renderedHtml])

  const onProseClick = useCallback((e: MouseEvent<HTMLDivElement>) => {
    const target = e.target as HTMLElement | null
    const anchor = target?.closest('a')
    if (!anchor) return
    if (anchor.hasAttribute('data-readme-unresolved')) {
      e.preventDefault()
      return
    }
    const href = anchor.getAttribute('href') || ''
    if (!href.startsWith('#')) return
    e.preventDefault()
    const rawSlug = decodeURIComponent(href.slice(1)).trim().toLowerCase()
    if (!rawSlug || !bodyRef.current) return
    const headings = bodyRef.current.querySelectorAll<HTMLElement>('[data-readme-slug]')
    for (const h of headings) {
      if (h.getAttribute('data-readme-slug') === rawSlug) {
        h.scrollIntoView({ behavior: 'smooth', block: 'start' })
        return
      }
    }
  }, [])

  if (!readme?.exists) return null

  const isMarkdown = readme.format === 'markdown'

  return (
    <Card
      flush
      title={
        <span className="flex min-w-0 items-center gap-2">
          <BookOpen className="h-4 w-4 shrink-0 text-muted" />
          <span className="truncate font-mono text-[13px]">{readme.path || 'README'}</span>
          {readme.source === 'remote' && <Tag>远端</Tag>}
          {readme.truncated && <Tag>已截断</Tag>}
        </span>
      }
      actions={
        <>
          {isMarkdown && !collapsed && (
            <button
              type="button"
              className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]"
              onClick={() => setShowRaw((v) => !v)}
              title={showRaw ? '切换为渲染预览' : '查看 Markdown 源码'}
            >
              {showRaw ? <Eye className="h-3.5 w-3.5" /> : <Code2 className="h-3.5 w-3.5" />}
              {showRaw ? '预览' : '源码'}
            </button>
          )}
          {readme.html_url && (
            <a
              href={readme.html_url}
              target="_blank"
              rel="noreferrer"
              className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]"
              title="在远端仓库打开"
            >
              <ExternalLink className="h-3.5 w-3.5" />
            </a>
          )}
          <button
            type="button"
            className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]"
            disabled={refreshing}
            onClick={() => load(true)}
            title="重新读取 README"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${refreshing ? 'animate-spin' : ''}`} />
          </button>
          <button
            type="button"
            className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]"
            onClick={() => setCollapsed((c) => !c)}
            title={collapsed ? '展开 README' : '收起 README'}
          >
            {collapsed ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronUp className="h-3.5 w-3.5" />}
            {collapsed ? '展开' : '收起'}
          </button>
        </>
      }
    >
      {!collapsed && (
        <div className="px-6 py-5">
          {!isMarkdown || showRaw ? (
            <pre className="overflow-x-auto whitespace-pre-wrap break-words font-mono text-[12.5px] leading-relaxed text-body">
              {readme.content || ''}
            </pre>
          ) : (
            <div
              ref={bodyRef}
              className="note-prose readme-prose"
              onClick={onProseClick}
              dangerouslySetInnerHTML={renderedMarkup}
            />
          )}
          {readme.truncated && (
            <div className="mt-4 border-t border-hairline-soft pt-3 text-[12px] text-muted">
              文件较大，仅展示前 512 KB 内容。
            </div>
          )}
        </div>
      )}
    </Card>
  )
}
