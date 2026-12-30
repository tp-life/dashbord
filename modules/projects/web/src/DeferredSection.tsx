/** 页面骨架与可选区域分别处理渲染错误，扩展的组件加载和请求不会替换已经可用的主区域。 */
import { Component, Suspense, useEffect, useRef, useState, type ReactNode } from 'react'
import { Notice } from './runtime'

/**
 * 隔离当前区域的异步组件与插槽。组件加载失败时保留上方导航和其他区域，切换具体页签后重建边界。
 * children 为渲染节点，message 为可选恢复说明，传空值时仅隐藏装饰性图标。错误只显示恢复入口，避免直接回显堆栈或远端请求内容。
 */
export class DetailBoundary extends Component<{ children: ReactNode; message?: string | null }, { failed: boolean }> {
  state = { failed: false }

  /** 接收渲染错误（unknown），返回失败状态。错误细节不进入展示文案。 */
  static getDerivedStateFromError(_error: unknown) {
    return { failed: true }
  }

  /** 无参数，返回正常内容或本区域的失败提示，重试由用户点击触发，无业务副作用。 */
  render() {
    if (!this.state.failed) return this.props.children
    if (this.props.message === null) return null
    return (
      <Notice tone="error" action={
        <button type="button" className="ui-btn ui-btn-sm" onClick={() => this.setState({ failed: false })}>重试</button>
      }>
        {this.props.message ?? '此区域暂时无法显示，仍可通过上方导航查看其他内容。'}
      </Notice>
    )
  }
}

/** 接收 children（延后挂载的扩展节点），返回独立加载和重试区域。
 * 距可见区不足一屏时再启动组件。没有观测能力的环境在首帧后直接挂载，切页释放观测与帧回调。 */
export function DeferredSection({ children }: { children: ReactNode }) {
  const root = useRef<HTMLDivElement>(null)
  const [ready, setReady] = useState(false)
  useEffect(() => {
    const node = root.current
    if (!node || ready) return
    let observer: IntersectionObserver | undefined
    // 首次渲染只创建占位，避免扩展组件的同步初始化拖延任务与导航的首帧。
    const frame = requestAnimationFrame(() => {
      if (typeof IntersectionObserver === 'undefined') {
        setReady(true)
        return
      }
      /** 接收 entries（可见性变化），首次接近视口后停止观测，无返回值。离开视口不卸载已编辑的扩展。 */
      observer = new IntersectionObserver(entries => {
        if (!entries.some(entry => entry.isIntersecting)) return
        observer?.disconnect()
        setReady(true)
      }, { rootMargin: '480px 0px' })
      observer.observe(node)
    })
    return () => {
      observer?.disconnect()
      cancelAnimationFrame(frame)
    }
  }, [ready])
  return <div ref={root}>
    {ready && <DetailBoundary>
      <Suspense fallback={<p className="text-sm text-muted" role="status">正在读取扩展内容…</p>}>{children}</Suspense>
    </DetailBoundary>}
  </div>
}
