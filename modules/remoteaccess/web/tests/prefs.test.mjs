/** 远程访问偏好合并、一键直连决策与快捷命令模板渲染纯函数单测。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import {
  extractTemplatePlaceholders,
  mergeDesktopPrefs,
  mergeTerminalPrefs,
  renderCommandTemplate,
  shouldOneClickConnect,
} from '../src/prefs.ts'

test('单档案终端偏好覆盖全局偏好并过滤越界或非法字段', () => {
  const global = {
    fontFamily: 'Menlo',
    fontSize: 13,
    lineHeight: 1.25,
    theme: 'dark',
    cursorStyle: 'block',
    copyOnSelect: true,
    rightClickPaste: false,
    scrollback: 5000,
    defaultTmux: false,
  }
  const merged = mergeTerminalPrefs(global, {
    theme: 'nord',
    fontSize: 16,
    copyOnSelect: false,
    scrollback: 999999, // 超上限应忽略
    cursorStyle: 'invalid', // 非法枚举应忽略
  })
  assert.equal(merged.theme, 'nord')
  assert.equal(merged.fontSize, 16)
  assert.equal(merged.copyOnSelect, false)
  assert.equal(merged.scrollback, 5000)
  assert.equal(merged.cursorStyle, 'block')
  assert.equal(merged.fontFamily, 'Menlo')
})

test('单档案桌面偏好覆盖全局偏好并保留未指定字段', () => {
  const global = {
    quality: 'balanced',
    scaleMode: 'fit',
    soundEnabled: true,
    clipboardMode: 'manual',
    defaultOpenMode: 'embedded',
    touchMode: 'direct',
  }
  const merged = mergeDesktopPrefs(global, {
    quality: 'hd',
    scaleMode: 'original',
    soundEnabled: false,
    clipboardMode: 'bogus',
  })
  assert.equal(merged.quality, 'hd')
  assert.equal(merged.scaleMode, 'original')
  assert.equal(merged.soundEnabled, false)
  assert.equal(merged.clipboardMode, 'manual')
  assert.equal(merged.touchMode, 'direct')
})

test('一键直连仅在后端确认可直连、无缺失字段且未强制弹窗时生效', () => {
  const ready = {
    prepare_id: 'p1',
    can_one_click_connect: true,
    required_fields: [],
  }
  assert.equal(shouldOneClickConnect(ready, false), true)
  assert.equal(shouldOneClickConnect(ready, true), false)
  assert.equal(shouldOneClickConnect({ ...ready, required_fields: ['password'] }, false), false)
  assert.equal(shouldOneClickConnect({ ...ready, can_one_click_connect: false }, false), false)
  assert.equal(shouldOneClickConnect(null, false), false)
})

test('快捷命令占位符渲染优先使用用户输入并回退默认值', () => {
  const placeholders = [
    { key: 'service', label: '服务名', default_value: 'nginx' },
    { key: 'lines', label: '行数', default_value: '100' },
  ]
  const rendered = renderCommandTemplate('journalctl -u {{service}} -n {{lines}} -f', placeholders, {
    service: 'dashbord',
  })
  assert.equal(rendered, 'journalctl -u dashbord -n 100 -f')
})

test('自动提取命令模板占位符并识别敏感参数且保留已有配置', () => {
  const extracted = extractTemplatePlaceholders(
    'curl -H "Authorization: Bearer {{api_token}}" https://{{host}}/v1?k={{api_token}}',
    [{ key: 'host', label: '目标主机', secret: false, default_value: 'localhost' }],
  )
  assert.equal(extracted.length, 2)
  assert.equal(extracted[0].key, 'api_token')
  assert.equal(extracted[0].secret, true)
  assert.equal(extracted[1].key, 'host')
  assert.equal(extracted[1].label, '目标主机')
  assert.equal(extracted[1].default_value, 'localhost')
})

test('新增终端保活与桌面协议/分辨率/全屏偏好正确合并与边界校验', () => {
  const term = mergeTerminalPrefs(
    { keepaliveSeconds: 25 },
    { keepaliveSeconds: 60 },
  )
  assert.equal(term.keepaliveSeconds, 60)
  const termInvalid = mergeTerminalPrefs(
    { keepaliveSeconds: 25 },
    { keepaliveSeconds: 999 },
  )
  assert.equal(termInvalid.keepaliveSeconds, 25)

  const desk = mergeDesktopPrefs(
    { defaultProtocol: 'auto', resolution: 'auto', defaultFullscreen: false },
    { defaultProtocol: 'rdp', resolution: '1920x1080', defaultFullscreen: true },
  )
  assert.equal(desk.defaultProtocol, 'rdp')
  assert.equal(desk.resolution, '1920x1080')
  assert.equal(desk.defaultFullscreen, true)
})
