/**
 * Dashbord host API adapter for Qiaomu Cover Design.
 *
 * Bridges the 26 upstream host methods onto Dashbord frontend plugin capabilities:
 * - Settings & workspace index -> ctx.storage (synced across devices)
 * - API keys / credentials     -> ctx.storage with { secret: true } (encrypted, respects sync_credentials)
 * - Small .qcover / .md files  -> ctx.storage (<= 200 KB, synced)
 * - Fonts / images / large doc -> IndexedDB local blob store (no KV quota pressure)
 * - External HTTP requests     -> ctx.net.fetch (host proxy, zero CORS issues)
 * - Cover export               -> Browser download + clipboard copy + optional Dashbord Notes link
 */

import type { DashbordPluginContext } from '../../../../sdk/dashbord-plugin-sdk';
import { createLocalBlobStore, type LocalBlobStore, type StoredFileRecord } from './idb-store';

export interface PluginRuntimeSettings {
  auto_download_export: boolean;
  use_host_ai: boolean;
  language: 'auto' | 'zh' | 'en';
}

export interface ExportNotificationPayload {
  filename: string;
  mime: string;
  bytes: Uint8Array;
  path?: string;
}

export interface CreateDashbordApiOptions {
  ctx: DashbordPluginContext;
  blobStore?: LocalBlobStore;
  getPluginSettings: () => PluginRuntimeSettings;
  onExported?: (payload: ExportNotificationPayload) => void;
}

interface SyncFileMeta {
  path: string;
  key: string;
  size: number;
  mtime: number;
  ctime: number;
  etag: string;
}

interface WorkspaceIndex {
  folders: Record<string, { mtime: number; ctime: number }>;
  files: Record<string, SyncFileMeta>;
  secrets: string[];
}

interface PersistedState {
  revision: number;
  data: Record<string, unknown>;
}

const STATE_KEY = 'qcover:state';
const INDEX_KEY = 'qcover:index';
const SECRET_PREFIX = 'sec:';
const FILE_PREFIX = 'ws:f:';
const SYNC_FILE_LIMIT_BYTES = 200 * 1024; // Keep well below Dashbord's 256 KB synced value limit
const MAX_FILE_BYTES = 64 * 1024 * 1024;

const LOCAL_ONLY_DIR_PREFIXES = [
  'QiaomuCoverData/fonts/',
  'QiaomuCoverData/gallery/',
  'QiaomuCoverData/image-jobs/',
];

const IMAGE_EXTENSIONS = new Set(['png', 'jpg', 'jpeg', 'webp', 'gif', 'avif', 'svg']);

export function bytesToBase64(bytes: Uint8Array): string {
  let value = '';
  for (let at = 0; at < bytes.length; at += 32768) {
    value += String.fromCharCode(...bytes.subarray(at, at + 32768));
  }
  return btoa(value);
}

export function base64ToBytes(base64: string): Uint8Array {
  const binary = atob(base64);
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i += 1) {
    bytes[i] = binary.charCodeAt(i);
  }
  return bytes;
}

function normalizeRelativePath(raw: unknown, allowEmpty = false): string {
  if (typeof raw !== 'string') {
    throw new Error('Choose a relative path within the cover workspace');
  }
  const normalized = raw.replace(/\\/g, '/').replace(/^\/+|\/+$/g, '').replace(/\/+/g, '/');
  if (!normalized) {
    if (allowEmpty) return '';
    throw new Error('Choose a relative path within the cover workspace');
  }
  if (normalized.includes('\0') || /^[A-Za-z]:/.test(normalized)) {
    throw new Error('Path outside workspace');
  }
  for (const seg of normalized.split('/')) {
    if (!seg || seg === '.' || seg === '..' || seg.startsWith('.')) {
      throw new Error('Choose a relative path within the cover workspace');
    }
  }
  return normalized;
}

function parentDirs(filePath: string): string[] {
  const parts = filePath.split('/');
  const dirs: string[] = [];
  for (let i = 1; i < parts.length; i += 1) {
    dirs.push(parts.slice(0, i).join('/'));
  }
  return dirs;
}

function fileExt(path: string): string {
  const base = path.split('/').at(-1) || '';
  const idx = base.lastIndexOf('.');
  return idx > 0 ? base.slice(idx + 1).toLowerCase() : '';
}

function mimeFromFilename(filename: string): string {
  switch (fileExt(filename)) {
    case 'png':
      return 'image/png';
    case 'jpg':
    case 'jpeg':
      return 'image/jpeg';
    case 'webp':
      return 'image/webp';
    case 'svg':
      return 'image/svg+xml';
    default:
      return 'application/octet-stream';
  }
}

async function sha256Hex(bytes: Uint8Array): Promise<string> {
  if (typeof crypto !== 'undefined' && crypto.subtle) {
    const copy = new Uint8Array(bytes.byteLength);
    copy.set(bytes);
    const hash = await crypto.subtle.digest('SHA-256', copy.buffer);
    return [...new Uint8Array(hash)].map((b) => b.toString(16).padStart(2, '0')).join('');
  }
  // Lightweight deterministic fallback for environments without WebCrypto
  let h1 = 0x811c9dc5;
  let h2 = 0x1000193;
  for (let i = 0; i < bytes.length; i += 1) {
    h1 ^= bytes[i];
    h1 = Math.imul(h1, 0x01000193);
    h2 ^= bytes[i] ^ (i & 0xff);
    h2 = Math.imul(h2, 0x01000193);
  }
  return `${(h1 >>> 0).toString(16).padStart(8, '0')}${(h2 >>> 0).toString(16).padStart(8, '0')}`;
}

async function storageKeyForPath(relPath: string): Promise<string> {
  const digest = await sha256Hex(new TextEncoder().encode(relPath));
  return `${FILE_PREFIX}${digest.slice(0, 32)}`;
}

function secretKeyForId(id: string): string {
  const clean = String(id || '').replace(/[^A-Za-z0-9._:-]/g, '_').slice(0, 110);
  if (!clean) throw new Error('Invalid secret id');
  return `${SECRET_PREFIX}${clean}`;
}

function shouldStoreInSyncedKV(relPath: string, isBinary: boolean, byteLength: number): boolean {
  if (isBinary) return false;
  if (byteLength > SYNC_FILE_LIMIT_BYTES) return false;
  for (const prefix of LOCAL_ONLY_DIR_PREFIXES) {
    if (relPath.startsWith(prefix)) return false;
  }
  const ext = fileExt(relPath);
  if (IMAGE_EXTENSIONS.has(ext) || ['woff', 'woff2', 'ttf', 'otf', 'gz', 'zip'].includes(ext)) {
    return false;
  }
  return true;
}

function isUserExportImage(relPath: string, isBinary: boolean): boolean {
  if (!isBinary) return false;
  if (relPath.startsWith('QiaomuCoverData/')) return false;
  const ext = fileExt(relPath);
  return ext === 'png' || ext === 'jpg' || ext === 'jpeg' || ext === 'webp';
}

export function triggerBrowserDownload(filename: string, bytes: Uint8Array, mime?: string): void {
  if (typeof document === 'undefined' || typeof URL === 'undefined' || !URL.createObjectURL) return;
  const copy = new Uint8Array(bytes.byteLength);
  copy.set(bytes);
  const blob = new Blob([copy.buffer], { type: mime || mimeFromFilename(filename) });
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement('a');
  anchor.href = url;
  anchor.download = filename;
  anchor.style.display = 'none';
  document.body.appendChild(anchor);
  anchor.click();
  anchor.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 10_000);
}

/** Browser-side directory handles chosen via showDirectoryPicker(), keyed by virtual label. */
const pickedDirectories = new Map<string, any>();

export async function pickBrowserDirectory(): Promise<string | null> {
  const picker = (globalThis as any).showDirectoryPicker;
  if (typeof picker !== 'function') {
    return null;
  }
  try {
    const handle = await picker({ mode: 'read' });
    const id = `/browser-folder/${handle.name || 'images'}`;
    pickedDirectories.set(id, handle);
    return id;
  } catch (err: any) {
    if (err?.name === 'AbortError') return null;
    throw err;
  }
}

export function createDashbordApi({
  ctx,
  blobStore = createLocalBlobStore(),
  getPluginSettings,
  onExported,
}: CreateDashbordApiOptions) {
  let writeLane = Promise.resolve<unknown>(undefined);
  const serial = <T>(fn: () => Promise<T>): Promise<T> => {
    const next = writeLane.catch(() => undefined).then(fn);
    writeLane = next;
    return next;
  };

  let indexCache: WorkspaceIndex | null = null;

  async function loadIndex(): Promise<WorkspaceIndex> {
    if (indexCache) return indexCache;
    const saved = await ctx.storage.get<WorkspaceIndex>(INDEX_KEY);
    indexCache = {
      folders: saved?.folders && typeof saved.folders === 'object' ? { ...saved.folders } : {},
      files: saved?.files && typeof saved.files === 'object' ? { ...saved.files } : {},
      secrets: Array.isArray(saved?.secrets) ? [...new Set(saved.secrets.filter((s) => typeof s === 'string'))] : [],
    };
    return indexCache;
  }

  async function saveIndex(index: WorkspaceIndex): Promise<void> {
    indexCache = index;
    await ctx.storage.set(INDEX_KEY, index);
  }

  function invalidateIndexCache(): void {
    indexCache = null;
  }

  function ensureFoldersInIndex(index: WorkspaceIndex, relPath: string, now: number): boolean {
    let changed = false;
    for (const dir of parentDirs(relPath)) {
      if (!index.folders[dir]) {
        index.folders[dir] = { mtime: now, ctime: now };
        changed = true;
      }
    }
    return changed;
  }

  async function readExistingEntry(relPath: string): Promise<{
    source: 'kv' | 'idb';
    binary: boolean;
    text?: string;
    bytes?: Uint8Array;
    size: number;
    mtime: number;
    ctime: number;
    etag: string;
  } | null> {
    const index = await loadIndex();
    const meta = index.files[relPath];
    if (meta) {
      const payload = await ctx.storage.get<{ text?: string; etag?: string }>(meta.key);
      if (payload && typeof payload.text === 'string') {
        return {
          source: 'kv',
          binary: false,
          text: payload.text,
          size: meta.size,
          mtime: meta.mtime,
          ctime: meta.ctime,
          etag: meta.etag,
        };
      }
    }
    const local = await blobStore.get(relPath);
    if (local) {
      return {
        source: 'idb',
        binary: local.binary,
        text: local.text,
        bytes: local.bytes ? new Uint8Array(local.bytes) : undefined,
        size: local.size,
        mtime: local.mtime,
        ctime: local.ctime,
        etag: local.etag,
      };
    }
    return null;
  }

  function detectPlatform(): string {
    const nav = typeof navigator !== 'undefined' ? navigator : undefined;
    const ua = String(nav?.userAgent || '').toLowerCase();
    if (ua.includes('mac')) return 'darwin';
    if (ua.includes('win')) return 'win32';
    return 'linux';
  }

  const api = {
    invalidateCache: invalidateIndexCache,

    async load() {
      const [saved, index] = await Promise.all([
        ctx.storage.get<PersistedState>(STATE_KEY),
        loadIndex(),
      ]);
      const secrets: Record<string, string> = {};
      await Promise.all(
        index.secrets.map(async (id) => {
          try {
            const val = await ctx.storage.get<string>(secretKeyForId(id));
            if (typeof val === 'string' && val.length > 0) {
              secrets[id] = val;
            }
          } catch {
            // Ignore unreadable secret keys when storage:secret is revoked
          }
        }),
      );
      return {
        revision: typeof saved?.revision === 'number' ? saved.revision : 0,
        data: saved?.data && typeof saved.data === 'object' ? saved.data : {},
        secrets,
      };
    },

    save(request: { revision?: number; data?: Record<string, unknown> }) {
      return serial(async () => {
        const current = await ctx.storage.get<PersistedState>(STATE_KEY);
        const currentRev = typeof current?.revision === 'number' ? current.revision : 0;
        const nextRev = Math.max(currentRev, typeof request?.revision === 'number' ? request.revision : 0) + 1;
        const next: PersistedState = {
          revision: nextRev,
          data: request?.data && typeof request.data === 'object' ? request.data : {},
        };
        await ctx.storage.set(STATE_KEY, next);
        return { revision: nextRev };
      });
    },

    async info() {
      return {
        platform: detectPlatform(),
        workspaceRoot: 'Dashbord://qiaomu-cover-design',
      };
    },

    async inventory() {
      const [index, localFiles] = await Promise.all([loadIndex(), blobStore.list()]);
      const fileMap = new Map<string, { path: string; stat: { type: 'file'; size: number; mtime: number; ctime: number }; etag: string }>();
      const folderMap = new Map<string, { path: string; stat: { type: 'folder'; size: number; mtime: number; ctime: number } }>();

      for (const [dir, ts] of Object.entries(index.folders)) {
        folderMap.set(dir, {
          path: dir,
          stat: { type: 'folder', size: 0, mtime: ts.mtime, ctime: ts.ctime },
        });
      }

      for (const meta of Object.values(index.files)) {
        fileMap.set(meta.path, {
          path: meta.path,
          stat: { type: 'file', size: meta.size, mtime: meta.mtime, ctime: meta.ctime },
          etag: meta.etag,
        });
        for (const dir of parentDirs(meta.path)) {
          if (!folderMap.has(dir)) {
            folderMap.set(dir, {
              path: dir,
              stat: { type: 'folder', size: 0, mtime: meta.mtime, ctime: meta.ctime },
            });
          }
        }
      }

      for (const local of localFiles) {
        if (!fileMap.has(local.path)) {
          fileMap.set(local.path, {
            path: local.path,
            stat: { type: 'file', size: local.size, mtime: local.mtime, ctime: local.ctime },
            etag: local.etag,
          });
        }
        for (const dir of parentDirs(local.path)) {
          if (!folderMap.has(dir)) {
            folderMap.set(dir, {
              path: dir,
              stat: { type: 'folder', size: 0, mtime: local.mtime, ctime: local.ctime },
            });
          }
        }
      }

      return {
        root: 'Dashbord://qiaomu-cover-design',
        files: [...fileMap.values()],
        folders: [...folderMap.values()],
      };
    },

    async fileStat(request: { path: string }) {
      const rel = normalizeRelativePath(request?.path, true);
      if (!rel) {
        return { type: 'folder', size: 0, mtime: Date.now(), ctime: Date.now() };
      }
      const entry = await readExistingEntry(rel);
      if (entry) {
        return { type: 'file', size: entry.size, mtime: entry.mtime, ctime: entry.ctime };
      }
      const index = await loadIndex();
      if (index.folders[rel]) {
        const ts = index.folders[rel];
        return { type: 'folder', size: 0, mtime: ts.mtime, ctime: ts.ctime };
      }
      // Implicit folder created by local IndexedDB files
      const prefix = `${rel}/`;
      const localFiles = await blobStore.list();
      const child = localFiles.find((f) => f.path.startsWith(prefix));
      if (child) {
        return { type: 'folder', size: 0, mtime: child.mtime, ctime: child.ctime };
      }
      return null;
    },

    async fileList(request?: { path?: string }) {
      const dir = normalizeRelativePath(request?.path || '', true);
      const snap = await api.inventory();
      const files = new Set<string>();
      const folders = new Set<string>();
      const prefix = dir ? `${dir}/` : '';

      for (const f of snap.files) {
        if (!f.path.startsWith(prefix)) continue;
        const rest = f.path.slice(prefix.length);
        const slash = rest.indexOf('/');
        if (slash === -1) files.add(f.path);
        else folders.add(`${prefix}${rest.slice(0, slash)}`);
      }
      for (const d of snap.folders) {
        if (!d.path.startsWith(prefix)) continue;
        const rest = d.path.slice(prefix.length);
        if (!rest) continue;
        const slash = rest.indexOf('/');
        if (slash === -1) folders.add(d.path);
        else folders.add(`${prefix}${rest.slice(0, slash)}`);
      }
      return { files: [...files], folders: [...folders] };
    },

    async fileRead(request: { path: string; binary?: boolean }) {
      const rel = normalizeRelativePath(request?.path);
      const entry = await readExistingEntry(rel);
      if (!entry) {
        throw new Error(`File not found: ${rel}`);
      }
      const stat = { type: 'file', size: entry.size, mtime: entry.mtime, ctime: entry.ctime };
      if (request?.binary) {
        const bytes = entry.bytes ?? new TextEncoder().encode(entry.text ?? '');
        return { path: rel, base64: bytesToBase64(bytes), etag: entry.etag, stat };
      }
      const text = entry.text ?? new TextDecoder().decode(entry.bytes ?? new Uint8Array());
      return { path: rel, text, etag: entry.etag, stat };
    },

    fileWrite(request: {
      path: string;
      text?: string;
      base64?: string;
      exclusive?: boolean;
      etag?: string;
      expected?: string;
    }) {
      return serial(async () => {
        const rel = normalizeRelativePath(request?.path);
        const isBinary = typeof request?.base64 === 'string' && typeof request?.text !== 'string';
        let bytes: Uint8Array;
        let text: string | undefined;

        if (typeof request?.text === 'string') {
          text = request.text;
          bytes = new TextEncoder().encode(text);
        } else if (typeof request?.base64 === 'string') {
          bytes = base64ToBytes(request.base64);
        } else {
          throw new Error('Invalid file data');
        }

        if (bytes.byteLength > MAX_FILE_BYTES) {
          throw new Error('File exceeds 64 MB');
        }

        const existing = await readExistingEntry(rel);
        if (request?.exclusive && existing) {
          throw new Error('File already exists');
        }
        if (request?.etag !== undefined && (existing?.etag ?? null) !== request.etag) {
          throw new Error('File changed in another editor');
        }
        if (request?.expected !== undefined && existing?.text !== request.expected) {
          throw new Error('File changed in another editor');
        }

        const now = Date.now();
        const ctime = existing?.ctime ?? now;
        const etag = await sha256Hex(bytes);
        const index = await loadIndex();
        let indexDirty = ensureFoldersInIndex(index, rel, now);

        const useSyncedKV = shouldStoreInSyncedKV(rel, isBinary, bytes.byteLength);
        if (useSyncedKV) {
          const key = index.files[rel]?.key ?? (await storageKeyForPath(rel));
          await ctx.storage.set(key, { text });
          index.files[rel] = { path: rel, key, size: bytes.byteLength, mtime: now, ctime, etag };
          indexDirty = true;
          // If previously stored in IDB (e.g., shrunk back under limit), remove stale local copy
          if (existing?.source === 'idb') {
            await blobStore.delete(rel);
          }
        } else {
          // Remove from synced KV if it grew past the sync limit
          if (index.files[rel]) {
            const oldKey = index.files[rel].key;
            delete index.files[rel];
            indexDirty = true;
            await ctx.storage.remove(oldKey).catch(() => undefined);
          }
          const copy = new Uint8Array(bytes.byteLength);
          copy.set(bytes);
          const record: StoredFileRecord = {
            path: rel,
            binary: isBinary,
            text: isBinary ? undefined : text,
            bytes: isBinary ? copy.buffer : undefined,
            size: bytes.byteLength,
            mtime: now,
            ctime,
            etag,
          };
          await blobStore.put(record);
        }

        if (indexDirty) {
          await saveIndex(index);
        }

        if (isUserExportImage(rel, isBinary)) {
          const filename = rel.split('/').at(-1) || 'cover.png';
          const mime = mimeFromFilename(filename);
          const prefs = getPluginSettings();
          if (prefs.auto_download_export) {
            triggerBrowserDownload(filename, bytes, mime);
          }
          onExported?.({ filename, mime, bytes, path: rel });
        }

        return {
          path: rel,
          etag,
          stat: { type: 'file', size: bytes.byteLength, mtime: now, ctime },
        };
      });
    },

    fileMkdir(request: { path: string }) {
      return serial(async () => {
        const rel = normalizeRelativePath(request?.path);
        const now = Date.now();
        const index = await loadIndex();
        let dirty = ensureFoldersInIndex(index, `${rel}/_`, now);
        if (!index.folders[rel]) {
          index.folders[rel] = { mtime: now, ctime: now };
          dirty = true;
        }
        if (dirty) await saveIndex(index);
        const ts = index.folders[rel];
        return {
          path: rel,
          stat: { type: 'folder', size: 0, mtime: ts.mtime, ctime: ts.ctime },
        };
      });
    },

    fileRename(request: { path: string; to: string; etag?: string }) {
      return serial(async () => {
        const from = normalizeRelativePath(request?.path);
        const to = normalizeRelativePath(request?.to);
        const now = Date.now();
        if (from === to) {
          const stat = await api.fileStat({ path: to });
          return { path: to, stat };
        }
        const existingTarget = await api.fileStat({ path: to });
        if (existingTarget) {
          throw new Error('Destination already exists');
        }

        const entry = await readExistingEntry(from);
        const index = await loadIndex();

        if (entry) {
          if (request?.etag !== undefined && entry.etag !== request.etag) {
            throw new Error('File changed before rename');
          }
          ensureFoldersInIndex(index, to, now);
          if (entry.source === 'kv') {
            const oldMeta = index.files[from];
            const newKey = await storageKeyForPath(to);
            await ctx.storage.set(newKey, { text: entry.text });
            delete index.files[from];
            index.files[to] = {
              path: to,
              key: newKey,
              size: entry.size,
              mtime: now,
              ctime: entry.ctime,
              etag: entry.etag,
            };
            await saveIndex(index);
            if (oldMeta && oldMeta.key !== newKey) {
              await ctx.storage.remove(oldMeta.key).catch(() => undefined);
            }
          } else {
            const local = await blobStore.get(from);
            if (local) {
              await blobStore.put({ ...local, path: to, mtime: now });
              await blobStore.delete(from);
            }
            await saveIndex(index);
          }
          return {
            path: to,
            stat: { type: 'file', size: entry.size, mtime: now, ctime: entry.ctime },
          };
        }

        // Folder rename
        const prefix = `${from}/`;
        const movedFolders: Record<string, { mtime: number; ctime: number }> = {};
        for (const [dir, ts] of Object.entries(index.folders)) {
          if (dir === from) movedFolders[to] = { ...ts, mtime: now };
          else if (dir.startsWith(prefix)) movedFolders[`${to}/${dir.slice(prefix.length)}`] = { ...ts, mtime: now };
          else movedFolders[dir] = ts;
        }
        index.folders = movedFolders;

        for (const [p, meta] of Object.entries({ ...index.files })) {
          if (!p.startsWith(prefix)) continue;
          const nextPath = `${to}/${p.slice(prefix.length)}`;
          const newKey = await storageKeyForPath(nextPath);
          const payload = await ctx.storage.get(meta.key);
          if (payload !== null) {
            await ctx.storage.set(newKey, payload);
          }
          delete index.files[p];
          index.files[nextPath] = { ...meta, path: nextPath, key: newKey, mtime: now };
          if (meta.key !== newKey) {
            await ctx.storage.remove(meta.key).catch(() => undefined);
          }
        }

        const localFiles = await blobStore.list();
        for (const local of localFiles) {
          if (!local.path.startsWith(prefix)) continue;
          const nextPath = `${to}/${local.path.slice(prefix.length)}`;
          await blobStore.put({ ...local, path: nextPath, mtime: now });
          await blobStore.delete(local.path);
        }

        await saveIndex(index);
        return {
          path: to,
          stat: { type: 'folder', size: 0, mtime: now, ctime: now },
        };
      });
    },

    fileTrash(request: { path: string }) {
      return serial(async () => {
        const rel = normalizeRelativePath(request?.path);
        const prefix = `${rel}/`;
        const index = await loadIndex();
        let dirty = false;

        for (const key of Object.keys(index.folders)) {
          if (key === rel || key.startsWith(prefix)) {
            delete index.folders[key];
            dirty = true;
          }
        }

        const kvKeysToRemove: string[] = [];
        for (const [p, meta] of Object.entries(index.files)) {
          if (p === rel || p.startsWith(prefix)) {
            kvKeysToRemove.push(meta.key);
            delete index.files[p];
            dirty = true;
          }
        }

        if (dirty) await saveIndex(index);
        await Promise.all(kvKeysToRemove.map((k) => ctx.storage.remove(k).catch(() => undefined)));

        const localFiles = await blobStore.list();
        await Promise.all(
          localFiles
            .filter((f) => f.path === rel || f.path.startsWith(prefix))
            .map((f) => blobStore.delete(f.path)),
        );

        return { recoveryPath: '' };
      });
    },

    async exportFile(request: { directory?: string; filename: string; base64: string }) {
      const filename = String(request?.filename || 'cover.png').split(/[\\/]/).at(-1) || 'cover.png';
      const bytes = base64ToBytes(request?.base64 || '');
      const mime = mimeFromFilename(filename);
      triggerBrowserDownload(filename, bytes, mime);
      onExported?.({ filename, mime, bytes, path: filename });
      return filename;
    },

    async folderImages(request: { folder: string }) {
      const handle = pickedDirectories.get(request?.folder);
      if (!handle) {
        throw new Error('浏览器前端插件无法直接访问任意本机路径，请点击「选择文件夹」授权目录，或直接拖入/上传图片。');
      }
      const out: { name: string; rel: string; size: number; mtime: number }[] = [];
      for await (const [name, entry] of handle.entries()) {
        if (entry.kind !== 'file') continue;
        if (!IMAGE_EXTENSIONS.has(fileExt(name))) continue;
        const file = await entry.getFile();
        out.push({ name, rel: name, size: file.size, mtime: file.lastModified });
        if (out.length >= 200) break;
      }
      return out.sort((a, b) => b.mtime - a.mtime);
    },

    async folderImageData(request: { folder: string; image: { name?: string; rel?: string } }) {
      const handle = pickedDirectories.get(request?.folder);
      const name = request?.image?.rel || request?.image?.name;
      if (!handle || !name) {
        throw new Error('目录句柄已失效，请重新选择图片文件夹。');
      }
      const fileHandle = await handle.getFileHandle(name);
      const file = await fileHandle.getFile();
      const buf = new Uint8Array(await file.arrayBuffer());
      return { base64: bytesToBase64(buf) };
    },

    async magpie() {
      return 'http://127.0.0.1:3425/v1';
    },

    async request(request: {
      url: string;
      method?: string;
      headers?: Record<string, string>;
      contentType?: string;
      body?: string;
      base64?: string;
      timeoutMs?: number;
    }) {
      const headers = new Headers(request?.headers || {});
      if (request?.contentType && !headers.has('Content-Type')) {
        headers.set('Content-Type', request.contentType);
      }

      let body: BodyInit | undefined;
      if (typeof request?.base64 === 'string') {
        const bytes = base64ToBytes(request.base64);
        const copy = new Uint8Array(bytes.byteLength);
        copy.set(bytes);
        body = copy;
      } else if (typeof request?.body === 'string') {
        body = request.body;
      }

      const timeoutMs = Math.min(Math.max(Number(request?.timeoutMs) || 60_000, 1_000), 60_000);
      const res = await ctx.net.fetch(request.url, {
        method: request.method || 'GET',
        headers,
        body,
        timeoutMs,
      });

      const buf = new Uint8Array(await res.arrayBuffer());
      const respHeaders: Record<string, string> = {};
      res.headers.forEach((value, key) => {
        respHeaders[key.toLowerCase()] = value;
      });
      return {
        status: res.status,
        headers: respHeaders,
        base64: bytesToBase64(buf),
      };
    },

    async secretGet(request: { id: string }) {
      const val = await ctx.storage.get<string>(secretKeyForId(request?.id));
      return typeof val === 'string' ? val : null;
    },

    secretSet(request: { id: string; value: string }) {
      return serial(async () => {
        const id = String(request?.id || '').trim();
        const key = secretKeyForId(id);
        const value = String(request?.value ?? '');
        const index = await loadIndex();

        if (!value) {
          await ctx.storage.remove(key).catch(() => undefined);
          if (index.secrets.includes(id)) {
            index.secrets = index.secrets.filter((s) => s !== id);
            await saveIndex(index);
          }
          return { ok: true };
        }

        await ctx.storage.set(key, value, { secret: true });
        if (!index.secrets.includes(id)) {
          index.secrets.push(id);
          await saveIndex(index);
        }
        return { ok: true };
      });
    },

    async oauthStart() {
      throw new Error('浏览器前端插件不支持本地 OAuth 回调端口，请改用 API Key 或 Dashbord 内置 AI 助手。');
    },
    async oauthPoll() {
      return { status: 'error', error: 'OAuth loopback unavailable in browser plugin' };
    },
    async oauthCancel() {
      return { ok: true };
    },

    async codexCall() {
      throw new Error('浏览器前端插件无法拉起本机 Codex CLI，请改用 API Key、Magpie 网关或 Dashbord 内置 AI 助手。');
    },
    async codexLoginStart() {
      throw new Error('浏览器前端插件无法拉起本机 Codex CLI。');
    },
    async codexLoginPoll() {
      return { status: 'error', error: 'Codex CLI unavailable in browser plugin' };
    },
    async codexLoginCancel() {
      return { ok: true };
    },
  };

  return api;
}
