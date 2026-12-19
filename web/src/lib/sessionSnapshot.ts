// Session snapshot of the converter queue.
//
// Signing in navigates the current tab to /login and back. The files and their
// per-file settings must survive that navigation, so the snapshot is written to
// IndexedDB (which can store File/Blob objects) and a small marker is left in
// sessionStorage. The marker is what tells the app to restore once on return;
// the entry is deleted as soon as it is read.
import type { FileItem, FileSettings, FileStatus, MediaKind, MediaProbe } from '@/lib/types';

const DB_NAME = 'fireconverter-session';
const DB_VERSION = 1;
const STORE_NAME = 'snapshots';
const SNAPSHOT_KEY = 'login-queue';
const MARKER_KEY = 'fireconverter.login-snapshot';
const MAX_AGE_MS = 30 * 60 * 1000;

export type SnapshotStatus = 'ready' | 'error' | 'canceled';

export interface SnapshotItem {
  id: string;
  file: Blob;
  fileName: string;
  fileType: string;
  fileLastModified: number;
  kind: MediaKind;
  name: string;
  size: number;
  status: SnapshotStatus;
  settings: FileSettings;
  probe?: MediaProbe;
  errorCode?: string;
  errorMessage?: string;
  warnings: string[];
}

export interface QueueSnapshot {
  version: 1;
  savedAt: number;
  items: SnapshotItem[];
}

let databasePromise: Promise<IDBDatabase> | null = null;

function requestResult<T>(request: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error ?? new Error('indexedDB request failed'));
  });
}

function transactionDone(transaction: IDBTransaction): Promise<void> {
  return new Promise((resolve, reject) => {
    transaction.oncomplete = () => resolve();
    transaction.onerror = () => reject(transaction.error ?? new Error('indexedDB transaction failed'));
    transaction.onabort = () => reject(transaction.error ?? new Error('indexedDB transaction aborted'));
  });
}

function openDatabase(): Promise<IDBDatabase> {
  if (!('indexedDB' in window)) {
    return Promise.reject(new Error('indexedDB is unavailable'));
  }
  if (!databasePromise) {
    databasePromise = new Promise((resolve, reject) => {
      const request = window.indexedDB.open(DB_NAME, DB_VERSION);
      request.onupgradeneeded = () => {
        const database = request.result;
        if (!database.objectStoreNames.contains(STORE_NAME)) {
          database.createObjectStore(STORE_NAME);
        }
      };
      request.onsuccess = () => resolve(request.result);
      request.onerror = () => {
        databasePromise = null;
        reject(request.error ?? new Error('indexedDB open failed'));
      };
    });
  }
  return databasePromise;
}

function snapshotStatus(status: FileStatus): SnapshotStatus {
  if (status === 'error' || status === 'canceled') return status;
  // Active and finished in-memory results cannot survive a page navigation.
  return 'ready';
}

function toSnapshotItem(item: FileItem): SnapshotItem {
  return {
    id: item.id,
    file: item.file,
    fileName: item.file.name,
    fileType: item.file.type,
    fileLastModified: item.file.lastModified,
    kind: item.kind,
    name: item.name,
    size: item.size,
    status: snapshotStatus(item.status),
    settings: { ...item.settings },
    probe: item.probe ? { ...item.probe } : undefined,
    errorCode: item.errorCode,
    errorMessage: item.errorMessage,
    warnings: [...item.warnings],
  };
}

/** saveQueueSnapshot stores the selected files, order and per-file settings. */
export async function saveQueueSnapshot(items: FileItem[]): Promise<void> {
  const snapshot: QueueSnapshot = {
    version: 1,
    savedAt: Date.now(),
    items: items.map(toSnapshotItem),
  };
  try {
    const database = await openDatabase();
    const transaction = database.transaction(STORE_NAME, 'readwrite');
    transaction.objectStore(STORE_NAME).put(snapshot, SNAPSHOT_KEY);
    await transactionDone(transaction);
    window.sessionStorage.setItem(MARKER_KEY, String(snapshot.savedAt));
  } catch {
    // Private mode or a full quota: sign-in still works, but the queue is not kept.
  }
}

/** takeQueueSnapshot reads and clears a pending snapshot, if the tab came back
 * from a login redirect recently. */
export async function takeQueueSnapshot(): Promise<QueueSnapshot | null> {
  let marker: string | null = null;
  try {
    marker = window.sessionStorage.getItem(MARKER_KEY);
    if (!marker) return null;
    window.sessionStorage.removeItem(MARKER_KEY);
  } catch {
    return null;
  }

  try {
    const database = await openDatabase();
    const transaction = database.transaction(STORE_NAME, 'readwrite');
    const store = transaction.objectStore(STORE_NAME);
    const read = store.get(SNAPSHOT_KEY);
    store.delete(SNAPSHOT_KEY);
    const snapshot = (await requestResult(read)) as QueueSnapshot | undefined;
    await transactionDone(transaction);
    if (!snapshot || snapshot.version !== 1 || !Array.isArray(snapshot.items)) return null;
    const savedAt = Number(marker) || snapshot.savedAt;
    if (!Number.isFinite(savedAt) || Date.now() - savedAt > MAX_AGE_MS) return null;
    return snapshot;
  } catch {
    return null;
  }
}
