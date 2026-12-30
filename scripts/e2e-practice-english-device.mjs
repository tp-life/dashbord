#!/usr/bin/env node
// 临时浏览器以空白画布和可撤回的语音目录测试英语输入，不读取用户相册，不启动真实摄像头、朗读服务或录音。
// 可选 --asr 使用 macOS 的 say、ffmpeg 与安装 pocketsphinx 的 PRACTICE_PYTHON，浏览器只接入合成文件。
import { execFileSync } from 'node:child_process'
import { createServer } from 'node:http'
import assert from 'node:assert/strict'
import { mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-english-'))
const children = []

/** fixture 无参数，返回一次性合成语音 WAV 的 Base64 字符串。系统发音或转换失败直接退出，绝不切换到物理设备。 */
function fixture() {
  const source = join(root, 'sample.aiff')
  const wav = join(root, 'sample.wav')
  execFileSync('say', ['-v', 'Samantha', '-r', '145', '-o', source, 'One two three four five. [[slnc 550]] Go forward ten meters.'])
  execFileSync('ffmpeg', ['-loglevel','error','-i',source,'-ar','48000','-ac','1','-af','apad=pad_dur=1','-c:a','pcm_s16le',wav])
  return readFileSync(wav).toString('base64')
}

/** recognize 接收转写请求 body（Buffer），返回本机模型识别出的单词及相对秒数。格式错误、识别失败或超时均终止测试。 */
function recognize(body) {
  const start = body.indexOf('RIFF')
  assert.ok(start > 0 && body.subarray(0, start).includes('filename="clip.wav"'))
  const wave = body.subarray(start)
  assert.equal(wave.readUInt16LE(22), 1)
  assert.equal(wave.readUInt32LE(24), 16000)
  assert.equal(wave.readUInt16LE(34), 16)
  const pcm = wave.subarray(44, 44 + wave.readUInt32LE(40))
  assert.ok(pcm.some(v => v !== 0), '录音只有静音，不能作为识别证据')
  // 解码对象是浏览器录制后实际上传的采样。识别器每秒一百帧，结束帧包含在内，需转为播放器的半开区间。
  const script = `
import json, sys
from pocketsphinx import Decoder
decoder = Decoder(samprate=16000, frate=100)
decoder.start_utt()
decoder.process_raw(sys.stdin.buffer.read(), False, True)
decoder.end_utt()
print(json.dumps([dict(text=s.word, start=s.start_frame/100, end=(s.end_frame+1)/100)
                  for s in decoder.seg() if s.word.isalpha()]))
`
  return JSON.parse(execFileSync(process.env.PRACTICE_PYTHON || 'python3', ['-c', script], {input:pcm, timeout:15000, encoding:'utf8'}))
}

/** verifySpeech 接收临时实例、标签及页面动作，返回异步联验任务。授权、时间或草稿隔离异常抛错。 */
async function verifySpeech(app, tab, click, check) {
  let calls = 0
  let segments = []
  let failure
  /** receive 接收本机 HTTP 请求和响应对象，异步返回识别结果。失败时只向应用报告服务异常，测试端保留原因。 */
  async function receive(req, res) {
    calls++
    try {
      const chunks = []
      for await (const part of req) chunks.push(part)
      segments = recognize(Buffer.concat(chunks))
      res.setHeader('Content-Type', 'application/json')
      res.end(JSON.stringify({segments}))
    } catch (error) {
      failure = error
      res.writeHead(500).end()
    }
  }
  const service = createServer(receive)
  try {
    await new Promise(resolve => service.listen(0, '127.0.0.1', resolve))
    const config = {provider:'openai', model:'unused', api_key:'local', base_url:'http://127.0.0.1:1/v1',
      asr_model:'pocketsphinx', asr_base_url:'http://127.0.0.1:' + service.address().port + '/v1'}
    assert.equal((await app.api('PUT','/api/ai/settings',config)).status, 200)
    // 无头浏览器可能将文件麦克风替换成静音，直接接入本机合成流。只替换输入，采集、编解码和上传仍走产品实现。
    await tab.eval(`(()=>{
      const bytes=Uint8Array.from(atob('${fixture()}'), c=>c.charCodeAt(0))
      /** getUserMedia 无需设备参数，只返回一次性合成流。解码失败时拒绝申请，绝不请求系统权限。 */
      navigator.mediaDevices.getUserMedia=async ()=>{
        const context=new AudioContext()
        const input=context.createBufferSource()
        // 解码会转移缓冲区所有权，每次授权都要提供独立副本，才能覆盖中断后的重录。
        input.buffer=await context.decodeAudioData(bytes.slice().buffer)
        const output=context.createMediaStreamDestination()
        input.connect(output)
        await context.resume()
        input.start(context.currentTime+0.15)
        window.inputTrack=output.stream.getAudioTracks()[0]
        window.finishFixture=()=>context.close()
        return output.stream
      }
    })()`)
    await click('开始本轮录音')
    await check("document.body.innerText.includes('正在录音')")
    // 系统撤权后常先发静音事件，检查旧音轨已停止、未生成可发送的半段录音，并可由本人重新发起采集。
    await tab.eval("window.inputTrack.dispatchEvent(new Event('mute'))")
    await check("window.inputTrack.readyState==='ended' && document.body.innerText.includes('录音中断') && !document.querySelector('[aria-label=试听本轮录音]')")
    await tab.eval('window.finishFixture()')
    await click('开始本轮录音')
    await check("document.body.innerText.includes('正在录音')")
    await sleep(4600)
    await click('停止并试听')
    const audio = "document.querySelector('[aria-label=试听本轮录音]')"
    await check(audio + '?.duration>4')
    await tab.eval('window.finishFixture()')
    await tab.eval('fetch(' + audio + '.src).then(r=>r.arrayBuffer()).then(b=>{window.original=new Uint8Array(b,44)})')
    await click('预览转写请求')
    await check("document.body.innerText.includes('pocketsphinx')")
    const consent = "document.querySelector('[aria-label=授权本次语音转写]')"
    await tab.eval(consent + ".click(); window.dispatchEvent(new Event('pagehide'))")
    await check('!' + consent)
    await click('预览转写请求')
    await check(consent + '?.checked===false')
    assert.equal(calls, 0)
    await tab.eval(consent + '.click()')
    await click('确认发送并转写')
    await check("!!document.querySelector('[aria-label=校对英语转写]')")
    assert.ok(segments.length > 1 && segments.some(s => /^(one|two|three|four|five|go|forward|ten|meters)$/.test(s.text)))
    assert.equal(await tab.eval("document.querySelector('[aria-label=校对英语转写]').value"), segments.map(s=>s.text).join('\n'))
    assert.equal(await tab.eval("document.querySelector('[aria-label=英语作答]').value"), '')
    await tab.eval(`(()=>{
      const rate=document.querySelector('[aria-label=回听速度]')
      rate.value='0.8'
      rate.dispatchEvent(new Event('change',{bubbles:true}))
    })()`)
    // 逐一核对识别器给出的每一段，确保裁切后的时长与语速独立，且未再次调用服务。
    for (const [i, line] of segments.entries()) {
      await tab.eval("document.querySelectorAll('[aria-label=分段核听] button')[" + (i + 1) + "].click()")
      // 单靠时长无法区分两个等长的词，必须逐字节核对播放器里实际选中的采样。
      const start = Math.round(line.start * 1000) * 32
      const length = Math.round((line.end - line.start) * 1000) * 32
      await check('Math.abs(' + audio + '.duration-' + (line.end - line.start) + ')<0.001 && ' + audio + '.playbackRate===0.8')
      await check(`fetch(${audio}.src).then(r=>r.arrayBuffer()).then(b=>b.byteLength===44+${length}
        && new Uint8Array(b,44).every((v,j)=>v===window.original[j+${start}]))`)
    }
    await tab.eval(audio + '.play()')
    await check(audio + '.ended')
    await tab.eval("window.typeText('校对英语转写','One two three.')")
    await click('采用校对文字')
    await check("!document.querySelector('[aria-label=分段核听]') && document.querySelector('[aria-label=英语作答]').value==='One two three.' && " + audio + '.duration>4')
    await click('清除录音与转写草稿')
    await check('!' + audio)
    assert.equal(calls, 1)
    console.log('通过本机合成、音轨中断、预览撤销、离线识别、慢速分段回听和校对采用，共', segments.length, '段')
  } finally {
    service.closeAllConnections()
    service.close()
    if (failure) throw failure
  }
}

/** verify 无参数，返回移动视口下的验收任务。输入丢失、权限变化后继续朗读或使用外部语音时抛出错误。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const asr = process.argv.includes('--asr')
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children, asr ? [
    '--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream', '--autoplay-policy=no-user-gesture-required'
  ] : [])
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
  // 每句重复两次，第二句结束后保留原有选词。切换文本或关掉控件后，即使旧语音迟到也不得续播。
  await tab.eval("window.typeText('英文文章','A reusable cache stores data. Check each update.')")
  await click('reusable')
  await click('逐句精听')
  await check("document.querySelector('[aria-label=本机英语语音]')?.options.length===1")
  await tab.eval(`(()=>{
    for (const [label,value] of [['重复次数','2'],['朗读间隔','0']]) {
      const el=document.querySelector('[aria-label='+label+']')
      el.value=value
      el.dispatchEvent(new Event('change',{bubbles:true}))
    }
    window.typeText('核对原句','A reusable cache stores copies.')
  })()`)
  await click('从本句连续精听')
  for (let i = 0; i < 4; i++) {
    await check('window.spoken.length===' + (i + 1))
    assert.equal(await tab.eval('window.spoken.at(-1).text'), i < 2 ? 'A reusable cache stores copies.' : 'Check each update.')
    await tab.eval('window.spoken.at(-1).onend()')
  }
  await check("document.querySelector('[aria-label=核对原句]').value==='A reusable cache stores copies.' && !!document.querySelector('[aria-label=语境释义]').value")
  await click('从本句连续精听')
  await click('关闭精听')
  await tab.eval('window.spoken.at(-1).onend()')
  await sleep(100)
  await check('window.stops===1 && window.spoken.length===5')
  await tab.eval("window.stops=0;window.spoken=[];window.typeText('核对原句','A reusable cache stores data.')")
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
  if (asr) {
    await click('返回生词本')
    await click('跟读')
    await verifySpeech(app, tab, click, check)
  }
  browser.close()
  console.log('通过照片移除、解码失败、手录保留、本机逐句精听、目录撤权、重复停止及键盘听写')
}

try { await verify() }
finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, {recursive:true, force:true, maxRetries:3})
}
