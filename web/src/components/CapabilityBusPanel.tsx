import { CapabilityBusPanel as KernelCapabilityBusPanel, type CapabilityProbe } from '@workbench/shell/settings'
import { shellBroker } from '../shell/broker'
import { useShellChrome } from '@workbench/shell'

/*
 * 扩展中心 › 能力总线 (ConnectorsModal): the kernel inspector over the flagship broker, with the
 * flagship's provider names (including non-module providers such as shell / workspace) and its
 * two capability self-tests.
 */

const MODULE_CN: Record<string, string> = {
  notes: '笔记',
  collect: '收藏',
  rss: '阅读',
  books: '书架',
  hot: '热点',
  market: '行情',
  warnings: '自我警示',
  deploy: '部署',
  frp: '组网穿透',
  projects: '项目',
  schedule: '日程',
  assets: '素材中心',
  practice: '学习练习',
  codelab: '源码阅读',
  github: 'GitHub',
  devtools: '接口调试',
  workspace: '首页与周报',
  shell: '宿主内核',
}

function modLabel(id: string): string {
  return MODULE_CN[id] ? `${MODULE_CN[id]} (${id})` : id
}

const PROBES: Record<string, CapabilityProbe> = {
  'notes.search.v1': {
    input: { query: '' },
    describe: (res: { notes?: unknown[] }) => `notes.search.v1 返回 ${res?.notes?.length ?? 0} 条笔记索引`,
  },
  'rss.html_to_markdown.v1': {
    input: { html: '<strong>Dashbord</strong> <em>Capability Broker</em>', url: 'https://example.com' },
    describe: (res: { markdown?: string }) => `转换结果 "${res?.markdown?.trim() || ''}"`,
  },
}

export function CapabilityBusPanel() {
  const { notify } = useShellChrome()
  return <KernelCapabilityBusPanel runtime={shellBroker} moduleLabel={modLabel} probes={PROBES} onNotify={notify} />
}
