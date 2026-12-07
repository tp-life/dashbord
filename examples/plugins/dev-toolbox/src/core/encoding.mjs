export function base64Encode(str, urlSafe = false) {
  const bytes = new TextEncoder().encode(str);
  let bin = '';
  for (const b of bytes) bin += String.fromCharCode(b);
  let b64 = btoa(bin);
  if (urlSafe) b64 = b64.replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  return b64;
}

export function base64Decode(input) {
  let s = String(input || '').trim().replace(/-/g, '+').replace(/_/g, '/');
  while (s.length % 4) s += '=';
  const bin = atob(s);
  const bytes = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
  return new TextDecoder().decode(bytes);
}

export function hexEncode(str) {
  return Array.from(new TextEncoder().encode(str))
    .map((b) => b.toString(16).padStart(2, '0'))
    .join('');
}

export function hexDecode(hex) {
  const clean = String(hex || '').replace(/\s+/g, '');
  if (clean.length % 2 !== 0) throw new Error('Hex 长度必须为偶数');
  const bytes = new Uint8Array(clean.length / 2);
  for (let i = 0; i < clean.length; i += 2) {
    const v = parseInt(clean.slice(i, i + 2), 16);
    if (Number.isNaN(v)) throw new Error('包含非法 Hex 字符');
    bytes[i / 2] = v;
  }
  return new TextDecoder().decode(bytes);
}

export function unicodeEscape(str) {
  return Array.from(str)
    .map((ch) => {
      const cp = ch.codePointAt(0);
      if (cp > 127) return '\\u' + cp.toString(16).padStart(4, '0');
      return ch;
    })
    .join('');
}

export function unicodeUnescape(str) {
  return str.replace(/\\u([0-9a-fA-F]{4})/g, (_, h) => String.fromCharCode(parseInt(h, 16)));
}

/**
 * Decodes JWT header & payload without verifying cryptographic signature.
 */
export function decodeJWT(token, nowMs = Date.now()) {
  const parts = String(token || '').trim().split('.');
  if (parts.length < 2) throw new Error('不是合法的 JWT（需至少包含 header.payload）');
  const header = JSON.parse(base64Decode(parts[0]));
  const payload = JSON.parse(base64Decode(parts[1]));
  const times = {};
  for (const k of ['iat', 'nbf', 'exp']) {
    if (typeof payload[k] === 'number') {
      times[k] = new Date(payload[k] * 1000).toLocaleString('zh-CN', { hour12: false });
    }
  }
  let expired = null;
  if (typeof payload.exp === 'number') {
    expired = payload.exp * 1000 < nowMs;
  }
  return {
    header,
    payload,
    signature: parts[2] || '',
    times,
    expired,
    warning: '注意：本工具仅解码 Base64URL 内容，不验证签名真伪。',
  };
}
