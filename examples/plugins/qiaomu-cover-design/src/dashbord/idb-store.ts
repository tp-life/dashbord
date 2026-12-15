/**
 * Lightweight IndexedDB blob/file store for local-only large assets
 * (34 on-demand bundled fonts, gallery images, generated artwork, and oversized projects).
 * Automatically falls back to an in-memory map in non-browser / test environments.
 */

export interface StoredFileRecord {
  path: string;
  binary: boolean;
  text?: string;
  bytes?: ArrayBuffer;
  size: number;
  mtime: number;
  ctime: number;
  etag: string;
}

export interface LocalBlobStore {
  get(path: string): Promise<StoredFileRecord | null>;
  put(record: StoredFileRecord): Promise<void>;
  delete(path: string): Promise<void>;
  list(): Promise<StoredFileRecord[]>;
  clear(): Promise<void>;
}

const DB_NAME = 'dashbord-qiaomu-cover-design-v1';
const STORE_NAME = 'files';

class MemoryBlobStore implements LocalBlobStore {
  private map = new Map<string, StoredFileRecord>();

  async get(path: string): Promise<StoredFileRecord | null> {
    return this.map.get(path) ?? null;
  }

  async put(record: StoredFileRecord): Promise<void> {
    this.map.set(record.path, record);
  }

  async delete(path: string): Promise<void> {
    this.map.delete(path);
  }

  async list(): Promise<StoredFileRecord[]> {
    return [...this.map.values()];
  }

  async clear(): Promise<void> {
    this.map.clear();
  }
}

class IndexedDbBlobStore implements LocalBlobStore {
  private dbPromise: Promise<IDBDatabase> | null = null;
  private fallback = new MemoryBlobStore();
  private useFallback = false;

  private open(): Promise<IDBDatabase> {
    if (this.dbPromise) return this.dbPromise;
    this.dbPromise = new Promise<IDBDatabase>((resolve, reject) => {
      try {
        const req = indexedDB.open(DB_NAME, 1);
        req.onupgradeneeded = () => {
          const db = req.result;
          if (!db.objectStoreNames.contains(STORE_NAME)) {
            db.createObjectStore(STORE_NAME, { keyPath: 'path' });
          }
        };
        req.onsuccess = () => resolve(req.result);
        req.onerror = () => reject(req.error ?? new Error('IndexedDB open failed'));
      } catch (err) {
        reject(err);
      }
    }).catch((err) => {
      this.useFallback = true;
      this.dbPromise = null;
      throw err;
    });
    return this.dbPromise;
  }

  private async run<T>(mode: IDBTransactionMode, fn: (store: IDBObjectStore) => IDBRequest<T>): Promise<T> {
    const db = await this.open();
    return new Promise<T>((resolve, reject) => {
      const tx = db.transaction(STORE_NAME, mode);
      const store = tx.objectStore(STORE_NAME);
      const req = fn(store);
      req.onsuccess = () => resolve(req.result);
      req.onerror = () => reject(req.error ?? new Error('IndexedDB request failed'));
    });
  }

  async get(path: string): Promise<StoredFileRecord | null> {
    if (this.useFallback) return this.fallback.get(path);
    try {
      const res = await this.run<StoredFileRecord | undefined>('readonly', (s) => s.get(path));
      return res ?? null;
    } catch {
      this.useFallback = true;
      return this.fallback.get(path);
    }
  }

  async put(record: StoredFileRecord): Promise<void> {
    if (this.useFallback) return this.fallback.put(record);
    try {
      await this.run('readwrite', (s) => s.put(record));
    } catch {
      this.useFallback = true;
      await this.fallback.put(record);
    }
  }

  async delete(path: string): Promise<void> {
    if (this.useFallback) return this.fallback.delete(path);
    try {
      await this.run('readwrite', (s) => s.delete(path));
    } catch {
      this.useFallback = true;
      await this.fallback.delete(path);
    }
  }

  async list(): Promise<StoredFileRecord[]> {
    if (this.useFallback) return this.fallback.list();
    try {
      const res = await this.run<StoredFileRecord[]>('readonly', (s) => s.getAll());
      return Array.isArray(res) ? res : [];
    } catch {
      this.useFallback = true;
      return this.fallback.list();
    }
  }

  async clear(): Promise<void> {
    if (this.useFallback) return this.fallback.clear();
    try {
      await this.run('readwrite', (s) => s.clear());
    } catch {
      this.useFallback = true;
      await this.fallback.clear();
    }
  }
}

export function createLocalBlobStore(): LocalBlobStore {
  if (typeof indexedDB !== 'undefined') {
    return new IndexedDbBlobStore();
  }
  return new MemoryBlobStore();
}
