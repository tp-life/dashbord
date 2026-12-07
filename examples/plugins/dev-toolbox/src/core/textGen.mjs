/** Checks JS regex for constructs unsupported by Go's RE2 regexp engine. */
export function checkGoRE2Compat(pattern) {
  const warnings = [];
  if (/\(\?[=!]/.test(pattern)) warnings.push('Go regexp (RE2) 不支持前瞻断言 (?=...) / (?!...)');
  if (/\(\?<[=!]/.test(pattern)) warnings.push('Go regexp (RE2) 不支持后顾断言 (?<=...) / (?<!...)');
  if (/\\[1-9]/.test(pattern)) warnings.push('Go regexp (RE2) 不支持反向引用 \\1..\\9');
  if (/\(\?>/.test(pattern)) warnings.push('Go regexp (RE2) 不支持原子分组 (?>...)');
  return warnings;
}

export function testRegex(pattern, flags, text) {
  const re2Warnings = checkGoRE2Compat(pattern);
  const safeFlags = flags.includes('g') ? flags : flags + 'g';
  const re = new RegExp(pattern, safeFlags);
  const matches = [];
  let m;
  let guard = 0;
  while ((m = re.exec(text)) !== null && guard++ < 500) {
    matches.push({ index: m.index, match: m[0], groups: m.slice(1) });
    if (m[0].length === 0) re.lastIndex++;
  }
  return { matches, re2Warnings };
}

/** Simple LCS line-level diff. */
export function diffLines(aText, bText) {
  const a = aText.replace(/\r\n/g, '\n').split('\n');
  const b = bText.replace(/\r\n/g, '\n').split('\n');
  const n = a.length;
  const m = b.length;
  const dp = Array.from({ length: n + 1 }, () => new Uint16Array(m + 1));
  for (let i = n - 1; i >= 0; i--) {
    for (let j = m - 1; j >= 0; j--) {
      dp[i][j] = a[i] === b[j] ? dp[i + 1][j + 1] + 1 : Math.max(dp[i + 1][j], dp[i][j + 1]);
    }
  }
  const out = [];
  let i = 0;
  let j = 0;
  while (i < n && j < m) {
    if (a[i] === b[j]) {
      out.push({ type: 'eq', line: a[i] });
      i++;
      j++;
    } else if (dp[i + 1][j] >= dp[i][j + 1]) {
      out.push({ type: 'del', line: a[i++] });
    } else {
      out.push({ type: 'add', line: b[j++] });
    }
  }
  while (i < n) out.push({ type: 'del', line: a[i++] });
  while (j < m) out.push({ type: 'add', line: b[j++] });
  return out;
}

export function convertCases(input) {
  const words = String(input || '')
    .replace(/([a-z0-9])([A-Z])/g, '$1 $2')
    .split(/[^A-Za-z0-9]+/)
    .filter(Boolean)
    .map((w) => w.toLowerCase());
  const cap = (w) => w.charAt(0).toUpperCase() + w.slice(1);
  return {
    camelCase: words.map((w, i) => (i === 0 ? w : cap(w))).join(''),
    PascalCase: words.map(cap).join(''),
    snake_case: words.join('_'),
    'kebab-case': words.join('-'),
    SCREAMING_SNAKE: words.join('_').toUpperCase(),
  };
}

// ---------------------------------------------------------------- UUID v4 / v7 & ULID

function randomBytes(n) {
  const arr = new Uint8Array(n);
  globalThis.crypto.getRandomValues(arr);
  return arr;
}

function bytesToUUID(b) {
  const hex = Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}

export function generateUUIDv4() {
  const b = randomBytes(16);
  b[6] = (b[6] & 0x0f) | 0x40;
  b[8] = (b[8] & 0x3f) | 0x80;
  return bytesToUUID(b);
}

export function generateUUIDv7(nowMs = Date.now()) {
  const b = randomBytes(16);
  const ts = BigInt(nowMs);
  b[0] = Number((ts >> 40n) & 0xffn);
  b[1] = Number((ts >> 32n) & 0xffn);
  b[2] = Number((ts >> 24n) & 0xffn);
  b[3] = Number((ts >> 16n) & 0xffn);
  b[4] = Number((ts >> 8n) & 0xffn);
  b[5] = Number(ts & 0xffn);
  b[6] = (b[6] & 0x0f) | 0x70;
  b[8] = (b[8] & 0x3f) | 0x80;
  return bytesToUUID(b);
}

const CROCKFORD = '0123456789ABCDEFGHJKMNPQRSTVWXYZ';
export function generateULID(nowMs = Date.now()) {
  let ts = nowMs;
  let timeStr = '';
  for (let i = 0; i < 10; i++) {
    timeStr = CROCKFORD[ts % 32] + timeStr;
    ts = Math.floor(ts / 32);
  }
  const r = randomBytes(16);
  let randStr = '';
  for (let i = 0; i < 16; i++) randStr += CROCKFORD[r[i] % 32];
  return timeStr + randStr;
}

export function generatePassword(len = 20) {
  const chars = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789!@#$%^&*_-';
  const r = randomBytes(len);
  return Array.from(r, (b) => chars[b % chars.length]).join('');
}

// ---------------------------------------------------------------- Pure JS MD5 + WebCrypto SHA / HMAC

export function md5(input) {
  const bytes = new TextEncoder().encode(input);
  const origLenBits = bytes.length * 8;
  const paddedLen = (((bytes.length + 8) >> 6) + 1) << 6;
  const buf = new Uint8Array(paddedLen);
  buf.set(bytes);
  buf[bytes.length] = 0x80;
  const dv = new DataView(buf.buffer);
  dv.setUint32(paddedLen - 8, origLenBits >>> 0, true);
  dv.setUint32(paddedLen - 4, Math.floor(origLenBits / 0x100000000) >>> 0, true);

  let a0 = 0x67452301, b0 = 0xefcdab89, c0 = 0x98badcfe, d0 = 0x10325476;
  const s = [
    7, 12, 17, 22, 7, 12, 17, 22, 7, 12, 17, 22, 7, 12, 17, 22,
    5, 9, 14, 20, 5, 9, 14, 20, 5, 9, 14, 20, 5, 9, 14, 20,
    4, 11, 16, 23, 4, 11, 16, 23, 4, 11, 16, 23, 4, 11, 16, 23,
    6, 10, 15, 21, 6, 10, 15, 21, 6, 10, 15, 21, 6, 10, 15, 21,
  ];
  const K = new Uint32Array(64);
  for (let i = 0; i < 64; i++) K[i] = Math.floor(Math.abs(Math.sin(i + 1)) * 0x100000000) >>> 0;

  for (let offset = 0; offset < paddedLen; offset += 64) {
    const M = new Uint32Array(16);
    for (let j = 0; j < 16; j++) M[j] = dv.getUint32(offset + j * 4, true);
    let A = a0, B = b0, C = c0, D = d0;
    for (let i = 0; i < 64; i++) {
      let F, g;
      if (i < 16) { F = (B & C) | (~B & D); g = i; }
      else if (i < 32) { F = (D & B) | (~D & C); g = (5 * i + 1) % 16; }
      else if (i < 48) { F = B ^ C ^ D; g = (3 * i + 5) % 16; }
      else { F = C ^ (B | ~D); g = (7 * i) % 16; }
      const sum = (A + F + K[i] + M[g]) >>> 0;
      const rot = ((sum << s[i]) | (sum >>> (32 - s[i]))) >>> 0;
      A = D; D = C; C = B; B = (B + rot) >>> 0;
    }
    a0 = (a0 + A) >>> 0; b0 = (b0 + B) >>> 0; c0 = (c0 + C) >>> 0; d0 = (d0 + D) >>> 0;
  }
  const out = new Uint8Array(16);
  const odv = new DataView(out.buffer);
  odv.setUint32(0, a0, true); odv.setUint32(4, b0, true); odv.setUint32(8, c0, true); odv.setUint32(12, d0, true);
  return Array.from(out, (b) => b.toString(16).padStart(2, '0')).join('');
}

export async function shaDigest(algo, text) {
  const digest = await globalThis.crypto.subtle.digest(algo, new TextEncoder().encode(text));
  return Array.from(new Uint8Array(digest), (b) => b.toString(16).padStart(2, '0')).join('');
}

export async function hmacSha256(key, text) {
  const enc = new TextEncoder();
  const ck = await globalThis.crypto.subtle.importKey('raw', enc.encode(key), { name: 'HMAC', hash: 'SHA-256' }, false, ['sign']);
  const sig = await globalThis.crypto.subtle.sign('HMAC', ck, enc.encode(text));
  return Array.from(new Uint8Array(sig), (b) => b.toString(16).padStart(2, '0')).join('');
}

// ---------------------------------------------------------------- Smart Paste Detector

export function detectInputKind(raw) {
  const s = String(raw || '').trim();
  if (!s) return null;
  if (/^[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*$/.test(s)) return { tool: 'jwt', label: 'JWT 令牌' };
  if (/^-?\d{10}$|^-?\d{13}$|^-?\d{19}$/.test(s)) return { tool: 'timestamp', label: 'Unix 时间戳' };
  if ((s.startsWith('{') && s.endsWith('}')) || (s.startsWith('[') && s.endsWith(']'))) {
    try { JSON.parse(s); return { tool: 'json-go', label: 'JSON 数据' }; } catch { /* ignore */ }
  }
  if (/^([*\d/,?-]+\s+){4,5}[*\d/,?-]+$/.test(s)) return { tool: 'cron', label: 'Cron 表达式' };
  if (/^[A-Za-z0-9+/=_-]{16,}$/.test(s) && s.length % 4 === 0) return { tool: 'encoding', label: 'Base64 编码' };
  return null;
}
