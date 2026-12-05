import { useSyncExternalStore } from 'react';
import type { Attachment } from './types';

export interface ComposerDraft {
  readonly text: string;
  readonly attachments: readonly Attachment[];
  readonly uploading: boolean;
  readonly sending: boolean;
}

interface PersistedDraft {
  text: string;
  attachments: Attachment[];
  updatedAt: number;
}

const STORAGE_KEY = 'agu.composer.drafts.v1';
const MAX_PERSISTED = 40;

const EMPTY_DRAFT: ComposerDraft = Object.freeze({
  text: '',
  attachments: Object.freeze([] as Attachment[]),
  uploading: false,
  sending: false,
});

const drafts = new Map<string, ComposerDraft>();
const uploadCounts = new Map<string, number>();
const listenersByKey = new Map<string, Set<() => void>>();

function loadFromSessionStorage(): void {
  if (typeof window === 'undefined') return;
  try {
    const raw = window.sessionStorage.getItem(STORAGE_KEY);
    if (!raw) return;
    const parsed = JSON.parse(raw) as Record<string, PersistedDraft>;
    if (!parsed || typeof parsed !== 'object') return;
    for (const [key, item] of Object.entries(parsed)) {
      if (!item || typeof item !== 'object') continue;
      const text = typeof item.text === 'string' ? item.text : '';
      const attachments = Array.isArray(item.attachments) ? item.attachments : [];
      if (!text && attachments.length === 0) continue;
      drafts.set(
        key,
        Object.freeze({
          text,
          attachments: Object.freeze([...attachments]),
          uploading: false,
          sending: false,
        }),
      );
    }
  } catch {
    // ignore corrupted or unavailable sessionStorage
  }
}

loadFromSessionStorage();

let persistTimer: number | null = null;
const updatedAtByKey = new Map<string, number>();

function schedulePersist(): void {
  if (typeof window === 'undefined') return;
  if (persistTimer !== null) return;
  persistTimer = window.setTimeout(() => {
    persistTimer = null;
    try {
      const entries: Array<[string, PersistedDraft]> = [];
      for (const [key, d] of drafts.entries()) {
        if (!d.text && d.attachments.length === 0) continue;
        entries.push([
          key,
          {
            text: d.text,
            attachments: [...d.attachments],
            updatedAt: updatedAtByKey.get(key) || Date.now(),
          },
        ]);
      }
      entries.sort((a, b) => b[1].updatedAt - a[1].updatedAt);
      const trimmed = Object.fromEntries(entries.slice(0, MAX_PERSISTED));
      if (Object.keys(trimmed).length === 0) {
        window.sessionStorage.removeItem(STORAGE_KEY);
      } else {
        window.sessionStorage.setItem(STORAGE_KEY, JSON.stringify(trimmed));
      }
    } catch {
      // ignore storage quota errors
    }
  }, 120);
}

function notify(key: string): void {
  const set = listenersByKey.get(key);
  if (!set) return;
  for (const fn of set) {
    fn();
  }
}

function writeDraft(key: string, next: ComposerDraft, persist = true): void {
  const isEmpty = !next.text && next.attachments.length === 0 && !next.uploading && !next.sending;
  if (isEmpty) {
    drafts.delete(key);
    updatedAtByKey.delete(key);
  } else {
    drafts.set(key, Object.freeze(next));
    if (persist) updatedAtByKey.set(key, Date.now());
  }
  if (persist) schedulePersist();
  notify(key);
}

export function getDraft(key: string): ComposerDraft {
  return drafts.get(key) || EMPTY_DRAFT;
}

export function subscribeDraft(key: string, listener: () => void): () => void {
  let set = listenersByKey.get(key);
  if (!set) {
    set = new Set();
    listenersByKey.set(key, set);
  }
  set.add(listener);
  return () => {
    const cur = listenersByKey.get(key);
    if (!cur) return;
    cur.delete(listener);
    if (cur.size === 0) listenersByKey.delete(key);
  };
}

export function setDraftText(key: string, text: string): void {
  const cur = getDraft(key);
  if (cur.text === text) return;
  writeDraft(key, { ...cur, text }, true);
}

export function addDraftAttachment(key: string, att: Attachment): void {
  const cur = getDraft(key);
  if (cur.attachments.some((a) => a.id === att.id)) return;
  writeDraft(
    key,
    {
      ...cur,
      attachments: Object.freeze([...cur.attachments, att]),
    },
    true,
  );
}

export function removeDraftAttachment(key: string, attId: string): void {
  const cur = getDraft(key);
  const nextAtts = cur.attachments.filter((a) => a.id !== attId);
  if (nextAtts.length === cur.attachments.length) return;
  writeDraft(
    key,
    {
      ...cur,
      attachments: Object.freeze(nextAtts),
    },
    true,
  );
}

export function beginDraftUpload(key: string): void {
  const nextCount = (uploadCounts.get(key) || 0) + 1;
  uploadCounts.set(key, nextCount);
  const cur = getDraft(key);
  if (!cur.uploading) {
    writeDraft(key, { ...cur, uploading: true }, false);
  }
}

export function endDraftUpload(key: string): void {
  const nextCount = Math.max(0, (uploadCounts.get(key) || 0) - 1);
  if (nextCount === 0) {
    uploadCounts.delete(key);
  } else {
    uploadCounts.set(key, nextCount);
  }
  const cur = getDraft(key);
  const shouldUpload = nextCount > 0;
  if (cur.uploading !== shouldUpload) {
    writeDraft(key, { ...cur, uploading: shouldUpload }, false);
  }
}

export function tryBeginDraftSend(key: string): boolean {
  const cur = getDraft(key);
  if (cur.sending) return false;
  writeDraft(key, { ...cur, sending: true }, false);
  return true;
}

export function endDraftSend(key: string, clearContent: boolean): void {
  const cur = getDraft(key);
  if (clearContent) {
    writeDraft(
      key,
      {
        text: '',
        attachments: Object.freeze([] as Attachment[]),
        uploading: cur.uploading,
        sending: false,
      },
      true,
    );
    return;
  }
  if (cur.sending) {
    writeDraft(key, { ...cur, sending: false }, false);
  }
}

export function clearAllDrafts(): void {
  const keys = Array.from(new Set([...drafts.keys(), ...listenersByKey.keys()]));
  drafts.clear();
  uploadCounts.clear();
  updatedAtByKey.clear();
  if (typeof window !== 'undefined') {
    try {
      window.sessionStorage.removeItem(STORAGE_KEY);
    } catch {
      // ignore
    }
  }
  for (const key of keys) {
    notify(key);
  }
}

export function useComposerDraft(key: string): ComposerDraft {
  return useSyncExternalStore(
    (onStoreChange) => subscribeDraft(key, onStoreChange),
    () => getDraft(key),
    () => EMPTY_DRAFT,
  );
}
