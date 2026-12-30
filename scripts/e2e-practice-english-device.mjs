#!/usr/bin/env node
// 临时浏览器以空白画布和可撤回的语音目录测试英语输入，不读取用户相册，不启动真实摄像头、朗读服务或录音。
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-english-'))
const children = []

/** verify 无参数，返回移动视口下的验收任务。输入丢失、权限变化后继续朗读或使用外部语音时抛出错误。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  const tab = await browser.tab(app.base + '/#practice/english', {width:390, height:844, wait:1200})
  /** check 接收浏览器条件 expr（string），返回等待任务。超时仅显示一次性页面的末尾提示。 */
  async function check(expr) {
    assert.ok(await tab.until(expr, 9000), expr + '\n' + await tab.eval('document.body.innerText.slice(-500)'))
  }
  /** click 接收按钮名 label（string），等待按钮可见后点击，无业务返回值。按钮不存在或不可用时超时。 */
  async function click(label) {
    await check(`[...document.querySelectorAll('button')].some(b=>{if(!b.getClientRects().length||b.disabled||b.innerText.trim()!==${JSON.stringify(label)})return false;b.click();return true})`)
  }
  await check("!!document.querySelector('[aria-label=拍照对照]')")
  // 只在当前标签替换语音目录和播报对象。主动调用结束回调模拟系统在取消后仍发出迟到事件。
  await tab.eval(`(()=>{
    window.voices=[{voiceURI:'network',lang:'en-US',name:'网络',localService:false},{voiceURI:'local',lang:'en-US',name:'本机',localService:true}]
    window.spoken=[]
    window.stops=0
    const synth = new EventTarget()
    synth.getVoices=()=>window.voices
    synth.speak=u=>window.spoken.push(u)
    synth.cancel=()=>window.stops++
    Object.defineProperty(window,'speechSynthesis',{value:synth,configurable:true})
    window.SpeechSynthesisUtterance=class {constructor(text){this.text=text}}
    const input=document.querySelector('[aria-label=拍照对照]')
    input.closest('details').open=true
    window.choosePicture=async valid=>{
      const data=new DataTransfer()
      const blob=valid?await new Promise(resolve=>document.createElement('canvas').toBlob(resolve)):new Blob(['invalid'])
      data.items.add(new File([blob],'page.png',{type:'image/png'}))
      input.files=data.files
      input.dispatchEvent(new Event('change',{bubbles:true}))
    }
    window.typeText=(label,value)=>{
      const el=document.querySelector('[aria-label="'+label+'"]')
      Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el),'value').set.call(el,value)
      el.dispatchEvent(new Event('input',{bubbles:true}))
    }
  })()`)
  await tab.eval("window.typeText('英文文章','A reusable cache stores data.')")
  await tab.eval("window.typeText('文章出处','我的手录')")
  await tab.eval('window.choosePicture(true)')
  await check("document.querySelector('img[alt=本机对照原图]')?.naturalWidth>0")
  await click('移除照片')
  await check("!document.querySelector('img[alt=本机对照原图]')")
  await tab.eval('window.choosePicture(false)')
  await check("document.body.innerText.includes('浏览器无法打开')")
  await check("document.querySelector('[aria-label=英文文章]').value==='A reusable cache stores data.' && document.querySelector('[aria-label=文章出处]').value==='我的手录'")
  await click('reusable')
  await click('保存到生词本')
  await check("document.body.innerText.includes('已保存到生词本')")
  await click('听写')
  await check("document.querySelector('[aria-label=本机英语语音]')?.options.length===1")
  await tab.eval("(()=>{const el=document.querySelector('[aria-label=重复次数]');el.value='3';el.dispatchEvent(new Event('change',{bubbles:true}))})()")
  await click('本机朗读')
  await check("window.spoken.length===1 && window.spoken[0].voice.voiceURI==='local'")
  await tab.eval("window.voices.pop();window.speechSynthesis.dispatchEvent(new Event('voiceschanged'));window.spoken[0].onend()")
  await check("window.stops===1 && window.spoken.length===1 && document.body.innerText.includes('未找到本地英语语音')")
  await tab.eval("window.typeText('英语作答','A reusable cache stores data.')")
  await click('核对本次作答')
  await check("document.body.innerText.includes('保存本次练习')")
  browser.close()
  console.log('通过照片移除、解码失败、手录保留、仅本机语音、目录撤权、重复停止及键盘听写')
}

try { await verify() }
finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, {recursive:true, force:true, maxRetries:3})
}
