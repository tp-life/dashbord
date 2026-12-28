import { useMemo } from 'react'
import { Blocks, Cloud, GitBranch, Globe, KeyRound, Monitor, Settings, Sparkles, Webhook } from 'lucide-react'
import { useShellChrome, type ShellCommand } from '@workbench/shell'
import { isDesktop } from './desktop'
import { promptPwaInstall, usePwaInstall } from './pwa'

/** ⌘K entries of the settings center and the PWA install (listed before the theme commands). */
export function useSettingsCommands(): ShellCommand[] {
  const { module, openPanelSettings, notify } = useShellChrome()
  const pwa = usePwaInstall()
  return useMemo<ShellCommand[]>(
    () => [
      {
        id: 'quick-capture', category: '工作台', title: '快速捕手 · 闪记、待办、收藏', sub: '支持离线暂存与语音速记',
        icon: Sparkles, module, run: () => { window.dispatchEvent(new Event('dashbord:capture')) },
      },
      {
        id: 'open-general-settings',
        category: '面板设置',
        title: '常规与本机设置（口令 / 开机自启 / sudo）',
        sub: '外观主题、访问口令、开机自启与本机提权密码',
        icon: Settings,
        module,
        run: () => openPanelSettings('general'),
      },
      {
        id: 'open-ai-settings',
        category: '面板设置',
        title: 'AI 模型配置（全局共享）',
        sub: '模型服务、API Key、思考力度与代理设置',
        icon: Sparkles,
        module,
        run: () => openPanelSettings('ai'),
      },
      {
        id: 'open-git-settings',
        category: '面板设置',
        title: 'GitHub 与 Git 平台账号',
        sub: '默认 GitHub 凭据及自建 GitLab / Gitea 账号',
        icon: GitBranch,
        module,
        run: () => openPanelSettings('git'),
      },
      {
        id: 'open-ssh-keys-settings',
        category: '面板设置',
        title: 'SSH 密钥库（主机与 Git 共用）',
        sub: '托管 SSH 私钥增删改查与指纹管理',
        icon: KeyRound,
        module,
        run: () => openPanelSettings('ssh-keys'),
      },
      {
        id: 'open-cloudflare-settings',
        category: '面板设置',
        title: 'Cloudflare DNS 凭据与默认域名',
        sub: '部署 Caddy / Headscale 与 FRP 泛解析共用',
        icon: Globe,
        module,
        run: () => openPanelSettings('cloudflare'),
      },
      {
        id: 'open-features-settings',
        category: '面板设置',
        title: '功能模块开关（本机）',
        sub: '按设备启用或停用内置模块',
        icon: Blocks,
        module,
        run: () => openPanelSettings('features'),
      },
      {
        id: 'open-sync-settings',
        category: '面板设置',
        title: '同步与备份设置（R2 / 恢复中心）',
        sub: '多端加密同步、模块选择、空间配额与快照回滚',
        icon: Cloud,
        module,
        run: () => openPanelSettings('sync'),
      },
      {
        id: 'open-token-settings',
        category: '面板设置',
        title: '接入令牌（推送源 / 浏览器扩展）',
        sub: '外部程序推送文章、浏览器扩展收藏所用的令牌',
        keywords: ['token', 'api', 'push', 'webhook', '令牌', '推送', '接口', '扩展'],
        icon: Webhook,
        module,
        run: () => openPanelSettings('tokens'),
      },
      ...(isDesktop()
        ? [
            {
              id: 'open-desktop-settings',
              category: '面板设置',
              title: '桌面端设置（快捷键 / 托盘 / 钥匙串）',
              sub: '全局快捷键、开机启动、托盘行为、主密钥钥匙串与版本更新',
              keywords: ['desktop', 'tauri', 'shortcut', 'tray', 'keychain', '桌面端', '快捷键', '托盘', '更新'],
              icon: Monitor,
              module,
              run: () => openPanelSettings('desktop'),
            },
          ]
        : []),
      ...(!isDesktop() && !pwa.standalone && pwa.canInstall
        ? [
            {
              id: 'install-desktop-pwa',
              category: '面板设置',
              title: '安装为桌面应用（PWA）',
              sub: '复用当前浏览器以独立无地址栏窗口运行',
              keywords: ['pwa', 'install', 'desktop', 'app', '桌面', '安装', '独立窗口'],
              icon: Monitor,
              module,
              run: () => {
                void promptPwaInstall().then((outcome) => {
                  if (outcome === 'accepted') notify('已安装为桌面应用（PWA），可从系统应用启动器或程序坞打开')
                })
              },
            } satisfies ShellCommand,
          ]
        : []),
    ],
    [module, openPanelSettings, pwa.standalone, pwa.canInstall, notify],
  )
}
