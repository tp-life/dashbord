// Decrypts a password-protected note published by dashbord.
// WebCrypto is used when available (HTTPS, localhost, file://). Plain-HTTP pages have no
// crypto.subtle, so a small PBKDF2-SHA256 + AES-256-CTR implementation takes over there (the
// GCM tag is not checked on that path; the password is verified with a separate check value).
(function () {
  'use strict'
  var K = [0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5, 0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174, 0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da, 0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967, 0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85, 0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070, 0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3, 0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2]
  var IV = [0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a, 0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19]

  function blk(H, W, M, o) {
    var t, a, b, c, d, e, f, g, h, x, y
    for (t = 0; t < 16; t++) W[t] = (M[o + 4 * t] << 24) | (M[o + 4 * t + 1] << 16) | (M[o + 4 * t + 2] << 8) | M[o + 4 * t + 3]
    for (t = 16; t < 64; t++) {
      x = W[t - 15]
      y = W[t - 2]
      W[t] = (((x >>> 7) | (x << 25)) ^ ((x >>> 18) | (x << 14)) ^ (x >>> 3)) + W[t - 7] + (((y >>> 17) | (y << 15)) ^ ((y >>> 19) | (y << 13)) ^ (y >>> 10)) + W[t - 16] | 0
    }
    a = H[0]; b = H[1]; c = H[2]; d = H[3]; e = H[4]; f = H[5]; g = H[6]; h = H[7]
    for (t = 0; t < 64; t++) {
      x = (h + (((e >>> 6) | (e << 26)) ^ ((e >>> 11) | (e << 21)) ^ ((e >>> 25) | (e << 7))) + ((e & f) ^ (~e & g)) + K[t] + W[t]) | 0
      y = ((((a >>> 2) | (a << 30)) ^ ((a >>> 13) | (a << 19)) ^ ((a >>> 22) | (a << 10))) + ((a & b) ^ (a & c) ^ (b & c))) | 0
      h = g; g = f; f = e; e = (d + x) | 0; d = c; c = b; b = a; a = (x + y) | 0
    }
    H[0] = (H[0] + a) | 0; H[1] = (H[1] + b) | 0; H[2] = (H[2] + c) | 0; H[3] = (H[3] + d) | 0
    H[4] = (H[4] + e) | 0; H[5] = (H[5] + f) | 0; H[6] = (H[6] + g) | 0; H[7] = (H[7] + h) | 0
  }
  function put(H, out) {
    for (var i = 0; i < 8; i++) {
      out[4 * i] = H[i] >>> 24; out[4 * i + 1] = H[i] >>> 16; out[4 * i + 2] = H[i] >>> 8; out[4 * i + 3] = H[i]
    }
  }
  // sha continues from state H0 that has already absorbed `pre` bytes.
  function sha(H0, pre, msg) {
    var H = new Int32Array(H0), W = new Int32Array(64), L = msg.length, n = ((L + 9 + 63) >> 6) << 6, M = new Uint8Array(n)
    M.set(msg)
    M[L] = 0x80
    var bits = (L + pre) * 8, hi = Math.floor(bits / 4294967296), lo = bits >>> 0
    M[n - 8] = hi >>> 24; M[n - 7] = hi >>> 16; M[n - 6] = hi >>> 8; M[n - 5] = hi
    M[n - 4] = lo >>> 24; M[n - 3] = lo >>> 16; M[n - 2] = lo >>> 8; M[n - 1] = lo
    for (var o = 0; o < n; o += 64) blk(H, W, M, o)
    var r = new Uint8Array(32)
    put(H, r)
    return r
  }
  function pbkdf2(pw, salt, iter) {
    var k = pw.length > 64 ? sha(IV, 0, pw) : pw, ip = new Uint8Array(64), op = new Uint8Array(64), i, j
    ip.set(k); op.set(k)
    for (i = 0; i < 64; i++) { ip[i] ^= 0x36; op[i] ^= 0x5c }
    var W = new Int32Array(64), HI = new Int32Array(IV), HO = new Int32Array(IV), H = new Int32Array(8)
    blk(HI, W, ip, 0); blk(HO, W, op, 0)
    var s = new Uint8Array(salt.length + 4)
    s.set(salt)
    s[s.length - 1] = 1
    var u = sha(HO, 64, sha(HI, 64, s)), T = new Uint8Array(u)
    // One 64-byte block holds a 32-byte message after a 64-byte key block: length 768 bits.
    var B = new Uint8Array(64)
    B.set(u); B[32] = 0x80; B[62] = 0x03
    for (j = 1; j < iter; j++) {
      H.set(HI); blk(H, W, B, 0); put(H, B)
      H.set(HO); blk(H, W, B, 0); put(H, B)
      for (i = 0; i < 32; i++) T[i] ^= B[i]
    }
    return T
  }

  var S = new Uint8Array(256)
  ;(function () {
    var p = 1, q = 1, x
    do {
      p = (p ^ (p << 1) ^ (p & 0x80 ? 0x1b : 0)) & 0xff
      q ^= q << 1; q ^= q << 2; q ^= q << 4; q &= 0xff
      if (q & 0x80) q ^= 0x09
      x = q ^ (((q << 1) | (q >> 7)) & 0xff) ^ (((q << 2) | (q >> 6)) & 0xff) ^ (((q << 3) | (q >> 5)) & 0xff) ^ (((q << 4) | (q >> 4)) & 0xff)
      S[p] = x ^ 0x63
    } while (p !== 1)
    S[0] = 0x63
  })()
  function x2(a) { return ((a << 1) ^ (a & 0x80 ? 0x1b : 0)) & 0xff }
  function expand(k) {
    var w = new Uint8Array(240), rc = 1, i, a, b, c, d, t
    w.set(k)
    for (i = 32; i < 240; i += 4) {
      a = w[i - 4]; b = w[i - 3]; c = w[i - 2]; d = w[i - 1]
      if (i % 32 === 0) { t = a; a = S[b] ^ rc; b = S[c]; c = S[d]; d = S[t]; rc = x2(rc) }
      else if (i % 32 === 16) { a = S[a]; b = S[b]; c = S[c]; d = S[d] }
      w[i] = w[i - 32] ^ a; w[i + 1] = w[i - 31] ^ b; w[i + 2] = w[i - 30] ^ c; w[i + 3] = w[i - 29] ^ d
    }
    return w
  }
  function encBlock(w, inp, s, t) {
    var i, r, c, a0, a1, a2, a3, x
    for (i = 0; i < 16; i++) s[i] = inp[i] ^ w[i]
    for (r = 1; r <= 14; r++) {
      for (c = 0; c < 4; c++) {
        t[4 * c] = S[s[4 * c]]
        t[4 * c + 1] = S[s[4 * ((c + 1) & 3) + 1]]
        t[4 * c + 2] = S[s[4 * ((c + 2) & 3) + 2]]
        t[4 * c + 3] = S[s[4 * ((c + 3) & 3) + 3]]
      }
      if (r < 14) {
        for (c = 0; c < 16; c += 4) {
          a0 = t[c]; a1 = t[c + 1]; a2 = t[c + 2]; a3 = t[c + 3]; x = a0 ^ a1 ^ a2 ^ a3
          t[c] = a0 ^ x ^ x2(a0 ^ a1); t[c + 1] = a1 ^ x ^ x2(a1 ^ a2); t[c + 2] = a2 ^ x ^ x2(a2 ^ a3); t[c + 3] = a3 ^ x ^ x2(a3 ^ a0)
        }
      }
      for (i = 0; i < 16; i++) s[i] = t[i] ^ w[16 * r + i]
    }
  }
  // GCM's keystream: AES-CTR from counter 2 with a 12-byte nonce.
  function ctr(key, nonce, data) {
    var w = expand(key), out = new Uint8Array(data.length), cb = new Uint8Array(16), ks = new Uint8Array(16), t = new Uint8Array(16), n = 2, o, i
    cb.set(nonce)
    for (o = 0; o < data.length; o += 16, n++) {
      cb[12] = n >>> 24; cb[13] = n >>> 16; cb[14] = n >>> 8; cb[15] = n
      encBlock(w, cb, ks, t)
      for (i = 0; i < 16 && o + i < data.length; i++) out[o + i] = data[o + i] ^ ks[i]
    }
    return out
  }
  function hex(b) {
    var s = ''
    for (var i = 0; i < b.length; i++) s += (b[i] < 16 ? '0' : '') + b[i].toString(16)
    return s
  }
  function utf8(s) { return new TextEncoder().encode(s) }
  // checkValue lets the fallback reject a wrong password (it skips the GCM tag).
  function checkValue(key) {
    var p = utf8('dashbord-note-check:'), m = new Uint8Array(p.length + key.length)
    m.set(p); m.set(key, p.length)
    return hex(sha(IV, 0, m)).slice(0, 32)
  }
  function fallback(d, pw) {
    var key = pbkdf2(pw, d.salt, d.iter)
    if (checkValue(key) !== d.check) return null
    return ctr(key, d.nonce, d.data.subarray(0, d.data.length - 16))
  }
  function b64(s) {
    var b = atob(s), u = new Uint8Array(b.length)
    for (var i = 0; i < b.length; i++) u[i] = b.charCodeAt(i)
    return u
  }
  async function decrypt(d, password) {
    var pw = utf8(password)
    if (typeof crypto !== 'undefined' && crypto.subtle) {
      var base = await crypto.subtle.importKey('raw', pw, 'PBKDF2', false, ['deriveKey'])
      var key = await crypto.subtle.deriveKey({ name: 'PBKDF2', salt: d.salt, iterations: d.iter, hash: 'SHA-256' }, base, { name: 'AES-GCM', length: 256 }, false, ['decrypt'])
      try {
        return new Uint8Array(await crypto.subtle.decrypt({ name: 'AES-GCM', iv: d.nonce }, key, d.data))
      } catch (e) {
        return null
      }
    }
    return fallback(d, pw)
  }

  if (typeof module === 'object' && module.exports) {
    module.exports = { fallback: fallback, pbkdf2: pbkdf2, sha: sha, IV: IV, checkValue: checkValue }
    return
  }

  var el = document.getElementById('sealed')
  var d = { salt: b64(el.dataset.salt), iter: +el.dataset.iter, nonce: b64(el.dataset.nonce), data: b64(el.dataset.data), check: el.dataset.check }
  var form = document.getElementById('unlock'), input = form.querySelector('input'), btn = form.querySelector('button'), msg = document.getElementById('unlock-msg')
  input.focus()
  form.addEventListener('submit', function (ev) {
    ev.preventDefault()
    if (!input.value) return
    btn.disabled = true
    msg.className = ''
    msg.textContent = '正在解密…'
    // Let the message paint before the (possibly synchronous) key derivation.
    setTimeout(function () {
      decrypt(d, input.value).then(function (plain) {
        btn.disabled = false
        if (!plain) {
          msg.className = 'err'
          msg.textContent = '密码不正确'
          input.select()
          return
        }
        el.innerHTML = new TextDecoder().decode(plain)
        el.hidden = false
        form.parentNode.removeChild(form)
      }, function (e) {
        btn.disabled = false
        msg.className = 'err'
        msg.textContent = '解密失败：' + e.message
      })
    }, 30)
  })
})()
