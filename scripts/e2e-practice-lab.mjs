#!/usr/bin/env node
// 用一次性数据目录及浏览器验证实验室编辑、版本对比与导师草稿。仅操作临时实例，退出后清理本次测试的数据和进程。
import { createServer } from 'node:http'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-lab-'))
const children = []

/** verify 无参数，返回异步验收任务。实验室保存、切换、对比或页面超时都会抛出断言错误。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  // 英语录音使用独立浏览器合成音轨。避免调用真实麦克风，也不沿用已有的设备许可。
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children,
    process.argv.includes('--english') ? ['--use-fake-device-for-media-stream','--use-fake-ui-for-media-stream'] : [])
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)

  /** check 接收浏览器表达式字符串，等待条件成立。超时显示末尾页面文本，便于复核异步加载问题。 */
  async function check(expr) {
    assert.equal(await tab.until(expr, 6500), true, expr + '\n' + browser.errors.join('\n') + '\n' + await tab.eval(`document.body.innerText.slice(-1000)`))
  }
  /** click 接收按钮文字，返回点击完成的异步任务。仅使用可见且可用的按钮，缺失时超时失败。 */
  async function click(label) {
    await check(`[...document.querySelectorAll('button,a')].some(b=>{if(!b.getClientRects().length||b.disabled||b.innerText.trim()!==${JSON.stringify(label)})return false;b.click();return true})`)
    await sleep(160)
  }
  const desktop = process.argv.includes('--desktop')
  const library = process.argv.includes('--library')
  const subjects = process.argv.includes('--subjects')
  const english = process.argv.includes('--english')
  const workshop = process.argv.includes('--workshop')
  const tab = await browser.tab(app.base + (library ? '/#practice/library' : subjects ? '/#practice/subjects' : english ? '/#practice/english' : workshop ? '/#practice/workshop' : '/#practice/problems'), { width: desktop ? 1440 : 390, height: desktop ? 960 : 844, wait: 1300 })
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
  if (library) {
    await verifyLibrary({app,tab,check,click,fill,pick})
    browser.close()
    return
  }
  if (subjects) {
    await verifySubjects({app,tab,check,click,fill,pick})
    browser.close()
    return
  }
  if (english) {
    await verifyLanguage({app,tab,check,click,fill,pick})
    browser.close()
    return
  }
  if (workshop) {
    await verifyWorkshop({app,tab,check,click,fill,pick})
    browser.close()
    return
  }
  await click('编程实验室')
  await check("document.body.innerText.includes('main.go')")
  if(process.argv.includes('--extensions')){
    // 在新工作区逐一创建版本，核对实际编辑器和手动保存，不通过页面执行未经授权的代码。
    const extra=[
      ['Java','Main.java','TestMain.java','Java 21'],
      ['C++','main.cpp','test_main.cpp','C++20'],
      ['Rust','main.rs','test_main.rs','Rust 2021'],
      ['SQL','main.sql','test_main.sql','lab_input'],
      ['Shell','main.sh','test_main.sh','Bash'],
    ]
    for(const [i,[language,entry,test,description]] of extra.entries()){
      await click(language)
      await check(`document.body.innerText.includes('${entry}')&&document.body.innerText.includes('${description}')&&document.querySelector('[aria-label="实验源码"]').value.length>20`)
      if(language==='C++'){
        await check("document.body.innerText.includes('sum.hpp')")
        await fill('新文件名','helper.h')
        await click('新增文件')
        await check("document.body.innerText.includes('helper.h')")
      }
      await click('添加单测模板')
      await check(`document.body.innerText.includes('${test}')&&document.documentElement.scrollWidth<=innerWidth`)
      await click('保存版本')
      await check(`document.body.innerText.includes('已保存第 ${i+1} 版')`)
    }
    await tab.reload(1300)
    await pick('打开已保存实验',1)
    await check("document.body.innerText.includes('test_main.sh')")
    await pick('对比版本',1)
    await check("document.body.innerText.includes('Shell · 入口')&&document.body.innerText.includes('SQL · 入口')")
    console.log('通过五种扩展语言切换、文件与断言模板、跨语言版本恢复及对比')
    browser.close()
    return
  }
  await click('JavaScript')
  await check("document.body.innerText.includes('main.js')")
  await click('TypeScript')
  await check("document.body.innerText.includes('main.ts')")
  await click('Python')
  const env = (await app.api('GET','/api/practice/lab')).json.tools
  assert.deepEqual(env.map(t=>t.language),['go','python','javascript','typescript','java','cpp','rust','sql','shell'])
  if (!env.find(t=>t.language==='python').version) await check("[...document.querySelectorAll('button')].some(b=>b.innerText==='运行全部用例' && b.disabled)")
  await fill('新文件名','../util.py')
  await click('新增文件')
  await check("document.body.innerText.includes('请输入不重名')")
  await fill('新文件名','helper.py')
  await click('新增文件')
  await fill('实验源码','value = 123')
  await click('添加单测模板')
  await check("document.body.innerText.includes('test_main.py')")
  await click('新增用例')
  await fill('标准输入','3 4')
  await fill('预期输出','7')
  await fill('评阅笔记','第一版评阅')
  await click('保存版本')
  await check("document.body.innerText.includes('已保存第 1 版')")
  await click('helper.py')
  await fill('实验源码','value = 456')
  await click('保存版本')
  await check("document.body.innerText.includes('已保存第 2 版')")
  await click('新建实验')
  await pick('打开已保存实验', 1)
  await check("document.body.innerText.includes('用例 3')")
  await pick('对比版本', 1)
  await check("document.body.innerText.includes('第一版评阅')")
  await tab.eval("[...document.querySelectorAll('button')].filter(b=>b.innerText==='helper.py').at(-1).click()")
  await check("document.body.innerText.includes('− value = 123') && document.body.innerText.includes('+ value = 456')")
  await check("document.documentElement.scrollWidth<=window.innerWidth")
  await click('采用这一版')
  await click('helper.py')
  await check(`document.querySelector('[aria-label="实验源码"]').value==='value = 123'`)
  await click('保存版本')
  await check("document.body.innerText.includes('已保存第 3 版')")
  await click('TypeScript')
  await check("document.body.innerText.includes('Python · 入口') && document.body.innerText.includes('TypeScript · 入口')")
  await check("document.body.innerText.includes('用例 3')")
  await click('保存版本')
  await check("document.body.innerText.includes('已保存第 4 版')")
  await pick('对比版本', 1)
  await click('采用这一版')
  await click('保存版本')
  await check("document.body.innerText.includes('已保存第 5 版')")
  await click('准备导师点评')
  await check("[...document.querySelectorAll('textarea')].some(t=>t.value.includes('value = 123'))")
  await tab.eval("location.hash='#practice/pattern:dp'")
  await click('用专题样例写代码')
  await check(`document.querySelector('[aria-label="预期输出"]')?.value==='14'`)
  await click('用例 2')
  await check(`document.querySelector('[aria-label="预期输出"]')?.value==='0'`)
  console.log('通过' + (desktop ? '桌面' : '手机') + '四语言切换、多文件、单测、版本保存与恢复、历史差异和导师草稿')
  browser.close()
}

try { await verify() }
finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}

/** verifyWorkshop 接收隔离实例、浏览器和交互助手，返回三档实战的验收任务。没有本机镜像时只验证明确降级，不模拟通过。 */
async function verifyWorkshop({app,tab,check,click,fill,pick}) {
  await check("document.body.innerText.includes('先备知识') && document.body.innerText.includes('cache.go')")
  await click('挑战模式')
  await check("!document.body.innerText.includes('先备知识') && document.body.innerText.includes('查看提示')")
  await click('独立模式')
  await check("!document.body.innerText.includes('查看提示') && !document.body.innerText.includes('评阅重点')")
  await fill('实验源码','// 当前练习的实现文件。\npackage main')
  await click('8 · 架构复盘')
  await check("document.body.innerText.includes('验收用例 · 8 组') && document.querySelector('[aria-label=实验源码]').value.includes('当前练习')")
  await check("document.documentElement.scrollWidth<=innerWidth")
  await fill('新文件名','main.go')
  await click('新增文件')
  await check("document.body.innerText.includes('请输入不重名')")
  await click('本次允许读取项目目录')
  await check("!!document.querySelector('[aria-label=实际项目]') || document.body.innerText.includes('项目不可用')")
  await click('撤销并清除本次读取')
  await fill('评阅笔记','检查恢复边界')
  await fill('阶段复盘','降级读路径')
  await click('保存版本')
  await check("document.body.innerText.includes('已保存第 1 版') && document.body.innerText.includes('已验收 0 / 8')")
  const directory=(await app.api('GET','/api/practice/lab')).json
  assert.equal(directory.items[0].stage,8)
  if (!directory.tools.find(t=>t.language==='go').version) {
    await check("[...document.querySelectorAll('button')].some(b=>b.innerText==='运行全部用例' && b.disabled)")
  }
  await click('新建实战')
  await pick('打开已保存实验',1)
  await check("document.body.innerText.includes('独立模式') && document.querySelector('[aria-label=阶段复盘]').value==='降级读路径'")
  await fill('阶段复盘','同步后重新核实')
  await click('保存版本')
  await check("document.body.innerText.includes('已保存第 2 版')")
  await pick('对比版本',1)
  await check("document.body.innerText.includes('阶段复盘 · 降级读路径') && document.documentElement.scrollWidth<=innerWidth")
  console.log('通过缓存项目三档训练、固定验收、项目查询撤销、分段保存与复盘回看')
}

/** verifyLanguage 接收一次性服务、页面与交互函数，返回取词到新场景表达的验证任务。只用键盘，不能把无设备的执行当作真实录音验收。 */
async function verifyLanguage({app,tab,check,click,fill,pick}) {
  await check("!!document.querySelector('[aria-label=选择英文原句]')")
  await pick('选择英文原句',1)
  await click('reusable')
  await check("document.querySelector('[aria-label=语境释义]').value.includes('可复用')")
  await click('保存到生词本')
  await check("document.body.innerText.includes('已保存到生词本')")
  await click('听写')
  await check("!document.body.innerText.includes('When a network')")
  await fill('英语作答','When the network is unreliable.')
  await click('核对本次作答')
  await check("document.body.innerText.includes('先核对第 2 词')")
  await click('保存本次练习')
  await check("document.body.innerText.includes('练习历史 · 1')")
  await click('换语境造句')
  await fill('英语作答','When a network is unreliable, a reusable local copy can prevent temporary failures.')
  await click('核对本次作答')
  await click('保存本次练习')
  await check("document.body.innerText.includes('不能照抄原句')")
  await fill('英语作答','I carry a reusable bottle.')
  await click('核对本次作答')
  await click('保存本次练习')
  await check("document.body.innerText.includes('练习历史 · 2')")
  await click('跟读')
  await verifyEnglishVoice({app,tab,check,click})
  await fill('英语作答','下次核对重音和停顿')
  await click('核对本次作答')
  await click('保存本次练习')
  await check("document.body.innerText.includes('练习历史 · 3')")
  await click('场景对话')
  await pick('对话场景',2)
  await check("document.body.innerText.includes('train is delayed')")
  await fill('英语作答','Can I take the next train?')
  await click('核对本次作答')
  await click('保存本次练习')
  await check("document.body.innerText.includes('练习历史 · 4')")
  await tab.eval("location.reload()")
  await sleep(1400)
  await check("document.body.innerText.includes('练习历史 · 4')")
  await check("document.documentElement.scrollWidth<=innerWidth")
  const records = (await app.api('GET','/api/practice/language')).json.rows
  assert.equal(records.length,5)
  assert.equal(records.find(r=>r.kind==='writing').assisted,true)
  assert.equal(records.find(r=>r.kind==='dialogue').scene,'旅行')
  assert.equal(JSON.stringify(records).includes('A cache keeps'),false)
  await tab.eval("location.hash='practice/english:dictation'")
  await check("!!document.querySelector('[aria-label=英语作答]') && !document.body.innerText.includes('When a network')")
  await click('返回生词本')
  await click('带单词和原句到导师分析')
  await check("document.querySelector('[aria-label=英语分析草稿]')?.value.includes('When a network') && !document.querySelector('[aria-label=英语分析草稿]').value.includes('bottle')")
  console.log('通过文章取词、听写核对、造句防照抄、跟读自评、旅行对话与历史恢复')
}

/** verifyEnglishVoice 接收临时实例及操作函数，异步检验合成录音的授权、响应草稿和撤销。服务仅绑定回环地址，绝不接入真实供应商。 */
async function verifyEnglishVoice({app,tab,check,click}) {
  const payloads = []
  /** receive 接收本机识别请求与响应器，返回异步处理任务。仅回送固定文字，确保模型输出不会自动写入作答。 */
  async function receive(req,res) {
    const chunks = []
    for await (const part of req) chunks.push(part)
    payloads.push(Buffer.concat(chunks))
    res.setHeader('Content-Type','application/json')
    res.end(JSON.stringify({text:'Local sample.'}))
  }
  const model = createServer(receive)
  try {
    await new Promise(resolve => model.listen(0,'127.0.0.1',resolve))
    const cfg = {provider:'openai',model:'unused',api_key:'local',base_url:'http://127.0.0.1:1/v1',
      asr_model:'english-double',asr_base_url:'http://127.0.0.1:'+model.address().port+'/v1'}
    assert.equal((await app.api('PUT','/api/ai/settings',cfg)).status,200)
    await click('开始本轮录音')
    await check("document.body.innerText.includes('正在录音')")
    await sleep(950)
    await click('停止并试听')
    await check("document.querySelector('[aria-label=试听本轮录音]')?.duration>0")
    await click('预览转写请求')
    await check("document.body.innerText.includes('本次英语练习') && document.body.innerText.includes('english-double')")
    assert.equal(payloads.length,0)
    await tab.eval("document.querySelector('[aria-label=授权本次语音转写]').click()")
    await click('确认发送并转写')
    await check("document.querySelector('[aria-label=校对英语转写]')?.value==='Local sample.' && !document.querySelector('[aria-label=英语作答]').value")
    assert.equal(payloads.length,1)
    assert.doesNotMatch(payloads[0].toString(),/When a network|reusable|english_speech|session/)
    await click('清除录音与转写草稿')
    await check("!document.querySelector('[aria-label=校对英语转写]') && !document.querySelector('[aria-label=试听本轮录音]')")
  } finally { model.closeAllConnections(); model.close() }
}

/** verifySubjects 接收临时服务和浏览器助手，返回模板到独立练习的验证任务。失败时报告实际页面，防止仅验证表单而遗漏训练联动。 */
async function verifySubjects({app,tab,check,click,fill,pick}) {
  await check("document.body.innerText.includes('使用数学示例') && document.body.innerText.includes('使用通识示例')")
  await click('使用数学示例')
  await fill('评价维度','计算准确\n过程完整')
  await fill('模板标签','个人草案，代数')
  await click('保存到我的模板')
  await check("!!document.querySelector('[aria-label=新目标名称]')")
  await check("document.documentElement.scrollWidth<=innerWidth")
  const pack=JSON.parse(await tab.eval("document.querySelector('[aria-label=模板导出预览]').textContent"))
  assert.deepEqual(pack.plan.rubric,['计算准确','过程完整'])
  assert.doesNotMatch(JSON.stringify(pack),/个人草案|concept_id|root/)
  await click('确认开始独立学习')
  await check("document.body.innerText.includes('先完成前面的训练')")
  await click('开始训练 · 公式配方')
  await check("document.body.innerText.includes('填写 c') && document.body.innerText.includes('计算准确')")
  await fill('我的回答','2')
  await pick('自评维度1',3)
  await click('基本掌握')
  await check("document.body.innerText.includes('请评完所有维度')")
  await pick('自评维度2',4)
  await click('提交回答')
  await check("document.body.innerText.includes('首次作答按已看答案记录')")
  await tab.eval("location.hash='practice/subjects'")
  await check("document.body.innerText.includes('计算准确 3/4') && document.body.innerText.includes('开始训练 · 图像与顶点')")
  await click('查看目标和路线')
  await click('查看学科训练进度')
  await check("location.hash.includes('subjects:') && document.body.innerText.includes('计算准确 3/4')")
  await tab.eval("location.hash='practice/subjects'")
  await check("document.body.innerText.includes('计算准确 3/4')")
  await click('我的模板')
  await click('修订此版')
  await fill('模板标题','修订后的代数')
  await click('保存新版本')
  await check("document.body.innerText.includes('修订后的代数') && document.querySelector('[aria-label=模板历史]').options.length===2")
  await click('确认开始独立学习')
  await check("document.body.innerText.includes('已作答 0 / 3') && document.querySelector('[aria-label=学习实例]').options.length===2")
  const data=(await app.api('GET','/api/practice/subjects')).json
  assert.equal(data.editions.length,2)
  assert.equal(data.runs.length,2)
  assert.deepEqual(data.runs.map(r=>r.steps[0].count).sort(),[0,1])
  await tab.eval('location.reload()')
  await sleep(1300)
  await check("document.querySelector('[aria-label=学习实例]')?.options.length===2 && document.documentElement.scrollWidth<=innerWidth")
  await click('我的模板')
  await click('归档模板')
  await check("document.body.innerText.includes('恢复模板')")
  await click('恢复模板')
  await check("document.body.innerText.includes('归档模板')")
  // 只使用本次导出的公开字段构造本机文件，预检阶段不应增加版本或创建实例。
  await tab.eval(`(()=>{
    const el=document.querySelector('[aria-label=模板文件]')
    el.closest('details').open=true
    const drop=new DataTransfer()
    drop.items.add(new File([${JSON.stringify(JSON.stringify(pack))}],'example.json',{type:'application/json'}))
    el.files=drop.files
    el.dispatchEvent(new Event('change',{bubbles:true}))
  })()`)
  await click('预检并打开草案')
  await check("!!document.querySelector('[aria-label=模板标题]')")
  assert.equal((await app.api('GET','/api/practice/subjects')).json.editions.length,4)
  await click('保存到我的模板')
  await check("document.querySelector('[aria-label=选择模板]')?.options.length===2")
  await click('复制模板')
  await click('保存到我的模板')
  await check("document.querySelector('[aria-label=选择模板]')?.options.length===3")
  for (const subject of ['金融','量化','区块链','计算机基础','经济学','考证','通识']) {
    await click('学科示例')
    await click('使用'+subject+'示例')
    await click('保存到我的模板')
    await check("!!document.querySelector('[aria-label=新目标名称]')")
  }
  const finalShelf=(await app.api('GET','/api/practice/subjects')).json
  assert.equal(new Set(finalShelf.editions.map(e=>e.plan.subject)).size,8)
  assert.equal(finalShelf.runs.length,2)
  console.log('通过模板编辑、分项自评、训练证据、版本修订、独立进度与交换范围')
}

/** verifyLibrary 接收临时服务和浏览器助手，返回私有内容库的验收任务。核对页面行为和真实存储，防止草案误提交或历史泄露到文件。 */
async function verifyLibrary({app,tab,check,click,fill,pick}) {
  await check("document.querySelector('[aria-label=新内容类型]')?.options.length===10")
  await pick('新内容类型',7)
  await click('从实战课程选取')
  await click('载入所选正文')
  await check("document.querySelector('[aria-label=编辑单元]')?.options.length===8")
  await click('取消编辑')
  await pick('新内容类型',8)
  await click('手动新建')
  await fill('内容标题','代数卡组')
  await fill('内容标签','个人专用，测试')
  await fill('回忆问题','如何配方？')
  await fill('参考内容','加减一次项系数一半的平方')
  await click('添加单元')
  await fill('回忆问题','如何验证？')
  await fill('参考内容','展开并比较系数')
  await click('确认存入内容库')
  await check("document.body.innerText.includes('开始独立学习') && document.documentElement.scrollWidth<=innerWidth")
  await click('收藏')
  await check("document.body.innerText.includes('取消收藏')")
  await fill('检索内容','个人专用 比较系数')
  await check("document.body.innerText.includes('1 条匹配内容')")
  await click('开始独立学习')
  await check("document.body.innerText.includes('如何配方')&&!document.body.innerText.includes('加减一次项')")
  await fill('我的复述','私人复述一')
  await click('对照参考内容')
  await click('基本掌握')
  await click('保存复述')
  await check("document.body.innerText.includes('已复述 1 / 2')&&document.body.innerText.includes('如何验证')")
  await tab.eval('location.reload()')
  await sleep(1200)
  await click('继续学习')
  await check("document.body.innerText.includes('如何验证')")
  await fill('我的复述','私人复述二')
  await click('对照参考内容')
  await click('可独立讲解')
  await click('保存复述')
  await check("document.body.innerText.includes('本次独立学习已完成')")
  await click('返回内容库')
  // 有意暂停后续目录读取，验证已确认的开练与复述可以独立推进，避免把网络耗时误判为缺少当前场次。
  await tab.eval(`(()=>{
    const original=window.fetch
    let resume
    const gate=new Promise(resolve=>{resume=resolve})
    /** 暂停内容库的 GET 请求，其他请求照常发送，恢复后继续原请求并向浏览器传递真实响应或异常。 */
    window.fetch=async function(input,init){
      if(String(input)==='/api/practice/library'&&(init?.method||'GET')==='GET')await gate
      return original.call(window,input,init)
    }
    /** 解除当前标签的模拟等待，不改动服务端状态。无参数或返回值。 */
    window.restoreLibrary=()=>{window.fetch=original;resume();delete window.restoreLibrary}
  })()`)
  // 再次回答同一版首题，留下一对可以比较的成果。修订后不得跨版本误配。
  await click('开始独立学习')
  // 必须打开新场次后才能键入，避免把前一场次的完成界面误当作可输入页面。
  await check("document.body.innerText.includes('已复述 0 / 2')&&!!document.querySelector('[aria-label=我的复述]')")
  await fill('我的复述','重新配方的回答')
  await click('对照参考内容')
  await click('可独立讲解')
  await click('保存复述')
  await check("document.body.innerText.includes('已复述 1 / 2')")
  await tab.eval('window.restoreLibrary()')
  await click('返回内容库')
  await click('修订内容')
  await fill('内容标题','新版代数')
  await click('保存修订')
  await check("document.querySelector('[aria-label=内容版本]')?.options.length===3")
  await click('开始独立学习')
  await check("document.body.innerText.includes('已复述 0 / 2')")
  await click('返回内容库')
  await click('检查导出内容')
  await check("!!document.querySelector('[aria-label=内容文件预览]')")
  const file=await tab.eval("document.querySelector('[aria-label=内容文件预览]').textContent")
  assert.doesNotMatch(file,/私人复述|个人专用|favorite|parent|archived/)
  assert.equal(JSON.parse(file).content.title,'新版代数')
  await click('取消导出')
  await click('复制内容')
  await click('确认存入内容库')
  await check("document.body.innerText.includes('2 条匹配内容')&&!document.body.innerText.includes('历次学习')")
  await click('归档内容')
  await click('恢复内容')
  await click('添加内容')
  await tab.eval(`(()=>{
    const el=document.querySelector('[aria-label=内容库文件]')
    el.closest('details').open=true
    const drop=new DataTransfer()
    drop.items.add(new File([${JSON.stringify(file)}],'library.json',{type:'application/json'}))
    el.files=drop.files
    el.dispatchEvent(new Event('change',{bubbles:true}))
  })()`)
  await click('预检内容文件')
  await check("document.body.innerText.includes('同一分类已有同名条目')")
  await click('确认存入内容库')
  await check("document.body.innerText.includes('3 条匹配内容')&&document.documentElement.scrollWidth<=innerWidth")
  const records=(await app.api('GET','/api/practice/library')).json.records
  assert.equal(records.filter(r=>r.action==='recall').length,3)
  assert.equal(records.filter(r=>r.action==='start').length,3)
  assert.equal(records.filter(r=>r.action==='save').length,7)
  console.log('通过私有内容创建、复述与接续、版本独立、复制、归档及脱敏预检')
  await tab.eval("location.hash='practice/growth'")
  await check("document.body.innerText.includes('年度总结')&&document.body.innerText.includes('对比首末')&&!document.body.innerText.includes('私人复述一')")
  await click('对比首末 · 2 次')
  await check("document.body.innerText.includes('私人复述一')&&document.body.innerText.includes('重新配方的回答')&&document.documentElement.scrollWidth<=innerWidth")
  await click('关闭对比')
  await click('移除此条')
  await check("document.body.innerText.includes('仅移除所选记录')&&document.body.innerText.includes('共 1 条')")
  await click('取消')
  await click('上一年')
  await check("document.body.innerText.includes('此范围还没有活动')")
  await click('今年')
  await click('预览从档案移除')
  await check("document.body.innerText.includes('共 3 条')&&document.body.innerText.includes('月度图')")
  await click('取消')
  await click('预览从档案移除')
  await click('确认从档案移除')
  await check("document.body.innerText.includes('此范围还没有活动')")
  await tab.eval('location.reload()')
  await check("document.body.innerText.includes('此范围还没有活动')&&document.documentElement.scrollWidth<=innerWidth")
  assert.equal((await app.api('GET','/api/practice/library')).json.records.length,records.length)
  console.log('通过成长档案年度切换、同版首末对比、移除预览与原记录保留')
  // 分享仅选择一份内容，文件原文必须独立于历史，重新预检时不能将已有内容当作新条目。
  await tab.eval("location.hash='practice/share'")
  await check("document.body.innerText.includes('选择公开内容')")
  await pick('分享类型',1)
  await tab.eval("document.querySelector('main fieldset input[type=checkbox]').click()")
  await click('预览分享包（1）')
  await check("document.body.innerText.includes('下载 JSON 文件')&&document.documentElement.scrollWidth<=innerWidth")
  const shared=await tab.eval("document.querySelector('[aria-label=分享包原文]').textContent")
  assert.equal(JSON.parse(shared).items[0].kind,'library')
  assert.ok(!shared.includes('私人复述一'))
  /** inspectFile 无参数，返回预检同一文件的异步操作。选择控件或预览失效时由浏览器断言终止。 */
  async function inspectFile(){
    await click('导入文件')
    await tab.eval(`(()=>{
    const el=document.querySelector('[aria-label=选择学习分享包]')
    const dt=new DataTransfer()
    dt.items.add(new File([${JSON.stringify(shared)}],'practice-share.json',{type:'application/json'}))
    el.files=dt.files
    el.dispatchEvent(new Event('change',{bubbles:true}))
  })()`)
    await click('预检分享包')
  }
  await inspectFile()
  await check("document.body.innerText.includes('内容库 · 重复')&&document.body.innerText.includes('确认导入 0 项')&&document.documentElement.scrollWidth<=innerWidth")
  // 用第二个独立工作区接收同一文件，核对导入和撤销真实写入。浏览器保持原来的窗口大小，不复制原工作区的授权。
  const receiver=await startDashbord(resolve(process.argv[2]||'bin/dashbord'),join(root,'receiver'),children)
  const enabled=(await receiver.api('GET','/api/features')).json.find(f=>f.id==='practice').enabled
  if(!enabled)assert.equal((await receiver.api('PUT','/api/features/practice',{enabled:true})).status,200)
  await tab.eval(`location.href=${JSON.stringify(receiver.base+'/#practice/share')}`)
  await sleep(1300)
  await inspectFile()
  await check("document.body.innerText.includes('内容库 · 新增')")
  await click('确认导入 1 项并保留保护点')
  await click('撤销这批导入')
  await click('确认整包撤销')
  await check("document.body.innerText.includes('已撤销')&&document.documentElement.scrollWidth<=innerWidth")
  const imported=(await receiver.api('GET','/api/practice/library')).json.records
  assert.equal(imported.length,2)
  assert.ok(imported.some(r=>r.archived))
  console.log('通过分享包原文核对、作答隔离、重复预检、跨工作区接收和整包撤销')
}
