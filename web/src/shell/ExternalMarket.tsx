// 壳层只负责受信外部页面的底栏和通知挂载，不注册行情页面或功能开关。
import { useEffect } from 'react'
import { PluginMount, hostToast, notifyModuleMounted, openRefEvent, pageNotificationsEnabled, useLiveEvent } from '@workbench/shell'
import { useMarketConnector } from './useMarketConnector'

/** 无参数，返回连接器提供的底栏，缺失时不显示任何占位内容，无网络异常。 */
export function TickerBar() {
  const page = useMarketConnector()
  return page ? <PluginMount {...page} data={{tab:'ticker'}} label="外部行情" /> : null
}

/** 无参数，订阅宿主通知和旧版引用导航，返回空视图。连接器停用后卸载，浏览器通知失败不影响站内通知。 */
export function MarketAlerts(){
  /** 无参数，注册旧引用转换并返回卸载清理函数。缺少标识的历史链接按页面导航处理。 */
  useEffect(() => {
    /** 输入宿主事件 e，转换旧模块标识为外部连接器的详情地址。无返回值，忽略无效事件。 */
    function navigate(e: Event) {
      const d = (e as CustomEvent).detail
      if (d?.module === 'market' && typeof d.ref === 'string' && d.ref) location.hash = '#market-v2/detail-' + encodeURIComponent(d.ref)
    }
    window.addEventListener(openRefEvent(), navigate)
    notifyModuleMounted('market')
    /** 无参数，取消当前实例的监听。无返回值或异常。 */
    return () => window.removeEventListener(openRefEvent(), navigate)
  }, [])
  /** 输入实时消息 m，仅处理持久化的行情提醒，无返回值；系统通知失败仍可从通知中心查看。 */
  useLiveEvent((m)=>{
    // 只接收经本机免打扰、来源与通道授权后的消息，原始行情事件只记录事实。
    if(m.type!=='push.desktop'||m.activity?.link?.module!=='market')return
    const a=m.activity
    hostToast({message:[a.title,a.detail].filter(Boolean).join(' · '),link:a.link,actionLabel:'看行情'})
    try{
      if(pageNotificationsEnabled() && 'Notification' in window && Notification.permission==='granted'){
        const n=new Notification(a.title,{body:a.detail,tag:'market-v2-'+a.seq})
        /** 无参数，用户点击时聚焦原窗口并打开提醒页，无返回值。 */
        n.onclick=()=>{window.focus();window.location.hash=a.link?.ref?'#market-v2/detail-'+encodeURIComponent(a.link.ref):'#market-v2/alerts';n.close()}
      }
    }catch{ /* 浏览器可能禁止页面创建通知。 */ }
  })
  return null
}
