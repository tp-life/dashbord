/** 项目资料的跨工作台联验。只有已确认的笔记与项目引用随所属通道传输。
 * 临时下载、页面会话、演练口令和原文比对数据只存在本轮内存或独立工作目录，退出时统一释放。 */
import { randomUUID } from 'node:crypto'
import { join } from 'node:path'
import { startDashbord } from './e2e-harness.mjs'
import { openObjectStore } from './e2e-object-store.mjs'
import { connect, editSampleTask } from './project-recovery.mjs'
import { emptyWorkspace, request } from './project-sampling.mjs'

const modules = ['projects', 'notes']
const sync = '/api/sync/'

/** 接收 env（临时宿主环境）和 role（工作目录名），返回启用资料能力的空宿主。
 * 启动、空库检查或启用失败均中止，避免把同步或恢复写入已有工作台。 */
export async function freshKnowledgeHost({ binary, dir, children }, role) {
  const host = await startDashbord(binary, join(dir, role), children)
  await emptyWorkspace(host.api)
  const features = await request(host.api, 'GET', '/api/features')
  if (!features.some(row => row.id === 'notes' && row.enabled)) {
    await request(host.api, 'PUT', '/api/features/notes', { enabled: true })
  }
  return host
}

/** 接收 store（临时对象服务）、record（布尔检查记录函数），返回手动同步函数。各轮串行独占对象服务，
 * 同时观察通道回执和对象写入，跳过、部分完成、冲突或意外上传都不能视为成功。 */
export function knowledgeExchange(store, record) {
  /** 接收 host（工作台）、stage（检查名）、direction（收发方向或空轮）及 selected（通道数组）。
   * 返回各通道计数。单独传输权限时只选笔记，防止项目刷新通知掩盖笔记撤权通知缺失。 */
  return async function exchange(host, stage, direction, selected = modules) {
    const before = store.stats()
    const result = await request(host.api, 'POST', sync + 'run', { modules: selected })
    const after = store.stats()
    record(stage, !result.error && !result.warnings?.length && Object.keys(result.modules).length === selected.length &&
      selected.every(id => {
        const row = result.modules[id]
        return !!row && !row.error && !row.skipped?.length && row.conflicts === 0 &&
          (direction ? row[direction] > 0 : row.pushed === 0 && row.pulled === 0)
      }) && (direction === 'pushed' ? after.bytes > before.bytes : after.puts === before.puts && after.bytes === before.bytes))
    return result.modules
  }
}

/** 接收 api（工作台请求函数）、project（引用方项目路径）、add 与 remove（页面标识或空串）。
 * 返回保存后重新读取的引用。使用刚看到的项目版本，另一端已修改时直接报错，不重试覆盖。 */
export async function changeReference(api, project, add, remove) {
  const path = project + '/knowledge'
  const page = await request(api, 'GET', path)
  await request(api, 'POST', path, { expected: page.updated_at, add, remove })
  return (await request(api, 'GET', path)).items
}

/** 接收 env（临时工作台、标签工厂与检查表）、sample（示例项目和已采纳记录）。
 * 返回保存后的周报标识和预览原文。人工确认之前必须没有副作用，未取得真实笔记回执时禁止继续备份。 */
async function saveReport({ app, open }, sample) {
  const { tab, act, check } = await open(app, 'projects/' + sample.project)
  try {
    await check('reportNavigation', 'p.button("概览")?.closest("nav")')
    await act('p.button("概览").click()')
    await check('reportOverview', 'p.button("查看资料")')
    await act('p.button("查看资料").click()')
    await check('reportReady', 'p.button("新建子笔记") && p.button("生成预览")')
    await act('p.button("生成预览").click()')
    await check('reportPreview', 'document.querySelector("fieldset pre")?.textContent.includes("核对目录范围")')
    // 使用浏览器输入使表单真正撤销旧确认。以当前显示内容为准，恢复时不能重新生成报告替代已保存的原文。
    await act('document.querySelector("[aria-label=人工反思]").focus()')
    await tab.type('核对主目录和决策记录')
    await check('reportEdited', 'document.querySelector("fieldset pre").textContent.includes("核对主目录和决策记录") && !p.button("保存到主笔记")')
    const markdown = await tab.eval('document.querySelector("fieldset pre").textContent')
    await act('[...document.querySelectorAll("label")].find(l => l.innerText.includes("确认保存正文")).querySelector("input").click()')
    await check('reportApproved', 'p.button("保存到主笔记")')
    await act('p.button("保存到主笔记").click()')
    await check('reportStored', 'location.hash.startsWith("#notes/") && p.button("Markdown")')
    await act('p.button("Markdown").click()')
    await check('reportContent', 'p.source()?.value === ' + JSON.stringify(markdown))
    return { markdown, id: await tab.eval('location.hash.slice("#notes/".length)') }
  } finally {
    await tab.close()
  }
}

/** 接收 open（标签工厂）、host（目标工作台）、prefix（检查项前缀）和 sample（来源原文与标识）。
 * 返回完成信号。每个目标使用全新站点上下文，只沿页面提供的链接追溯。页面未加载或任务不可用时失败。 */
async function review(open, host, prefix, sample) {
  const { tab, act, check } = await open(host, 'notes/' + sample.report.id)
  try {
    await check(prefix + 'Editor', 'p.button("Markdown")')
    await act('p.button("Markdown").click()')
    await check(prefix + 'Report', 'p.source()?.value === ' + JSON.stringify(sample.report.markdown))
    await act('p.taskID = ' + JSON.stringify(sample.task) + '; p.taskTitle = ' + JSON.stringify(sample.title) + '; p.first = ' + JSON.stringify(sample.first) +
      '; location.hash = "#notes/" + ' + JSON.stringify(sample.second))
    await check(prefix + 'Decision', 'p.source()?.value === ' + JSON.stringify(sample.current) + ' && p.task() && !p.previous()')
    await act('p.button("阅读").click()')
    await check(prefix + 'Trace', 'p.historyLink()')
    await act('p.historyLink().click()')
    await check(prefix + 'Original', 'location.hash === "#notes/" + p.first && p.task() && p.button("Markdown")')
    await act('p.button("Markdown").click()')
    await check(prefix + 'Prior', 'p.source()?.value === ' + JSON.stringify(sample.prior))
    await act('p.task().click()')
    await check(prefix + 'Task', 'location.hash.startsWith("#projects/" + ' + JSON.stringify(sample.project) +
      ') && document.querySelector("[role=dialog] input[data-autofocus]")?.value === p.taskTitle')
  } finally {
    await tab.close()
  }
}

/** 接收 env（临时进程环境与结果表）、source（已核验的项目和决策），返回完成信号。恢复端不参加同步，
 * 同步端不调用恢复，防止某条路径的缺失被另一条补齐。任何失败均关闭对象服务，工作台交给调用者清理。 */
export async function recoverKnowledge(env, source) {
  const { app, open, checks } = env
  /** 接收 name（固定检查名）、ok（布尔判定），无返回值。不向报告输出用户正文、对象键或确认信息。 */
  function record(name, ok) {
    checks[name] = ok === true
    if (!checks[name]) throw new Error(name)
  }
  const backup = await freshKnowledgeHost(env, 'backup')
  const remote = await freshKnowledgeHost(env, 'sync')
  const store = await openObjectStore()
  try {
    const passphrase = randomUUID()
    const devices = new Set()
    for (const host of [app, backup, remote]) devices.add(await connect(host.api, store.endpoint, passphrase, modules))
    record('independentDevices', devices.size === 3)
    const policy = source.path + '/ai/policy'
    const context = source.path + '/ai/context?task_id=' + encodeURIComponent(source.task)
    const tree = source.path + '/note-tree'
    const current = await request(app.api, 'GET', policy)
    await request(app.api, 'POST', policy, { ...current, policy: 'disabled' })
    const sample = { ...source, title: '核对目录范围', report: await saveReport(env, source) }
    const shared = await changeReference(app.api, sample.other, sample.second, '')
    record('sourceShared', shared.length === 1 && shared[0].header?.id === sample.second)
    const origin = await request(app.api, 'GET', context)
    const session = origin.session
    const initial = await request(app.api, 'GET', tree)
    record('sourceReady', session?.project_id === sample.project && session.task_id === sample.task && !!session.revision &&
      initial.status === 'linked' && initial.children.length === 6 && initial.children.some(row => row.id === sample.report.id))
    // 先证明来源会话在原工作台可用，排除用一份本就无效的会话验证跨设备隔离的假阳性。
    const proof = await request(app.api, 'POST', policy, { policy: 'disabled', updated_at: origin.updated_at, session })
    record('sourceSession', proof.policy === 'disabled' && proof.updated_at === origin.updated_at)
    const point = await request(app.api, 'POST', sync + 'backups', { force: true })
    record('backupCreated', !!point.ok && !!point.key && !point.skipped)

    /** 接收 id（单一同步通道名），返回完成信号。项目必须取得差异确认，笔记按宿主声明处理。
     * 未提供差异预览时，以本轮实际创建的目录和直接子页作为数量下限，随后逐页核实正文，拒绝越界恢复。 */
    async function restore(id) {
      const input = { key: point.key, modules: [id] }
      const preview = await request(backup.api, 'POST', sync + 'restore/preview', input)
      const item = preview.modules?.[0]
      record(id + 'Preview', preview.required
        ? !!preview.preview_token && preview.modules?.length === 1 && item.id === id &&
          !item.missing && item.records > 0 && !item.detail?.blockers?.length
        : id === 'notes' && preview.required === false && !preview.preview_token && !preview.modules?.length)
      const result = await request(backup.api, 'POST', sync + 'backups/restore', { ...input, preview_token: preview.preview_token })
      const row = result.results?.[id]
      record(id + 'Restored', !!result.ok && Object.keys(result.results).length === 1 &&
        (item ? row?.Restored === item.records : row?.Restored >= initial.children.length + 1) &&
        !row.Skipped && !row.Warnings?.length)
    }
    await restore('projects')
    const missing = await request(backup.api, 'GET', tree)
    record('weakReference', missing.note_id === initial.note_id && missing.status === 'missing' && !missing.root && !missing.children.length)
    const links = sample.other + '/knowledge'
    const detached = await request(backup.api, 'GET', links)
    record('unresolvedShared', detached.items.length === 1 && detached.items[0].id === sample.second && !detached.items[0].header)
    await restore('notes')

    /** 接收 host（工作台）、prefix（检查项前缀）、id（预期共享页面标识），返回完成信号。
     * 直接引用只公开一页，搜索不得跟随决策链接扩大范围。全项目查询也只能命中同一实体一次。 */
    async function reference(host, prefix, id) {
      const page = await request(host.api, 'GET', links)
      record(prefix + 'Reference', page.items.length === 1 && page.items[0].id === id && page.items[0].header?.id === id)
      const path = sample.other + '/activity/query'
      const filter = { source: 'note', query: '', merged: true }
      const local = await request(host.api, 'POST', path, { ...filter, scope: 'project' })
      const all = await request(host.api, 'POST', path, { ...filter, scope: 'all' })
      record(prefix + 'Scoped', local.items.length === 1 && local.items[0].id === id && all.items.filter(row => row.id === id).length === 1)
    }

    /** 接收 host（目标宿主）、prefix（检查名前缀），返回完成信号。用目标端当前版本、同一任务和同一禁用规则复核旧会话，
     * 只替换会话时当前端应接受，证明拒绝原因来自窗口隔离。此操作不打开模型或放宽外发限制。 */
    async function verify(host, prefix) {
      const restored = await request(host.api, 'GET', tree)
      record(prefix + 'Directory', restored.status === 'linked' && restored.root?.id === initial.note_id &&
        restored.children.length === initial.children.length && initial.children.every(page =>
          restored.children.some(row => row.id === page.id && row.title === page.title)))
      const view = await request(host.api, 'GET', context)
      record(prefix + 'Policy', view.policy === 'disabled' && !view.recent?.length && !view.has_note &&
        view.session?.project_id === sample.project && view.session.task_id === sample.task && !!view.session.revision &&
        view.session.revision !== session.revision)
      const input = { policy: view.policy, updated_at: view.updated_at }
      record(prefix + 'ForeignSession', (await host.api('POST', policy, { ...input, session })).status === 409)
      const approved = await request(host.api, 'POST', policy, { ...input, session: view.session })
      record(prefix + 'LocalSession', approved.policy === input.policy && approved.updated_at === input.updated_at)
      await reference(host, prefix, sample.second)
      await review(open, host, prefix, sample)
    }
    await verify(backup, 'backup')

    const exchange = knowledgeExchange(store, record)
    await exchange(app, 'publish', 'pushed')
    await exchange(remote, 'receive', 'pulled')
    // 阅读也可能产生本设备的进度记录。先核对尚未浏览时的空轮，再验证用户操作后的反向同步与收敛。
    await exchange(app, 'sourceIdle', '')
    await exchange(remote, 'remoteIdle', '')
    await verify(remote, 'sync')
    const plan = await request(remote.api, 'GET', sample.path + '/plan')
    const task = plan.tasks.find(row => row.id === sample.task)
    record('linkedTask', task?.project_id === sample.project && task.title === sample.title)
    const title = '跨端核实目录权限'
    const updated = await editSampleTask(remote.api, task, { title })
    record('renamed', updated.id === sample.task && updated.title === title)
    // 显式创建新页面使反向同步不依赖阅读进度写入时机。引用方改选这一页，原主树仍需保留旧记录。
    const parent = (await request(remote.api, 'GET', tree)).root
    const manual = await request(remote.api, 'POST', sample.path + '/knowledge/create', {
      kind: 'runbook', title: '异机复查手册', parent_id: parent.id, parent_version: parent.updated_at, operation: randomUUID(),
    })
    const replaced = await changeReference(remote.api, sample.other, manual.id, sample.second)
    record('reselected', !!manual.id && manual.parent_id === initial.note_id && replaced.length === 1 && replaced[0].header?.id === manual.id)
    const sent = await exchange(remote, 'returnChanges', 'pushed')
    const received = await exchange(app, 'applyChanges', 'pulled')
    record('bidirectional', sent.projects.pushed === 2 && modules.every(id =>
      sent[id].pulled === 0 && received[id].pushed === 0 && sent[id].pushed === received[id].pulled))
    await exchange(app, 'sourceSettled', '')
    await exchange(remote, 'remoteSettled', '')
    await reference(app, 'returned', manual.id)
    await reference(backup, 'unchanged', sample.second)
    const combined = await request(app.api, 'GET', tree)
    record('retainedPages', combined.children.length === initial.children.length + 1 &&
      combined.children.some(row => row.id === manual.id && row.title === '异机复查手册') &&
      initial.children.every(page => combined.children.some(row => row.id === page.id)))
    // 决策正文和周报是采纳时的记录，任务按钮则必须实时解析改名后的目标。独立备份不应被同步污染。
    await review(open, app, 'updated', { ...sample, title })
    const separate = await request(backup.api, 'GET', sample.path + '/plan')
    record('backupIsolated', separate.tasks.some(row => row.id === sample.task && row.title === sample.title))
  } finally {
    await store.close()
  }
}
