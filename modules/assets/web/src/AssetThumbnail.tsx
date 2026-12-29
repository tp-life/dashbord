/**
 * 素材列表和侧栏共用的缩略图加载队列。仅维护当前页面的网络请求，不持久化或同步。
 * 本机工作台通过 HTTP/1.1 提供服务，浏览器的同源连接还需承载事件流、上传和列表刷新。
 * 限制实际设置 src 的数量，避免一屏慢缩略图占满所有连接，令上传请求无法发出。
 */
import { useEffect, useRef, type ImgHTMLAttributes } from 'react'

const MAX_ACTIVE = 3
const pending = new Set<() => void>()
let active = 0

/**
 * 按进入可视范围的顺序分配空闲连接。无参数，无返回值。
 * 图片加载失败由浏览器异步报告，和加载成功一样归还名额。
 */
function drainThumbnails(): void {
  for (const start of pending) {
    if (active >= MAX_ACTIVE) break
    pending.delete(start)
    active++
    start()
  }
}

/**
 * 接近视口后才排队，保留原生图片缓存、跨域展示和调用方的错误占位。
 * @param props {ImgHTMLAttributes<HTMLImageElement> & {src: string}} 图片属性，src 为缩略图地址，其余属性透传给原生图片。
 * @returns 图片元素。网络失败通过 onError 通知父组件，不抛出请求异常。
 */
export function AssetThumbnail({ src, ...props }: ImgHTMLAttributes<HTMLImageElement> & { src: string }) {
  const ref = useRef<HTMLImageElement>(null)
  useEffect(() => {
    const image = ref.current
    if (!image) return
    let loading = false
    let disposed = false

    /**
     * 释放本图片占用的名额。无参数，无返回值，不抛异常。
     * 卸载可能紧跟加载事件，重复释放会突破并发上限。
     */
    function finish() {
      if (!loading) return
      loading = false
      active--
      drainThumbnails()
    }

    /** 取得名额后发起请求。无参数，无返回值，加载错误由图片事件处理。 */
    const start = () => {
      loading = true
      image.addEventListener('load', finish, { once: true })
      image.addEventListener('error', finish, { once: true })
      image.src = src
    }

    // 不叠加浏览器原生懒加载，否则已获名额的屏外图片可能一直不发请求。
    const observer = new IntersectionObserver(([entry]) => {
      // 已排入浏览器事件队列的回调可能晚于组件卸载到达。
      if (disposed) return
      if (!entry.isIntersecting) {
        pending.delete(start)
        return
      }
      observer.disconnect()
      pending.add(start)
      drainThumbnails()
    }, { rootMargin: '240px' })
    observer.observe(image)
    return () => {
      disposed = true
      observer.disconnect()
      pending.delete(start)
      image.removeEventListener('load', finish)
      image.removeEventListener('error', finish)
      image.removeAttribute('src')
      finish()
    }
  }, [src])

  return <img key={src} ref={ref} {...props} />
}
