import { jsonToGo } from './core/jsonToGo.mjs';
import { convertFormat, formatJSON, queryJSONPath } from './core/formats.mjs';
import { base64Decode, base64Encode, decodeJWT, hexDecode, hexEncode, unicodeEscape, unicodeUnescape } from './core/encoding.mjs';
import { explainCron, formatGoLayout, formatInTimezones, parseTimestampAuto } from './core/timeCron.mjs';
import {
  convertCases,
  detectInputKind,
  diffLines,
  generatePassword,
  generateULID,
  generateUUIDv4,
  generateUUIDv7,
  hmacSha256,
  md5,
  shaDigest,
  testRegex,
} from './core/textGen.mjs';

const MAX_RECENT_BYTES = 64 * 1024;

function esc(s) {
  return String(s ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

async function copyText(text, btn) {
  let ok = false;
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      ok = true;
    }
  } catch {
    // fall back below
  }
  if (!ok) {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.setAttribute('readonly', '');
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    try {
      ok = document.execCommand('copy');
    } catch {
      ok = false;
    }
    ta.remove();
  }
  if (btn) {
    const prev = btn.dataset.origLabel || btn.textContent;
    btn.dataset.origLabel = prev;
    btn.textContent = ok ? '已复制' : '复制失败';
    clearTimeout(btn._copyTimer);
    btn._copyTimer = setTimeout(() => {
      btn.textContent = prev;
    }, 1500);
  }
}

function buildTools(helpers) {
  return [
    {
      id: 'json-go',
      title: 'JSON → Go Struct',
      category: '数据转换',
      mount(el, state) {
        const opts = state.prefs['json-go'] || { omitempty: true, pointers: false, yamlTag: false, rootName: 'Payload' };
        el.innerHTML = `
          <div class="dtb-row">
            <input class="dtb-input" data-k="rootName" value="${esc(opts.rootName)}" placeholder="Root Struct 名称" />
            <label><input type="checkbox" data-k="omitempty" ${opts.omitempty ? 'checked' : ''}/> omitempty</label>
            <label><input type="checkbox" data-k="pointers" ${opts.pointers ? 'checked' : ''}/> 指针字段</label>
            <label><input type="checkbox" data-k="yamlTag" ${opts.yamlTag ? 'checked' : ''}/> yaml tag</label>
            <button class="db-btn db-btn-primary" data-act="copy">复制 Go 代码</button>
          </div>
          <div class="dtb-grid">
            <textarea class="dtb-ta" data-role="in" placeholder='粘贴 JSON，如 {"user_id":1,"api_url":"https://..."}'>${esc(state.recent || '{"user_id": 1001, "api_url": "https://api.example.com", "tags": ["go", "backend"], "meta": {"http_status": 200, "note": null}}')}</textarea>
            <textarea class="dtb-ta" data-role="out" readonly></textarea>
          </div>
          <div data-role="err"></div>`;
        const inp = el.querySelector('[data-role=in]');
        const out = el.querySelector('[data-role=out]');
        const err = el.querySelector('[data-role=err]');
        const run = (persist = false) => {
          err.innerHTML = '';
          try {
            out.value = jsonToGo(inp.value, opts);
          } catch (e) {
            err.innerHTML = `<div class="dtb-err">${esc(e.message)}</div>`;
          }
          if (persist) helpers.saveRecent('json-go', inp.value);
        };
        inp.addEventListener('input', () => run(true));
        el.querySelectorAll('[data-k]').forEach((node) => {
          node.addEventListener('change', () => {
            opts[node.dataset.k] = node.type === 'checkbox' ? node.checked : node.value;
            helpers.savePrefs('json-go', opts);
            run(false);
          });
        });
        const copyBtn = el.querySelector('[data-act=copy]');
        copyBtn.addEventListener('click', () => void copyText(out.value, copyBtn));
        run(false);
      },
    },
    {
      id: 'json-fmt',
      title: 'JSON 格式化 / JSONPath',
      category: '数据转换',
      mount(el, state) {
        el.innerHTML = `
          <div class="dtb-row">
            <button class="db-btn db-btn-primary" data-act="fmt">格式化</button>
            <button class="db-btn" data-act="min">压缩</button>
            <button class="db-btn" data-act="sort">按键排序</button>
            <input class="dtb-input" data-role="jp" placeholder="JSONPath，如 $.items[*].name" style="flex:1;min-width:160px"/>
            <button class="db-btn" data-act="query">查询</button>
          </div>
          <div class="dtb-grid">
            <textarea class="dtb-ta" data-role="in">${esc(state.recent || '{"b":1,"a":2,"items":[{"name":"go"},{"name":"rust"}]}')}</textarea>
            <textarea class="dtb-ta" data-role="out" readonly></textarea>
          </div>
          <div data-role="err"></div>`;
        const inp = el.querySelector('[data-role=in]');
        const out = el.querySelector('[data-role=out]');
        const err = el.querySelector('[data-role=err]');
        const jp = el.querySelector('[data-role=jp]');
        const exec = (fn, persist = false) => {
          err.innerHTML = '';
          try {
            out.value = fn();
            if (persist) helpers.saveRecent('json-fmt', inp.value);
          } catch (e) {
            err.innerHTML = `<div class="dtb-err">${esc(e.message)}</div>`;
          }
        };
        el.querySelector('[data-act=fmt]').onclick = () => exec(() => formatJSON(inp.value), true);
        el.querySelector('[data-act=min]').onclick = () => exec(() => formatJSON(inp.value, { minify: true }), true);
        el.querySelector('[data-act=sort]').onclick = () => exec(() => formatJSON(inp.value, { sortKeys: true }), true);
        el.querySelector('[data-act=query]').onclick = () => exec(() => JSON.stringify(queryJSONPath(JSON.parse(inp.value), jp.value), null, 2), true);
        exec(() => formatJSON(inp.value), false);
      },
    },
    {
      id: 'yaml-toml',
      title: 'JSON / YAML / TOML 互转',
      category: '数据转换',
      mount(el, state) {
        el.innerHTML = `
          <div class="dtb-row">
            <select class="dtb-input" data-role="from"><option value="json">JSON</option><option value="yaml">YAML</option><option value="toml">TOML</option></select>
            <span>→</span>
            <select class="dtb-input" data-role="to"><option value="yaml">YAML</option><option value="toml">TOML</option><option value="json">JSON</option></select>
            <button class="db-btn db-btn-primary" data-act="go">转换</button>
          </div>
          <div class="dtb-grid">
            <textarea class="dtb-ta" data-role="in">${esc(state.recent || '{"server":{"host":"127.0.0.1","port":8080},"debug":true}')}</textarea>
            <textarea class="dtb-ta" data-role="out" readonly></textarea>
          </div>
          <div data-role="err"></div>`;
        const inp = el.querySelector('[data-role=in]');
        const out = el.querySelector('[data-role=out]');
        const err = el.querySelector('[data-role=err]');
        const from = el.querySelector('[data-role=from]');
        const to = el.querySelector('[data-role=to]');
        const run = (persist = false) => {
          err.innerHTML = '';
          try {
            out.value = convertFormat(inp.value, from.value, to.value);
            if (persist) helpers.saveRecent('yaml-toml', inp.value);
          } catch (e) {
            err.innerHTML = `<div class="dtb-err">${esc(e.message)}</div>`;
          }
        };
        el.querySelector('[data-act=go]').onclick = () => run(true);
        from.onchange = () => run(false);
        to.onchange = () => run(false);
        run(false);
      },
    },
    {
      id: 'encoding',
      title: 'Base64 / URL / Hex / Unicode',
      category: '编码',
      mount(el, state) {
        el.innerHTML = `
          <div class="dtb-row">
            <select class="dtb-input" data-role="mode">
              <option value="b64">Base64 标准</option>
              <option value="b64url">Base64 URL 安全</option>
              <option value="url">URL 编码</option>
              <option value="hex">Hex 十六进制</option>
              <option value="unicode">Unicode 转义</option>
            </select>
            <button class="db-btn db-btn-primary" data-act="enc">编码 →</button>
            <button class="db-btn" data-act="dec">← 解码</button>
          </div>
          <div class="dtb-grid">
            <textarea class="dtb-ta" data-role="in">${esc(state.recent || 'Hello Dashbord 你好')}</textarea>
            <textarea class="dtb-ta" data-role="out"></textarea>
          </div>
          <div data-role="err"></div>`;
        const mode = el.querySelector('[data-role=mode]');
        const inp = el.querySelector('[data-role=in]');
        const out = el.querySelector('[data-role=out]');
        const err = el.querySelector('[data-role=err]');
        const doOp = (enc, persist = false) => {
          err.innerHTML = '';
          try {
            const src = enc ? inp.value : out.value || inp.value;
            let res = '';
            if (mode.value === 'b64') res = enc ? base64Encode(src, false) : base64Decode(src);
            else if (mode.value === 'b64url') res = enc ? base64Encode(src, true) : base64Decode(src);
            else if (mode.value === 'url') res = enc ? encodeURIComponent(src) : decodeURIComponent(src);
            else if (mode.value === 'hex') res = enc ? hexEncode(src) : hexDecode(src);
            else res = enc ? unicodeEscape(src) : unicodeUnescape(src);
            if (enc) out.value = res;
            else inp.value = res;
            if (persist) helpers.saveRecent('encoding', inp.value);
          } catch (e) {
            err.innerHTML = `<div class="dtb-err">${esc(e.message)}</div>`;
          }
        };
        el.querySelector('[data-act=enc]').onclick = () => doOp(true, true);
        el.querySelector('[data-act=dec]').onclick = () => doOp(false, true);
        doOp(true, false);
      },
    },
    {
      id: 'jwt',
      title: 'JWT 解析',
      category: '编码',
      mount(el, state) {
        el.innerHTML = `
          <div class="dtb-warn">⚠ 仅本地解码 Header / Payload，<strong>不验证签名</strong>；输入仅存本机，不同步。</div>
          <textarea class="dtb-ta" style="min-height:90px" data-role="in" placeholder="粘贴 eyJ...">${esc(state.recent || '')}</textarea>
          <div data-role="out"></div>`;
        const inp = el.querySelector('[data-role=in]');
        const out = el.querySelector('[data-role=out]');
        const run = (persist = false) => {
          if (!inp.value.trim()) { out.innerHTML = ''; return; }
          if (persist) helpers.saveRecent('jwt', inp.value);
          try {
            const d = decodeJWT(inp.value);
            const expBadge = d.expired === null ? '' : d.expired ? '<span class="dtb-err">已过期</span>' : '<span style="color:#10b981">未过期</span>';
            out.innerHTML = `
              <div class="dtb-row" style="margin-bottom:8px">${expBadge} ${Object.entries(d.times).map(([k, v]) => `<span class="db-muted">${k}: ${esc(v)}</span>`).join(' · ')}</div>
              <div class="dtb-grid">
                <div><div class="db-eyebrow">Header</div><pre class="dtb-ta" style="min-height:100px">${esc(JSON.stringify(d.header, null, 2))}</pre></div>
                <div><div class="db-eyebrow">Payload</div><pre class="dtb-ta" style="min-height:100px">${esc(JSON.stringify(d.payload, null, 2))}</pre></div>
              </div>`;
          } catch (e) {
            out.innerHTML = `<div class="dtb-err">${esc(e.message)}</div>`;
          }
        };
        inp.addEventListener('input', () => run(true));
        run(false);
      },
    },
    {
      id: 'timestamp',
      title: '时间戳转换',
      category: '时间',
      mount(el, state) {
        const zones = String(state.settings.timezones || 'Asia/Shanghai,UTC,America/New_York').split(',').map((s) => s.trim()).filter(Boolean);
        el.innerHTML = `
          <div class="dtb-row">
            <input class="dtb-input" data-role="in" style="flex:1" value="${esc(state.recent || String(Math.floor(Date.now() / 1000)))}" placeholder="Unix 秒/毫秒/纳秒 或 ISO 日期"/>
            <input class="dtb-input" data-role="layout" value="2006-01-02 15:04:05" placeholder="Go layout"/>
            <button class="db-btn" data-act="now">当前时间</button>
          </div>
          <div data-role="out" class="db-card" style="padding:12px"></div>`;
        const inp = el.querySelector('[data-role=in]');
        const lay = el.querySelector('[data-role=layout]');
        const out = el.querySelector('[data-role=out]');
        const run = (persist = false) => {
          try {
            const p = parseTimestampAuto(inp.value);
            const tzs = formatInTimezones(p.date, zones);
            out.innerHTML = `
              <div class="db-mono" style="display:grid;gap:6px">
                <div>识别精度: <b>${p.unit}</b></div>
                <div>Unix 秒: <b>${Math.floor(p.ms / 1000)}</b> · 毫秒: <b>${p.ms}</b> · 纳秒: <b>${p.ms}000000</b></div>
                <div>Go Layout (${esc(lay.value)}): <b>${esc(formatGoLayout(p.date, lay.value))}</b></div>
                <div>ISO-8601: <b>${p.date.toISOString()}</b></div>
                ${tzs.map((z) => `<div>${esc(z.tz)}: <b>${esc(z.value)}</b></div>`).join('')}
              </div>`;
            if (persist) helpers.saveRecent('timestamp', inp.value);
          } catch (e) {
            out.innerHTML = `<div class="dtb-err">${esc(e.message)}</div>`;
          }
        };
        el.querySelector('[data-act=now]').onclick = () => { inp.value = String(Math.floor(Date.now() / 1000)); run(true); };
        inp.addEventListener('input', () => run(true));
        lay.addEventListener('input', () => run(false));
        run(false);
      },
    },
    {
      id: 'cron',
      title: 'Cron 表达式解释',
      category: '时间',
      mount(el, state) {
        el.innerHTML = `
          <div class="dtb-row">
            <input class="dtb-input db-mono" data-role="in" style="flex:1" value="${esc(state.recent || '*/5 * * * *')}" placeholder="5 段或 6 段（含秒 robfig/cron）"/>
          </div>
          <div data-role="out" class="db-card" style="padding:12px"></div>`;
        const inp = el.querySelector('[data-role=in]');
        const out = el.querySelector('[data-role=out]');
        const run = (persist = false) => {
          try {
            const r = explainCron(inp.value, new Date(), 5);
            out.innerHTML = `
              <div style="margin-bottom:8px"><b>${r.fields} 段 Cron：</b>${esc(r.description)}</div>
              <div class="db-eyebrow" style="margin-bottom:4px">接下来 5 次执行时间</div>
              <ol class="db-mono" style="margin:0;padding-left:20px">${r.nextRuns.map((d) => `<li>${d.toLocaleString('zh-CN', { hour12: false })}</li>`).join('')}</ol>`;
            if (persist) helpers.saveRecent('cron', inp.value);
          } catch (e) {
            out.innerHTML = `<div class="dtb-err">${esc(e.message)}</div>`;
          }
        };
        inp.addEventListener('input', () => run(true));
        run(false);
      },
    },
    {
      id: 'regex',
      title: '正则测试 (Go RE2 提示)',
      category: '文本',
      mount(el, state) {
        el.innerHTML = `
          <div class="dtb-row">
            <input class="dtb-input db-mono" data-role="pat" style="flex:1" value="${esc(state.recent || '(\\w+)=(\\d+)')}" placeholder="正则表达式"/>
            <input class="dtb-input db-mono" data-role="flags" style="width:70px" value="g" placeholder="flags"/>
          </div>
          <div data-role="warn"></div>
          <textarea class="dtb-ta" style="min-height:110px" data-role="txt">port=8080 timeout=30 retry=3</textarea>
          <div data-role="out" class="db-card" style="padding:10px"></div>`;
        const pat = el.querySelector('[data-role=pat]');
        const flags = el.querySelector('[data-role=flags]');
        const txt = el.querySelector('[data-role=txt]');
        const warn = el.querySelector('[data-role=warn]');
        const out = el.querySelector('[data-role=out]');
        const run = (persist = false) => {
          warn.innerHTML = '';
          try {
            const r = testRegex(pat.value, flags.value, txt.value);
            if (r.re2Warnings.length) {
              warn.innerHTML = `<div class="dtb-warn">${r.re2Warnings.map(esc).join('<br/>')}</div>`;
            }
            out.innerHTML = r.matches.length
              ? `<div>命中 <b>${r.matches.length}</b> 处：</div>` +
                r.matches.map((m, i) => `<div class="db-mono">#${i + 1} [${m.index}] ${esc(m.match)} ${m.groups.length ? `→ (${m.groups.map(esc).join(', ')})` : ''}</div>`).join('')
              : '<div class="db-muted">无匹配</div>';
            if (persist) helpers.saveRecent('regex', pat.value);
          } catch (e) {
            out.innerHTML = `<div class="dtb-err">${esc(e.message)}</div>`;
          }
        };
        pat.addEventListener('input', () => run(true));
        flags.addEventListener('input', () => run(false));
        txt.addEventListener('input', () => run(false));
        run(false);
      },
    },
    {
      id: 'diff',
      title: '文本行级对比',
      category: '文本',
      mount(el) {
        el.innerHTML = `
          <div class="dtb-grid">
            <textarea class="dtb-ta" style="min-height:130px" data-role="a">line 1\nline 2\nline 3</textarea>
            <textarea class="dtb-ta" style="min-height:130px" data-role="b">line 1\nline 2 modified\nline 3\nline 4</textarea>
          </div>
          <div data-role="out" class="db-card" style="padding:8px"></div>`;
        const a = el.querySelector('[data-role=a]');
        const b = el.querySelector('[data-role=b]');
        const out = el.querySelector('[data-role=out]');
        const run = () => {
          const rows = diffLines(a.value, b.value);
          out.innerHTML = rows
            .map((r) => `<div class="dtb-diff-${r.type}">${r.type === 'add' ? '+ ' : r.type === 'del' ? '- ' : '  '}${esc(r.line)}</div>`)
            .join('');
        };
        a.addEventListener('input', run);
        b.addEventListener('input', run);
        run();
      },
    },
    {
      id: 'case',
      title: '命名风格转换',
      category: '文本',
      mount(el, state) {
        el.innerHTML = `
          <input class="dtb-input db-mono" data-role="in" style="width:100%" value="${esc(state.recent || 'user_profile_url')}" />
          <div data-role="out" class="db-card" style="padding:12px"></div>`;
        const inp = el.querySelector('[data-role=in]');
        const out = el.querySelector('[data-role=out]');
        const run = (persist = false) => {
          const r = convertCases(inp.value);
          out.innerHTML = Object.entries(r)
            .map(([k, v]) => `<div class="dtb-row" style="justify-content:space-between;padding:4px 0"><span class="db-muted">${k}</span><code class="db-mono">${esc(v)}</code></div>`)
            .join('');
          if (persist) helpers.saveRecent('case', inp.value);
        };
        inp.addEventListener('input', () => run(true));
        run(false);
      },
    },
    {
      id: 'id-gen',
      title: 'UUID / ULID / 随机密码',
      category: '生成',
      mount(el) {
        el.innerHTML = `
          <div class="dtb-row">
            <select class="dtb-input" data-role="kind">
              <option value="v4">UUID v4</option>
              <option value="v7">UUID v7 (时间有序)</option>
              <option value="ulid">ULID</option>
              <option value="pwd">随机强密码 (20位)</option>
            </select>
            <input class="dtb-input" type="number" min="1" max="50" value="5" style="width:70px" data-role="cnt"/>
            <button class="db-btn db-btn-primary" data-act="gen">生成</button>
          </div>
          <textarea class="dtb-ta" data-role="out" readonly></textarea>`;
        const kind = el.querySelector('[data-role=kind]');
        const cnt = el.querySelector('[data-role=cnt]');
        const out = el.querySelector('[data-role=out]');
        const gen = () => {
          const n = Math.min(50, Math.max(1, Number(cnt.value) || 5));
          const list = [];
          for (let i = 0; i < n; i++) {
            if (kind.value === 'v4') list.push(generateUUIDv4());
            else if (kind.value === 'v7') list.push(generateUUIDv7());
            else if (kind.value === 'ulid') list.push(generateULID());
            else list.push(generatePassword(20));
          }
          out.value = list.join('\n');
        };
        el.querySelector('[data-act=gen]').onclick = gen;
        kind.onchange = gen;
        cnt.oninput = gen;
        gen();
      },
    },
    {
      id: 'hash',
      title: '哈希 & HMAC',
      category: '生成',
      mount(el, state) {
        el.innerHTML = `
          <textarea class="dtb-ta" style="min-height:90px" data-role="in" placeholder="输入原文">${esc(state.recent || 'hello world')}</textarea>
          <input class="dtb-input db-mono" data-role="key" placeholder="HMAC-SHA256 密钥（可选）" style="width:100%"/>
          <div data-role="out" class="db-card db-mono" style="padding:12px;word-break:break-all;display:grid;gap:6px"></div>`;
        const inp = el.querySelector('[data-role=in]');
        const key = el.querySelector('[data-role=key]');
        const out = el.querySelector('[data-role=out]');
        let seq = 0;
        const run = async (persist = false) => {
          const cur = ++seq;
          const t = inp.value;
          const m = md5(t);
          if (persist) helpers.saveRecent('hash', t);
          if (!globalThis.crypto?.subtle) {
            out.innerHTML = `
              <div><b>MD5:</b> ${m}</div>
              <div class="dtb-warn">SHA / HMAC 需要安全上下文（HTTPS 或 localhost），当前环境仅支持 MD5。</div>`;
            return;
          }
          try {
            const s1 = await shaDigest('SHA-1', t);
            const s256 = await shaDigest('SHA-256', t);
            const s512 = await shaDigest('SHA-512', t);
            const hm = key.value ? await hmacSha256(key.value, t) : '';
            if (cur !== seq) return;
            out.innerHTML = `
              <div><b>MD5:</b> ${m}</div>
              <div><b>SHA-1:</b> ${s1}</div>
              <div><b>SHA-256:</b> ${s256}</div>
              <div><b>SHA-512:</b> ${s512}</div>
              ${hm ? `<div><b>HMAC-SHA256:</b> ${hm}</div>` : ''}`;
          } catch (e) {
            if (cur !== seq) return;
            out.innerHTML = `
              <div><b>MD5:</b> ${m}</div>
              <div class="dtb-err">${esc(e.message)}</div>`;
          }
        };
        inp.addEventListener('input', () => void run(true));
        key.addEventListener('input', () => void run(false));
        void run(false);
      },
    },
    {
      id: 'radix-bytes',
      title: '进制转换 & 字节单位',
      category: '其他',
      mount(el) {
        el.innerHTML = `
          <div class="dtb-grid">
            <div class="db-card" style="padding:12px;display:grid;gap:8px">
              <div class="db-eyebrow">数字进制转换</div>
              <div class="dtb-row">
                <input class="dtb-input db-mono" data-role="num" value="255" style="flex:1"/>
                <select class="dtb-input" data-role="base"><option value="10">十进制</option><option value="16">十六进制</option><option value="2">二进制</option><option value="8">八进制</option></select>
              </div>
              <div data-role="nout" class="db-mono"></div>
            </div>
            <div class="db-card" style="padding:12px;display:grid;gap:8px">
              <div class="db-eyebrow">字节单位换算</div>
              <div class="dtb-row">
                <input class="dtb-input db-mono" data-role="bval" value="1048576" style="flex:1"/>
                <select class="dtb-input" data-role="bunit"><option value="1">B</option><option value="1024">KiB</option><option value="1048576">MiB</option><option value="1073741824">GiB</option></select>
              </div>
              <div data-role="bout" class="db-mono"></div>
            </div>
          </div>`;
        const num = el.querySelector('[data-role=num]');
        const base = el.querySelector('[data-role=base]');
        const nout = el.querySelector('[data-role=nout]');
        const runN = () => {
          const v = parseInt(num.value.trim(), Number(base.value));
          if (Number.isNaN(v)) { nout.innerHTML = '<span class="dtb-err">无效数字</span>'; return; }
          nout.innerHTML = `BIN: ${v.toString(2)}<br/>OCT: ${v.toString(8)}<br/>DEC: ${v.toString(10)}<br/>HEX: 0x${v.toString(16).toUpperCase()}`;
        };
        num.addEventListener('input', runN);
        base.addEventListener('change', runN);
        runN();

        const bval = el.querySelector('[data-role=bval]');
        const bunit = el.querySelector('[data-role=bunit]');
        const bout = el.querySelector('[data-role=bout]');
        const runB = () => {
          const bytes = Number(bval.value) * Number(bunit.value);
          if (Number.isNaN(bytes)) { bout.innerHTML = '<span class="dtb-err">无效数值</span>'; return; }
          bout.innerHTML = `B: ${bytes}<br/>KiB: ${(bytes / 1024).toFixed(3)}<br/>MiB: ${(bytes / 1048576).toFixed(4)}<br/>GiB: ${(bytes / 1073741824).toFixed(6)}`;
        };
        bval.addEventListener('input', runB);
        bunit.addEventListener('change', runB);
        runB();
      },
    },
  ];
}

export function activate(ctx) {
  let settings = { timezones: 'Asia/Shanghai,UTC,America/New_York', remember_recent: true };
  let favorites = ['json-go', 'jwt', 'timestamp'];
  let prefs = {};
  let activeToolId = 'json-go';
  let pageMounted = false;
  let drawPage = null;
  const chromeViews = new Set();
  const toolViews = new Set();
  const recentTimers = new Map();
  const syncChrome = () => chromeViews.forEach((fn) => fn());
  const rerenderTools = () => toolViews.forEach((fn) => fn());

  const helpers = {
    async saveRecentNow(toolId, value) {
      if (!settings.remember_recent) return;
      clearTimeout(recentTimers.get(toolId));
      recentTimers.delete(toolId);
      const clipped = String(value || '').slice(0, MAX_RECENT_BYTES);
      await ctx.storage.set('recent:' + toolId, clipped, { localOnly: true }).catch(() => {});
    },
    saveRecent(toolId, value) {
      if (!settings.remember_recent) return;
      clearTimeout(recentTimers.get(toolId));
      const t = setTimeout(() => {
        recentTimers.delete(toolId);
        const clipped = String(value || '').slice(0, MAX_RECENT_BYTES);
        void ctx.storage.set('recent:' + toolId, clipped, { localOnly: true }).catch(() => {});
      }, 350);
      recentTimers.set(toolId, t);
    },
    async savePrefs(toolId, val) {
      prefs = { ...prefs, [toolId]: val };
      await ctx.storage.set('prefs', prefs).catch(() => {});
    },
  };

  const tools = buildTools(helpers);
  const toolMap = new Map(tools.map((t) => [t.id, t]));

  const updatePageNav = () => {
    if (!pageMounted) return;
    ctx.setPageNav(
      tools.map((t) => ({
        id: t.id,
        label: (favorites.includes(t.id) ? '★ ' : '') + t.title,
        icon: 'code',
        section: t.category,
      })),
      activeToolId,
      setTool,
    );
  };

  const toggleFav = async (id) => {
    favorites = favorites.includes(id) ? favorites.filter((x) => x !== id) : [...favorites, id];
    updatePageNav();
    syncChrome();
    await ctx.storage.set('favorites', favorites).catch(() => {});
  };

  const load = async (isInitial = false) => {
    const prevSettings = JSON.stringify(settings);
    settings = { ...settings, ...(await ctx.getSettings().catch(() => ({}))) };
    const fav = await ctx.storage.get('favorites').catch(() => null);
    if (Array.isArray(fav)) favorites = fav;
    const pr = await ctx.storage.get('prefs').catch(() => null);
    if (pr && typeof pr === 'object') prefs = pr;
    updatePageNav();
    syncChrome();
    if (!isInitial && JSON.stringify(settings) !== prevSettings) {
      rerenderTools();
    }
  };

  const ready = load(true);

  const setTool = (id) => {
    if (!toolMap.has(id)) return;
    activeToolId = id;
    updatePageNav();
    if (drawPage) void drawPage();
  };

  ctx.registerPage(({ container, data }) => {
    if (data?.tab && toolMap.has(data.tab)) activeToolId = data.tab;
    pageMounted = true;
    updatePageNav();

    let renderSeq = 0;
    const syncHeaderFav = () => {
      const btn = container.querySelector('[data-act=fav]');
      const tool = toolMap.get(activeToolId) || tools[0];
      if (btn) btn.textContent = favorites.includes(tool.id) ? '★ 已收藏' : '☆ 收藏';
    };

    const drawTool = async () => {
      const seq = ++renderSeq;
      await ready;
      if (seq !== renderSeq) return;
      const tool = toolMap.get(activeToolId) || tools[0];
      const recent = settings.remember_recent ? await ctx.storage.get('recent:' + tool.id).catch(() => '') : '';
      if (seq !== renderSeq) return;
      container.innerHTML = `
        <div class="dtb-root">
          <div class="dtb-header">
            <div><span class="dtb-title">${esc(tool.title)}</span> <span class="db-muted">· ${esc(tool.category)}</span></div>
            <button class="db-btn" data-act="fav">${favorites.includes(tool.id) ? '★ 已收藏' : '☆ 收藏'}</button>
          </div>
          <div data-role="smart"></div>
          <div data-role="body"></div>
        </div>`;
      container.querySelector('[data-act=fav]').onclick = () => void toggleFav(tool.id);
      const body = container.querySelector('[data-role=body]');
      tool.mount(body, { settings, prefs, recent: recent || '' });

      container.onpaste = (e) => {
        const text = e.clipboardData?.getData('text');
        const guess = detectInputKind(text);
        if (guess && guess.tool !== tool.id) {
          const smart = container.querySelector('[data-role=smart]');
          smart.innerHTML = `<div class="dtb-banner"><span>检测到粘贴内容可能是 <b>${esc(guess.label)}</b></span><button class="db-btn db-btn-primary" data-jump="${guess.tool}">用 ${esc(toolMap.get(guess.tool)?.title)} 打开</button></div>`;
          smart.querySelector('[data-jump]').onclick = async () => {
            await helpers.saveRecentNow(guess.tool, text);
            setTool(guess.tool);
          };
        }
      };
    };

    drawPage = drawTool;
    chromeViews.add(syncHeaderFav);
    toolViews.add(drawTool);
    void drawTool();
    return () => {
      renderSeq++;
      pageMounted = false;
      if (drawPage === drawTool) drawPage = null;
      chromeViews.delete(syncHeaderFav);
      toolViews.delete(drawTool);
    };
  });

  ctx.registerRightDock(({ container }) => {
    let query = '';
    let dockToolId = favorites[0] || 'json-go';
    let renderSeq = 0;

    container.innerHTML = `
      <div class="dtb-dock">
        <input class="dtb-input" data-role="search" placeholder="搜索工具或直接粘贴内容..."/>
        <div class="dtb-chips" data-role="chips"></div>
        <div data-role="body"></div>
      </div>`;
    const sInp = container.querySelector('[data-role=search]');
    const chipsEl = container.querySelector('[data-role=chips]');
    const bodyEl = container.querySelector('[data-role=body]');

    const renderChips = () => {
      const q = query.trim().toLowerCase();
      const filtered = tools
        .filter((t) => !q || t.title.toLowerCase().includes(q) || t.category.toLowerCase().includes(q) || t.id.includes(q))
        .sort((a, b) => Number(favorites.includes(b.id)) - Number(favorites.includes(a.id)));
      const tool = toolMap.get(dockToolId) || tools[0];
      chipsEl.innerHTML = filtered
        .map((t) => `<button class="dtb-chip" data-tid="${t.id}" data-active="${t.id === tool.id}">${favorites.includes(t.id) ? '★ ' : ''}${esc(t.title)}</button>`)
        .join('');
    };

    const drawTool = async () => {
      const seq = ++renderSeq;
      await ready;
      if (seq !== renderSeq) return;
      if (!toolMap.has(dockToolId)) dockToolId = favorites[0] || tools[0].id;
      renderChips();
      const tool = toolMap.get(dockToolId) || tools[0];
      const recent = settings.remember_recent ? await ctx.storage.get('recent:' + tool.id).catch(() => '') : '';
      if (seq !== renderSeq) return;
      tool.mount(bodyEl, { settings, prefs, recent: recent || '' });
    };

    sInp.oninput = () => {
      query = sInp.value;
      renderChips();
    };
    sInp.onpaste = (e) => {
      const txt = e.clipboardData?.getData('text');
      const guess = detectInputKind(txt);
      if (guess) {
        e.preventDefault();
        void helpers.saveRecentNow(guess.tool, txt).then(() => {
          dockToolId = guess.tool;
          void drawTool();
        });
      }
    };
    chipsEl.onclick = (e) => {
      const b = e.target.closest('[data-tid]');
      if (!b) return;
      dockToolId = b.dataset.tid;
      void drawTool();
    };

    chromeViews.add(renderChips);
    toolViews.add(drawTool);
    void drawTool();
    return () => {
      renderSeq++;
      chromeViews.delete(renderChips);
      toolViews.delete(drawTool);
    };
  });

  ctx.registerCommands(
    tools.map((t) => ({
      id: 'tool-' + t.id,
      title: '工具箱：' + t.title,
      run: () => {
        setTool(t.id);
        ctx.navigate({ tab: t.id });
      },
    })),
  );

  const offStorage = ctx.storage.onChange(() => void load(false));
  return () => {
    offStorage();
    recentTimers.forEach((t) => clearTimeout(t));
    recentTimers.clear();
    chromeViews.clear();
    toolViews.clear();
  };
}
