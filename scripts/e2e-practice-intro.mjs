/** 临时工作台验收使用说明、实验源码高亮与英语播放。仅在显式指定运行库和权重时导入本机测试副本。 */
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-intro-'))
const children = []
const model_dir = process.env.DASHBORD_NEUTTS_TEST_MODEL
const runtime_path = process.env.DASHBORD_NEUTTS_TEST_RUNTIME

/** prepare 接收临时实例 app（对象），返回 Promise<void>。只在临时目录进行离线导入，权限拒绝或等待超时则抛错。 */
async function prepare(app) {
  const result = await app.api('POST', '/api/local-models/neutts-mini-1/import', {model_dir, runtime_path, enable_after_install: true})
  assert.equal(result.status, 202, result.json.error)
  // 原生运行库加载耗时取决于当前设备。最长等待约三十秒，不轮询生产实例。
  for (let i = 0; i < 100; i++) {
    const st = (await app.api('GET', '/api/local-models/tts/status')).json
    if (st.ready) return
    assert.ok(!st.task?.error, st.task?.error)
    await sleep(300)
  }
  assert.fail('等待本机模型就绪超时')
}

/** observe 接收是否使用真实模型 live（boolean），返回注入浏览器的脚本。没有测试资源时用静音 WAV 验证原生播放，异常交由页面断言处理。 */
function observe(live) {
  return `(() => {
    // 不提供系统语音，确保浏览器缺少英语包时也能使用本机模型。
    Object.defineProperty(window, 'speechSynthesis', { value: undefined, configurable: true })
    window.requests = []
    window.played = []
    const original = window.fetch
    const play = HTMLMediaElement.prototype.play
    /** 记录播放事件，仍由浏览器解码音频。无参数，原样返回播放承诺及错误。 */
    HTMLMediaElement.prototype.play = function() {
      this.addEventListener('playing', () => window.played.push(this), { once: true })
      return play.call(this)
    }
    /** 接收原始地址及请求选项，返回原生响应或临时音频。只有指定的测试接口可被替换，异常原样抛出。 */
    window.fetch = async (url, options) => {
      const path = String(url?.url ?? url)
      if (path.endsWith('/local-models/tts/status') && !${live}) {
        return Response.json({ready:true, voice:'mei', voices:[{id:'mei',language:'zh',name:'Mei'}, {id:'amelia',language:'en',name:'Amelia'}]})
      }
      if (path.endsWith('/local-models/tts/speech')) {
        window.requests.push(JSON.parse(options.body))
        if (!${live}) {
          // 单声道 8 kHz、16 位的静音样本。用真实解码过程检验播放结束和重复，无需依赖声卡。
          const bytes = new Uint8Array(8044)
          const view = new DataView(bytes.buffer)
          for (const [at, word] of [[0,'RIFF'],[8,'WAVEfmt '],[36,'data']]) bytes.set(new TextEncoder().encode(word),at)
          for (const [at, value] of [[4,8036],[16,16],[24,8000],[28,16000],[40,8000]]) view.setUint32(at,value,true)
          for (const [at, value] of [[20,1],[22,1],[32,2],[34,16]]) view.setUint16(at,value,true)
          return new Response(bytes, {headers:{'Content-Type':'audio/wav'}})
        }
      }
      return original.call(window, url, options)
    }
  })()`
}

try {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  const live = !!(model_dir && runtime_path)
  if (live) await prepare(app)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children, ['--autoplay-policy=no-user-gesture-required'])
  const tab = await browser.tab(app.base + '/#practice/today', {width:process.argv.includes('--desktop') ? 1440 : 390, height:844, wait:1200, before:observe(live)})

  /** check 接收条件 expr（string）与超时毫秒数 ms（number），返回 Promise<void>。仅接受明确的真值，超时显示临时页面提示。 */
  async function check(expr, ms=6000) {
    assert.equal(await tab.until(expr,ms),true,expr + '\n' + await tab.eval('document.body.innerText.slice(0,750)'))
  }
  /** click 接收可见按钮标题 label（string），返回点击任务。未找到或按钮持续被禁用时抛出断言错误。 */
  async function click(label) {
    await check(`[...(document.querySelector('[role=dialog]') ?? document).querySelectorAll('button,a')].some(b=>b.getClientRects().length>0 && !b.disabled && b.innerText.trim()===${JSON.stringify(label)} && (b.click(),true))`)
    await sleep(200)
  }
  await check("document.body.innerText.includes('创建首个目标')")
  await check("!document.querySelector('[aria-label=自由学习内容]') && document.body.innerText.includes('5 分钟练习')")
  await check("[...document.querySelectorAll('button')].some(b=>b.innerText.startsWith('更多安排') && (b.click(),true))")
  await check("!!document.querySelector('[aria-label=自由学习内容]')")
  await click('收起更多安排')
  await click('学习使用方法')
  await check("document.querySelector('[role=dialog]')?.innerText.includes('采纳计划')")
  await click('写代码')
  await click('打开编程实验室')
  await check("!!document.querySelector('.ui-code-editor .hljs-keyword')")
  await check(`(() => {
    const word = document.querySelector('.ui-code-editor .hljs-keyword')
    const layer = word.closest('pre')
    return getComputedStyle(word).color !== getComputedStyle(layer).color && layer.textContent.trim() === document.querySelector('[aria-label=实验源码]').value.trim()
  })()`)
  for (const language of ['Python','JavaScript','TypeScript','Java','C++','Rust','SQL','Shell','Go']) {
    await click(language)
    await check(`(() => {
      const field = document.querySelector('[aria-label=实验源码]')
      const layer = field?.parentElement.querySelector('pre')
      return !!layer?.querySelector('[class*=hljs-]') && layer.textContent.trim()===field.value.trim()
    })()`)
  }
  // 混合制表符、长行和标签字面量，验证两轴滚动及转义。覆盖键入时的更新，防止只给初始示例着色。
  await tab.eval("document.querySelector('[aria-label=实验源码]').select()")
  await tab.type('package main\n' + '\t// <img src=x> ' + 'x'.repeat(160) + '\n' + 'var n = 1\n'.repeat(40))
  await tab.eval("const source=document.querySelector('[aria-label=实验源码]'); source.scrollTop=220; source.scrollLeft=85")
  await check(`(() => {
    const layer = source.parentElement.querySelector('pre')
    return layer.scrollTop===220 && layer.scrollLeft===85 && !layer.querySelector('img') && !!layer.querySelector('.hljs-number') && layer.textContent.trim()===source.value.trim()
  })()`)
  await check('document.documentElement.scrollWidth<=innerWidth')
  await click('学习使用方法')
  await check("document.querySelector('[role=dialog]')?.innerText.includes('整数相加')")
  await click('回到当前页试一试')
  await check("source.value.includes('<img src=x>')")
  await tab.eval("location.hash='practice/english'")
  await click('逐句精听')
  await check(`document.querySelector('[aria-label=本机英语语音]')?.selectedOptions[0]?.textContent.includes('NeuTTS')`)
  assert.deepEqual(await tab.eval('window.requests'), [])
  await tab.eval(`for (const [name,value] of [['重复次数','2'],['朗读间隔','0']]) {
    const field = document.querySelector('[aria-label='+name+']')
    field.value=value
    field.dispatchEvent(new Event('change',{bubbles:true}))
  }`)
  await click('从本句连续精听')
  await check('window.played.length>=2', 45000)
  assert.equal(await tab.eval('window.played[0].playbackRate'), 0.85)
  assert.equal(await tab.eval('window.played[0]===window.played[1]'), true)
  assert.equal(await tab.eval('window.requests.length'), 1)
  const [request] = await tab.eval('window.requests')
  assert.equal(request.text, await tab.eval("document.querySelector('[aria-label=核对原句]').value"))
  assert.match(request.voice, /^(amelia|oscar)$/)
  await click('停止朗读')
  await check('window.played[0].paused && window.requests.length===1')
  await check('document.documentElement.scrollWidth<=innerWidth')
  // 生词本单独播词与盲听写共用播放器。切到听写时卸载原播放，不能把原句提前显示出来。
  await click('cache')
  await click('保存到生词本')
  await check("[...document.querySelectorAll('label')].some(el=>el.innerText.includes('单独听') && (el.click(),true))")
  await click('本机朗读')
  await check("window.requests[1]?.text==='cache' && window.played.length===3", 30000)
  await click('听写')
  await check("window.played[2].paused && !document.body.innerText.includes('A cache keeps')")
  await click('本机朗读')
  await check("window.requests[2]?.text===window.requests[0].text && window.played.length===4", 30000)
  await click('停止朗读')
  await check('document.documentElement.scrollWidth<=innerWidth')
  console.log('通过使用说明跳转、九种语言着色、滚动与转义、英语音色筛选、重复播放、停止、单词和盲听写', live ? '本机 NeuTTS' : '静音样本')
  browser.close()
} finally {
  for (const p of children.reverse()) p.kill()
  await sleep(400)
  rmSync(root,{recursive:true,force:true,maxRetries:3})
}
