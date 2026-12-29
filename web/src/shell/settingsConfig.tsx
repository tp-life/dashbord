import { lazy } from 'react'
import { Bell, Cpu, GitBranch, Globe, KeyRound, Monitor, Terminal } from 'lucide-react'
import type { SettingsCenterConfig } from '@workbench/shell'
import { api } from '../api'
import { MODULE_SETTINGS } from '../components/settings/modulePanes'
import { isDesktop } from './desktop'

/*
 * The flagship's part of the kernel settings center (docs/plans/shell-convergence.md C6): its own
 * tabs (desktop, Git accounts, SSH keys, Cloudflare), its versions of the sync, AI and token panes,
 * the general tab's extra cards, the module panes and the panel password endpoint. The panes load
 * as one chunk (components/settings/flagshipPanes.tsx) when the settings center shows them.
 */

const panes = () => import('../components/settings/flagshipPanes')
const GeneralSections = lazy(() => panes().then((m) => ({ default: m.FlagshipGeneralSections })))
const DesktopPane = lazy(() => panes().then((m) => ({ default: m.DesktopPane })))
const SyncPane = lazy(() => panes().then((m) => ({ default: m.SyncPane })))
const AIPane = lazy(() => panes().then((m) => ({ default: m.AIPane })))
const GitPane = lazy(() => panes().then((m) => ({ default: m.GitPane })))
const SSHKeysPane = lazy(() => panes().then((m) => ({ default: m.SSHKeysPane })))
const CloudflarePane = lazy(() => panes().then((m) => ({ default: m.CloudflarePane })))
const TokensPane = lazy(() => panes().then((m) => ({ default: m.TokensPane })))
const MCPPane = lazy(() => panes().then((m) => ({ default: m.MCPPane })))
const AutomationPushPane = lazy(() => panes().then((m) => ({ default: m.AutomationPushPane })))
const RemoteAccessSettingsPane = lazy(() =>
  import('@workbench-modules/remoteaccess/SettingsPane').then((m) => ({ default: m.RemoteAccessSettingsPane })),
)

const GLOBAL_PREFS = '随「全局偏好与集成」同步'
const always = () => true

export const flagshipSettings: SettingsCenterConfig = {
  groups: ['面板', '跨模块能力与凭据'],
  hide: ['extensions', 'bus'],
  generalSections: [GeneralSections],
  moduleSettings: [...MODULE_SETTINGS],
  password: {
    save: async (password) => {
      await api('/api/settings/panel', { method: 'PUT', body: JSON.stringify({ new_password: password }) })
    },
    clear: async () => {
      await api('/api/settings/panel', { method: 'PUT', body: JSON.stringify({ clear_password: true }) })
    },
    envTokenName: 'DASHBORD_TOKEN',
  },
  tabs: [
    { id: 'general', label: '常规与本机', description: '外观主题、访问口令、开机自动启动与本机 sudo 提权凭据。' },
    {
      id: 'desktop',
      group: '面板',
      order: 30,
      label: '桌面端',
      icon: Monitor,
      title: '桌面端',
      description: '托盘与窗口、系统通知、全局快捷键、下载目录与主密钥存储方式（仅桌面应用中显示）。',
      syncBadge: { label: '仅本机 · 不同步', tone: 'neutral' },
      visible: () => isDesktop(),
      Pane: DesktopPane,
    },
    // The flagship syncs through its own syncer modules (no kernel "sync" manifest).
    { id: 'sync', label: '同步与备份', visible: always, Pane: SyncPane },
    {
      id: 'ai',
      label: 'AI 模型',
      description: '全局共享的语言模型配置，供阅读、笔记、行情、热点、学习、源码、开发、每周回顾与插件共用。',
      syncBadge: { label: `${GLOBAL_PREFS} · API Key 受凭据开关控制`, tone: 'info' },
      visible: always,
      Pane: AIPane,
    },
    {
      id: 'git',
      group: '跨模块能力与凭据',
      order: 20,
      label: 'GitHub 与 Git 账号',
      icon: GitBranch,
      title: 'GitHub 与 Git 平台账号',
      description: '管理默认 GitHub 凭据（项目 CI / 开发动态 / 插件安装共用）及自建 GitLab / Gitea / 多 GitHub 账号。',
      syncBadge: { label: `${GLOBAL_PREFS} · Token 受凭据开关控制`, tone: 'info' },
      Pane: GitPane,
    },
    {
      id: 'ssh-keys',
      group: '跨模块能力与凭据',
      order: 30,
      label: 'SSH 密钥库',
      icon: KeyRound,
      title: '托管 SSH 密钥库',
      description: '一次录入、全局复用，供远程部署主机登录与项目 Git SSH 克隆共用。',
      syncBadge: { label: `${GLOBAL_PREFS} · 私钥受凭据开关控制`, tone: 'info' },
      Pane: SSHKeysPane,
    },
    {
      id: 'remote-access',
      group: '跨模块能力与凭据',
      order: 35,
      label: '远程访问',
      icon: Terminal,
      title: '远程访问偏好、网关与本机安全',
      description: '配置快速终端与远程桌面全局默认偏好，管理本机 RDP 网关（guacd）、服务器中转白名单、会话配额与可信指纹。',
      syncBadge: { label: '终端/桌面偏好随「全局偏好」同步 · 策略与网关仅本机', tone: 'info' },
      Pane: RemoteAccessSettingsPane,
    },
    {
      id: 'cloudflare',
      group: '跨模块能力与凭据',
      order: 40,
      label: 'Cloudflare DNS',
      icon: Globe,
      title: 'Cloudflare DNS 配置',
      description: '配置 API Token 与默认根域名，供部署 Caddy / Headscale、DNS 记录管理与 FRP 泛解析共用。',
      syncBadge: { label: `${GLOBAL_PREFS} · Token 受凭据开关控制`, tone: 'info' },
      Pane: CloudflarePane,
    },
    {
      id: 'tokens',
      label: '接入令牌',
      description: '外部程序写入本面板：推送源（AI 每日要闻等）、浏览器扩展，以及本机签发的全部令牌。',
      syncBadge: { label: '令牌仅本机 · 推送源随「阅读」同步', tone: 'neutral' },
      Pane: TokensPane,
    },
    {
      id: 'mcp',
      group: '跨模块能力与凭据',
      order: 60,
      label: 'MCP 接入',
      icon: Cpu,
      title: 'MCP Server 与全域索引',
      description: '将工作台精选能力与只读资源暴露给 Claude Code / Codex / Cursor，并管理跨模块引用索引。',
      syncBadge: { label: '开关与日志仅本机 · 模块偏好随「全局偏好」同步', tone: 'info' },
      Pane: MCPPane,
    },
    {
      id: 'push-automation',
      group: '跨模块能力与凭据',
      order: 70,
      label: '推送与自动化',
      icon: Bell,
      title: '多渠道推送与个人自动化引擎',
      description: '配置 Web Push / 桌面通知 / 本机 Webhook 与免打扰时段，编排事件驱动的跨模块自动联动规则。',
      syncBadge: { label: '通道与开关仅本机 · 规则 E2EE 同步', tone: 'info' },
      Pane: AutomationPushPane,
    },
  ],
}
