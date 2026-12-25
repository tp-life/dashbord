import { configureShellFrame, configureShellModules, useFeatures } from '@workbench/shell'
import { lazyComponent } from '@workbench/ui'
import { HardDrive, Rocket } from 'lucide-react'
import { LaterTrayButton } from '../components/LaterTrayButton'
import { CONNECTOR_MODULES, FALLBACK_CONNECTOR } from '../modules/registry'
import { Logo } from '../ui/Logo'
import { BUILTIN_BY_ID, BUILTIN_MODULES, HOME_MODULE_DEF, SIDEBAR_GROUPS } from './builtinModules'
// Home page blocks, lead block, banner and notification-center actions.
import '../workbench/homeConfig'

/*
 * The flagship's module table and frame pieces for the kernel shell (docs/plans/shell-convergence.md
 * C5): rail entries, sidebar groups, merged modules, connector looks, ⌘K tags and keywords; the logo,
 * the 稍后看 tray and the 行情 ticker. Imported by hostConfig, before anything renders.
 */

/** Extra search keywords (aliases, English IDs, pinyin) shared by the ⌘K palette and the "更多" popover. */
const MENU_KEYWORDS: Record<string, string[]> = {
  home: ['home', 'workbench', 'gongzuotai', '首页', '主页', '概览', '总览', '仪表盘'],
  projects: ['projects', 'project', 'xiangmu', 'git', 'repo', 'deploy', 'local', '仓库', '部署', '机器', '本机服务'],
  devtools: ['devtools', 'dev', 'kaifa', 'http', 'api', 'websocket', 'ws', 'sse', 'postman', 'openapi', '调试', '接口', '开发工具'],
  github: ['github', 'star', 'stars', 'release', 'pr', 'issue', '星标', '仓库收藏', '通知', '新版本'],
  schedule: ['schedule', 'calendar', 'richeng', 'todo', 'gtd', '日历', '待办', '提醒'],
  notes: ['notes', 'note', 'biji', 'markdown', 'md', '文档', '笔记本'],
  collect: ['collect', 'bookmark', 'favorite', 'shoucang', 'clip', '收藏', '书签', '摘抄', '稍后'],
  assets: ['assets', 'media', 'oss', 's3', 'sucai', 'tuchuang', '素材', '素材中心', '图床', '图片', '视频素材', '音效', 'b-roll'],
  rss: ['rss', 'feed', 'read', 'reader', 'yuedu', 'article', 'video', '订阅', '文章', '精选', '视频', '播客'],
  market: ['market', 'stock', 'crypto', 'quote', 'hangqing', '股市', '股票', 'A股', '港股', '美股', '加密货币', '币圈', '指数', '价格提醒'],
  hot: ['hot', 'trending', 'redian', '热榜', '热搜', '趋势', '榜单'],
  practice: ['practice', 'study', 'xuexi', 'leetcode', 'algo', 'card', 'interview', '刷题', '题库', '题单', '知识卡片', '复习', '面试', 'codelab', 'code', 'source', 'yuanma', '源码', '源码导读', '开源', '代码阅读'],
  proxyd: ['proxyd', 'proxy', 'daili', '代理', '节点', '订阅', '规则', '远程访问', '远程桌面'],
  network: ['network', 'tailscale', 'headscale', 'tailnet', 'frp', 'vpn', 'mesh', 'zuwang', '组网', '内网穿透', '隧道'],
  tailscale: ['tailscale', 'headscale', 'tailnet', 'frp', 'vpn', 'mesh', 'zuwang', '组网', '内网穿透', '隧道'],
}

/** ⌘K tags that differ from the module label (or belong to IDs without a module entry). */
const PALETTE_TAGS: Record<string, string> = {
  codelab: '源码',
  deploy: '部署',
  local: '本机',
  proxyd: '代理',
  network: '组网',
  tailscale: '组网',
}

const meta = (m: (typeof BUILTIN_MODULES)[number]) => ({
  id: m.id,
  label: m.label,
  sub: m.sub,
  icon: m.icon,
  group: m.group,
  mergedInto: m.mergedInto,
  isNew: m.isNew,
  locked: m.locked,
  keywords: MENU_KEYWORDS[m.id],
  tag: PALETTE_TAGS[m.id],
})

configureShellModules({
  home: { ...meta(HOME_MODULE_DEF), tag: '工作台' },
  modules: BUILTIN_MODULES.map(meta),
  groups: [...SIDEBAR_GROUPS],
  // No rail entry, but summaries, alerts and activity under their own id (远程部署 lives inside 项目).
  summaryOnly: {
    deploy: { id: 'deploy', label: '部署', sub: '部署实例、机器与巡检', icon: Rocket },
    local: { id: 'local', label: '本机服务', sub: '本机服务与进程管理', icon: HardDrive },
    codelab: { id: 'codelab', label: '源码阅读', sub: '开源项目源码导读', icon: BUILTIN_BY_ID.codelab.icon },
  },
  connectors: Object.fromEntries(Object.entries(CONNECTOR_MODULES).map(([id, { icon, color, sub, label }]) => [id, { icon, color, sub, label }])),
  fallbackConnector: FALLBACK_CONNECTOR,
  // 组网 (network) is the builtin page of the Tailscale connector.
  hiddenConnectors: ['tailscale'],
  connectorGroup: '工作',
  extensionGroup: '扩展',
  keywords: MENU_KEYWORDS,
  tags: PALETTE_TAGS,
})

const TickerBar = lazyComponent(() => import('@workbench-modules/market/Ticker').then((m) => m.TickerBar))

function MarketTicker() {
  const { enabled } = useFeatures()
  return enabled('market') ? <TickerBar /> : null
}

configureShellFrame({ Logo, TopBarTrays: LaterTrayButton, BottomBar: MarketTicker })
