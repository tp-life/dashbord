/** Extra search keywords (aliases, English IDs, pinyin) shared by CommandPalette and RailMorePopover. */
export const MENU_KEYWORDS: Record<string, string[]> = {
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
