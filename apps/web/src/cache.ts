import type {
  Artifact,
  DocInfo,
  Memory,
  MemoryChange,
  MemoryStats,
  Project,
  ProjectDetail,
  Thread,
  ThreadDetail,
  ThreadDiff,
} from './types';
import { api } from './api';

export interface CachedContextData {
  memories: Memory[];
  memStats: MemoryStats | null;
  memChanges: MemoryChange[];
  docs: DocInfo[];
}

export interface CachedFileView {
  path: string;
  body: string;
  kind?: string;
  previewPath?: string;
  sources?: Array<{ id: string; title: string; status: string }>;
  noSources?: boolean;
  memoryMeta?: Memory;
}

interface PersistedSnapshot {
  v: number;
  projects: Project[];
  projectDetails: Array<[string, ProjectDetail]>;
  threadDetails: Array<[string, ThreadDetail]>;
}

const MAX_PERSISTED_PROJECTS = 4;
const MAX_PERSISTED_THREADS = 12;
const MAX_MEMORY_THREADS = 40;
const MAX_MEMORY_FILES = 30;
const PREFETCH_COOLDOWN_MS = 12_000;

class AguSWRCache {
  private scopeKey = '';
  private projects: Project[] | null = null;
  private projectDetails = new Map<string, ProjectDetail>();
  private projectAt = new Map<string, number>();
  private threadDetails = new Map<string, ThreadDetail>();
  private threadAt = new Map<string, number>();
  private threadDiffs = new Map<string, ThreadDiff>();
  private diffAt = new Map<string, number>();
  private contextData = new Map<string, CachedContextData>();
  private artifacts = new Map<string, { artifact: Artifact; content: string; mime?: string }>();
  private files = new Map<string, CachedFileView>();

  private inflightProjects = new Map<string, Promise<ProjectDetail>>();
  private inflightThreads = new Map<string, Promise<ThreadDetail>>();
  private persistTimer: number | null = null;
  private pendingTimers = new Set<number>();
  private generation = 0;

  private storageKey(): string {
    return this.scopeKey ? `agu.swr.v1.${this.scopeKey}` : '';
  }

  setScope(scopeKey: string) {
    const clean = scopeKey.trim();
    if (clean === this.scopeKey) return;
    this.clearMemory();
    this.scopeKey = clean;
    if (clean) {
      this.hydrateFromStorage();
    }
  }

  clearAll() {
    const key = this.storageKey();
    this.clearMemory();
    this.scopeKey = '';
    if (key && typeof window !== 'undefined') {
      try {
        localStorage.removeItem(key);
      } catch {
        // ignore
      }
    }
  }

  private clearMemory() {
    this.generation += 1;
    if (this.persistTimer) {
      window.clearTimeout(this.persistTimer);
      this.persistTimer = null;
    }
    for (const tid of this.pendingTimers) {
      window.clearTimeout(tid);
    }
    this.pendingTimers.clear();
    this.projects = null;
    this.projectDetails.clear();
    this.projectAt.clear();
    this.threadDetails.clear();
    this.threadAt.clear();
    this.threadDiffs.clear();
    this.diffAt.clear();
    this.contextData.clear();
    this.artifacts.clear();
    this.files.clear();
    this.inflightProjects.clear();
    this.inflightThreads.clear();
  }

  private hydrateFromStorage() {
    if (typeof window === 'undefined') return;
    const key = this.storageKey();
    if (!key) return;
    try {
      const raw = localStorage.getItem(key);
      if (!raw) return;
      const snap = JSON.parse(raw) as PersistedSnapshot;
      if (!snap || snap.v !== 1) return;
      if (Array.isArray(snap.projects)) {
        this.projects = snap.projects;
      }
      if (Array.isArray(snap.projectDetails)) {
        for (const [id, d] of snap.projectDetails) {
          if (id && d?.project?.id) {
            this.projectDetails.set(id, d);
          }
        }
      }
      if (Array.isArray(snap.threadDetails)) {
        for (const [id, d] of snap.threadDetails) {
          if (id && d?.thread?.id) {
            this.threadDetails.set(id, d);
          }
        }
      }
    } catch {
      // ignore corrupted storage
    }
  }

  private schedulePersist() {
    if (typeof window === 'undefined' || !this.scopeKey) return;
    if (this.persistTimer) window.clearTimeout(this.persistTimer);
    this.persistTimer = window.setTimeout(() => {
      this.persistTimer = null;
      this.persistNow();
    }, 500);
  }

  private persistNow() {
    const key = this.storageKey();
    if (!key || typeof window === 'undefined') return;
    try {
      // Keep recent projects and compact threads (last 20 msgs, recomputing oldestRowId/hasMore accurately).
      const recentProjects = Array.from(this.projectDetails.entries())
        .slice(-MAX_PERSISTED_PROJECTS)
        .map(([id, d]): [string, ProjectDetail] => {
          const allCoord = d.coordinatorMessages || [];
          const slicedCoord = allCoord.slice(-20);
          const trimmed = allCoord.length > slicedCoord.length;
          return [
            id,
            {
              ...d,
              coordinatorMessages: slicedCoord,
              coordinatorHasMore: Boolean(d.coordinatorHasMore || trimmed),
              coordinatorOldestRowId: trimmed
                ? slicedCoord[0]?.rowId || 0
                : d.coordinatorOldestRowId || slicedCoord[0]?.rowId || 0,
            },
          ];
        });
      const recentThreads = Array.from(this.threadDetails.entries())
        .slice(-MAX_PERSISTED_THREADS)
        .map(([id, d]): [string, ThreadDetail] => {
          const allMsgs = d.messages || [];
          const slicedMsgs = allMsgs.slice(-20);
          const trimmed = allMsgs.length > slicedMsgs.length;
          const runningActs = (d.activities || []).filter((a) => a.status === 'running');
          return [
            id,
            {
              ...d,
              messages: slicedMsgs,
              hasMoreMessages: Boolean(d.hasMoreMessages || trimmed),
              oldestMessageRowId: trimmed
                ? slicedMsgs[0]?.rowId || 0
                : d.oldestMessageRowId || slicedMsgs[0]?.rowId || 0,
              activities: runningActs,
              activitiesLoaded: d.activitySummary
                ? d.activitySummary.total === runningActs.length
                : d.activitiesLoaded,
            },
          ];
        });

      const snap: PersistedSnapshot = {
        v: 1,
        projects: this.projects || [],
        projectDetails: recentProjects,
        threadDetails: recentThreads,
      };
      const payload = JSON.stringify(snap);
      if (payload.length <= 1_800_000) {
        localStorage.setItem(key, payload);
      } else {
        // Fallback: persist projects + project details only if thread payloads grew large.
        localStorage.setItem(
          key,
          JSON.stringify({ v: 1, projects: snap.projects, projectDetails: recentProjects, threadDetails: [] }),
        );
      }
    } catch {
      // ignore storage quota errors
    }
  }

  // ---------- Projects ----------

  getProjects(): Project[] | null {
    return this.projects;
  }

  setProjects(list: Project[]) {
    this.projects = list;
    this.schedulePersist();
  }

  getProjectDetail(projectId: string): ProjectDetail | undefined {
    const d = this.projectDetails.get(projectId);
    if (d) {
      // Bump LRU order
      this.projectDetails.delete(projectId);
      this.projectDetails.set(projectId, d);
    }
    return d;
  }

  setProjectDetail(projectId: string, detail: ProjectDetail) {
    this.projectDetails.delete(projectId);
    this.projectDetails.set(projectId, detail);
    this.projectAt.set(projectId, Date.now());
    this.schedulePersist();
  }

  isProjectFresh(projectId: string, ttlMs = PREFETCH_COOLDOWN_MS): boolean {
    const ts = this.projectAt.get(projectId);
    return Boolean(ts && Date.now() - ts < ttlMs);
  }

  prefetchProject(projectId: string): void {
    if (!projectId || this.isProjectFresh(projectId) || this.inflightProjects.has(projectId)) return;
    const scopeSnap = this.scopeKey;
    const genSnap = this.generation;
    const p = api
      .getProject(projectId)
      .then((d) => {
        if (this.scopeKey === scopeSnap && this.generation === genSnap) {
          this.setProjectDetail(projectId, d);
        }
        return d;
      })
      .finally(() => {
        this.inflightProjects.delete(projectId);
      });
    this.inflightProjects.set(projectId, p);
    p.catch(() => {});
  }

  // ---------- Threads ----------

  getThreadDetail(threadId: string): ThreadDetail | undefined {
    const d = this.threadDetails.get(threadId);
    if (d) {
      this.threadDetails.delete(threadId);
      this.threadDetails.set(threadId, d);
    }
    return d;
  }

  setThreadDetail(threadId: string, detail: ThreadDetail) {
    this.threadDetails.delete(threadId);
    this.threadDetails.set(threadId, detail);
    this.threadAt.set(threadId, Date.now());
    while (this.threadDetails.size > MAX_MEMORY_THREADS) {
      const oldestKey = this.threadDetails.keys().next().value;
      if (oldestKey) {
        this.threadDetails.delete(oldestKey);
        this.threadAt.delete(oldestKey);
      } else {
        break;
      }
    }
    this.schedulePersist();
  }

  isThreadFresh(threadId: string, ttlMs = PREFETCH_COOLDOWN_MS): boolean {
    const ts = this.threadAt.get(threadId);
    return Boolean(ts && Date.now() - ts < ttlMs);
  }

  prefetchThread(threadId: string): void {
    if (!threadId || this.isThreadFresh(threadId) || this.inflightThreads.has(threadId)) return;
    const scopeSnap = this.scopeKey;
    const genSnap = this.generation;
    const p = api
      .getThread(threadId)
      .then((d) => {
        if (this.scopeKey !== scopeSnap || this.generation !== genSnap) return d;
        const prev = this.threadDetails.get(threadId);
        // Never overwrite already-expanded activities on a passive prefetch.
        if (prev && prev.activities.length > d.activities.length) {
          this.setThreadDetail(threadId, {
            ...d,
            activities: prev.activities,
            activitiesLoaded: prev.activitiesLoaded,
          });
        } else {
          this.setThreadDetail(threadId, d);
        }
        return d;
      })
      .finally(() => {
        this.inflightThreads.delete(threadId);
      });
    this.inflightThreads.set(threadId, p);
    p.catch(() => {});
  }

  prefetchTopThreads(threads: Thread[], limit = 3): void {
    const targets = threads
      .filter((t) => t.resolution === 'open')
      .slice(0, limit)
      .map((t) => t.id)
      .filter((id) => !this.isThreadFresh(id) && !this.inflightThreads.has(id));
    if (targets.length === 0) return;
    const genSnap = this.generation;
    // Stagger lightly so primary UI traffic always goes first.
    targets.forEach((tid, idx) => {
      const handle = window.setTimeout(() => {
        this.pendingTimers.delete(handle);
        if (this.generation !== genSnap) return;
        this.prefetchThread(tid);
      }, 220 + idx * 140);
      this.pendingTimers.add(handle);
    });
  }

  // ---------- Diffs ----------

  getThreadDiff(threadId: string): ThreadDiff | undefined {
    return this.threadDiffs.get(threadId);
  }

  setThreadDiff(threadId: string, diff: ThreadDiff) {
    this.threadDiffs.set(threadId, diff);
    this.diffAt.set(threadId, Date.now());
  }

  isDiffFresh(threadId: string, ttlMs = 30_000): boolean {
    const ts = this.diffAt.get(threadId);
    return Boolean(ts && Date.now() - ts < ttlMs);
  }

  // ---------- Context Tab (Memories & Docs) ----------

  getContextData(projectId: string): CachedContextData | undefined {
    return this.contextData.get(projectId);
  }

  setContextData(projectId: string, data: CachedContextData) {
    this.contextData.set(projectId, data);
  }

  // ---------- Artifacts & Files ----------

  getArtifact(id: string): { artifact: Artifact; content: string; mime?: string } | undefined {
    return this.artifacts.get(id);
  }

  setArtifact(id: string, data: { artifact: Artifact; content: string; mime?: string }) {
    this.artifacts.set(id, data);
  }

  getFileView(key: string): CachedFileView | undefined {
    const v = this.files.get(key);
    if (v) {
      this.files.delete(key);
      this.files.set(key, v);
    }
    return v;
  }

  setFileView(key: string, data: CachedFileView) {
    this.files.delete(key);
    this.files.set(key, data);
    while (this.files.size > MAX_MEMORY_FILES) {
      const oldestKey = this.files.keys().next().value;
      if (oldestKey) this.files.delete(oldestKey);
      else break;
    }
  }
}

export const swrCache = new AguSWRCache();
