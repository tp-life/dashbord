/** 项目资料权限联验。在临时工作台使用笔记页面的正常操作，项目端只读取本模块的公开投影。
 * 合成页面和弱引用只在临时工作台间同步。随机密码和浏览器回执不进入报告、同步或备份，退出时销毁临时环境。 */
import { randomUUID } from 'node:crypto'
import { request } from './project-sampling.mjs'
import { changeReference, freshKnowledgeHost, knowledgeExchange } from './project-knowledge-recovery.mjs'
import { openObjectStore } from './e2e-object-store.mjs'
import { connect } from './project-recovery.mjs'

/** 接收 path（本项目的检索路径字符串），在引用方标签挂起一次真实的成功读取。无返回值。
 * 预先收完字节以模拟无法取消的适配器，提交期间若撤权，消费方仍须拒绝旧请求。其他请求原样通过。 */
function holdSearch(path) {
  const p = window.knowledgeProbe
  const send = window.fetch.bind(window)
  /** 接收 input（请求或地址）与 init（请求配置），返回真实响应。网络异常原样传递，命中样本才允许延后回执。 */
  window.fetch = async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : input, location.href)
    if (!p.hold || url.origin !== location.origin || url.pathname !== path ||
        JSON.parse(init?.body || '{}').source !== 'note') return send(input, init)
    p.hold = false
    const started = performance.now()
    const reply = await send(input, init)
    if (!reply.ok) return reply
    const bytes = await reply.arrayBuffer()
    const data = JSON.parse(new TextDecoder().decode(bytes))
    if (data.items.length === 1 && data.items[0].title === p.title) {
      await new Promise(resolve => { p.releaseSearch = resolve })
      // 超过项目检索的四秒预算时，无法区分超时与撤权丢弃，两者不能混作同一个通过结果。
      p.inTime = performance.now() - started < 4000
      p.delivered = true
    }
    return new Response(bytes, { status: reply.status, headers: reply.headers })
  }
}

/** 无参数，在引用方空结果已经显示后放行旧检索。无返回值，未捕获回执则抛错。
 * 记录同一帧内插入后立刻删除的标题，避免只在最后取样漏掉短暂出现的旧结果。 */
function releaseAndWatch() {
  const p = window.knowledgeProbe
  /** 接收 records（DOM 变更列表），仅记录是否曾出现样本，不留存节点、标题或检索正文。 */
  const observer = new MutationObserver(records => {
    for (const record of records) {
      if (record.type === 'characterData') {
        if (record.target.data.includes(p.title) || record.oldValue?.includes(p.title)) p.leaked = true
      } else {
        for (const node of record.addedNodes) if (node.textContent?.includes(p.title)) p.leaked = true
      }
    }
  })
  observer.observe(document.body, { subtree: true, childList: true, characterData: true, characterDataOldValue: true })
  p.watch = observer
  p.releaseSearch()
}

/** 接收 controls（页面操作与检查函数）及 prefix（固定检查名前缀），返回检索完成信号。
 * 单独使用笔记来源，确保无命中状态不能被其他来源掩盖，输入变化后再提交。 */
async function search({ act, check }, prefix) {
  await check(prefix + 'Ready', 'p.input("检索词") && p.matches() === 1')
  await act('const source = document.querySelector("select[aria-label=来源]"); source.value = "note"; source.dispatchEvent(new Event("change", {bubbles:true}))')
  await act('p.fill("检索词", "权限样本")')
  await act('p.input("检索词").form.requestSubmit()')
  await check(prefix + 'Found', 'p.matches() === 2 && p.noteResult()')
}

/** 接收 controls（笔记窗口操作方法）、label（命令名）和 key（检查名），返回菜单操作完成信号。
 * 每个命令只点一次，菜单缺失或页面错误时停止，防止重复切换访问范围。 */
async function menu({ act, check }, label, key) {
  await check(key + 'Ready', 'document.querySelector("button[aria-label=笔记操作], button[title=笔记操作]")')
  await act('document.querySelector("button[aria-label=笔记操作], button[title=笔记操作]").click()')
  await check(key + 'Action', 'p.button(' + JSON.stringify(label) + ')')
  await act('p.button(' + JSON.stringify(label) + ').click()')
}

/** 接收 controls（笔记编辑标签）、password（本轮随机字符串）、mode（设置、解锁或移除）、prefix（检查名前缀）。
 * 返回表单操作完成信号。只在活动弹窗或明确的解锁页输入本轮密码，不探测本机已有页面。 */
async function passwordAction({ act, check, tab }, password, mode, prefix = '') {
  const dialog = mode === 'unlock' ? 'form' : '[role=dialog]'
  const fields = dialog + ' input[type=password]'
  const label = { set: '加密', unlock: '解锁', remove: '移除密码' }[mode]
  const count = mode === 'set' ? 2 : 1
  await check(prefix + mode + 'Form', 'document.querySelectorAll(' + JSON.stringify(fields) + ').length === ' + count)
  for (let index = 0; index < count; index++) {
    await act('document.querySelectorAll(' + JSON.stringify(fields) + ')[' + index + '].focus()')
    await tab.type(password)
  }
  if (mode === 'set') {
    // 子页面正文、标题和图标一并保护，仅对本轮新建的主目录启用。
    await check(prefix + 'descendants', 'document.querySelector("[role=dialog]").innerText.includes("1 个子页面")')
    for (const text of ['同时隐藏标题', '我已记住密码']) {
      await act('[...document.querySelectorAll("[role=dialog] label")].find(el => el.innerText.includes("' + text + '")).querySelector("input").click()')
    }
  }
  await check(prefix + mode + 'Submit', 'p.button("' + label + '")?.closest("' + dialog + '")')
  await act('p.button("' + label + '").click()')
}

/** 接收 env（临时宿主、标签工厂、检查表及来源项目）。返回联验完成信号。
 * 同一子页同时通过主目录和另一个项目的单页引用可见。权限变化时核对两种范围及跨项目去重，失败立即停止。 */
export async function checkKnowledgePermissions(env) {
  const { app, open, checks, base, project, controls } = env
  const { api } = app
  const root = base + encodeURIComponent(project.id)
  const tree = await request(api, 'GET', root + '/note-tree')
  const page = tree.children[0]
  if (!tree.root?.id || tree.children.length !== 1 || page.title !== '权限样本手册') throw new Error('资料范围不符')
  const peer = await request(api, 'POST', base + 'empty', { name: '单页查阅', operation_id: randomUUID() })
  const other = base + encodeURIComponent(peer.id)
  await changeReference(api, other, page.id, '')

  /** 接收 key（固定检查名）、visible（是否允许检索）、locked（是否禁止人工查看）、read（目标工作台请求函数）。
   * 返回核对完成信号。有效的空页才能证明没有检索命中，模块不可用或 HTTP 错误不视为撤权成功。 */
  async function verify(key, visible, locked, read = api) {
    const directory = await request(read, 'GET', root + '/note-tree')
    const shared = await request(read, 'GET', other + '/knowledge')
    const link = shared.items[0]
    checks[key + 'Directory'] = directory.note_id === tree.note_id && shared.items.length === 1 && link.id === page.id &&
      (locked ? directory.status === 'denied' && !directory.root && !directory.children.length && !link.header :
        directory.status === 'linked' && directory.root?.id === tree.note_id && directory.children.length === 1 &&
        directory.children[0].id === page.id && link.header?.title === page.title)
    if (!checks[key + 'Directory']) throw new Error(key + 'Directory')
    for (const [path, scope, suffix] of [[root, 'project', 'Root'], [other, 'project', 'Shared'], [other, 'all', 'All']]) {
      const result = await request(read, 'POST', path + '/activity/query', { source: 'note', query: '权限样本', scope, merged: true })
      checks[key + suffix] = !result.next && (visible ? result.items.length === 1 && result.items[0].id === page.id :
        result.items.length === 0 && !JSON.stringify(result).includes(page.title))
      if (!checks[key + suffix]) throw new Error(key + suffix)
    }
  }

  const shared = await open(app, 'projects/' + peer.id)
  const denied = 'p.cleared() && document.body.innerText.includes("当前无权读取，已保留关联") && !p.button("新建子笔记")'
  const hidden = '!p.matches() && !p.noteResult() && !document.body.innerText.includes(p.title) && document.body.innerText.includes("暂不可用 · ") && document.body.innerText.includes("暂无结果")'
  try {
    await shared.check('peerOverview', 'p.button("概览")?.closest("nav")')
    await shared.act('p.button("概览").click()')
    await shared.check('peerResources', 'p.button("查看资料")')
    await shared.act('p.button("查看资料").click()')
    const notes = await open(app, 'notes/' + tree.note_id)
    try {
      await verify('before', true, false)
      await search(controls, 'directory')
      await search(shared, 'peer')
      // 仅排除上级目录。子页的人工入口仍要可用，但两个已经打开的检索列表都必须撤下命中。
      await menu(notes, '对 AI 隐藏（不参与规划记忆）', 'exclude')
      const excluded = 'p.matches() === 1 && !p.noteResult() && document.body.innerText.includes("暂无结果")'
      await controls.check('rootExcluded', excluded)
      await shared.check('peerExcluded', excluded)
      await verify('excluded', false, false)
      await menu(notes, '允许 AI 规划读取（及子页面）', 'include')
      await controls.check('rootIncluded', 'p.matches() === 2 && p.noteResult()')
      await shared.check('peerIncluded', 'p.matches() === 2 && p.noteResult()')
      await verify('included', true, false)

      // 先准备加密表单，再让引用方读取旧结果，尽量缩短真实回执等待窗口。
      await menu(notes, '设置密码（加密）', 'password')
      await shared.act('(' + holdSearch.toString() + ')(' + JSON.stringify(other + '/activity/query') + '); p.hold = true; p.fill("检索词", p.title)')
      await shared.act('p.input("检索词").form.requestSubmit()')
      await shared.check('heldSearch', 'p.releaseSearch && p.matches() === 1')
      const password = randomUUID()
      await passwordAction(notes, password, 'set')
      await controls.check('rootLocked', denied)
      await shared.check('peerLocked', hidden)
      await shared.act('(' + releaseAndWatch.toString() + ')()')
      await shared.check('delivered', 'p.delivered && p.inTime')
      // 等待浏览器消化旧响应并完成绘制，避免把刚释放回执的同一帧误当成核对结果。
      await shared.tab.eval('new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve(true))))')
      await verify('locked', false, true)
      await shared.check('lateIgnored', hidden + ' && !p.leaked')

      // 个人解锁仅允许当前笔记编辑页查阅，不能使项目检索或共享页标题重新获得权限。
      await notes.check('canLock', 'p.button("锁定")')
      await notes.act('p.button("锁定").click()')
      await notes.check('lockedScreen', 'document.body.innerText.includes("这篇笔记已加密")')
      await passwordAction(notes, password, 'unlock')
      await notes.check('unlockedScreen', 'p.button("锁定")')
      await verify('editorOnly', false, true)
      await controls.check('rootStillLocked', denied)
      await shared.check('peerStillLocked', hidden)
      await shared.act('p.watch.disconnect()')
      await shared.check('noFlash', '!p.leaked')
      await menu(notes, '移除密码', 'removePassword')
      await passwordAction(notes, password, 'remove')
      await controls.check('rootReopened', 'p.button("新建子笔记") && p.matches() === 2 && p.noteResult()')
      await shared.check('peerReopened', 'p.matches() === 2 && p.noteResult()')
      await verify('restored', true, false)
    } finally {
      await notes.tab.close()
    }
    await syncPermissions(env, { shared, verify, denied, hidden, id: tree.note_id })
  } finally {
    await shared.tab.close()
  }
}

/** 接收 env（本轮进程、页面与报告）和 sample（两处已打开的查阅入口、主目录标识及核对方法）。
 * 返回完成信号。先交换原始引用，再只传输笔记变化。任一端权限投影错误时中止并关闭临时对象服务。 */
async function syncPermissions(env, { shared, verify, denied, hidden, id }) {
  const { app, open, controls, checks } = env
  const remote = await freshKnowledgeHost(env, 'permissions')
  const store = await openObjectStore()
  /** 接收 name（固定检查名）和 ok（布尔结果），无返回值。报告仅写检查状态，失败不记录密文或对象键。 */
  function record(name, ok) {
    checks[name] = ok === true
    if (!checks[name]) throw new Error(name)
  }
  try {
    const passphrase = randomUUID()
    const channels = ['projects', 'notes']
    const source = await connect(app.api, store.endpoint, passphrase, channels)
    const target = await connect(remote.api, store.endpoint, passphrase, channels)
    record('separateDevices', !!source && !!target && source !== target)
    const exchange = knowledgeExchange(store, record)
    await exchange(app, 'sendOriginal', 'pushed')
    await exchange(remote, 'receiveOriginal', 'pulled')
    await verify('copied', true, false, remote.api)
    const editor = await open(remote, 'notes/' + id)
    try {
      const password = randomUUID()
      await menu(editor, '设置密码（加密）', 'remotePassword')
      await passwordAction(editor, password, 'set', 'remote')
      await editor.check('remoteProtected', 'p.button("锁定")')
      await verify('remoteDenied', false, true, remote.api)
      await exchange(remote, 'sendLock', 'pushed', ['notes'])
      // 手动同步前甲端仍有旧权限，必须看到真实命中。收到笔记通知后应自行撤下，不能重载或重新提交查询。
      await controls.check('beforeLockPull', 'p.matches() === 2 && p.noteResult()')
      await shared.check('beforePeerPull', 'p.matches() === 2 && p.noteResult()')
      await exchange(app, 'receiveLock', 'pulled', ['notes'])
      await controls.check('syncedRootLocked', denied)
      await shared.check('syncedPeerLocked', hidden)
      await verify('syncedDenied', false, true)
      await menu(editor, '移除密码', 'remoteRemove')
      await passwordAction(editor, password, 'remove', 'remote')
      await editor.check('remoteRemoved', '!document.querySelector("[role=dialog]") && !p.button("锁定")')
      await verify('remoteRestored', true, false, remote.api)
      await exchange(remote, 'sendRestore', 'pushed', ['notes'])
      await controls.check('beforeRestorePull', denied)
      await shared.check('beforePeerRestorePull', hidden)
      await exchange(app, 'receiveRestore', 'pulled', ['notes'])
      await controls.check('syncedRootRestored', 'p.button("新建子笔记") && p.matches() === 2 && p.noteResult()')
      await shared.check('syncedPeerRestored', 'p.matches() === 2 && p.noteResult()')
      await verify('syncedRestored', true, false)
    } finally {
      await editor.tab.close()
    }
    await exchange(app, 'receiverIdle', '')
    await exchange(remote, 'senderIdle', '')
  } finally {
    await store.close()
  }
}
