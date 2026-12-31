#!/usr/bin/env node
// 用一次性数据目录及浏览器验证音视频片段与字幕逐次授权、定位与版本失效。仅操作临时实例，退出后清理本次测试的数据和进程。
import { randomUUID } from 'node:crypto'
import { createServer } from 'node:http'
import { execFileSync } from 'node:child_process'
import { readFileSync, writeFileSync } from 'node:fs'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-media-'))
const children = []

/** verify 无参数，返回异步验收任务。原件关联、脱敏、复核或页面超时都会抛出断言错误。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  let browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  for (const f of (await app.api('GET','/api/features')).json) {
    if (['practice'].includes(f.id) && !f.enabled) assert.equal((await app.api('PUT','/api/features/'+f.id,{enabled:true})).status,200)
  }
  const desktop = process.argv.includes('--desktop')
  const viewport = { width: desktop ? 1440 : 390, height: desktop ? 960 : 844, wait: 1300 }
  let tab = await browser.tab(app.base + '/#practice/materials', viewport)
  /** check 接收浏览器断言字符串，返回异步等待任务。超时附上可见文字，避免把脚本异常当作成功。 */
  async function check(expr) {
    assert.equal(await tab.until(expr, 5500), true, expr + '\n' + await tab.eval('document.body.innerText.slice(-1300)'))
  }
  /** click 接收按钮文字或无障碍名称以及可选容器表达式，只点击可见按钮。超时抛出错误，无业务返回值。 */
  async function click(label, container = 'document') {
    await check(`[...${container}.querySelectorAll('button')].some(b=>{if(!b.getClientRects().length||b.disabled||![b.ariaLabel,b.innerText.trim()].includes(${JSON.stringify(label)}))return false;b.click();return true})`)
    await sleep(105)
  }
  /** choose 接收选择框的无障碍名称和目标值，通过真实变化事件更新表单，无匹配项时报告错误。 */
  async function choose(label, value) {
    const selector = JSON.stringify('[aria-label="' + label + '"]')
    await check(`!!document.querySelector(${selector})`)
    await tab.eval(`(()=>{const el=document.querySelector(${selector});el.value=${JSON.stringify(value)};el.dispatchEvent(new Event('change',{bubbles:true}))})()`)
    await sleep(130)
  }
  /** fill 接收标签和输入内容，模拟真实输入替换已有值，无业务返回，控件缺失时报错。 */
  async function fill(label, value) {
    const selector = JSON.stringify('[aria-label="' + label + '"]')
    await check(`!!document.querySelector(${selector})`)
    await tab.eval(`(()=>{const el=document.querySelector(${selector});el.focus();el.select()})()`)
    await tab.type(value)
  }
  await click('登记资料')
  const tag = desktop ? 'video' : 'audio'
  await fill('资料名称','本地课程')
  await choose('资料类型',tag)
  await click('保存资料')
  const focus = process.argv.includes('--focus')
  if (!focus) await click('音视频学习')
  const name = desktop ? 'private-course.mp4' : 'private-course.wav'
  // 构造无内容的纯色短片和静音音轨，避免依赖版权录音、网络或用户个人文件。
  // 视频使用真实容器目录，音频使用独立章节轨。标题与普通字幕内容分开，便于验收候选的私密边界。
  const meta = join(root,'chapters.txt')
  writeFileSync(meta,';FFMETADATA1\n[CHAPTER]\nTIMEBASE=1/1000\nSTART=0\nEND=61000\ntitle=片头\n[CHAPTER]\nTIMEBASE=1/1000\nSTART=61000\nEND=80000\ntitle=片尾\n')
  // 转写样本仅在选区之外加入固定电平，检查边界相邻采样没有被带入授权音轨。视频同时提供独立音轨。
  const speech = process.argv.includes('--speech')
  const sample = 'aevalsrc=if(between(t\\,60\\,62)\\,0\\,0.25):s=8000:d=80'
  execFileSync('ffmpeg', ['-loglevel','error','-f','lavfi','-i',desktop ? 'color=c=gray:s=240x144:r=5:d=80' : speech ? sample : 'anullsrc=r=8000:cl=mono:d=80',
    ...(speech && desktop ? ['-f','lavfi','-i',sample,'-c:a','aac'] : []),
    ...(desktop ? ['-i',meta,'-map_metadata',speech?'2':'1','-map_chapters',speech?'2':'1'] : []),join(root,name)])
  const bytes = readFileSync(join(root,name))
  const mime = desktop ? 'video/mp4' : 'audio/wav'
  /** file 接收选择器名称、虚拟文件名、类型及字节数组，异步触发文件选择。文件由浏览器持有，控件缺失或事件异常时报错。 */
  async function file(label, name, type, data) {
    const sel = JSON.stringify('[aria-label="' + label + '"]')
    await check(`!!document.querySelector(${sel})`)
    assert.equal(await tab.eval(`(()=>{const el=document.querySelector(${sel}),dt=new DataTransfer()
      dt.items.add(new File([Uint8Array.from(atob('${Buffer.from(data).toString('base64')}'), c=>c.charCodeAt(0))],${JSON.stringify(name)},{type:${JSON.stringify(type)}}))
      el.files=dt.files;el.dispatchEvent(new Event('change',{bubbles:true}));return true})()`),true)
    await sleep(180)
  }
  /** time 接收不足两分钟的整数秒，返回合法 SRT 时间戳。样本跨越第一分钟，避免把序号和分钟数混用。 */
  function time(t) { return '00:0'+Math.floor(t/60)+':'+String(t%60).padStart(2,'0')+',000' }
  const captions=Array.from({length:70},(_,i)=>[i+1,time(i)+' --> '+time(i+1),i===0?'第一章 未确认候选':i===61?'Chapter 2 未确认候选':'临时原句'+(i+1)].join('\r\n')).join('\r\n\r\n')
  const translation='WEBVTT\n\n01:00.000 --> 01:02.000\n临时译文\n'
  if (focus) {
    // 不准备任何本机文本副本，验证纯音视频用户可以从今日任务进入课程。
    const dayPath = '/api/practice/study-day'
    const snapshot = (await app.api('GET',dayPath+'?device_zone=Asia%2FShanghai&budget=45')).json
    const task = { id:'',kind:'manual',ref:randomUUID(),title:'听课与笔记',minutes:10,reason:'核对时间',locked:false }
    assert.equal((await app.api('POST',dayPath,{ id:randomUUID(),day:snapshot.agenda.day,
      plan:{budget:45,reason:'专注听课',items:[task],allow_over:false} })).status,200)
    await tab.eval("location.hash='#practice/today'")
    await click('开始学习')
    await click('沉浸学习')
    await click('阅读资料')
    const room = "document.querySelector('[aria-label=专注音视频]')"
    const player = room+".querySelector('"+tag+"')"
    const timer = "document.querySelector('[aria-label=专注学习]')"
    const note = "document.querySelector('textarea[placeholder*=读到]')"
    /** openCourse 无参数，异步选择当前专注中的课程，确认顶层面板没有横向溢出，缺少课程或遮挡时抛出断言错误。 */
    async function openCourse() {
      await check("[...document.querySelectorAll('[aria-label=专注阅读] button')].some(b=>{if(!b.innerText.includes('本地课程'))return false;b.click();return true})")
      await check(room+" && "+timer+".matches(':popover-open') && "+timer+".scrollWidth<=innerWidth")
    }
    await openCourse()
    await file('本机音视频',name,mime,bytes)
    await file('原文字幕','private.srt','text/plain',captions)
    await check(player+".readyState>=2 && !"+player+".seeking && "+room+".innerText.includes('临时原句')")
    await tab.eval(player+'.currentTime=12')
    await check('!'+player+'.seeking && '+player+'.currentTime===12')
    await click('标疑当前时间')
    await check(note+".value.includes('本地课程 · 00:00:12.000') && !"+note+".value.includes('临时原句')")
    await fill('课程停点笔记','课程笔记单独保存')
    await click('保存当前停点')
    await check(room+".innerText.includes('已保存停点') && !"+note+".value.includes('单独保存')")
    await tab.eval(player+'.muted=true;void '+player+'.play()')
    await check(player+'.currentTime>12.2')
    await click('收起资料')
    await check(player+'.paused')
    await click('阅读资料')
    await click('关闭课程')
    await check("!"+room+" && document.body.innerText.includes('继续播放 · 00:00:12.000')")
    await openCourse()
    await file('本机音视频',name,mime,Buffer.concat([bytes,Buffer.of(1)]))
    await check(room+".innerText.includes('文件版本不一致') && !"+player)
    await file('本机音视频','copy-'+name,mime,bytes)
    await check(player+'.readyState>=2 && !'+player+'.seeking && '+player+'.currentTime===12')
    await check(timer+".scrollWidth<=innerWidth && !"+room+".innerText.includes('临时原句')")
    // 使用真实媒体时钟，模拟可见性事件，跳播只结束后台计时，后续播放不会重启计时。后台节流和系统休眠另行真机验证。
    await tab.eval(player+'.muted=true;void '+player+'.play()')
    await check(player+'.currentTime>12.3')
    const hidePage = "Object.defineProperty(document,'hidden',{configurable:true,value:true});document.dispatchEvent(new Event('visibilitychange'))"
    const showPage = "delete document.hidden;document.dispatchEvent(new Event('visibilitychange'))"
    await tab.eval(hidePage)
    await sleep(2200)
    await tab.eval(showPage)
    await check(timer+".innerText.includes('正在专注') && !"+player+".paused")
    // 成功返回后重新切到后台，检查入库增量。媒体时间跳过三十余秒，不能把跳过的区间当成学习。
    await sleep(450)
    const before = (await app.api('GET',dayPath+'?device_zone=Asia%2FShanghai&budget=45')).json.agenda.seconds
    await tab.eval(hidePage)
    await sleep(3500)
    await check(timer+".innerText.includes('正在专注')")
    await tab.eval(player+'.currentTime=47')
    await check(timer+".innerText.includes('后台播放已中断') && "+timer+".innerText.includes('已暂停')")
    await tab.eval(showPage)
    await click('关闭课程')
    await click('保存并退出')
    await check("!"+timer)
    const day = (await app.api('GET',dayPath+'?device_zone=Asia%2FShanghai&budget=45')).json
    const stored = (await app.api('GET','/api/practice/materials')).json
    assert.ok(JSON.stringify(day).includes('本地课程 · 00:00:12.000'))
    assert.ok(day.agenda.seconds - before >= 2 && day.agenda.seconds - before <= 6, JSON.stringify([before,day.agenda.seconds]))
    assert.equal(stored.items[0].value.progress.point.at_ms,12000)
    assert.ok(!/临时原句|private-course|private.srt/.test(JSON.stringify([day,stored])))
    console.log('通过专注课程的原件核验、字幕、时间标疑、独立停点、收起暂停、续播与后台跳播暂停')
    browser.close()
    return
  }
  const el = "document.querySelector('[role=dialog] "+tag+"')"
  await file('本机音视频',name,mime,bytes)
  await file('原文字幕','private.srt','text/plain',captions)
  await file('对照字幕','private.vtt','text/vtt',translation)
  if (speech) {
    await verifySpeech({app,tab,el,click,fill,choose,check,file,desktop})
    browser.close()
    return
  }
  if (process.argv.includes('--translate')) {
    await verifyTranslation({app,tab,el,click,fill,choose,check})
    browser.close()
    return
  }
  // 单独确认后方可读取画面；取消时既无预览也无导出。下载名只包含时间，不暴露用户文件名。
  if (desktop) {
    await check(`${el}.readyState>=2 && !${el}.seeking`)
    await click('截取画面')
    await check("!document.querySelector('a[download]') && !document.querySelector('img[alt=当前视频截图预览]')")
    await click('取消截图')
    await click('截取画面')
    await click('我有权保存，截取这一帧')
    await check("document.querySelector('img[alt=当前视频截图预览]')?.naturalWidth===240")
    const png=await tab.eval(`(async()=>{const a=document.querySelector('a[download="frame-0.png"]');const b=await (await fetch(a.href)).blob();return [b.type,b.size]})()`)
    assert.equal(png[0],'image/png')
    assert.ok(png[1]>0)
    await click('关闭截图')
  } else await check("!document.body.innerText.includes('截取画面')")
  await click('识别或添加章节')
  await click('从原文字幕识别')
  await check("document.body.innerText.includes('识别到 2 章') && document.body.innerText.includes('第一章 未确认候选')")
  await click('放弃候选')
  if (desktop) await click('识别内嵌章节')
  else await file('章节轨','private-chapters.vtt','text/vtt','WEBVTT\n\n00:00.000 --> 01:01.000\n片头\n\n01:01.000 --> 01:20.000\n片尾\n')
  await check("document.body.innerText.includes('识别到 2 章') && document.body.innerText.includes('片尾')")
  assert.equal((await app.api('GET','/api/practice/materials')).json.items[0].value.outline,undefined)
  await click('采用候选章节')
  await fill('章节标题 1','复述练习')
  await fill('章节开始毫秒 1','60000')
  await fill('章节结束毫秒 1','61500')
  await check("document.body.innerText.includes('重叠')")
  await fill('章节结束毫秒 1','61000')
  await click('移除第 2 章')
  await file('章节轨','private-retry.vtt','text/vtt','WEBVTT\n\n00:00.000 --> 01:01.000\n片头\n\n01:01.000 --> 01:20.000\n片尾\n')
  await click('仅补充新章节')
  await check("document.querySelector('[aria-label=\"章节标题 1\"]').value==='复述练习' && document.querySelector('[aria-label=\"章节开始毫秒 1\"]').value==='60000'")
  await click('保存课程章节')
  await check("document.body.innerText.includes('课程目录 · 2 章') && !document.body.innerText.includes('核对课程章节')")
  // 检查原生跳转、章节循环和正常到达章末三种情况，只有最后一种显示测验选项。
  await tab.eval(el+'.muted=true;'+el+'.currentTime=62')
  await check(`Math.abs(${el}.currentTime-62)<0.01 && !document.body.innerText.includes('已到章末')`)
  await tab.eval(`document.querySelector('[aria-label="播放第 1 章"]').closest('details').open=true`)
  await click('循环第 1 章')
  await sleep(1100)
  await check(`!${el}.paused && ${el}.currentTime>=60 && ${el}.currentTime<61 && !document.body.innerText.includes('已到章末')`)
  await click('播放第 1 章')
  await check(`${el}.paused && document.body.innerText.includes('已到章末 · 复述练习')`)
  await click('学习下一章')
  await check(`!${el}.paused && ${el}.currentTime>=61 && !document.body.innerText.includes('已到章末')`)
  await tab.eval(el+'.pause()')
  const saved=(await app.api('GET','/api/practice/materials')).json.items[0].value
  assert.equal(saved.progress.state,'new')
  assert.deepEqual(saved.outline.chapters[0],{id:'chapter-0',title:'复述练习',start_ms:60000,end_ms:61000})
  // 进度许可只作用于之后的连续播放。片尾自动保存必须保留未提交输入在页面内，重听同一章不得再产生一条修订。
  const auto = "[...document.querySelectorAll('label')].find(l=>l.innerText.includes('保存观看进度'))?.querySelector('input')"
  await fill('停点笔记','未提交的草稿')
  await tab.eval(auto+'.click()')
  await check(auto+'.checked')
  await click('播放第 1 章')
  await check("document.body.innerText.includes('已保存观看进度 00:01:01.000')")
  const arrived = (await app.api('GET','/api/practice/materials')).json.items[0]
  assert.equal(arrived.value.progress.state,'reading')
  assert.equal(arrived.value.progress.point.at_ms,61000)
  assert.ok(!arrived.value.progress.point.note)
  assert.ok(!JSON.stringify(arrived).includes('未提交的草稿'))
  await check(`document.querySelector('[aria-label=停点笔记]').value==='未提交的草稿'`)
  await click('重听本章')
  await check(`${el}.paused && document.body.innerText.includes('已到章末 · 复述练习')`)
  assert.equal((await app.api('GET','/api/practice/materials')).json.items[0].history.length,arrived.history.length)
  await click('下一页字幕')
  await click('下一页字幕')
  await check("!!document.querySelector('[aria-label=\"播放第 61 段\"]')")
  await fill('查找字幕','#61')
  await choose('播放倍速','1.5')
  await tab.eval(el+'.muted=true')
  await click('循环第 61 段')
  await sleep(1530)
  await check(`!${el}.paused && ${el}.currentTime>=60 && ${el}.currentTime<61 && ${el}.playbackRate===1.5 && document.querySelector('[aria-label=当前字幕]').innerText.includes('临时译文')`)
  await click('隐藏原文听写')
  await fill('本句听写','私人试答')
  await click('核对原句')
  await check("document.body.innerText.includes('临时原句61')")
  await click('本句填空')
  await fill('填写空缺','私人填空')
  await click('核对原句')
  await check("document.body.innerText.includes('原文填入') && document.body.innerText.includes('临时原句61')")
  await check('document.documentElement.scrollWidth<=innerWidth')
  await click('取消循环')
  await tab.eval(el+'.pause();'+el+'.currentTime=60.25')
  await fill('停点笔记','这里值得重听')
  await click('保存当前停点')
  await check("document.body.innerText.includes('已保存停点 00:01:00.250')")
  await click('停止并释放文件')
  await check(`!${el} && !document.body.innerText.includes('临时原句')`)
  // 用另一份空白浏览器配置续学，同时确认停点来自已提交的资料且本地授权和字幕没有随之迁移。
  await tab.close()
  browser.close()
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', join(root,'second'), children)
  tab = await browser.tab(app.base + '/#practice/materials', viewport)
  await click('继续音视频学习')
  await check(`!${el} && !document.body.innerText.includes('临时原句')`)
  await file('本机音视频',name,mime,Buffer.concat([bytes,Buffer.of(1)]))
  await check(`!${el} && document.body.innerText.includes('文件版本不一致')`)
  await file('本机音视频','renamed-'+name,mime,bytes)
  await check(`Math.abs(${el}.currentTime-60.25)<0.015`)
  await check(auto+'.checked===false')
  await check("document.body.innerText.includes('按时间回看笔记 · 1')")
  await click('设为起点')
  await tab.eval(el+'.currentTime=62')
  await click('设为终点')
  await check("document.body.innerText.includes('00:01:00.250 – 00:01:02.000')")
  await file('原文字幕','private.srt','text/plain',captions)
  await fill('查找字幕','#61')
  await tab.eval(el+'.muted=true')
  await click('播放第 61 段')
  await check(`${el}.paused && Math.abs(${el}.currentTime-61)<0.02`)
  await check("!document.body.innerText.includes('已到章末')")
  await click('从片段制卡')
  await fill('资料卡问题','关键问题')
  await fill('资料卡答案','自主复述')
  await click('保存卡片与出处')
  await check("document.body.innerText.includes('已保存问答卡和引用位置')")
  const result=await app.api('GET','/api/practice/materials')
  assert.doesNotMatch(result.text,/未确认候选|临时原句|临时译文|私人试答|私人填空|private-course|private.srt|renamed-|blob:/)
  const item=result.json.items[0]
  assert.equal(item.value.progress.point.at_ms,60250)
  assert.equal(item.value.progress.state,'reading')
  assert.equal(item.value.progress.point.note,'这里值得重听')
  const clip=item.history.find(r=>r.citation).citation.clip
  assert.deepEqual([clip.cue,clip.start_ms,clip.end_ms,clip.version],[61,60000,61000,item.value.progress.point.version])
  assert.equal(clip.chapter,'chapter-0')
  assert.equal(clip.track.length,64)
  await tab.eval("document.querySelector('a[href^=\"#practice/cards:\"]').click()")
  await click('查看背面')
  await click('查看资料出处')
  await click('回放引用片段')
  await file('本机音视频',name,mime,bytes)
  await check(`Math.abs(${el}.currentTime-60)<0.015`)
  await file('原文字幕','private.srt','text/plain',captions+'_CHANGED')
  await check("document.body.innerText.includes('字幕版本或时间已变化')")
  await file('原文字幕','private.srt','text/plain',captions)
  await check("document.body.innerText.includes('临时原句61') && !document.querySelector('[aria-label=查找字幕]')")
  await tab.eval(el+'.currentTime=40')
  await check(`Math.abs(${el}.currentTime-60)<0.015`)
  await tab.eval(el+".dispatchEvent(new Event('error'))")
  await check(`!${el} && document.body.innerText.includes('读取权限已失效')`)
  assert.ok((await app.api('GET','/api/practice/materials')).json.items[0].history.length===item.history.length)
  // 回到目录解除带有停点的引用。授权失效不能妨碍管理个人记录，删除引用也不能级联清除停点。
  await tab.eval("location.hash='#practice/materials'")
  await check("[...document.querySelectorAll('summary')].some(el=>{if(!el.innerText.includes('卡片引用'))return false;el.parentElement.open=true;return true})")
  await click('解除卡片引用')
  await check("!document.body.innerText.includes('解除卡片引用')")
  const after=(await app.api('GET','/api/practice/materials')).json.items[0]
  assert.equal(after.citations?.length || 0,0)
  assert.deepEqual(after.value.progress,item.value.progress)
  // 从第 61 句发布，换到邻句时不应该列出该题。首练见过答案，正式提交只能形成需要复测的成绩。
  await click('继续音视频学习')
  await file('本机音视频',name,mime,bytes)
  await file('原文字幕','private.srt','text/plain',captions)
  await fill('查找字幕','#61')
  await tab.eval(el+'.muted=true')
  await click('播放第 61 段')
  await click('片段自测')
  await click('为片段出题')
  await check("!document.body.innerText.includes('导师出题数量')")
  await click('手写一道数据变式')
  for (const [name,text] of Object.entries({prompt:'如何复述选中片段',key:'手写参考答案',hint:'独立提示',reason:'课程依据'})) {
    await tab.eval(`document.querySelector('form [name="${name}"]').focus()`)
    await tab.type(text)
  }
  await click('确认发布变式')
  await check("document.body.innerText.includes('已发布 1 道片段题')")
  const report=await app.api('GET','/api/practice/training')
  const question=report.json.catalog.find(q=>q.prompt==='如何复述选中片段')
  assert.deepEqual(question.variation.reading,{clip})
  assert.doesNotMatch(report.text,/临时原句|私人试答|private-course|private.srt/)
  await tab.key('Escape')
  await fill('查找字幕','#62')
  await click('播放第 62 段')
  await click('片段自测')
  await check("document.body.innerText.includes('当前范围还没有题')")
  await tab.key('Escape')
  // 原生连续播放到同一边界后，通过章末入口选择先前发布的片段题。
  await tab.eval(el+'.currentTime=60;'+el+'.play()')
  await check(`${el}.paused && document.body.innerText.includes('已到章末 · 复述练习')`)
  await click('本章自测')
  await check(`!!document.querySelector('[aria-label="选择自测题 如何复述选中片段"]')`)
  await tab.eval(`document.querySelector('[aria-label="选择自测题 如何复述选中片段"]').click()`)
  await click('开始片段自测 · 1 题')
  await check(`location.hash.startsWith('#practice/paper:') && !${el} && !!document.querySelector('[aria-label=我的回答]')`)
  await fill('我的回答','本人第一次回答')
  await click('基本掌握')
  await click('提交回答')
  await check("document.body.innerText.includes('需独立复测') && document.body.innerText.includes('00:01:00.000')")
  await tab.reload(1000)
  await check("document.body.innerText.includes('需独立复测') && document.body.innerText.includes('本人第一次回答')")
  assert.deepEqual((await app.api('GET','/api/practice/materials')).json.items[0].value.progress,item.value.progress)
  console.log('通过'+(desktop?'桌面视频':'手机音频')+'目录核对、章末自测、字幕跳播、循环、双语对照、听写、停点、片段制卡、版本复核、授权失效、按区间组卷与自测')
  browser.close()
}

/** verifyTranslation 接收一次性实例、标签页、播放器选择器与表单操作，返回异步验证结果。只连接回环替身，越权、错位、持久化或撤权失效时抛错。 */
async function verifyTranslation({app,tab,el,click,fill,choose,check}) {
  const requests=[]
  let hold=false
  /** respond 接收本机模型请求与响应，按临时序号生成固定译文，无业务返回值。撤权用例保持响应未完成，测试结束后统一销毁。 */
  async function respond(req,res) {
    let raw=''
    for await (const chunk of req) raw+=chunk
    const body=JSON.parse(raw)
    requests.push(body)
    if (hold) return
    const lines=JSON.parse(body.messages[1].content).map(({index})=>({index,text:'候选翻译'+index}))
    res.setHeader('content-type','application/json')
    res.end(JSON.stringify({choices:[{finish_reason:'stop',message:{content:JSON.stringify({lines})}}],usage:{prompt_tokens:72,completion_tokens:35}}))
  }
  const model=createServer(respond)
  try {
    const saved=(await app.api('GET','/api/practice/materials')).json.items
    await tab.eval(el+'.currentTime=60.5')
    await check("document.querySelector('[aria-label=当前字幕]').innerText.includes('临时译文')")
    // 无模型配置也能手动校对，关闭显示开关后恢复已导入的时间对照轨。
    await click('翻译与校对')
    await click('手动填写译文')
    await fill('译文 61','本人手译')
    await click('应用到本次播放')
    const caption="document.querySelector('[aria-label=当前字幕]').innerText"
    await check(caption+".includes('本人手译')")
    await tab.eval("document.querySelector('[aria-label=显示已校对译文]').click()")
    await check(caption+".includes('临时译文')")
    await new Promise(resolve=>model.listen(0,'127.0.0.1',resolve))
    const cfg={provider:'openai',model:'caption-double',api_key:'local-test',base_url:'http://127.0.0.1:'+model.address().port+'/v1'}
    assert.equal((await app.api('PUT','/api/ai/settings',cfg)).status,200)
    await click('翻译与校对')
    await fill('翻译结束段号','63')
    await fill('翻译选文 61','准许发出的文字')
    await tab.eval(`document.querySelector('[aria-label="翻译第 62 段"]').click()`)
    await choose('翻译目标语言','en')
    await click('预览翻译请求')
    await check("document.body.innerText.includes('caption-double') && document.body.innerText.includes('英语')")
    assert.equal(requests.length,0)
    await check("[...document.querySelectorAll('button')].some(b=>b.innerText==='确认发送并翻译' && b.disabled)")
    await click('撤销预览')
    await click('预览翻译请求')
    await check("!!document.querySelector('[aria-label=授权本次字幕翻译]')")
    await tab.eval("document.querySelector('[aria-label=授权本次字幕翻译]').click()")
    await click('确认发送并翻译')
    await check(`document.querySelector('[aria-label="译文 63"]')?.value==='候选翻译2'`)
    assert.equal(requests.length,1)
    assert.deepEqual(JSON.parse(requests[0].messages[1].content),[{index:1,text:'准许发出的文字'},{index:2,text:'临时原句63'}])
    assert.doesNotMatch(JSON.stringify(requests),/private|临时原句61|未确认候选|临时译文|本人手译|本地课程|[a-f0-9]{64}/)
    await fill('译文 61','我校对的译文')
    await click('应用到本次播放')
    await check(caption+".includes('我校对的译文')")
    await tab.eval(el+'.currentTime=61.5')
    await check(caption+".includes('临时译文')")
    await tab.eval(el+'.currentTime=62.5')
    await check(caption+".includes('候选翻译2')")
    await check('document.documentElement.scrollWidth<=innerWidth')
    // 模型已接收请求后立即停止。在途请求不能覆盖旧校对，停止也不能让页面自动切换模型再次调用。
    hold=true
    await click('翻译与校对')
    await click('预览翻译请求')
    await check("!!document.querySelector('[aria-label=授权本次字幕翻译]')")
    await tab.eval("document.querySelector('[aria-label=授权本次字幕翻译]').click()")
    await click('确认发送并翻译')
    for (let n=0;n<30 && requests.length<2;n++) await sleep(80)
    assert.equal(requests.length,2)
    await click('停止翻译')
    await click('取消翻译')
    await check(caption+".includes('候选翻译2')")
    await click('清除原文字幕')
    await check("!document.body.innerText.includes('候选翻译') && !document.body.innerText.includes('已校对')")
    const ledger=await app.api('GET','/api/practice/tutor')
    assert.doesNotMatch(ledger.text,/候选翻译|准许发出|临时原句|我校对|本人手译/)
    assert.equal(ledger.json.calls.length,2)
    assert.ok(ledger.json.calls.every(c=>c.purpose==='caption_translation' && !c.running))
    assert.deepEqual((await app.api('GET','/api/practice/materials')).json.items,saved)
    assert.equal(requests.length,2)
    console.log('通过字幕手填、选段脱敏、预览撤回、翻译校对、原轨回退、停止调用和隐私隔离')
  } finally {
    model.close()
    model.closeAllConnections()
  }
}

try { await verify() }
finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, {recursive:true,force:true,maxRetries:3})
}

/** verifySpeech 接收一次性工作台与浏览器操作，异步核对音轨裁切、按次授权、校时与本地重载。任何外发越界或未授权写入均抛错。 */
async function verifySpeech({app,tab,el,click,fill,choose,check,file,desktop}) {
  const requests=[]
  let hold=false
  /** respond 接收模拟语音请求并捕获实际表单，返回两条相对时间字幕。保持连接时由停止请求或测试退出回收。 */
  async function respond(req,res) {
    const chunks=[]
    for await (const chunk of req) chunks.push(chunk)
    const body=Buffer.concat(chunks)
    const form=await new Response(body,{headers:{'Content-Type':req.headers['content-type']}}).formData()
    requests.push({body,form,path:req.url})
    if (hold) return
    res.setHeader('Content-Type','application/json')
    res.end(JSON.stringify({segments:[{start:0,end:0.9,text:'模拟第一段'},{start:1,end:1.8,text:'模拟第二段'}]}))
  }
  const service=createServer(respond)
  try {
    const saved=(await app.api('GET','/api/practice/materials')).json.items
    await new Promise(resolve=>service.listen(0,'127.0.0.1',resolve))
    const cfg={provider:'openai',model:'not-used',api_key:'local-test',base_url:'http://127.0.0.1:1/v1',
      asr_model:'speech-double',asr_base_url:'http://127.0.0.1:'+service.address().port+'/v1'}
    assert.equal((await app.api('PUT','/api/ai/settings',cfg)).status,200)
    assert.equal((await app.api('POST','/api/practice/tutor?speech=1',{action:'run'})).status,403)
    await tab.eval(el+'.currentTime=60.5')
    await check("document.querySelector('[aria-label=当前字幕]').innerText.includes('临时译文')")
    await click('选段转写')
    await fill('转写开始毫秒','60000')
    await fill('转写结束毫秒','62000')
    await click('提取试听片段')
    await check("document.querySelector('[aria-label=试听转写选段]')?.duration===2")
    await choose('转写语言','zh')
    await click('预览转写请求')
    await check("document.body.innerText.includes('speech-double')")
    await check("[...document.querySelectorAll('button')].some(b=>b.innerText==='确认发送并转写' && b.disabled)")
    await click('撤销转写预览')
    assert.equal(requests.length,0)
    /** send 无参数，完成一次新的预览与勾选，异步点击确认。授权步骤缺失或超时抛错。 */
    async function send() {
      await click('预览转写请求')
      await check("!!document.querySelector('[aria-label=授权本次语音转写]')")
      await tab.eval("document.querySelector('[aria-label=授权本次语音转写]').click()")
      await click('确认发送并转写')
    }
    await send()
    await check(`document.querySelector('[aria-label="转写正文 1"]')?.value==='模拟第一段'`)
    assert.equal(requests.length,1)
    const {body,form,path}=requests[0]
    assert.equal(path,'/v1/audio/transcriptions')
    assert.deepEqual([...form.keys()],['model','response_format','timestamp_granularities[]','language','file'])
    assert.equal(form.get('language'),'zh')
    assert.equal(form.get('model'),'speech-double')
    assert.equal(form.get('file').name,'clip.wav')
    assert.doesNotMatch(body.toString(),/private|临时原句|未确认候选|临时译文|本地课程|[a-f0-9]{64}/)
    const wav=Buffer.from(await form.get('file').arrayBuffer())
    assert.equal(wav.length,64044)
    assert.equal(wav.readUInt32LE(24),16000)
    assert.equal(wav.readUInt16LE(22),1)
    // 有损音频在电平切换处会出现编码残差，取内部一秒做检查。无损样本应从头到尾为静音。
    assert.ok(wav.subarray(desktop?16044:44,desktop?48044:64044).every(b=>b===0))
    await fill('字幕结束 2','63000')
    await check("!document.querySelector('a[download$=\".vtt\"]')")
    await fill('字幕结束 2','61980')
    await fill('转写正文 1','我核对的字幕')
    await check("!!document.querySelector('a[download$=\".vtt\"]')")
    const text=await tab.eval("fetch(document.querySelector('a[download$=\".vtt\"]').href).then(r=>r.text())")
    assert.equal(text,'WEBVTT\n\n00:01:00.000 --> 00:01:00.900\n我核对的字幕\n\n00:01:01.000 --> 00:01:01.980\n模拟第二段\n\n')
    // 保留第一段后只提供下一段的本机范围，必须重新试听、预览和授权。下载的轨道按原件时间累积。
    await click('保留并选下一段')
    await check("document.querySelector('[aria-label=转写开始毫秒]').value==='62000'")
    assert.equal(requests.length,1)
    await click('提取试听片段')
    await send()
    await check("!![...document.links].find(a=>a.innerText==='下载合并字幕')")
    const combined=await tab.eval("fetch([...document.links].find(a=>a.innerText==='下载合并字幕').href).then(r=>r.text())")
    assert.equal(combined,text+'00:01:02.000 --> 00:01:02.900\n模拟第一段\n\n00:01:03.000 --> 00:01:03.800\n模拟第二段\n\n')
    assert.equal(requests.length,2)
    await click('确认替换原文字幕')
    const current="document.querySelector('[aria-label=当前字幕]').innerText"
    await check(current+".includes('我核对的字幕') && !"+current+".includes('临时译文')")
    await click('清除原文字幕')
    await file('原文字幕','verified.vtt','text/vtt',combined)
    await check(current+".includes('我核对的字幕')")
    await check('document.documentElement.scrollWidth<=innerWidth')
    hold=true
    await click('选段转写')
    await click('提取试听片段')
    await send()
    for (let n=0; n<30 && requests.length<3; n++) await sleep(80)
    assert.equal(requests.length,3)
    await click('停止转写')
    await click('取消转写')
    await check(current+".includes('我核对的字幕')")
    const ledger=await app.api('GET','/api/practice/tutor')
    assert.doesNotMatch(ledger.text,/模拟第一段|模拟第二段|我核对|private-course/)
    assert.equal(ledger.json.calls.length,3)
    assert.ok(ledger.json.calls.every(c=>c.purpose==='speech' && !c.running && !c.reserved))
    assert.deepEqual((await app.api('GET','/api/practice/materials')).json.items,saved)
    console.log('通过转写试听、授权撤回、音轨隔离、绝对校时、导出重载、停止和本机流水验证')
  } finally {
    service.close()
    service.closeAllConnections()
  }
}
