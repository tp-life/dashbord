import test from 'node:test';
import assert from 'node:assert/strict';
import { jsonToGo, toGoIdent } from '../src/core/jsonToGo.mjs';
import { convertFormat, formatJSON, queryJSONPath } from '../src/core/formats.mjs';
import { base64Decode, base64Encode, decodeJWT, hexDecode, hexEncode, unicodeEscape, unicodeUnescape } from '../src/core/encoding.mjs';
import { explainCron, formatGoLayout, parseTimestampAuto } from '../src/core/timeCron.mjs';
import {
  checkGoRE2Compat,
  convertCases,
  detectInputKind,
  diffLines,
  generateULID,
  generateUUIDv4,
  generateUUIDv7,
  hmacSha256,
  md5,
  shaDigest,
  testRegex,
} from '../src/core/textGen.mjs';

test('JSON -> Go struct handles acronyms, nested structs, array merge, null and yaml tags', () => {
  assert.equal(toGoIdent('user_id'), 'UserID');
  assert.equal(toGoIdent('http_url'), 'HTTPURL');
  const sample = JSON.stringify({
    user_id: 42,
    api_url: 'https://example.com',
    items: [
      { id: 1, label: 'a', extra: null },
      { id: 2, label: 'b', score: 9.5 },
    ],
  });
  const go = jsonToGo(sample, { rootName: 'Resp', omitempty: true, yamlTag: true });
  assert.match(go, /type Resp struct/);
  assert.match(go, /UserID int64 `json:"user_id,omitempty" yaml:"user_id,omitempty"`/);
  assert.match(go, /APIURL string/);
  assert.match(go, /Items \[\]Item/);
  assert.match(go, /Score \*float64/);
});

test('JSON / YAML / TOML conversion and JSONPath', () => {
  const src = '{"b":1,"a":2,"items":[{"name":"go"},{"name":"rust"}]}';
  assert.equal(formatJSON(src, { minify: true, sortKeys: true }), '{"a":2,"b":1,"items":[{"name":"go"},{"name":"rust"}]}');
  assert.deepEqual(queryJSONPath(JSON.parse(src), '$.items[*].name'), ['go', 'rust']);

  const yaml = convertFormat('{"server":{"port":8080,"tls":true}}', 'json', 'yaml');
  const back = JSON.parse(convertFormat(yaml, 'yaml', 'json'));
  assert.equal(back.server.port, 8080);
  assert.equal(back.server.tls, true);

  const toml = convertFormat('{"db":{"host":"localhost","port":5432}}', 'json', 'toml');
  const backToml = JSON.parse(convertFormat(toml, 'toml', 'json'));
  assert.equal(backToml.db.host, 'localhost');
  assert.equal(backToml.db.port, 5432);
});

test('Base64, Hex, Unicode, and JWT decode', () => {
  const txt = '你好 Go!';
  assert.equal(base64Decode(base64Encode(txt, true)), txt);
  assert.equal(hexDecode(hexEncode(txt)), txt);
  assert.equal(unicodeUnescape(unicodeEscape(txt)), txt);

  const hdr = base64Encode(JSON.stringify({ alg: 'HS256', typ: 'JWT' }), true);
  const pay = base64Encode(JSON.stringify({ sub: 'tp', exp: 1800000000 }), true);
  const decoded = decodeJWT(`${hdr}.${pay}.sig`, 1700000000 * 1000);
  assert.equal(decoded.header.alg, 'HS256');
  assert.equal(decoded.payload.sub, 'tp');
  assert.equal(decoded.expired, false);
  assert.match(decoded.warning, /不验证签名/);
});

test('Timestamp precision auto-detection, Go layout, and 5/6-field Cron', () => {
  assert.equal(parseTimestampAuto('1700000000').unit, 's');
  assert.equal(parseTimestampAuto('1700000000000').unit, 'ms');
  assert.equal(parseTimestampAuto('1700000000000000000').unit, 'ns');
  const d = new Date(2026, 11, 7, 9, 5, 3);
  assert.equal(formatGoLayout(d, '2006-01-02 15:04:05'), '2026-12-07 09:05:03');

  const c5 = explainCron('*/15 * * * *', new Date('2026-12-07T00:00:00Z'), 5);
  assert.equal(c5.fields, 5);
  assert.equal(c5.nextRuns.length, 5);
  const c6 = explainCron('0 */10 * * * *', new Date('2026-12-07T00:00:00Z'), 5);
  assert.equal(c6.fields, 6);
  assert.equal(c6.nextRuns.length, 5);
});

test('Regex RE2 check, Diff, Case conversion, UUID/ULID, MD5/SHA/HMAC, Smart Paste', async () => {
  assert.ok(checkGoRE2Compat('(?<=foo)bar').length > 0);
  assert.ok(checkGoRE2Compat('(\\w+)\\1').length > 0);
  const rt = testRegex('(\\w+)=(\\d+)', 'g', 'a=1 b=2');
  assert.equal(rt.matches.length, 2);

  const diff = diffLines('a\nb\nc', 'a\nx\nc');
  assert.ok(diff.some((d) => d.type === 'del' && d.line === 'b'));
  assert.ok(diff.some((d) => d.type === 'add' && d.line === 'x'));

  const cs = convertCases('http_request_id');
  assert.equal(cs.camelCase, 'httpRequestId');
  assert.equal(cs.PascalCase, 'HttpRequestId');
  assert.equal(cs['kebab-case'], 'http-request-id');

  assert.match(generateUUIDv4(), /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
  assert.match(generateUUIDv7(), /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
  assert.equal(generateULID().length, 26);

  // RFC 1321 MD5 test vector for "abc"
  assert.equal(md5('abc'), '900150983cd24fb0d6963f7d28e17f72');
  assert.equal(await shaDigest('SHA-256', 'abc'), 'ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad');
  assert.equal((await hmacSha256('secret', 'msg')).length, 64);

  assert.equal(detectInputKind('1700000000').tool, 'timestamp');
  assert.equal(detectInputKind('*/5 * * * *').tool, 'cron');
  assert.equal(detectInputKind('{"a":1}').tool, 'json-go');
});
