#!/usr/bin/env node
// 用一次性数据目录及浏览器验证岗位面试多轮、授权及自评回看。仅操作临时实例，退出后清理本次测试的数据和进程。
import { createServer } from 'node:http'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-job-'))
const children = []

/** verify 无参数，返回异步验收任务。面试选题、追问、复盘或页面超时都会抛出断言错误。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const voice = process.argv.includes('--voice')
  // 强制使用浏览器合成设备。模拟录音和转写只在一次性配置中运行，不接触系统麦克风。
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children,
    voice ? ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream', '--autoplay-policy=no-user-gesture-required'] : [])
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)

  /** check 接收浏览器表达式字符串，等待条件成立。超时显示末尾页面文本，便于复核异步加载问题。 */
  async function check(expr) {
    assert.equal(await tab.until(expr, 6500), true, expr + '\n' + await tab.eval(`document.body.innerText.slice(-1000)`))
  }
  /** click 接收按钮文字，返回点击完成的异步任务。仅使用可见且可用的按钮，缺失时超时失败。 */
  async function click(label) {
    await check(`[...document.querySelectorAll('button,a')].some(b=>{if(!b.getClientRects().length||b.disabled||b.innerText.trim()!==${JSON.stringify(label)})return false;b.click();return true})`)
    await sleep(160)
  }
  const desktop = process.argv.includes('--desktop')
  const tab = await browser.tab(app.base + '/#practice/interview', { width: desktop ? 1440 : 390, height: desktop ? 960 : 844, wait: 1300 })
  /** fill 接收字段标签与内容，返回模拟真实输入的任务。控件缺失或不接受键入时失败。 */
  async function fill(label, value) {
    await tab.eval(`(()=>{const el=document.querySelector('[aria-label="${label}"]');el.focus();el.select()})()`)
    await tab.type(value)
  }
  /** pick 接收下拉框标签和序号，返回选择完成任务，控件缺失则报错。 */
  async function pick(label, index) {
    await tab.eval(`(()=>{const el=document.querySelector('[aria-label="${label}"]');el.selectedIndex=${index};el.dispatchEvent(new Event('change',{bubbles:true}))})()`)
    await sleep(200)
  }
  if (process.argv.includes('--design')) {
    await verifyDesign({app, tab, check, click, pick, fill})
    browser.close()
    return
  }
  await click('定制岗位面试')
  await check(`!!document.querySelector('[aria-label="训练类型"]')`)
  await pick('训练类型', 6)
  await check(`[...document.querySelectorAll('button')].some(b=>b.innerText==='开始岗位面试' && b.disabled)`)
  await pick('训练类型', 1)
  await tab.eval(`document.querySelector('[aria-label="本次使用简历"]').click()`)
  await fill('简历摘录', '个人机密编号12345 Redis')
  await check("document.body.innerText.includes('缓存')")
  await tab.eval(`document.querySelector('[aria-label="本次使用简历"]').click()`)
  await check(`!document.querySelector('[aria-label="简历摘录"]')`)
  await tab.eval(`document.querySelector('[aria-label="本次使用项目经历"]').click()`)
  await fill('项目经历摘录', '隔离材料不入历史 Redis')
  await click('开始岗位面试')
  if (voice) {
    await verifyVoice({app, tab, check, click, pick, fill})
    browser.close()
    return
  }
  await fill('岗位面试回答', '先检查数据库与缓存的一致性')
  await click('提交并追问')
  await check("document.body.innerText.includes('写在中途失败')")
  await fill('岗位面试回答', '标记失效并触发重试')
  await click('提交并进入下一轮')
  await check("document.body.innerText.includes('热点键同时过期')")
  await fill('岗位面试回答', '分散过期时间')
  await click('立即停止并复盘')
  assert.equal((await app.api('GET','/api/practice/interviews')).json.items.length, 0)
  await pick('表达结构',3)
  await pick('技术深度',4)
  await pick('证据与权衡',2)
  await fill('待加强考点','一致性')
  await fill('下一次改进','补充基线和最坏情况')
  await check("document.documentElement.scrollWidth<=window.innerWidth")
  await click('确认保存至面试历史')
  await check("document.body.innerText.includes('岗位自评') && document.body.innerText.includes('补充基线和最坏情况')")
  const iv = (await app.api('GET','/api/practice/interviews')).json.items[0]
  const record = await app.api('GET','/api/practice/interviews/'+iv.id)
  assert.equal(record.json.messages.length,6)
  assert.deepEqual(record.json.messages.map(m=>m.role),['assistant','user','assistant','user','assistant','user'])
  assert.doesNotMatch(record.text,/隔离材料|个人机密/)
  for (const action of ['finish','message','save-note']) {
    assert.equal((await app.api('POST','/api/practice/interviews/'+iv.id+'/'+action,{content:'重写'})).status,409)
  }
  await click('定制岗位面试')
  await pick('组卷方式',3)
  await pick('面试弱项',1)
  await pick('时间规则',1)
  await click('开始岗位面试')
  await check("document.body.innerText.includes('围绕「一致性」')")
  await fill('岗位面试回答','超时后只做预览')
  // 仅推进临时浏览器页面的时钟，断言后台恢复时按实际截止时间锁定，不会自动保存。
  await tab.eval('window.originalJobTime=Date.now;Date.now=()=>window.originalJobTime()+960000')
  await check("document.body.innerText.includes('计时结束') && document.body.innerText.includes('超时后只做预览')")
  assert.equal((await app.api('GET','/api/practice/interviews')).json.items.length, 1)
  console.log('通过' + (desktop ? '桌面' : '手机') + '岗位选题、按次材料、追问、主动停止、保存回看、弱项重练与严格超时')
  browser.close()
}

try { await verify() }
finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}

/** verifyVoice 接收临时工作台、浏览器和操作回调，异步检查录音许可、外发内容、按轮撤权与历史保存。任何未授权发送或录音未释放都会抛出断言。 */
async function verifyVoice({app, tab, check, click, pick, fill}) {
  const requests = []
  let hold = false
  /** respond 接收本机语音请求与响应，记录实际表单并返回模拟识别内容。撤销用例保持连接，退出统一回收。 */
  async function respond(req, res) {
    const chunks = []
    for await (const chunk of req) chunks.push(chunk)
    const body = Buffer.concat(chunks)
    const form = await new Response(body, { headers: { 'Content-Type': req.headers['content-type'] } }).formData()
    requests.push({ body, form, path: req.url })
    if (hold) return
    res.setHeader('Content-Type', 'application/json')
    res.end(JSON.stringify({text:'未校对的识别草稿'}))
  }
  const model = createServer(respond)
  const answer = "document.querySelector('[aria-label=岗位面试回答]')"
  /** toggle 接收勾选项名称，等待后打开对应许可，无返回值，找不到控件时抛错。 */
  async function toggle(label) {
    await check(`!!document.querySelector('[aria-label="${label}"]')`)
    await tab.eval(`document.querySelector('[aria-label="${label}"]').click()`)
  }
  /** capture 无参数，录制一秒合成语音后手动停止。采集未释放或未能试听即失败。 */
  async function capture() {
    await click('开始本轮录音')
    await check("document.body.innerText.includes('正在录音')")
    await sleep(1040)
    await click('停止并试听')
    await check("document.querySelector('[aria-label=试听本轮录音]')?.duration>0 && window.lastTrack.readyState==='ended'")
  }
  try {
    await new Promise(resolve => model.listen(0,'127.0.0.1',resolve))
    const cfg = {provider:'openai',model:'unused',api_key:'local',base_url:'http://127.0.0.1:1/v1',
      asr_model:'interview-double',asr_base_url:'http://127.0.0.1:'+model.address().port+'/v1'}
    assert.equal((await app.api('PUT','/api/ai/settings',cfg)).status,200)
    // 先模拟拒绝，再允许合成设备。原输入必须保留，取消请求后才到达的音轨必须立即关闭。
    await fill('岗位面试回答','已有文字')
    await tab.eval(`window.originalMic=navigator.mediaDevices.getUserMedia.bind(navigator.mediaDevices);
      navigator.mediaDevices.getUserMedia=()=>Promise.reject(new DOMException('denied','NotAllowedError'));true`)
    await click('开始本轮录音')
    await check("document.body.innerText.includes('无法开启麦克风') && "+answer+".value==='已有文字'")
    await tab.eval(`window.mic=async opts=>{const stream=await originalMic(opts);window.lastTrack=stream.getAudioTracks()[0];return stream};
      navigator.mediaDevices.getUserMedia=opts=>new Promise(resolve=>{window.allowLater=()=>resolve(mic(opts))});true`)
    await click('开始本轮录音')
    await click('取消录音')
    await tab.eval('window.allowLater();navigator.mediaDevices.getUserMedia=window.mic;true')
    await check("window.lastTrack?.readyState==='ended'")
    await capture()
    await click('预览转写请求')
    await check("document.body.innerText.includes('面试第 1 轮') && document.body.innerText.includes('interview-double')")
    assert.equal(requests.length,0)
    await toggle('授权本次语音转写')
    await click('确认发送并转写')
    await check("document.querySelector('[aria-label=校对面试转写]')?.value==='未校对的识别草稿' && "+answer+".value==='已有文字'")
    assert.equal(requests.length,1)
    const {form,body,path}=requests[0]
    assert.equal(path,'/v1/audio/transcriptions')
    assert.deepEqual([...form.keys()],['model','response_format','timestamp_granularities[]','file'])
    assert.equal(form.get('file').name,'clip.wav')
    assert.doesNotMatch(body.toString(),/隔离材料|个人机密|已有文字|数据库|Redis|缓存|session|job_speech/)
    await fill('校对面试转写','缓存与数据库的一致性')
    await click('采用校对文字')
    await check(answer+".value==='已有文字\\n缓存与数据库的一致性'")
    await toggle('本场允许回放本轮录音')
    await click('提交并追问')
    await check("document.body.innerText.includes('写在中途失败')")
    await capture()
    await toggle('本场允许回放本轮录音')
    await click('提交并进入下一轮')
    await fill('岗位面试回答','第三轮手写')
    await capture()
    hold=true
    await click('预览转写请求')
    await toggle('授权本次语音转写')
    await click('确认发送并转写')
    for (let i=0;i<30 && requests.length<2;i++) await sleep(80)
    assert.equal(requests.length,2)
    await click('清除录音与转写草稿')
    await click('立即停止并复盘')
    await check("document.querySelectorAll('audio[aria-label^=回放第]').length===2 && document.body.innerText.includes('本轮仅作语音练习')")
    // 持有已移出页面的播放器，验证撤权也会终止浏览器缓冲播放并解除原始地址。
    await tab.eval(`window.detached=document.querySelector('[aria-label="回放第 2 轮录音"]');true`)
    await check("!!window.detached.src")
    await click('清除第 2 轮录音')
    await check("window.detached.paused && !window.detached.hasAttribute('src')")
    await check("document.querySelectorAll('audio[aria-label^=回放第]').length===1")
    await check("document.documentElement.scrollWidth<=innerWidth")
    await click('清除本场全部录音')
    await check("!document.querySelector('audio[aria-label^=回放第],audio[aria-label=试听本轮录音]')")
    await click('引用本轮回答到改进计划')
    await check("document.querySelector('[aria-label=下一次改进]').value.includes('缓存与数据库')")
    await pick('表达结构',3)
    await pick('技术深度',4)
    await pick('证据与权衡',2)
    await toggle('第 1 轮制卡')
    await check(`document.querySelector('[aria-label="面试卡答案 1"]')?.value==='' && [...document.querySelectorAll('button')].some(b=>b.innerText==='确认保存复盘和 1 张候选卡' && b.disabled)`)
    await click('带入第 1 轮文字回答')
    await check(`document.querySelector('[aria-label="面试卡答案 1"]').value.includes('缓存与数据库')`)
    await fill('面试卡问题 1','如何验证一致性')
    await fill('面试卡答案 1','明确校验窗口与对账步骤')
    await toggle('第 2 轮制卡')
    await toggle('第 2 轮制卡')
    assert.equal(((await app.api('GET','/api/practice/cards?status=pending')).json.items||[]).length,0)
    await click('确认保存复盘和 1 张候选卡')
    await check("document.body.innerText.includes('岗位自评')")
    const iv=(await app.api('GET','/api/practice/interviews')).json.items[0]
    const record=await app.api('GET','/api/practice/interviews/'+iv.id)
    const pending=(await app.api('GET','/api/practice/cards?status=pending')).json.items.filter(c=>c.source_id===iv.id)
    assert.equal(pending.length,1)
    assert.equal(pending[0].source_kind,'interview')
    assert.equal(pending[0].front,'如何验证一致性')
    assert.equal(pending[0].back,'明确校验窗口与对账步骤')
    assert.equal(record.json.messages.length,6)
    assert.match(record.json.messages[1].content,/已有文字\n缓存与数据库/)
    assert.match(record.json.messages[3].content,/本轮仅作语音练习/)
    assert.match(record.json.messages[5].content,/第三轮手写/)
    assert.doesNotMatch(record.text,/隔离材料|个人机密|未校对的识别草稿|clip.wav|audio\/|blob:|data:audio/)
    const ledger=await app.api('GET','/api/practice/tutor')
    assert.equal(ledger.json.calls.length,2)
    assert.ok(ledger.json.calls.every(c=>c.purpose==='job_speech'&&!c.running))
    assert.doesNotMatch(ledger.text,/隔离材料|已有文字|未校对的识别草稿|缓存与数据库/)
    await click('定制岗位面试')
    await pick('时间规则',1)
    await click('开始岗位面试')
    await click('开始本轮录音')
    await check("window.lastTrack.readyState==='live'")
    await tab.eval('window.realNow=Date.now;Date.now=()=>window.realNow()+960000')
    await check("document.body.innerText.includes('计时结束') && window.lastTrack.readyState==='ended' && !document.querySelector('audio[aria-label^=回放第],audio[aria-label=试听本轮录音]')")
    assert.equal(requests.length,2)
    console.log('通过岗位录音拒绝、迟到授权、纯语音、转写校对、按轮回放与撤权、引用、候选卡、自评保存与超时停麦')
  } finally {
    model.close()
    model.closeAllConnections()
  }
}

/** verifyDesign 接收隔离实例、浏览器与页面交互函数，返回推演验证任务。核对从空白、零值到十倍流量及历史复制，任一计算或权限不符即失败。 */
async function verifyDesign({app, tab, check, click, pick, fill}) {
  await click('系统设计自练')
  await fill('设计题目','订单查询甲')
  await fill('需求范围','只读接口与写入容量')
  await click('下一步')
  await check("document.querySelector('[aria-label=容量与故障推演]').innerText.includes('待补')")
  await fill('读请求占比','101')
  await check("document.body.innerText.includes('0 至 100')")
  for (const [key, value] of Object.entries({'日请求量':'8640000','峰值倍率':'2','读请求占比':'80','读缓存命中率':'75','数据库承载上限':'100',
    '每次写入新增':'1','数据保留期':'30','总副本数':'2','存储月单价':'0','假设与价格来源':'教学样本'})) await fill(key, value)
  // 日均一百、峰值两百。正常回源四十次写加四十次未命中，失效时全部回源。最右列叠加十倍流量和失效，免费报价必须保留为零。
  const table=await tab.eval("[...document.querySelectorAll('tbody tr')].map(row=>[...row.cells].map(c=>c.innerText))")
  assert.deepEqual(table.find(row=>row[0]==='回源 QPS'),['回源 QPS','80','800','200','2,000'])
  assert.deepEqual(table.find(row=>row[0]==='库余量 QPS'),['库余量 QPS','20','超出 700','超出 100','超出 1,900'])
  assert.deepEqual(table.find(row=>row[0]==='存储元/月'),['存储元/月','0','0','0','0'])
  await click('下一步')
  await fill('领域边界','订单聚合按编号读取')
  await click('下一步')
  await click('插入订单系统示例')
  await check("document.documentElement.scrollWidth<=innerWidth")
  await tab.eval("document.querySelector('g[aria-label=客户端]').dispatchEvent(new KeyboardEvent('keydown',{key:'ArrowDown',bubbles:true}))")
  await check("document.querySelector('g[aria-label=客户端]').getAttribute('transform')==='translate(90 65)'")
  // 先滚到可视区，再以屏幕坐标拖动。窄屏画板存在独立滚动，不能固定假定逻辑坐标等于视口坐标。
  await tab.eval("document.querySelector('g[aria-label=客户端]').scrollIntoView({block:'center',inline:'nearest',behavior:'instant'})")
  await sleep(150)
  const [x,y]=await tab.eval("(()=>{const b=document.querySelector('g[aria-label=客户端]').getBoundingClientRect();return [b.x+b.width/2,b.y+b.height/2]})()")
  await tab.drag(x,y,x+15,y+30)
  await check("document.querySelector('g[aria-label=客户端]').getAttribute('transform')!=='translate(90 65)'")
  const point=await tab.eval("(()=>{const m=document.querySelector('g[aria-label=客户端]').transform.baseVal.getItem(0).matrix;return {x:m.e,y:m.f}})()")
  assert.ok(point.y>65 && point.x>90)
  await click('下一步')
  await check("document.querySelector('[aria-label=节点失效推演]').innerText.includes('候选单点 · 2')")
  await fill('缓存失效预案','按优先级降级')
  await click('下一步')
  await fill('设计结论','需要压测')
  assert.equal((await app.api('GET','/api/practice/interviews')).json.items.length,0)
  await click('确认保存设计推演')
  await check("document.body.innerText.includes('已保存的推演') && document.documentElement.scrollWidth<=innerWidth")
  const record=(await app.api('GET','/api/practice/interviews')).json.items[0]
  assert.equal(record.kind,'architecture')
  assert.deepEqual(JSON.parse(record.report).positions.Client,point)
  await click('基于此方案重新推演')
  await fill('设计题目','订单查询乙')
  await click('下一步')
  await fill('读缓存命中率','0')
  await click('6 · 总结复盘')
  await click('确认保存设计推演')
  await check("!!document.querySelector('[aria-label=对照方案]')")
  await pick('对照方案',1)
  await check("document.querySelectorAll('[aria-label=架构图预览]').length===2 && document.documentElement.scrollWidth<=innerWidth")
  assert.deepEqual(await tab.eval("[...document.querySelectorAll('tbody tr')].find(row=>row.cells[0].innerText==='回源 QPS')?.innerText.split('\\t')"),['回源 QPS','200','2,000','200','2,000','80'])
  assert.equal((await app.api('GET','/api/practice/interviews/'+record.id)).json.report,record.report)
  console.log('通过六阶段设计、缺参与零报价、故障推演、画板移动、历史回看与方案对比')
}
