#!/usr/bin/env node
// 使用一个临时工作台目录顺序重启服务。所有请求仅指向该目录对应的回环实例，不使用正式账号、录音、模型或容器。
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { once } from 'node:events'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const extensions = [
  ['algorithm', 'pattern:dp', '切换解法，观察同一组输入的每一步'],
  ['lab', 'lab', '刷新运行环境'],
  ['research', 'research', '刷新研究记录'],
  ['job', 'interview:job', '本机组卷与规则追问'],
  ['architecture', 'interview:architecture', '先写约束，再核算容量与故障影响'],
  ['workshop', 'workshop', '八阶段累计验收'],
  ['english', 'english', '从原句取词'],
  ['subjects', 'subjects', '刷新模板'],
  ['share', 'share', '选择公开内容'],
]
const root = mkdtempSync(join(tmpdir(), 'practice-rollout-'))
const children = []
const binary = resolve(process.argv[2] || 'bin/dashbord')

/** check 接收浏览器标签 tab 和断言字符串 expression，等待真实页面完成挂载。无返回值，超时附带临时页面文字。 */
async function check(tab, expression) {
  assert.ok(await tab.until(expression, 8000), expression + '\n' + await tab.eval('document.body.innerText.slice(-700)'))
}

/** generic 接收临时服务 app 与浏览器标签 tab，返回已保存报告的编号，校验失败时抛出断言错误。
 * 在同一工作区完成诊断、独立训练、卡片复习及会话报告，避免用多个互不相干的首页加载替代学习闭环。
 */
async function generic(app, tab) {
  /** post 接收相对路径 path 和操作对象 body，返回已确认的结果对象。业务拒绝时中止，不重试评分。 */
  async function post(path, body) {
    const res = await app.api('POST', '/api/practice/' + path, body)
    assert.equal(res.status, 200, res.text)
    return res.json
  }
  /** drill 接收训练命令对象 body，分配单次操作号并返回确认编号。传输异常直接上抛。 */
  async function drill(body) {
    return (await post('training', { ...body, id: randomUUID() })).id
  }
  const catalog = (await app.api('GET', '/api/practice/training')).json
  assert.equal(catalog.patterns?.length ?? 0, 0)
  assert.ok(!catalog.weekly)
  const diag = await drill({ action:'start', set:{ title:'基础诊断', mode:'diagnose', scene:'并发', items:[catalog.starter[0]] } })
  await drill({ action:'submit', base:diag, answer:'B', raw:'good' })
  const points = (await app.api('GET', '/api/practice/training?starting_points=1')).json
  assert.equal(points.starting_points.length, 1)
  const exercise = await drill({ action:'exercise', exercise:{kind:'blank', prompt:'通道容量为三，缓冲能放几个元素？',key:'3',reason:'由缓冲容量决定',hint:'容量'} })
  const start = await drill({action:'start',set:{title:'独立练习', mode:'strict', scene:'并发',items:[exercise]}})
  const head = await drill({action:'submit',base:start,answer:'3',raw:'good'})
  const card = await post('cards',{front:'容量由什么确定？',back:'创建通道时的容量参数',kind:'qa',status:'active'})
  const rating = await post('cards/' + card.id + '/review',{grade:'good',operation:randomUUID()})
  assert.equal(rating.review.card_id, card.id)
  assert.equal(rating.review.grade, 'good')
  await tab.eval("location.hash='practice/reports:" + head + "'")
  await check(tab, "document.body.innerText.includes('会话报告 · 独立练习')")
  await check(tab, "[...document.querySelectorAll('button')].some(b=>{if(b.matches(':disabled')||b.innerText.trim()!=='保存到报告历史')return false;b.click();return true})")
  // 只轮询读取，不能因为回执延迟再次点击保存。
  for (let i = 0; i < 50; i++) {
    const history = (await app.api('GET','/api/practice/reports')).json.reports
    if (history?.length) {
      assert.equal(history.length,1)
      const report = await post('reports',{action:'markdown',id:history[0].id})
      assert.match(report.markdown,/独立通过 1 \/ 1/)
      return history[0].id
    }
    await sleep(100)
  }
  assert.fail('未取得通用训练报告')
}

/** checkHistory 接收临时服务 app、实验编号 project（字符串），返回异步任务。停用后误删原件或仍可写入时断言失败。 */
async function checkHistory(app, project) {
  const growth = '/api/practice/growth'
  const { scope } = (await app.api('GET',growth)).json
  assert.ok(scope)
  const headers = { 'X-Practice-Scope':scope }
  const filter = { from:'1970-01-01', to:'9999-12-31', kind:'lab' }
  /** command 接收操作对象 body、预期状态码 status（数字），返回档案响应。服务错误不重试，避免重复确认。 */
  async function command(body, status = 200) {
    const result = await app.api('POST', growth, { filter, ...body }, headers)
    assert.equal(result.status, status, result.text)
    return result.json
  }
  const { rows } = await command({action:'query'})
  assert.equal(rows.length, 1)
  // 档案移除不能转为原件删除。先检查错误模式，再以同一条记录验证正常移除和版本链保留。
  const preview = await command({action:'preview', mode:'archive'})
  assert.ok(preview.token)
  const refused = await command({action:'remove', mode:'attempts', token:preview.token},409)
  assert.match(refused.error,/限定为算法作答/)
  assert.deepEqual((await command({action:'query'})).rows,rows)
  assert.equal((await command({action:'remove',mode:'archive',token:preview.token})).removed,1)
  assert.equal((await command({action:'query'})).rows.length,0)
  const history = await app.api('GET','/api/practice/lab?project='+project,undefined,headers)
  assert.equal(history.status,200,history.text)
  assert.equal(history.json.rows[0].source.files[0].text,'旧版草稿')
  const blocked = await app.api('POST','/api/practice/lab',{id:randomUUID(),project},headers)
  assert.equal(blocked.json.code,'practice_extension_disabled')
}

/** verify 无参数，顺序开放各专业入口，返回异步任务。每轮先等待旧进程退出再重用库，避免并发迁移及串用旧响应。 */
async function verify() {
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  let report
  const project = randomUUID()
  for (let count = 0; count <= extensions.length; count++) {
    const disabled = extensions.slice(count).map(([name])=>name)
    const app = await startDashbord(binary, join(root,'data'), children, {DASHBORD_PRACTICE_DISABLED:disabled.join(',')})
    const server = children.at(-1)
    const feature = (await app.api('GET','/api/features')).json.find(f=>f.id==='practice')
    if (!feature.enabled) assert.equal((await app.api('PUT','/api/features/practice',{enabled:true})).status,200)
    const nav = (await app.api('GET','/api/practice/navigation')).json
    assert.deepEqual(Object.keys(nav.disabled).sort(), disabled.sort())
    const current = extensions[count-1]
    const tab = await browser.tab(app.base+'/#practice/'+(current?.[1] || 'training'), {width:count%2?1440:390,height:900,wait:650})
    if (!current) {
      await check(tab, "document.body.innerText.includes('开始诊断')")
      assert.ok(!await tab.eval("document.body.innerText.includes('算法专题')"))
      report = await generic(app, tab)
      for (const [name,route] of extensions) {
        await tab.eval("location.hash='practice/"+route+"'")
        const expected = name==='share'?'本机已停用新分享':'本机已停用这项扩展'
        await check(tab, "location.hash==='#practice/"+route+"' && document.body.innerText.includes('"+expected+"')")
      }
      await tab.eval("location.hash='practice/interview'")
      await check(tab, "document.body.innerText.includes('发起模拟面试')")
      assert.ok(!await tab.eval("document.body.innerText.includes('定制岗位面试') || document.body.innerText.includes('系统设计自练')"))
      console.log('通过全部扩展停用后的诊断、独立训练、复习、会话报告、旧链接和文字面试')
    } else {
      await check(tab, "document.body.innerText.includes("+JSON.stringify(current[2])+")")
      const reports = (await app.api('GET','/api/practice/reports')).json.reports
      assert.equal(reports.length,1)
      assert.equal(reports[0].id,report)
      if (count === extensions.length) {
        // 仅手录一份实验，不执行代码。最后回退到全关状态，确认历史读取不依赖运行环境。
        const { scope } = (await app.api('GET','/api/practice/growth')).json
        const source = { title:'回退演练',language:'go',files:[{name:'main.go',text:'旧版草稿'}],cases:[{name:'手录'}] }
        const saved = await app.api('POST','/api/practice/lab',{id:project,project,source},{'X-Practice-Scope':scope})
        assert.equal(saved.status,200,saved.text)
      }
      console.log('通过逐项开放和报告保留',current[0])
    }
    await tab.close()
    const exited = once(server,'exit',{signal:AbortSignal.timeout(12000)})
    server.kill()
    await exited
  }
  const app = await startDashbord(binary, join(root,'data'), children, {DASHBORD_PRACTICE_DISABLED:extensions.map(([name])=>name).join(',')})
  await checkHistory(app,project)
  assert.equal((await app.api('GET','/api/practice/reports')).json.reports[0].id,report)
  console.log('通过全量回退、档案移除与原始实验保留')
  browser.close()
}

try { await verify() }
finally {
  for (const child of children) if (child.exitCode===null && child.signalCode===null) child.kill()
  await sleep(400)
  rmSync(root,{recursive:true,force:true,maxRetries:3})
}
