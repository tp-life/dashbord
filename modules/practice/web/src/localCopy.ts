/** 学习模块本机未提交副本的保护工具。仅在内存持有密钥，将身份、用途和操作号组成的存储键一同认证。 */
const utf8 = new TextEncoder()

/** decode 接收 Base64 字符串，返回字节数组，损坏数据由浏览器抛出解码错误。 */
function decode(value: string) {
  return Uint8Array.from(atob(value), c => c.charCodeAt(0))
}

/** seal 接收临时密钥、存储键和待保护的对象，异步返回密文。加密失败向页面报错，不降级写明文。 */
export async function seal(key: CryptoKey, name: string, copy: object) {
  const iv = crypto.getRandomValues(new Uint8Array(12))
  const body = await crypto.subtle.encrypt({ name: 'AES-GCM', iv, additionalData: utf8.encode(name) }, key, utf8.encode(JSON.stringify(copy)))
  const bytes = new Uint8Array(iv.length + body.byteLength)
  bytes.set(iv)
  bytes.set(new Uint8Array(body), iv.length)
  let text = ''
  for (let i = 0; i < bytes.length; i += 4096) text += String.fromCharCode(...bytes.subarray(i, i + 4096))
  return btoa(text)
}

/** localKey 接收服务端授权的 Base64 字符串，异步返回不可导出密钥，环境或编码不支持时抛错。 */
export function localKey(value: string) {
  return crypto.subtle.importKey('raw', decode(value), 'AES-GCM', false, ['encrypt', 'decrypt'])
}

/** unseal 接收当前身份密钥、存储键和密文，返回解密的 JSON 对象，认证或解析失败由上层保留损坏副本。 */
export async function unseal<T>(key: CryptoKey, name: string, sealed: string): Promise<T> {
  const bytes = decode(sealed)
  const raw = await crypto.subtle.decrypt({ name: 'AES-GCM', iv: bytes.slice(0, 12), additionalData: utf8.encode(name) }, key, bytes.slice(12))
  return JSON.parse(new TextDecoder().decode(raw))
}
