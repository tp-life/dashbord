import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { createDashbordApi, bytesToBase64 } from '../src/dashbord/dashbord-api.ts';
import { createLocalBlobStore } from '../src/dashbord/idb-store.ts';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');

function createMockCtx() {
  const kv = new Map();
  const kvMeta = new Map();
  const netCalls = [];
  return {
    kv,
    kvMeta,
    netCalls,
    ctx: {
      pluginId: 'qiaomu-cover-design',
      version: '0.1.0',
      assetBaseUrl: '/plugins/qiaomu-cover-design/0.1.0/',
      asset: (p) => `/plugins/qiaomu-cover-design/0.1.0/${p}`,
      storage: {
        async get(key) {
          return kv.has(key) ? structuredClone(kv.get(key)) : null;
        },
        async set(key, value, opts) {
          kv.set(key, structuredClone(value));
          kvMeta.set(key, opts || {});
        },
        async remove(key) {
          kv.delete(key);
          kvMeta.delete(key);
        },
        async keys() {
          return [...kv.keys()];
        },
        onChange() {
          return () => {};
        },
      },
      net: {
        async fetch(url, init) {
          netCalls.push({ url, init });
          const bodyBytes = new TextEncoder().encode(JSON.stringify({ ok: true, echoed: url }));
          return new Response(bodyBytes, {
            status: 200,
            headers: { 'Content-Type': 'application/json', 'X-Test': 'dashbord' },
          });
        },
      },
    },
  };
}

test('dual-layer storage routes small .qcover to synced KV and binary/oversized files to local blob store', async () => {
  const { ctx, kv } = createMockCtx();
  const blobStore = createLocalBlobStore();
  const exports = [];
  const api = createDashbordApi({
    ctx,
    blobStore,
    getPluginSettings: () => ({ auto_download_export: false, use_host_ai: true, language: 'zh' }),
    onExported: (p) => exports.push(p),
  });

  // 1. Small .qcover file goes into synced KV
  const writeRes = await api.fileWrite({ path: 'Designs/demo.qcover', text: '{"title":"hello"}', exclusive: true });
  assert.equal(writeRes.path, 'Designs/demo.qcover');
  assert.ok(writeRes.etag);
  assert.equal((await blobStore.get('Designs/demo.qcover')), null);

  const readRes = await api.fileRead({ path: 'Designs/demo.qcover' });
  assert.equal(readRes.text, '{"title":"hello"}');
  assert.equal(readRes.etag, writeRes.etag);

  // Exclusive collision and etag optimistic lock
  await assert.rejects(
    () => api.fileWrite({ path: 'Designs/demo.qcover', text: 'x', exclusive: true }),
    /already exists/,
  );
  await assert.rejects(
    () => api.fileWrite({ path: 'Designs/demo.qcover', text: 'x', etag: 'wrong-etag' }),
    /changed/,
  );

  // 2. Binary font file goes to local blobStore (not synced KV)
  const fontBytes = new Uint8Array([0x77, 0x4f, 0x46, 0x32, 1, 2, 3, 4]);
  await api.fileWrite({ path: 'QiaomuCoverData/fonts/demo.woff2', base64: bytesToBase64(fontBytes) });
  assert.ok(await blobStore.get('QiaomuCoverData/fonts/demo.woff2'));
  const readFont = await api.fileRead({ path: 'QiaomuCoverData/fonts/demo.woff2', binary: true });
  assert.equal(readFont.base64, bytesToBase64(fontBytes));

  // 3. Oversized text file (> 200 KB) falls back to local blobStore
  const hugeText = 'x'.repeat(210 * 1024);
  await api.fileWrite({ path: 'Designs/huge.qcover', text: hugeText });
  assert.ok(await blobStore.get('Designs/huge.qcover'));
  const readHuge = await api.fileRead({ path: 'Designs/huge.qcover' });
  assert.equal(readHuge.text.length, hugeText.length);

  // 4. Inventory merges synced KV + local blobStore cleanly
  const inv = await api.inventory();
  const paths = inv.files.map((f) => f.path).sort();
  assert.deepEqual(paths, [
    'Designs/demo.qcover',
    'Designs/huge.qcover',
    'QiaomuCoverData/fonts/demo.woff2',
  ]);

  // 5. Rename & trash
  await api.fileRename({ path: 'Designs/demo.qcover', to: 'Designs/renamed.qcover' });
  assert.equal(await api.fileStat({ path: 'Designs/demo.qcover' }), null);
  assert.equal((await api.fileRead({ path: 'Designs/renamed.qcover' })).text, '{"title":"hello"}');

  await api.fileTrash({ path: 'Designs/renamed.qcover' });
  assert.equal(await api.fileStat({ path: 'Designs/renamed.qcover' }), null);

  // 6. Exported PNG triggers export callback
  const pngStub = new Uint8Array([137, 80, 78, 71]);
  await api.fileWrite({ path: 'Covers/out.png', base64: bytesToBase64(pngStub) });
  assert.equal(exports.length, 1);
  assert.equal(exports[0].filename, 'out.png');
  assert.equal(exports[0].mime, 'image/png');

  // Ensure KV keys respect Dashbord key pattern
  for (const key of kv.keys()) {
    assert.match(key, /^[A-Za-z0-9._:-]{1,128}$/);
    assert.ok(!key.startsWith('__'));
  }
});

test('secrets use storage:secret flag and reload via load()', async () => {
  const { ctx, kvMeta } = createMockCtx();
  const api = createDashbordApi({
    ctx,
    blobStore: createLocalBlobStore(),
    getPluginSettings: () => ({ auto_download_export: true, use_host_ai: true, language: 'zh' }),
  });

  await api.secretSet({ id: 'openai-key', value: 'sk-test-123' });
  assert.equal(kvMeta.get('sec:openai-key')?.secret, true);
  assert.equal(await api.secretGet({ id: 'openai-key' }), 'sk-test-123');

  const loaded = await api.load();
  assert.equal(loaded.secrets['openai-key'], 'sk-test-123');

  await api.save({ revision: loaded.revision, data: { settings: { defaultPlatform: 'xhs-3x4' } } });
  const reloaded = await api.load();
  assert.equal(reloaded.revision, 1);
  assert.equal(reloaded.data.settings.defaultPlatform, 'xhs-3x4');
});

test('path traversal and unsafe relative paths are rejected', async () => {
  const { ctx } = createMockCtx();
  const api = createDashbordApi({
    ctx,
    blobStore: createLocalBlobStore(),
    getPluginSettings: () => ({ auto_download_export: true, use_host_ai: true, language: 'zh' }),
  });

  await assert.rejects(() => api.fileWrite({ path: '../escape.txt', text: 'bad' }));
  await assert.rejects(() => api.fileWrite({ path: '.hidden/secret.txt', text: 'bad' }));
  await assert.rejects(() => api.fileWrite({ path: 'C:\\Windows\\bad.txt', text: 'bad' }));
});

test('network request bridges through ctx.net.fetch with headers and base64 payload', async () => {
  const { ctx, netCalls } = createMockCtx();
  const api = createDashbordApi({
    ctx,
    blobStore: createLocalBlobStore(),
    getPluginSettings: () => ({ auto_download_export: true, use_host_ai: true, language: 'zh' }),
  });

  const res = await api.request({
    url: 'https://api.example.com/v1/test',
    method: 'POST',
    contentType: 'application/json',
    headers: { Authorization: 'Bearer tok' },
    body: '{"hello":1}',
  });

  assert.equal(res.status, 200);
  assert.equal(res.headers['x-test'], 'dashbord');
  const decoded = JSON.parse(Buffer.from(res.base64, 'base64').toString('utf8'));
  assert.equal(decoded.ok, true);
  assert.equal(netCalls.length, 1);
  assert.equal(netCalls[0].url, 'https://api.example.com/v1/test');
});

test('manifest.json and dist/manifest.json are valid Dashbord manifests', async () => {
  const rootManifest = JSON.parse(await readFile(path.join(ROOT, 'manifest.json'), 'utf8'));
  assert.equal(rootManifest.manifest_version, 1);
  assert.equal(rootManifest.id, 'qiaomu-cover-design');
  assert.equal(rootManifest.shadow_dom, false);
  assert.ok(rootManifest.contributes.page);
  assert.ok(rootManifest.contributes.right_dock);

  const distManifest = JSON.parse(await readFile(path.join(ROOT, 'dist/manifest.json'), 'utf8'));
  assert.equal(distManifest.entry, 'index.js');
  assert.equal(distManifest.style, 'style.css');
  assert.equal(distManifest.icon, 'assets/logo.svg');
});
